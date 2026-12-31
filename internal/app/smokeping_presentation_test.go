package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/web"
)

func TestSmokePingTargetPresentation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	config := `*** General ***
datadir = /tmp/smokeping-data
*** Presentation ***
+ overview
width = 600
height = 50
max_rtt = 0.8
median_color = 12abef
strftime = overview %F
+ detail
width = 600
height = 200
max_rtt = 0.9
strftime = detail %F
nodata_color = f0e1d2
loss_background = yes
logarithmic = yes
"Day" 1d
+ multihost
colors = 12abef f0e1d2
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ FPing
binary = /usr/bin/fping
*** Targets ***
probe = FPing
title = Network & status
remark = Root <script>unsafe</script>
+ site
menu = Site
title = Site "title"
remark = Site <b>details</b>
host = localhost
`
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SmokeOverviewMaxRTT != 0.8 || cfg.SmokeOverviewMedianColor == nil || *cfg.SmokeOverviewMedianColor != [3]byte{0x12, 0xab, 0xef} {
		t.Fatalf("overview median color not translated: %v", cfg.SmokeOverviewMedianColor)
	}
	if cfg.SmokeDetailMaxRTT != 0.9 || !cfg.SmokeDetailLogarithmic {
		t.Fatalf("detail RTT limit not translated: %v", cfg.SmokeDetailMaxRTT)
	}
	if cfg.SmokeOverviewTimeFormat != "overview %F" || cfg.SmokeDetailTimeFormat != "detail %F" {
		t.Fatalf("caption formats not translated: %q %q", cfg.SmokeOverviewTimeFormat, cfg.SmokeDetailTimeFormat)
	}
	if cfg.SmokeDetailNoDataColor == nil || *cfg.SmokeDetailNoDataColor != [3]byte{0xf0, 0xe1, 0xd2} || !cfg.SmokeDetailLossBackground {
		t.Fatalf("no-data color not translated: %v", cfg.SmokeDetailNoDataColor)
	}
	if len(cfg.SmokeMultihostColors) != 2 || cfg.SmokeMultihostColors[0] != [3]byte{0x12, 0xab, 0xef} || cfg.SmokeMultihostColors[1] != [3]byte{0xf0, 0xe1, 0xd2} {
		t.Fatalf("multihost palette not translated: %v", cfg.SmokeMultihostColors)
	}
	dashboard, err := web.NewDashboard(10)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.ConfigureLayout(cfg.Layout)
	dashboard.ConfigureTargetTree(cfg.TargetTree)
	for _, path := range []string{"/", "/fragments/targets", "/fragments/navigation"} {
		response := httptest.NewRecorder()
		dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("%s status %d: %s", path, response.Code, response.Body)
		}
		var expectedValues []string
		if path != "/fragments/navigation" {
			expectedValues = append(expectedValues, "Network &amp; status", "Root &lt;script&gt;unsafe&lt;/script&gt;")
		}
		if path != "/fragments/targets" {
			expectedValues = append(expectedValues, `title="Site &#34;title&#34;"`, "Site &lt;b&gt;details&lt;/b&gt;")
		}
		for _, expected := range expectedValues {
			if !strings.Contains(response.Body.String(), expected) {
				t.Errorf("%s missing %q in %s", path, expected, response.Body)
			}
		}
	}
}
