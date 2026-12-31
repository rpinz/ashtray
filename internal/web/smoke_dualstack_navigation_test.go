package web

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func dualStackNavigationFixture(t *testing.T) *Dashboard {
	t.Helper()
	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureSmokeHistoryHosts(map[string]string{"v4": "192.0.2.1"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{
		Source: "v6~edge", LocalSource: "v6", Host: "2001:db8::1", Sender: "Friendly edge", SenderIdentity: "edge", History: true,
	}})
	d.ConfigureSmokeHistory(map[string]bool{"v4": true, "v6~edge": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{}, nil
	})
	if err := d.ConfigureSmokeDualStackComparisons([]SmokeDualStackComparison{{
		Source: "compare", Group: "families", Label: "Family <comparison>",
		IPv4: SmokeDualStackMember{Source: "v4", Host: "192.0.2.1", Address: "192.0.2.1", Sender: SmokeDualStackLocalSender},
		IPv6: SmokeDualStackMember{Source: "v6~edge", Host: "2001:db8::1", Address: "2001:db8::1", Sender: "edge"},
	}}); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestSmokeDualStackDashboardNavigation(t *testing.T) {
	d := dualStackNavigationFixture(t)
	d.ConfigureLayout(&Layout{IndexColumns: 1, IndexRows: 1})
	for _, path := range []string{"/", "/fragments/targets"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		body := response.Body.String()
		for _, want := range []string{
			"Family &lt;comparison&gt;", "Compare IPv4 / IPv6 history",
			`href="/smoke-dualstack?source=compare&amp;group=families"`,
			`hx-get="/smoke-dualstack?source=compare&amp;group=families"`,
			`hx-target="#history"`,
		} {
			if response.Code != http.StatusOK || !strings.Contains(body, want) {
				t.Fatalf("%s missing %q: %d %s", path, want, response.Code, body)
			}
		}
		if strings.Contains(body, `/group?source=compare`) {
			t.Fatalf("comparison links to unsupported group route: %s", body)
		}
	}
	for _, fragment := range []bool{false, true} {
		request := httptest.NewRequest(http.MethodGet, "/smoke-dualstack?source=compare&group=families", nil)
		if fragment {
			request.Header.Set("HX-Request", "true")
		}
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, request)
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, `class="dualstack-panels"`) ||
			strings.Contains(body, "<!doctype") == fragment {
			t.Fatalf("fragment=%v: %d %s", fragment, response.Code, body)
		}
		if !fragment && !strings.Contains(body, `class="back-link" href="/"`) {
			t.Fatalf("standalone comparison missing dashboard return link: %s", body)
		}
	}
}

func TestSmokeDualStackNavigationRespectsHiddenTargetsAndHierarchy(t *testing.T) {
	for _, source := range []string{"compare", "v4", "v6", "v6~edge"} {
		t.Run(source, func(t *testing.T) {
			d := dualStackNavigationFixture(t)
			d.ConfigureTargetTree([]TargetNode{{Source: source, Hidden: true}})
			for _, path := range []string{"/", "/fragments/targets"} {
				response := httptest.NewRecorder()
				d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
				if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "Family &lt;comparison&gt;") ||
					strings.Contains(response.Body.String(), "/smoke-dualstack?") {
					t.Fatalf("hidden %s leaked via %s: %d %s", source, path, response.Code, response.Body)
				}
			}
		})
	}
	d := dualStackNavigationFixture(t)
	d.ConfigureTargetTree([]TargetNode{
		{HierarchyHeader: true, Hierarchy: "other", Label: "Other"},
		{Source: "v4", Group: "targets", Label: "IPv4"},
		{Source: "v6", Group: "targets", Label: "IPv6"},
	})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/?hierarchy=other", nil))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "/smoke-dualstack?") {
		t.Fatalf("comparison exposed members outside selected hierarchy: %d %s", response.Code, response.Body)
	}
	d.ConfigureTargetTree([]TargetNode{
		{HierarchyHeader: true, Hierarchy: "other", Label: "Other"},
		{Source: "v4", Group: "targets", Label: "IPv4"},
		{Source: "v6", Group: "targets", Label: "IPv6"},
		{Source: "v4", Hierarchy: "other", Alternate: true, Label: "IPv4"},
		{Source: "v6", Hierarchy: "other", Alternate: true, Label: "IPv6"},
	})
	for _, path := range []string{"/?hierarchy=other", "/fragments/targets?hierarchy=other"} {
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `group=families&amp;hierarchy=other"`) {
			t.Fatalf("visible comparison lost hierarchy: %d %s", response.Code, response.Body)
		}
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-dualstack?source=compare&group=families&hierarchy=other", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `href="/?hierarchy=other"`) ||
		!strings.Contains(response.Body.String(), `&amp;hierarchy=other" hx-target="#history"`) ||
		!strings.Contains(response.Body.String(), `&amp;hierarchy=other">Open IPv4 history</a>`) {
		t.Fatalf("comparison navigation lost hierarchy: %d %s", response.Code, response.Body)
	}
}

func TestSmokeDualStackNavigationUsesAuthenticatedDashboardHandler(t *testing.T) {
	d := dualStackNavigationFixture(t)
	auth := &DashboardAuth{user: sha256.Sum256([]byte("viewer")), password: sha256.Sum256([]byte("fixture-password"))}
	handler := auth.Protect(d.Handler())
	for _, path := range []string{"/", "/fragments/targets", "/smoke-dualstack?source=compare&group=families"} {
		for _, authorized := range []bool{false, true} {
			request := httptest.NewRequest(http.MethodGet, path, nil)
			if authorized {
				request.SetBasicAuth("viewer", "fixture-password")
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if !authorized {
				if response.Code != http.StatusUnauthorized || strings.Contains(response.Body.String(), "Family") {
					t.Fatalf("unauthenticated comparison exposed via %s: %d %s", path, response.Code, response.Body)
				}
			} else if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Family &lt;comparison&gt;") {
				t.Fatalf("authorized comparison unavailable via %s: %d %s", path, response.Code, response.Body)
			}
		}
	}
}
