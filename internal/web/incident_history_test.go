package web

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/incidenttrace"
)

type incidentHistoryFixture []incidenttrace.Result

func (s incidentHistoryFixture) History() []incidenttrace.Result { return s }

func TestIncidentHistoryEscapesAndPreservesUnknowns(t *testing.T) {
	addr := netip.MustParseAddr("192.0.2.1")
	fixture := incidentHistoryFixture{
		{Target: "router<script>alert(1)</script>", Kind: incidenttrace.Healthy,
			Started: time.Date(2026, 12, 15, 11, 12, 13, 0, time.UTC), Destination: addr,
			Hops:       []incidenttrace.Hop{{TTL: 1, Address: addr}, {TTL: 2}, {TTL: 3, Address: addr}},
			Comparison: []incidenttrace.Comparison{{TTL: 1, Previous: addr, Current: addr, Status: "same"}}},
		{Target: "router<script>alert(1)</script>", Kind: incidenttrace.Incident, Destination: addr,
			Hops: []incidenttrace.Hop{{TTL: 1, Address: addr}, {TTL: 2}, {TTL: 3, Address: addr}}},
		{Target: "different", Kind: incidenttrace.Incident, Destination: addr,
			Hops:       []incidenttrace.Hop{{TTL: 1, Address: addr}, {TTL: 2}},
			Comparison: []incidenttrace.Comparison{{TTL: 1, Previous: addr, Current: addr, Status: "same"}, {TTL: 2, Status: "unknown"}}},
		{Target: "failed", Kind: incidenttrace.Incident, Error: "<error>",
			Comparison: []incidenttrace.Comparison{{TTL: 1, Previous: addr, Current: addr, Status: "same"}}},
	}
	response := httptest.NewRecorder()
	incidentHistoryHandler(`<svg onload="bad">`, fixture).ServeHTTP(response, httptest.NewRequest(http.MethodGet, incidentHistoryPath, nil))
	body := response.Body.String()
	for _, want := range []string{
		`&lt;svg onload=&#34;bad&#34;&gt;`, "router&lt;script&gt;alert(1)&lt;/script&gt;",
		"2026-12-15T11:12:13Z", "192.0.2.1", "<td>2</td><td>unknown</td>",
		"No previous healthy path comparison available.", "Comparison with previous healthy capture",
		"<td>2</td><td>unknown</td><td>unknown</td><td>unknown</td>",
		"Capture error: &lt;error&gt;",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if response.Code != http.StatusOK || strings.Contains(body, "<script>") ||
		strings.Count(body, "Comparison with previous healthy capture") != 1 {
		t.Fatalf("unsafe or fabricated comparison: %d %s", response.Code, body)
	}
	if response.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(response.Header().Get("Content-Security-Policy"), ViewScriptPolicy()) ||
		!strings.Contains(body, `src="/ui/view.js"`) {
		t.Fatalf("privacy headers: %v", response.Header())
	}
}

func TestIncidentHistoryBoundsAndNoFabricatedComparison(t *testing.T) {
	var history incidentHistoryFixture
	for i := 0; i < 130; i++ {
		history = append(history, incidenttrace.Result{Target: fmt.Sprintf("target-%03d", i), Kind: incidenttrace.Incident})
	}
	for i := 1; i <= 70; i++ {
		history[129].Hops = append(history[129].Hops, incidenttrace.Hop{TTL: i})
	}
	response := httptest.NewRecorder()
	incidentHistoryHandler("edge", history).ServeHTTP(response, httptest.NewRequest(http.MethodGet, incidentHistoryPath, nil))
	body := response.Body.String()
	if strings.Contains(body, "target-000") || strings.Contains(body, "target-001") ||
		!strings.Contains(body, "target-002") || !strings.Contains(body, "<td>64</td><td>unknown</td>") ||
		strings.Contains(body, "<td>65</td><td>unknown</td>") ||
		strings.Contains(body, "Comparison with previous healthy capture") {
		t.Fatalf("unbounded output or fabricated comparison")
	}
}

func TestIncidentHistoryDisabledAndAuth(t *testing.T) {
	dashboard, err := NewDashboard(1)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, incidentHistoryPath, nil)
	response := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(response, req)
	if response.Code != http.StatusNotFound {
		t.Fatalf("disabled: %d", response.Code)
	}

	dir := t.TempDir()
	marker := filepath.Join(dir, "calls")
	exe := filepath.Join(dir, "trace")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho called > '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	manager, err := incidenttrace.New(incidenttrace.Config{
		Executable: exe, Targets: map[string]string{"router": "example.test"},
		Timeout: time.Second, DNSTimeout: time.Second, Cooldown: time.Minute,
		Concurrent: 1, History: 1, Hops: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	auth := &DashboardAuth{user: sha256.Sum256([]byte("viewer")), password: sha256.Sum256([]byte("secret"))}
	if _, err := WithIncidentTraceHistory(dashboard.Handler(), nil, "edge", manager); err == nil {
		t.Fatal("enabled without authentication")
	}
	if _, err := WithIncidentTraceHistory(dashboard.Handler(), auth, "edge", nil); err == nil {
		t.Fatal("enabled without a manager")
	}
	handler, err := WithIncidentTraceHistory(dashboard.Handler(), auth, "edge", manager)
	if err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("unprotected: %d", response.Code)
	}
	authorized := httptest.NewRequest(http.MethodGet, incidentHistoryPath, nil)
	authorized.SetBasicAuth("viewer", "secret")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, authorized)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Local vantage: edge") ||
		!strings.Contains(response.Body.String(), "No captures.") {
		t.Fatalf("authorized: %d %s", response.Code, response.Body)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("history request started traceroute: %v", err)
	}
	post := httptest.NewRequest(http.MethodPost, incidentHistoryPath, nil)
	post.SetBasicAuth("viewer", "secret")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, post)
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", response.Code)
	}
	query := httptest.NewRequest(http.MethodGet, incidentHistoryPath+"?target=router", nil)
	query.SetBasicAuth("viewer", "secret")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, query)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("query: %d", response.Code)
	}
}
