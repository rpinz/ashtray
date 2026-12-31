package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/web"
)

func TestSmokePingAlternateHierarchyNavigation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	config := `*** General ***
datadir = /tmp/data
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ FPing
binary = /bin/true
*** Presentation ***
+ hierarchies
++ owner
title = Owner
++ location
title = Location
*** Targets ***
probe = FPing
+ private
hide = yes
++ child
menu = AlternateChild
host = hidden.example
parents = owner:/Team location:/
+ public
menu = Public
host = visible.example
`
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Probes) != 2 || len(cfg.SmokeRRD) != 2 || len(cfg.SmokeTargets) != 2 {
		t.Fatalf("alternate links allocated measurements: probes=%d rrd=%d targets=%d", len(cfg.Probes), len(cfg.SmokeRRD), len(cfg.SmokeTargets))
	}
	d, err := web.NewDashboard(10)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureTargets(cfg.Targets)
	d.ConfigureGroupPlots(cfg.GroupPlots)
	d.ConfigureLayout(cfg.Layout)
	d.ConfigureTargetTree(cfg.TargetTree)
	d.ConfigureRemoteSmokeTargets([]web.RemoteSmokeTarget{{Source: smokeSourceID("private/child") + "~edge",
		LocalSource: smokeSourceID("private/child"), Host: "hidden.example", Sender: "Edge"}})
	for _, tc := range []struct {
		path, present, absent string
	}{
		{"/", "Public", "AlternateChild"},
		{"/?hierarchy=owner", "AlternateChild", "Public"},
		{"/fragments/navigation?hierarchy=location", "AlternateChild", "Public"},
		{"/target-search?filter=AlternateChild&hierarchy=owner", "AlternateChild", "No matching targets"},
		{"/target-search?filter=AlternateChild", "No matching targets", "AlternateChild</a>"},
	} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, tc.path, nil))
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, tc.present) || strings.Contains(body, tc.absent) {
			t.Errorf("%s: unexpected response %d: %s", tc.path, response.Code, body)
		}
		if strings.Contains(tc.path, "hierarchy=owner") &&
			!strings.Contains(body, "source="+smokeSourceID("private/child")+"&amp;group=targets&amp;hierarchy=owner") {
			t.Errorf("%s: alternate link does not preserve physical target and hierarchy: %s", tc.path, body)
		}
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/?hierarchy=unknown", nil))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unknown hierarchy: %d", response.Code)
	}
	for _, sample := range []struct{ path, host string }{{"private/child", "hidden.example"}, {"public", "visible.example"}} {
		if err := d.Emit(message.Message{Type: "fping", Source: smokeSourceID(sample.path), TS: 42, Data: []map[string]any{{
			"host": sample.host, "min": 1.0, "max": 1.0, "avg": 1.0, "median": 1.0, "loss": 0.0, "cnt": 1, "data": []float64{1},
		}}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ path, present, absent string }{
		{"/live", "visible.example", "hidden.example"},
		{"/live?hierarchy=owner", "hidden.example", "visible.example"},
	} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), tc.present) || strings.Contains(response.Body.String(), tc.absent) {
			t.Errorf("%s: wrong visible live sources: %s", tc.path, response.Body)
		}
	}
	group := httptest.NewRecorder()
	d.Handler().ServeHTTP(group, httptest.NewRequest(http.MethodGet, "/group?source="+smokeSourceID("private/child")+"&group=targets&hierarchy=owner", nil))
	if group.Code != http.StatusOK || !strings.Contains(group.Body.String(), `value="owner" selected`) ||
		!strings.Contains(group.Body.String(), `name="source" value="`+smokeSourceID("private/child")+`"`) ||
		!strings.Contains(group.Body.String(), "Edge live") {
		t.Fatalf("group did not retain hierarchy selection: %d %s", group.Code, group.Body)
	}
}
