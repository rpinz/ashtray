package app

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/dynamicaddr"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/web"
)

func TestLoadSmokePingDynamicTarget(t *testing.T) {
	dir := t.TempDir()
	dataDir, dynamicDir := filepath.Join(dir, "data"), filepath.Join(dir, "dynamic")
	sum := md5.Sum([]byte("secret"))
	hash := base64.RawStdEncoding.EncodeToString(sum[:])
	config := fmt.Sprintf(`*** General ***
datadir = %s
dyndir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /usr/bin/fping
*** Targets ***
probe = FPing
+ site
++ router
host = DYNAMIC/%s
`, dataDir, dynamicDir, hash)
	path := filepath.Join(dir, "smokeping.conf")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	target := cfg.Probes[0]
	addressFile := filepath.Join(dynamicDir, "site", "router.adr")
	if target.DynamicAddressFile != addressFile || target.DynamicTargetHost != "DYNAMIC" ||
		cfg.SmokeDynamicTargets["site/router"] != hash || cfg.SmokeRRD["rrd_"+smokeSourceID("site/router")].DynamicAddressFile != addressFile {
		t.Fatalf("dynamic config was not wired end to end: probe=%+v targets=%v", target, cfg.SmokeDynamicTargets)
	}
	for _, public := range []any{cfg.Targets, cfg.TargetTree, cfg.GroupPlots, cfg.Probes, cfg.SmokeTargets} {
		if strings.Contains(fmt.Sprint(public), hash) {
			t.Fatalf("credential-derived hash exposed in public runtime configuration: %T", public)
		}
	}
	dashboard, err := web.NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.ConfigureTargets(cfg.Targets)
	dashboard.ConfigureTargetTree(cfg.TargetTree)
	source := cfg.Probes[0].Name
	dashboard.ConfigureSmokeHistory(map[string]bool{source: true}, func(_ context.Context, gotSource, gotHost, _ string, _ int64, row map[string]any) (web.SmokeHistorySeries, error) {
		if gotSource != source || gotHost != "DYNAMIC" || row["host"] != "DYNAMIC" {
			t.Fatalf("public history identity changed: source=%q host=%q row=%v", gotSource, gotHost, row)
		}
		return web.SmokeHistorySeries{From: 100, Until: 101, Step: 1,
			Points: []web.SmokeHistoryPoint{{Median: 2, Pings: []float64{1, 2, 3}}}}, nil
	})
	if err := dashboard.Emit(message.Message{Type: "fping", Source: source, TS: 101,
		Data: []map[string]any{{"host": "DYNAMIC", "cnt": 3, "loss": 0.0, "data": []float64{1, 2, 3}, "median": 2.0, "min": 1.0, "max": 3.0, "avg": 2.0}}}); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{
		"/fragments/targets",
		"/targets?source=" + url.QueryEscape(source+".targets"),
		"/smoke-history?" + (url.Values{"source": {source}, "host": {"DYNAMIC"}}).Encode(),
	} {
		response := httptest.NewRecorder()
		dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, endpoint, nil))
		if response.Code != http.StatusOK || strings.Contains(response.Body.String(), hash) ||
			!strings.Contains(response.Body.String(), "DYNAMIC") {
			t.Fatalf("public dynamic endpoint %s: %d %s", endpoint, response.Code, response.Body.String())
		}
	}
}

func TestSmokeDynamicAddressHandler(t *testing.T) {
	dir := t.TempDir()
	sum := md5.Sum([]byte("secret"))
	hash := base64.RawStdEncoding.EncodeToString(sum[:])
	cfg := Config{SmokeDynamicDir: dir, SmokeDynamicTargets: map[string]string{"site/router": hash}}
	handler := smokeDynamicAddressHandler(http.NotFoundHandler(), cfg)

	request := httptest.NewRequest(http.MethodGet, "/?target=site.router&secret=secret", nil)
	request.RemoteAddr = "192.0.2.45:1234"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	path := filepath.Join(dir, "site", "router.adr")
	data, err := os.ReadFile(path)
	if response.Code != http.StatusOK || err != nil || string(data) != "192.0.2.45\n" {
		t.Fatalf("dynamic update response=%d data=%q err=%v", response.Code, data, err)
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodGet, "/?target=site.router&secret=secret", nil)
	request.RemoteAddr = "192.0.2.45:4321"
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	info, err := os.Stat(path)
	if response.Code != http.StatusOK || err != nil {
		t.Fatalf("unchanged address update: status=%d err=%v", response.Code, err)
	}
	if !info.ModTime().Equal(old) {
		t.Fatalf("unchanged address refreshed uptime: mtime=%v want %v", info.ModTime(), old)
	}
	snmpFile := dynamicaddr.SNMPFile(path)
	if err := os.WriteFile(snmpFile, []byte("identity\n"), 0600); err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodGet, "/?target=site.router&secret=secret", nil)
	request.RemoteAddr = "192.0.2.46:4321"
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	data, err = os.ReadFile(path)
	if response.Code != http.StatusOK || err != nil || string(data) != "192.0.2.46\n" {
		t.Fatalf("changed address response=%d data=%q err=%v", response.Code, data, err)
	}
	if _, err := os.Stat(snmpFile); !os.IsNotExist(err) {
		t.Fatalf("native sibling SNMP identity was not removed: %v", err)
	}

	for _, tc := range []struct {
		name, method, target, secret, remote string
		status                               int
	}{
		{"wrong secret", http.MethodGet, "site.router", "wrong", "192.0.2.45:1", http.StatusNotFound},
		{"unknown target", http.MethodGet, "site.unknown", "secret", "192.0.2.45:1", http.StatusNotFound},
		{"non-get", http.MethodPost, "site.router", "secret", "192.0.2.45:1", http.StatusMethodNotAllowed},
		{"invalid remote address", http.MethodGet, "site.router", "secret", "not-an-address", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(tc.method, "/?target="+tc.target+"&secret="+tc.secret, nil)
			request.RemoteAddr = tc.remote
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("status=%d, want %d: %s", response.Code, tc.status, strings.TrimSpace(response.Body.String()))
			}
		})
	}
}
