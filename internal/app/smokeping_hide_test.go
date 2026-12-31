package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/web"
)

func TestSmokePingHiddenTargets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := `*** General ***
datadir = /tmp/data
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ FPing
binary = /bin/true
*** Presentation ***
literalsearch = yes
*** Targets ***
probe = FPing
+ private
menu = PrivateGroup
hide = yes
++ child
menu = PrivateChild
host = hidden.example
hide = no
+ hiddenleaf
menu = HiddenLeaf
host = other.example
hide = yes
+ visible
menu = VisibleTarget
host = visible.example
`
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Probes) != 3 || len(cfg.SmokeTargets) != 3 {
		t.Fatalf("hidden targets must still be measured: %#v", cfg.SmokeTargets)
	}
	if !cfg.TargetSearchLiteral {
		t.Fatal("native literal search setting was not propagated")
	}
	dashboard, err := web.NewDashboard(10)
	if err != nil {
		t.Fatal(err)
	}
	hiddenSource := smokeSourceID("private/child")
	remoteSource := hiddenSource + "~agent"
	cfg.Targets = append(cfg.Targets, web.Target{Source: remoteSource, Host: "hidden.example", Name: "RemotePrivate", Groups: []string{"targets"}})
	cfg.GroupPlots = append(cfg.GroupPlots, web.GroupPlot{Source: remoteSource, Name: "targets", Field: "median", DisplayName: "RemotePrivate"})
	dashboard.ConfigureTargets(cfg.Targets)
	dashboard.ConfigureGroupPlots(cfg.GroupPlots)
	dashboard.ConfigureLayout(cfg.Layout)
	dashboard.ConfigureTargetTree(cfg.TargetTree)
	dashboard.ConfigureTargetSearch(cfg.TargetSearchLiteral)
	dashboard.ConfigureRemoteSmokeTargets([]web.RemoteSmokeTarget{{Source: remoteSource, LocalSource: hiddenSource, Host: "hidden.example", Sender: "agent"}})
	for _, sample := range []struct{ source, host string }{
		{hiddenSource, "hidden.example"}, {smokeSourceID("hiddenleaf"), "other.example"},
		{smokeSourceID("visible"), "visible.example"}, {remoteSource, "hidden.example"},
	} {
		if err := dashboard.Emit(message.Message{Type: "fping", Source: sample.source, TS: 42, Data: []map[string]any{
			{"host": sample.host, "min": 1.0, "avg": 2.0, "max": 3.0, "median": 2.0, "loss": 0.0, "cnt": 3, "data": []float64{1, 2, 3}},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, endpoint := range []string{"/", "/fragments/targets"} {
		response := httptest.NewRecorder()
		dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, endpoint, nil))
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, "VisibleTarget") {
			t.Fatalf("visible target missing: %d %s", response.Code, body)
		}
		for _, hidden := range []string{"PrivateGroup", "PrivateChild", "HiddenLeaf", "hidden.example", "other.example", "RemotePrivate"} {
			if strings.Contains(body, hidden) {
				t.Errorf("%s exposes hidden item %q", endpoint, hidden)
			}
		}
	}
	search := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(search, httptest.NewRequest(http.MethodGet, "/target-search?filter=Target", nil))
	if search.Code != http.StatusOK || !strings.Contains(search.Body.String(), "VisibleTarget") ||
		strings.Contains(search.Body.String(), "PrivateChild") || strings.Contains(search.Body.String(), "HiddenLeaf") {
		t.Fatalf("search did not preserve native hidden targets: %d %s", search.Code, search.Body)
	}
	search = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(search, httptest.NewRequest(http.MethodGet, "/target-search?filter=Visible.Target", nil))
	if !strings.Contains(search.Body.String(), "No matching targets") {
		t.Fatalf("native literal search interpreted regex: %s", search.Body)
	}
	for _, direct := range []struct{ source, label string }{{hiddenSource, "PrivateChild"}, {remoteSource, "RemotePrivate"}} {
		response := httptest.NewRecorder()
		q := url.Values{"source": {direct.source}, "group": {"targets"}}
		dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/group?"+q.Encode(), nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), direct.label) {
			t.Fatalf("direct link to hidden target failed: %d %s", response.Code, response.Body)
		}
	}
}
