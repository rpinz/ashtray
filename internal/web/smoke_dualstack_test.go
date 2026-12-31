package web

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSmokeDualStackLoadsAndDisplaysEachFamilyIndependently(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"v4": "192.0.2.4"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "v6", Host: "2001:db8::6", Sender: "Western sender", SenderIdentity: "sender-west", History: true}})
	d.ConfigureSmokeHistoryPresentation([]SmokeHistoryRange{{Label: "Hour", Range: "1h"}}, 600, 200)
	calls := make([]string, 0, 2)
	d.ConfigureSmokeHistory(map[string]bool{"v4": true, "v6": true}, func(_ context.Context, source, host, span string, end int64, row map[string]any) (SmokeHistorySeries, error) {
		calls = append(calls, source+"/"+host)
		if span != "-1h" || end != 1700000000 || row["host"] != host {
			t.Errorf("history fetch %s/%s had unexpected arguments: %q %d %#v", source, host, span, end, row)
		}
		switch source {
		case "v4":
			return SmokeHistorySeries{From: 1699996400, Until: 1700000000, Step: 1800, Points: []SmokeHistoryPoint{
				{Loss: math.NaN(), Median: 8},
				{Loss: .25, Median: 12},
			}}, nil
		case "v6":
			return SmokeHistorySeries{From: 1699996400, Until: 1700000000, Step: 1800, Points: []SmokeHistoryPoint{
				{Loss: 1, Median: math.NaN()},
				{Loss: 1, Median: math.NaN()},
			}}, nil
		default:
			return SmokeHistorySeries{}, errors.New("unexpected source")
		}
	})
	comparison := SmokeDualStackComparison{
		Source: "site", Group: "edge", Label: "Edge target",
		IPv4: SmokeDualStackMember{Source: "v4", Host: "192.0.2.4", Sender: SmokeDualStackLocalSender, Address: "192.0.2.4"},
		IPv6: SmokeDualStackMember{Source: "v6", Host: "2001:db8::6", Sender: "sender-west", Address: "2001:db8::6"},
	}
	if err := d.ConfigureSmokeDualStackComparisons([]SmokeDualStackComparison{comparison}); err != nil {
		t.Fatal(err)
	}

	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-dualstack?source=site&group=edge&range=1h&until=1700000000", nil))
	body := response.Body.String()
	for _, want := range []string{
		"IPv4 / IPv6 history: Edge target",
		`data-family="IPv4" data-state="loss"`,
		`data-family="IPv6" data-state="loss"`,
		"Sender: local", "Sender: sender-west", "192.0.2.4", "2001:db8::6",
		"Latest loss: 25.0%", "Latest loss: 100.0%",
		"Latest median: 12.00 ms", "Latest median: unknown ms",
		"Unknown packet loss", "No combined health value is calculated",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("response missing %q: %s", want, body)
		}
	}
	if response.Code != http.StatusOK || strings.Join(calls, ",") != "v4/192.0.2.4,v6/2001:db8::6" {
		t.Fatalf("family histories were not fetched independently: status=%d calls=%v body=%s", response.Code, calls, body)
	}
}

func TestSmokeDualStackAxesMatchArchiveIntervals(t *testing.T) {
	panel := smokeDualStackPanelFromSeries(smokeDualStackPanel{}, SmokeHistorySeries{
		From: 1704067200, Until: 1704067380, Step: 60,
		Points: []SmokeHistoryPoint{{Median: 2, Loss: 0}, {Median: math.NaN(), Loss: math.NaN()}, {Median: 8, Loss: 1}},
	})
	if panel.LatencyAxes.Values != [5]string{"8", "6", "4", "2", "0"} ||
		panel.LossAxes.Values != [5]string{"100", "75", "50", "25", "0"} ||
		panel.LatencyAxes.Times[0].Timestamp != "2024-01-01T00:00:00Z" ||
		panel.LatencyAxes.Times[4].Timestamp != "2024-01-01T00:03:00Z" {
		t.Fatalf("unexpected axes: %+v %+v", panel.LatencyAxes, panel.LossAxes)
	}
	if panel.Points[0].X != "100.00" || panel.Points[0].LossX != "0.00" ||
		panel.Points[0].LossWidth != "100.0000" || panel.Points[0].MedianY != "72.50" ||
		panel.Points[2].X != "300.00" || panel.Points[2].LossY != "0.00" ||
		panel.Points[1].HasMedian || panel.Points[1].HasLoss || len(panel.MedianLines) != 0 {
		t.Fatalf("incorrect interval geometry or gap: %+v", panel)
	}
}

func TestBrowserSmokeDualStackAxesAlign(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test graph axes in a browser")
	}
	d := dualStackNavigationFixture(t)
	d.ConfigureSmokeHistory(map[string]bool{"v4": true, "v6~edge": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1704067200, Until: 1704067380, Step: 60,
			Points: []SmokeHistoryPoint{{Median: 2, Loss: 0}, {Median: 4, Loss: .25}, {Median: 8, Loss: 1}}}, nil
	})
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/axis-test" {
			handler.ServeHTTP(w, r)
			return
		}
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/smoke-dualstack?source=compare&group=families&range=1h&until=1704067380", nil)
		req.Header.Set("HX-Request", "true")
		handler.ServeHTTP(recorder, req)
		fmt.Fprintf(w, `<!doctype html><link rel="stylesheet" href="/static/dashboard.css"><div id="fixture">%s</div>
<script>
const plots = [...document.querySelectorAll(".dualstack-panel .history-plot")];
let ok = plots.length === 4;
for (const width of [250, 390, 1000]) {
 document.getElementById("fixture").style.width = width + "px";
 for (const plot of plots) {
  const svg = plot.querySelector("svg").getBoundingClientRect();
  const loss = !!plot.querySelector(".dualstack-loss");
  const ticks = [...plot.querySelectorAll(".history-y-axis span")];
  ok = ok && ticks.length === 5 && ticks.every((tick, i) => {
    const r = tick.getBoundingClientRect();
    const y = loss ? i * 25 : 5 + i * 22.5;
    return Math.abs(r.top + r.height / 2 - (svg.top + svg.height * y / 100)) < 2;
  });
  const labels = [...plot.querySelectorAll(".history-time-tick")].filter(t => getComputedStyle(t).display !== "none");
  const rects = labels.map(t => t.getBoundingClientRect());
  ok = ok && rects.every((r, i) => i === 0 || rects[i-1].right <= r.left + 0.1);
  ok = ok && plot.querySelectorAll(".graph-grid line").length === 10;
 }
}
document.body.dataset.result = String(ok);
</script>`, recorder.Body.String())
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking", "--no-first-run",
		"--user-data-dir="+filepath.Join(t.TempDir(), "chrome"), "--virtual-time-budget=5000", "--dump-dom", server.URL+"/axis-test")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="true"`) {
		t.Fatalf("dual-stack axes: %v: %s", err, output)
	}
}

func TestSmokeDualStackKeepsMissingFamilyUnknown(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"v4": "192.0.2.1", "v6": "2001:db8::1"})
	d.ConfigureSmokeHistory(map[string]bool{"v4": true, "v6": true}, func(_ context.Context, source, _, _ string, _ int64, _ map[string]any) (SmokeHistorySeries, error) {
		if source == "v6" {
			return SmokeHistorySeries{}, errors.New("history unavailable")
		}
		return SmokeHistorySeries{From: 1, Until: 2, Step: 1, Points: []SmokeHistoryPoint{{Loss: 0, Median: 2}}}, nil
	})
	err := d.ConfigureSmokeDualStackComparisons([]SmokeDualStackComparison{{
		Source: "c", Group: "g",
		IPv4: SmokeDualStackMember{Source: "v4", Host: "192.0.2.1", Sender: SmokeDualStackLocalSender, Address: "192.0.2.1"},
		IPv6: SmokeDualStackMember{Source: "v6", Host: "2001:db8::1", Sender: SmokeDualStackLocalSender, Address: "2001:db8::1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-dualstack?source=c&group=g", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK ||
		!strings.Contains(body, `data-family="IPv4" data-state="measured"`) ||
		!strings.Contains(body, `data-family="IPv6" data-state="unknown"`) ||
		!strings.Contains(body, "Latest loss: 0.0%") ||
		!strings.Contains(body, "Latest loss: unknown") {
		t.Fatalf("missing family did not remain unknown: %d %s", response.Code, body)
	}
}

func TestConfigureSmokeDualStackRejectsFamilyAndArchiveAmbiguity(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"v4": "192.0.2.1", "v6": "2001:db8::1", "named": "target.example"})
	d.ConfigureSmokeHistory(map[string]bool{"v4": true, "v6": true, "named": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{}, nil
	})
	base := SmokeDualStackComparison{Source: "c", Group: "g",
		IPv4: SmokeDualStackMember{Source: "v4", Host: "192.0.2.1", Sender: SmokeDualStackLocalSender, Address: "192.0.2.1"},
		IPv6: SmokeDualStackMember{Source: "v6", Host: "2001:db8::1", Sender: SmokeDualStackLocalSender, Address: "2001:db8::1"},
	}
	cases := []struct {
		name       string
		comparison SmokeDualStackComparison
		remote     []RemoteSmokeTarget
	}{
		{"wrong IPv4 family", func() SmokeDualStackComparison { c := base; c.IPv4.Address = "2001:db8::1"; return c }(), nil},
		{"hostname requires explicit address", func() SmokeDualStackComparison { c := base; c.IPv6.Address = "target.example"; return c }(), nil},
		{"same archive", func() SmokeDualStackComparison {
			c := base
			c.IPv6.Source, c.IPv6.Host = c.IPv4.Source, c.IPv4.Host
			return c
		}(), nil},
		{"arbitrary local sender", func() SmokeDualStackComparison { c := base; c.IPv4.Sender = "another-machine"; return c }(), nil},
		{"unrelated address", func() SmokeDualStackComparison { c := base; c.IPv6.Address = "2001:db8::2"; return c }(), nil},
		{"named archive unverified", func() SmokeDualStackComparison {
			c := base
			c.IPv6.Source, c.IPv6.Host = "named", "target.example"
			return c
		}(), nil},
		{"mapped IPv4 not IPv6", func() SmokeDualStackComparison {
			c := base
			c.IPv6.Address, c.IPv6.Host = "::ffff:192.0.2.1", "::ffff:192.0.2.1"
			return c
		}(), nil},
		{"sender mismatch", base, []RemoteSmokeTarget{{Source: "v6", Host: "2001:db8::1", Sender: "known-sender", SenderIdentity: "known-sender", History: true}}},
		{"display label is not identity", base, []RemoteSmokeTarget{{Source: "v6", Host: "2001:db8::1", Sender: SmokeDualStackLocalSender, SenderIdentity: "known-sender", History: true}}},
		{"remote sender absent", base, []RemoteSmokeTarget{{Source: "v6", Host: "2001:db8::1", History: true}}},
		{"remote impersonating local", base, []RemoteSmokeTarget{{Source: "v6", Host: "2001:db8::1", Sender: "Remote label", SenderIdentity: SmokeDualStackLocalSender, History: true}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.remote) > 0 {
				d.ConfigureRemoteSmokeTargets(tc.remote)
			} else {
				d.ConfigureRemoteSmokeTargets(nil)
			}
			err := d.ConfigureSmokeDualStackComparisons([]SmokeDualStackComparison{tc.comparison})
			if err == nil {
				t.Fatal("invalid comparison accepted")
			}
		})
	}
}

func TestSmokeDualStackRevalidatesArchiveIdentityBeforeFetching(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"v4": "192.0.2.1"})
	remote := RemoteSmokeTarget{Source: "v6", Host: "2001:db8::1", Sender: "Friendly edge", SenderIdentity: "edge", History: true}
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{remote})
	fetched := false
	d.ConfigureSmokeHistory(map[string]bool{"v4": true, "v6": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		fetched = true
		return SmokeHistorySeries{}, nil
	})
	comparison := SmokeDualStackComparison{Source: "c", Group: "g",
		IPv4: SmokeDualStackMember{Source: "v4", Host: "192.0.2.1", Sender: SmokeDualStackLocalSender, Address: "192.0.2.1"},
		IPv6: SmokeDualStackMember{Source: "v6", Host: "2001:db8::1", Sender: "edge", Address: "2001:db8:0:0::1"},
	}
	if err := d.ConfigureSmokeDualStackComparisons([]SmokeDualStackComparison{comparison}); err != nil {
		t.Fatalf("equivalent literal address rejected: %v", err)
	}
	labelAsIdentity := comparison
	labelAsIdentity.IPv6.Sender = remote.Sender
	if err := d.ConfigureSmokeDualStackComparisons([]SmokeDualStackComparison{labelAsIdentity}); err == nil {
		t.Fatal("display label accepted as actual remote identity")
	}
	missingIdentity := remote
	missingIdentity.Sender, missingIdentity.SenderIdentity = "edge", ""
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{missingIdentity})
	if err := d.ConfigureSmokeDualStackComparisons([]SmokeDualStackComparison{comparison}); err == nil {
		t.Fatal("display label used as implicit identity without explicit sender metadata")
	}
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{remote})
	wrong := comparison
	wrong.IPv6.Address = "2001:db8::2"
	if err := d.ConfigureSmokeDualStackComparisons([]SmokeDualStackComparison{wrong}); err == nil {
		t.Fatal("unrelated address accepted for remote archive")
	}
	for _, change := range []string{"local host", "remote sender"} {
		t.Run(change, func(t *testing.T) {
			d.ConfigureSmokeHistoryHosts(map[string]string{"v4": "192.0.2.1"})
			d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{remote})
			if change == "local host" {
				d.ConfigureSmokeHistoryHosts(map[string]string{"v4": "192.0.2.2"})
			} else {
				other := remote
				other.SenderIdentity = "another-edge"
				d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{other})
			}
			response := httptest.NewRecorder()
			d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-dualstack?source=c&group=g", nil))
			if response.Code != http.StatusNotFound || fetched {
				t.Fatalf("obsolete identity fetched or rendered: status=%d fetched=%v", response.Code, fetched)
			}
		})
	}
}
