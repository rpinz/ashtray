package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/web"
	"gopkg.in/yaml.v3"
)

type layoutReloader struct {
	apps map[string]any
	path string
}

func newLayoutReloader(apps map[string]any) *layoutReloader {
	graphsrv := apps["graphsrv"].(map[string]any)
	return &layoutReloader{apps: apps, path: graphsrv["layout_config_file"].(string)}
}

func sameLayoutFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

type layoutController struct {
	mu        sync.Mutex
	dashboard *web.Dashboard
	reloader  *layoutReloader
	loaded    os.FileInfo
}

func (c *layoutController) readLayout(reloader *layoutReloader) (*web.Layout, os.FileInfo, error) {
	if reloader == nil {
		return nil, nil, nil
	}
	before, err := os.Stat(reloader.path)
	if err != nil {
		return nil, nil, fmt.Errorf("stat layout %q: %w", reloader.path, err)
	}
	if !before.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("layout %q is not a regular file", reloader.path)
	}
	layout, err := dashboardLayout(reloader.apps)
	if err != nil {
		return nil, nil, err
	}
	after, err := os.Stat(reloader.path)
	if err != nil {
		return nil, nil, fmt.Errorf("stat layout %q: %w", reloader.path, err)
	}
	if !sameLayoutFile(before, after) {
		return nil, nil, fmt.Errorf("layout %q changed during reload", reloader.path)
	}
	return layout, after, nil
}

func (c *layoutController) refresh() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reloader == nil {
		return nil
	}
	before, err := os.Stat(c.reloader.path)
	if err != nil {
		c.loaded = nil
		return fmt.Errorf("stat layout %q: %w", c.reloader.path, err)
	}
	if sameLayoutFile(before, c.loaded) {
		return nil
	}
	layout, after, err := c.readLayout(c.reloader)
	if err != nil {
		c.loaded = nil
		return err
	}
	c.dashboard.ConfigureLayout(layout)
	c.loaded = after
	return nil
}

// reloadableSource removes the main-config fields that can be changed in place.
func reloadableSource(data []byte, layout bool) (map[string]any, error) {
	var source map[string]any
	if err := yaml.Unmarshal(data, &source); err != nil {
		return nil, err
	}
	plugins, _ := source["plugins"].([]any)
	pluginTypes := make(map[string]string)
	for _, entry := range plugins {
		plugin, _ := entry.(map[string]any)
		name, _ := plugin["name"].(string)
		kind, _ := plugin["type"].(string)
		pluginTypes[name] = kind
		if kind == "fping" {
			delete(plugin, "interval")
		}
		if !layout || plugin["type"] != "vodka" {
			continue
		}
		apps, _ := plugin["apps"].(map[string]any)
		graphsrv, _ := apps["graphsrv"].(map[string]any)
		delete(graphsrv, "layout_config_file")
	}
	probes, _ := source["probes"].([]any)
	for _, entry := range probes {
		probe, _ := entry.(map[string]any)
		kind, _ := probe["type"].(string)
		if pluginKind, found := pluginTypes[kind]; found {
			kind = pluginKind
		}
		if kind == "fping" {
			delete(probe, "interval")
		}
	}
	return source, nil
}

// ReloadLoggingUnchanged checks the original logging section, including options
// that the runtime only warns about and does not translate.
func ReloadLoggingUnchanged(current, candidate Config) bool {
	if len(current.reloadSource) == 0 || len(candidate.reloadSource) == 0 {
		return false
	}
	old, err := reloadableSource(current.reloadSource, false)
	if err != nil {
		return false
	}
	next, err := reloadableSource(candidate.reloadSource, false)
	return err == nil && reflect.DeepEqual(old["logging"], next["logging"])
}

func validateReload(current, candidate Config) (map[string]time.Duration, error) {
	if len(current.reloadSource) == 0 || len(candidate.reloadSource) == 0 {
		return nil, errors.New("configuration reload requires Ashtray YAML configuration")
	}
	if current.SmokeSerialSchedule != nil || len(current.SmokeSchedules) != 0 {
		return nil, errors.New("scheduled SmokePing probes cannot be reloaded")
	}
	oldSource, err := reloadableSource(current.reloadSource, current.DashboardOutput != "")
	if err != nil {
		return nil, err
	}
	newSource, err := reloadableSource(candidate.reloadSource, current.DashboardOutput != "")
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(oldSource, newSource) {
		return nil, errors.New("only fping intervals and apps.graphsrv.layout_config_file can change during reload")
	}
	if len(current.Probes) != len(candidate.Probes) {
		return nil, errors.New("changing fping probes requires a restart")
	}
	intervals := make(map[string]time.Duration, len(candidate.Probes))
	for i, old := range current.Probes {
		next := candidate.Probes[i]
		if next.Interval <= 0 {
			return nil, fmt.Errorf("fping probe %q requires a positive interval", next.Name)
		}
		intervals[next.Name] = next.Interval
		old.Interval, next.Interval = 0, 0
		if !reflect.DeepEqual(old, next) {
			return nil, errors.New("changing fping settings other than interval requires a restart")
		}
	}
	return intervals, nil
}

func (c *layoutController) replace(ctx context.Context, current, candidate Config) error {
	return c.replaceConfig(ctx, current, &candidate)
}

func (c *layoutController) replaceConfig(ctx context.Context, current Config, candidate *Config) error {
	if _, err := validateReload(current, *candidate); err != nil {
		return err
	}
	layout, loaded, err := c.readLayout(candidate.layoutReload)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	c.dashboard.ConfigureLayout(layout)
	c.reloader, c.loaded = candidate.layoutReload, loaded
	candidate.Layout = layout
	return nil
}

func (c *layoutController) handler() http.Handler {
	handler := c.dashboard.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if r.Method == http.MethodGet && (path == "/" || path == "/group" || path == "/live" ||
			path == "/fragments/targets" || path == "/fragments/group" || path == "/fragments/live" ||
			strings.HasPrefix(path, "/view/")) {
			if err := c.refresh(); err != nil {
				logging.Printf("vodka", "ERROR", "dashboard layout reload: %v", err)
			}
		}
		handler.ServeHTTP(w, r)
	})
}

func layoutHandler(dashboard *web.Dashboard, reloader *layoutReloader) http.Handler {
	return (&layoutController{dashboard: dashboard, reloader: reloader}).handler()
}
