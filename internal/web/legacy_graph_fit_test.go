package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestLegacyGraphFit(t *testing.T) {
	d, _ := NewDashboard(2)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	for _, tc := range []struct {
		fit, height string
		fitted      bool
	}{
		{"", "250px", false},
		{"no", "250px", false},
		{"yes", "100%", true},
	} {
		t.Run(tc.fit, func(t *testing.T) {
			r := httptest.NewRecorder()
			d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/graph?source=p.g&targets=all&fit="+tc.fit, nil))
			match := regexp.MustCompile(`frame\.src=("(?:[^"\\]|\\.)*")`).FindStringSubmatch(r.Body.String())
			if r.Code != http.StatusOK || len(match) != 2 || !strings.Contains(r.Body.String(), "height:"+tc.height+";") {
				t.Fatalf("graph script: %d %s", r.Code, r.Body)
			}
			var path string
			if err := json.Unmarshal([]byte(match[1]), &path); err != nil {
				t.Fatal(err)
			}
			parsed, err := url.Parse(path)
			if err != nil || (parsed.Query().Get("fit") == "yes") != tc.fitted {
				t.Fatalf("graph fit URL: %q (%v)", path, err)
			}
			page := httptest.NewRecorder()
			d.Handler().ServeHTTP(page, httptest.NewRequest(http.MethodGet, path, nil))
			body := page.Body.String()
			if page.Code != http.StatusOK || strings.Contains(body, `class="legacy-graph-fit"`) != tc.fitted ||
				strings.Contains(body, `&amp;fit=yes`) != tc.fitted {
				t.Fatalf("graph page: %d %s", page.Code, body)
			}
			fragmentRequest := httptest.NewRequest(http.MethodGet, path, nil)
			fragmentRequest.Header.Set("HX-Request", "true")
			fragment := httptest.NewRecorder()
			d.Handler().ServeHTTP(fragment, fragmentRequest)
			if fragment.Code != http.StatusOK || strings.Contains(fragment.Body.String(), "<!doctype") {
				t.Fatalf("graph refresh: %d %s", fragment.Code, fragment.Body)
			}
		})
	}
	for _, path := range []string{
		"/graph?source=p.g&targets=all&fit=bad",
		"/legacy-graph-view?source=p.g&fit=bad",
	} {
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		if r.Code < 400 {
			t.Errorf("%s: expected error, got %d", path, r.Code)
		}
	}
}
