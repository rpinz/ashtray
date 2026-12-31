package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLegacyGraphDefaultAllTargetAdapter(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "h", Groups: []string{"g"}},
		{Source: "latency", Host: "8.8.8.8", Groups: []string{"public_dns"}},
	})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 10, Data: []map[string]any{
		{"host": "h", "cnt": 1, "data": []float64{2}, "min": 2.0, "max": 2.0, "avg": 2.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := d.Emit(Message{Type: "fping", Source: "latency", TS: 1700000000.125, Data: []map[string]any{
		{"host": "8.8.8.8", "cnt": 1, "data": []float64{1.5}, "min": 1.5, "max": 1.5, "avg": 1.5, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, `/graph?source=p.g&targets=all&type=multitarget&fit=yes&id=%3Cscript%3E&size=3000`, nil))
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/javascript") ||
		!strings.Contains(body, `/legacy-graph-view?source=p.g`) || !strings.Contains(body, `\u003cscript\u003e`) ||
		strings.Contains(body, `<script>`) || !strings.Contains(body, `document.currentScript`) {
		t.Fatalf("unexpected adapter: %d %s", response.Code, body)
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, `/graph?source=latency.public_dns&config=multitarget&type=multitarget&targets=all&fit=yes&size=3000&id=multitarget-1`, nil))
	if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/javascript") ||
		!strings.Contains(response.Body.String(), `/legacy-graph-view?source=latency.public_dns`) ||
		!strings.Contains(response.Body.String(), `"multitarget-1"`) {
		t.Fatalf("named multitarget fixture: %d %s", response.Code, response.Body)
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, `/legacy-graph-view?source=latency.public_dns`, nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `8.8.8.8`) ||
		!strings.Contains(response.Body.String(), `class="graph-point"`) {
		t.Fatalf("named fixture graph: %d %s", response.Code, response.Body)
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=p.g", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "<!doctype html>") ||
		!strings.Contains(response.Body.String(), `hx-trigger="every 3s"`) || !strings.Contains(response.Body.String(), `0.00,5.00`) ||
		!strings.Contains(response.Body.String(), `class="graph-point"`) {
		t.Fatalf("unexpected graph view: %d %s", response.Code, response.Body)
	}
	request := httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=p.g", nil)
	request.Header.Set("HX-Request", "true")
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "<!doctype") ||
		response.Header().Get("Vary") != "HX-Request" {
		t.Fatalf("unexpected graph fragment: %d %s", response.Code, response.Body)
	}
	for _, path := range []string{
		"/graph?source=p.g&targets=all&config=other",
		"/graph?source=p.g&targets=all&config=multitarget&type=smokestack",
		"/graph?source=p.g&targets=all&other=1",
		"/legacy-graph-view?source=p.g&targets=all&config=other",
	} {
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusNotImplemented {
			t.Errorf("%s: %d %s", path, response.Code, response.Body)
		}
	}
}

func TestLegacyGraphSelectedTargets(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "h&1", Groups: []string{"g"}},
		{Source: "p", Host: "h2", Groups: []string{"g"}},
	})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 10, Data: []map[string]any{
		{"host": "h&1", "cnt": 1, "data": []float64{2}, "min": 2.0, "max": 2.0, "avg": 2.0, "loss": 0.0},
		{"host": "h2", "cnt": 1, "data": []float64{20}, "min": 20.0, "max": 20.0, "avg": 20.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}

	t.Run("unsupported named configuration", func(t *testing.T) {
		d, _ := NewDashboard(5)
		d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
		d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "g", Field: "avg", GraphName: "multitarget", LegacyUnsupported: true}})
		if err := d.Emit(Message{Type: "fping", Source: "p", TS: 10, Data: []map[string]any{
			{"host": "h", "cnt": 1, "data": []float64{2}, "min": 2.0, "max": 2.0, "avg": 2.0, "loss": 0.0},
		}}); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{
			"/graph?source=p.g&targets=all&config=multitarget",
			"/legacy-graph-view?source=p.g&targets=all&config=multitarget",
		} {
			response := httptest.NewRecorder()
			d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
			if response.Code != http.StatusNotImplemented {
				t.Errorf("%s: %d %s", path, response.Code, response.Body)
			}
		}
	})
	request := httptest.NewRequest(http.MethodGet, "/graph?source=p.g&targets=h%261", nil)
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `targets=h%261`) {
		t.Fatalf("graph script: %d %s", response.Code, response.Body)
	}
	for _, hx := range []bool{false, true} {
		request = httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=p.g&targets=h%261", nil)
		if hx {
			request.Header.Set("HX-Request", "true")
		}
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, request)
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, "h&amp;1") || strings.Contains(body, "h2") ||
			!strings.Contains(body, `<span title="2">2</span>`) || strings.Contains(body, `<span title="20">20</span>`) ||
			!strings.Contains(body, `class="graph-point"`) {
			t.Fatalf("selected graph (HX=%v): %d %s", hx, response.Code, body)
		}
		if !hx && !strings.Contains(body, `targets=h%261`) {
			t.Fatalf("refresh dropped target selection: %s", body)
		}
	}
	for _, tc := range []struct {
		targets string
		want    []string
	}{
		{"h%261,h2", []string{"h&amp;1", "h2"}},
		{"missing", []string{"No numeric samples for this group."}},
	} {
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=p.g&targets="+tc.targets, nil))
		for _, want := range tc.want {
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), want) {
				t.Errorf("targets %q missing %q: %d %s", tc.targets, want, response.Code, response.Body)
			}
		}
	}
	for _, value := range []string{"", "h,,h2", "all,h2", "h,h", strings.Repeat("x", 4097), strings.Repeat("x,", 128) + "y"} {
		request = httptest.NewRequest(http.MethodGet, "/graph?source=p.g&targets="+value, nil)
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusBadRequest {
			t.Errorf("targets %q: %d", value, response.Code)
		}
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=p.g&targets="+value, nil))
		if response.Code != http.StatusBadRequest {
			t.Errorf("view targets %q: %d", value, response.Code)
		}
	}
}

func TestLegacyMTRGraphAdapter(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{
		{Source: "m", Host: "first", Groups: []string{"route"}},
		{Source: "m", Host: "selected", Name: "<selected>", Groups: []string{"route"}},
	})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "m", Name: "route", Kind: "mtr"}})
	for i, host := range []string{"first", "selected"} {
		if err := d.Emit(Message{Type: "fping_mtr", Source: "m", TS: float64(i + 1), Data: []map[string]any{{
			"host": host, "hops": []string{host + "-hop"}, "data": map[string]any{
				host + "-hop": map[string]any{"host": host + "-hop", "min": 1.0, "max": 2.0, "avg": 1.5, "loss": 0.25},
			},
		}}}); err != nil {
			t.Fatal(err)
		}
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/graph?source=m.route&type=mtr&config=mtr&targets=selected&id=route", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `targets=selected`) {
		t.Fatalf("MTR script: %d %s", response.Code, response.Body)
	}
	for _, hx := range []bool{false, true} {
		request := httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=m.route&targets=selected", nil)
		if hx {
			request.Header.Set("HX-Request", "true")
		}
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, request)
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, "MTR &lt;selected&gt;") ||
			!strings.Contains(body, "selected-hop") || !strings.Contains(body, "25.0%") ||
			strings.Contains(body, "first-hop") || (hx && strings.Contains(body, "<!doctype")) {
			t.Fatalf("MTR graph (HX=%v): %d %s", hx, response.Code, body)
		}
	}
	for _, tc := range []struct {
		targets, want, absent string
	}{
		{"all", "first-hop", "selected-hop"},
		{"missing", "No MTR route samples", "selected-hop"},
	} {
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=m.route&targets="+tc.targets, nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), tc.want) || strings.Contains(response.Body.String(), tc.absent) {
			t.Fatalf("MTR targets %s: %d %s", tc.targets, response.Code, response.Body)
		}
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/graph?source=m.route&type=smokestack&targets=all", nil))
	if response.Code != http.StatusNotImplemented {
		t.Fatalf("unsupported MTR option: %d", response.Code)
	}
}

func TestOverviewReadFileEmptyContract(t *testing.T) {
	d, _ := NewDashboard(1)
	for _, tc := range []struct {
		method string
		status int
	}{
		{http.MethodGet, http.StatusOK},
		{http.MethodHead, http.StatusOK},
		{http.MethodOptions, http.StatusOK},
		{http.MethodPost, http.StatusMethodNotAllowed},
	} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(tc.method, "/overview_read_file", nil))
		if response.Code != tc.status || (tc.status == http.StatusOK && (response.Body.Len() != 0 ||
			response.Header().Get("Content-Type") != "text/html; charset=utf-8")) {
			t.Errorf("%s: %d %q", tc.method, response.Code, response.Body.String())
		}
	}
}
