package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/web"
)

func dualStackRRDCommand(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	command := filepath.Join(dir, "rrdtool")
	script := `#!/bin/sh
case "$2" in
*/Network/v4.rrd) loss=0; median=0.010 ;;
*/Network/v6~agent6.rrd) loss=3; median=NaN ;;
*) exit 2 ;;
esac
case "$1" in
create) : > "$2" ;;
update) : ;;
info)
  printf 'rrd_version = "0003"\nstep = 30\n'
  index=0
  for name in uptime loss median ping1 ping2 ping3; do
    max=NaN
    if [ "$name" = loss ]; then max=3.0; fi
    printf 'ds[%s].index = %s\nds[%s].type = "GAUGE"\nds[%s].minimal_heartbeat = 60\nds[%s].min = 0.0\nds[%s].max = %s\n' "$name" "$index" "$name" "$name" "$name" "$name" "$max"
    index=$((index+1))
  done ;;
fetch)
  printf 'uptime loss median ping1 ping2 ping3\n\n'
  printf '1700000000: NaN %s %s %s %s %s\n' "$loss" "$median" "$median" "$median" "$median"
  printf '1700000030: NaN %s %s %s %s %s\n' "$loss" "$median" "$median" "$median" "$median" ;;
*) exit 3 ;;
esac
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return command
}

func TestSmokeDualStackConfiguredDisplayNameThroughHistory(t *testing.T) {
	cfg := dualStackAppFixture(t)
	comparisons, err := loadDualStackJSON(t, dualStackFixtureJSON, cfg)
	if err != nil {
		t.Fatal(err)
	}
	command := dualStackRRDCommand(t)
	stores := make(map[string]*rrd.SmokeOutput)
	for name, spec := range cfg.SmokeRRD {
		spec.Command = command
		cfg.SmokeRRD[name] = spec
		stores[name], err = rrd.NewSmoke(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
	}
	dashboard, err := web.NewDashboard(2)
	if err != nil {
		t.Fatal(err)
	}
	remote := make(map[string]remoteSmokeOutput)
	if err := registerArchivedSmokeSenders(context.Background(), &cfg, remote); err != nil {
		t.Fatal(err)
	}
	remoteSource := comparisons[0].IPv6.Source
	if remote[remoteSource].sender != "Friendly IPv6 label" {
		t.Fatalf("native display label unexpectedly replaced: %#v", remote[remoteSource])
	}
	dashboard.ConfigureTargets(cfg.Targets)
	dashboard.ConfigureGroupPlots(cfg.GroupPlots)
	dashboard.ConfigureTargetTree(cfg.TargetTree)
	configureHistory(dashboard, cfg, nil, nil, stores, remote)
	if err := dashboard.ConfigureSmokeDualStackComparisons(comparisons); err != nil {
		t.Fatalf("configured display_name blocked actual sender identity: %v", err)
	}
	response := httptest.NewRecorder()
	path := "/smoke-dualstack?source=" + comparisons[0].Source + "&group=targets&range=1h&until=1700000100"
	dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	body := response.Body.String()
	for _, want := range []string{
		"Sender: local", "Sender: agent6",
		`data-family="IPv4" data-state="measured"`,
		`data-family="IPv6" data-state="loss"`,
		"Latest loss: 0.0%", "Latest loss: 100.0%", "Latest median: 10.00 ms",
	} {
		if response.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Fatalf("missing %q through native history wiring: %d %s", want, response.Code, body)
		}
	}
	// Legacy history continues to display the friendly label, while the
	// comparison validator must not accept that label as sender identity.
	dashboard.ConfigureSmokeDetailHistory(func(context.Context, string, string, string, int64, map[string]any) (web.SmokeHistorySeries, error) {
		return web.SmokeHistorySeries{From: 1, Until: 3, Step: 1, Points: []web.SmokeHistoryPoint{
			{Median: 1, Loss: 0, Pings: []float64{1}}, {Median: 2, Loss: 0, Pings: []float64{2}},
		}}, nil
	})
	response = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source="+remoteSource+"&host=2001:db8::1", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Friendly IPv6 label") {
		t.Fatalf("legacy sender display name changed: %d %s", response.Code, response.Body)
	}
	comparisons[0].IPv6.Sender = "Friendly IPv6 label"
	if err := dashboard.ConfigureSmokeDualStackComparisons(comparisons); err == nil {
		t.Fatal("presentation label accepted as actual sender identity")
	}
}

func TestSmokeArchiveSenderIdentity(t *testing.T) {
	for _, tc := range []struct{ remote, local, want string }{
		{"smoke_target~agent6", "smoke_target", "agent6"},
		{"smoke_target~Friendly label", "smoke_target", ""},
		{"smoke_target~local", "smoke_target", ""},
		{"smoke_target~agent6~another", "smoke_target", ""},
		{"smoke_target~../agent6", "smoke_target", ""},
		{"unrelated~agent6", "smoke_target", ""},
	} {
		if got := smokeArchiveSenderIdentity(tc.remote, tc.local); got != tc.want {
			t.Errorf("archive identity %q/%q: got %q want %q", tc.remote, tc.local, got, tc.want)
		}
	}
}
