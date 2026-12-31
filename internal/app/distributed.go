package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-zeromq/zmq4"
	"gopkg.in/yaml.v3"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/web"
	"github.com/rpinz/ashtray/internal/zeromq"
)

type ReceiverConfig struct {
	Name, DataID, Type, Endpoint string
}

type DashboardConfig struct {
	Bind              string
	DashboardAuthFile string
	Limit             int
	HistoryLimits     map[string]int
	Receivers         []ReceiverConfig
	Warnings          []string
	Targets           []web.Target
	Layout            *web.Layout
	layoutReload      *layoutReloader
	GroupPlots        []web.GroupPlot
	LegacyGraphs      map[string]web.GroupPlot
	Logging           *logging.Config
}

// LoadDashboardConfig loads the supported subset of a standalone Vodka config.
func LoadDashboardConfig(home string) (DashboardConfig, error) {
	data, path, err := readConfig(home)
	if err != nil {
		return DashboardConfig{}, err
	}
	var raw struct {
		Data    []map[string]any `yaml:"data"`
		Apps    map[string]any   `yaml:"apps"`
		Plugins []map[string]any `yaml:"plugins"`
		Logging map[string]any   `yaml:"logging"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&raw); err != nil {
		return DashboardConfig{}, fmt.Errorf("parse %s: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return DashboardConfig{}, fmt.Errorf("parse %s: expected one YAML document", path)
	}
	cfg := DashboardConfig{Bind: "127.0.0.1:7021", Limit: 500, HistoryLimits: make(map[string]int)}
	if len(raw.Apps) > 0 {
		cfg.Layout, err = dashboardLayout(raw.Apps)
		if err != nil {
			return DashboardConfig{}, err
		}
		if cfg.Layout != nil {
			cfg.layoutReload = newLayoutReloader(raw.Apps)
		}
		cfg.Warnings = append(cfg.Warnings, "graphsrv graphs, layouts and routes are supported only in part")
	}
	cfg.Targets, err = distributedTargets(raw.Apps)
	if err != nil {
		return DashboardConfig{}, err
	}
	var warnings []string
	cfg.GroupPlots, warnings, err = groupPlots(raw.Apps, make(map[graphGroup]string), nil, cfg.Targets)
	if err != nil {
		return DashboardConfig{}, err
	}
	cfg.Warnings = append(cfg.Warnings, warnings...)
	cfg.LegacyGraphs = legacyGraphDefinitions(raw.Apps)
	if len(raw.Logging) > 0 {
		cfg.Logging, err = logging.Parse(raw.Logging)
		if err != nil {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("unsupported logging configuration; using Go defaults: %v", err))
		}
	}
	types := make(map[string]bool)
	for _, entry := range raw.Data {
		for key := range entry {
			if key != "type" && key != "handlers" {
				cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("dashboard data option %q is not yet supported", key))
			}
		}
		kind, ok := entry["type"].(string)
		if !ok || (kind != "fping" && kind != "fping_mtr" && kind != "logparse") {
			return DashboardConfig{}, fmt.Errorf("unsupported dashboard data type %v", entry["type"])
		}
		types[kind] = true
		handlers, ok := entry["handlers"].([]any)
		if !ok {
			return DashboardConfig{}, fmt.Errorf("data type %q requires handlers", kind)
		}
		for _, value := range handlers {
			handler, ok := value.(map[string]any)
			if !ok {
				return DashboardConfig{}, errors.New("invalid data handler")
			}
			for key := range handler {
				switch key {
				case "type", "index", "container", "limit":
				default:
					cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("dashboard handler option %q is not yet supported", key))
				}
			}
			switch handler["type"] {
			case "index":
				if handler["index"] != "host" && handler["index"] != "path" {
					return DashboardConfig{}, fmt.Errorf("unsupported data index %v", handler["index"])
				}
			case "store":
				if container, ok := handler["container"]; ok && container != "list" {
					return DashboardConfig{}, fmt.Errorf("unsupported store container %v", container)
				}
				limit, err := positiveInt(handler, "limit", 500)
				if err != nil {
					return DashboardConfig{}, err
				}
				if previous, exists := cfg.HistoryLimits[kind]; exists && previous != limit {
					return DashboardConfig{}, fmt.Errorf("conflicting history limits for %q", kind)
				}
				cfg.HistoryLimits[kind] = limit
			default:
				return DashboardConfig{}, fmt.Errorf("unsupported data handler %v", handler["type"])
			}
		}
	}
	names := make(map[string]bool)
	httpFound := false
	for _, node := range raw.Plugins {
		name, _ := node["name"].(string)
		kind, _ := node["type"].(string)
		if name == "" || names[name] {
			return DashboardConfig{}, fmt.Errorf("missing or duplicate plugin name %q", name)
		}
		names[name] = true
		switch kind {
		case "zeromq_probe":
			endpoint, _ := node["bind"].(string)
			dataType, _ := node["data"].(string)
			id := name
			if value, ok := node["data_id"]; ok {
				var valid bool
				id, valid = value.(string)
				if !valid {
					return DashboardConfig{}, fmt.Errorf("receiver %q: invalid data_id", name)
				}
				if id == "" {
					id = name
				}
			}
			if endpoint == "" || !types[dataType] {
				return DashboardConfig{}, fmt.Errorf("receiver %q requires bind and a configured data type", name)
			}
			if err := zeromq.ValidateEndpoint(endpoint); err != nil {
				return DashboardConfig{}, fmt.Errorf("receiver %q: %w", name, err)
			}
			cfg.Receivers = append(cfg.Receivers, ReceiverConfig{Name: name, DataID: id, Type: dataType, Endpoint: endpoint})
			for key := range node {
				switch key {
				case "name", "type", "bind", "data", "data_id", "interval", "async":
				default:
					return DashboardConfig{}, fmt.Errorf("receiver %q: unsupported option %q", name, key)
				}
			}
		case "flask":
			if httpFound {
				return DashboardConfig{}, errors.New("multiple HTTP plugins are not supported")
			}
			httpFound = true
			if value, ok := node["bind"]; ok {
				var valid bool
				cfg.Bind, valid = value.(string)
				if !valid || cfg.Bind == "" {
					return DashboardConfig{}, errors.New("invalid HTTP bind address")
				}
			}
			cfg.Warnings = append(cfg.Warnings, "Flask server options and custom routes are not yet supported")
		default:
			return DashboardConfig{}, fmt.Errorf("unsupported dashboard plugin %q", kind)
		}
	}
	if !httpFound || len(cfg.Receivers) == 0 {
		return DashboardConfig{}, errors.New("dashboard requires an HTTP plugin and at least one receiver")
	}
	cfg.Warnings = append(cfg.Warnings, "ZeroMQ receiver interval and async settings are not applied by the Go preview")
	return cfg, nil
}

// RunDashboard receives messages and serves the standalone HTMX dashboard.
func RunDashboard(ctx context.Context, listener net.Listener, cfg DashboardConfig) error {
	if listener == nil || len(cfg.Receivers) == 0 {
		return errors.New("dashboard requires a listener and receivers")
	}
	auth, err := web.LoadDashboardAuth(cfg.DashboardAuthFile)
	if err != nil {
		return err
	}
	dashboard, err := web.NewDashboard(cfg.Limit)
	if err != nil {
		return err
	}
	if err := dashboard.ConfigureTypeLimits(cfg.HistoryLimits); err != nil {
		return err
	}
	dashboard.ConfigureTargets(cfg.Targets)
	dashboard.ConfigureGroupPlots(cfg.GroupPlots)
	dashboard.ConfigureLegacyGraphs(cfg.LegacyGraphs)
	dashboard.ConfigureLayout(cfg.Layout)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	server := &http.Server{Handler: auth.Protect(layoutHandler(dashboard, cfg.layoutReload)), ReadHeaderTimeout: 10 * time.Second}
	errs := make(chan error, len(cfg.Receivers)+1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errs <- fmt.Errorf("HTTP server: %w", err)
		}
	}()
	for _, receiver := range cfg.Receivers {
		receiver := receiver
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := receive(ctx, receiver, dashboard); err != nil && ctx.Err() == nil {
				errs <- fmt.Errorf("receiver %q: %w", receiver.Name, err)
			}
		}()
	}
	var result error
	select {
	case result = <-errs:
	case <-ctx.Done():
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if err := server.Shutdown(shutdown); err != nil {
		_ = server.Close()
		result = errors.Join(result, fmt.Errorf("HTTP server shutdown: %w", err))
	}
	wg.Wait()
	return result
}

func receive(ctx context.Context, cfg ReceiverConfig, dashboard *web.Dashboard) error {
	for {
		socket := zmq4.NewSub(ctx, zmq4.WithDialerMaxRetries(0), zmq4.WithDialerTimeout(2*time.Second))
		if err := socket.SetOption(zmq4.OptionSubscribe, ""); err != nil {
			_ = socket.Close()
			return err
		}
		err := socket.Dial(cfg.Endpoint)
		if err == nil {
			err = receiveFrames(socket, cfg, dashboard)
		}
		closeErr := socket.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var unknown zmq4.UnknownTransportError
		if errors.As(err, &unknown) {
			return err
		}
		logging.Printf("vodka", "WARNING", "receiver %q: connection lost or unavailable: %v", cfg.Name, err)
		if closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			logging.Printf("vodka", "WARNING", "receiver %q: close: %v", cfg.Name, closeErr)
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func receiveFrames(socket zmq4.Socket, cfg ReceiverConfig, dashboard *web.Dashboard) error {
	for {
		frame, err := socket.Recv()
		if err != nil {
			return err
		}
		if len(frame.Frames) != 1 {
			logging.Printf("vodka", "WARNING", "receiver %q: expected one JSON frame, got %d", cfg.Name, len(frame.Frames))
			continue
		}
		msg, err := decodeMessage(frame.Frames[0])
		if err != nil {
			logging.Printf("vodka", "WARNING", "receiver %q: invalid JSON: %v", cfg.Name, err)
			continue
		}
		msg.Type, msg.Source = cfg.Type, cfg.DataID
		if err := dashboard.Emit(msg); err != nil {
			logging.Printf("vodka", "WARNING", "receiver %q: invalid message: %v", cfg.Name, err)
		}
	}

}

func decodeMessage(data []byte) (message.Message, error) {
	var msg message.Message
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&msg); err != nil {
		return message.Message{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return message.Message{}, err
		}
		return message.Message{}, errors.New("multiple JSON values")
	}
	return msg, nil
}
