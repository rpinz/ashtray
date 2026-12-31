package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSenderSampleStatus(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargetTree([]TargetNode{{Source: "p", Group: "targets", Label: "Public"}, {Source: "secret", Group: "targets", Hidden: true}})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{
		{Source: "p~edge", LocalSource: "p", Host: "h", Sender: "Edge"},
		{Source: "secret~edge", LocalSource: "secret", Host: "hidden", Sender: "Private"},
	})
	render := func() string {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/navigation", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("dashboard: %d %s", response.Code, response.Body)
		}

		return response.Body.String()
	}
	if body := render(); !strings.Contains(body, "Edge: no sample since startup") || strings.Contains(body, "Private") {
		t.Fatalf("waiting state: %s", body)
	}
	if err := d.Emit(Message{Type: "fping", Source: "p~edge", TS: 100, Data: []map[string]any{
		{"host": "h", "cnt": 1, "data": []float64{1}, "min": 1.0, "max": 1.0, "avg": 1.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	if body := render(); !strings.Contains(body, `Edge: latest sample <time datetime="1970-01-01T00:01:40Z">`) || strings.Contains(body, "Edge: no sample") {
		t.Fatalf("latest sample: %s", body)
	}
}

func TestSenderMeasurementFreshness(t *testing.T) {
	now := time.Now()
	freshness, err := smokeping.NewSenderFreshness(now.Add(-time.Hour), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := NewDashboard(5)
	d.ConfigureTargetTree([]TargetNode{{Source: "p", Group: "targets", Label: "Public"}})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{
		Source: "p~edge", LocalSource: "p", Host: "h", Sender: "Edge", Freshness: freshness,
	}})
	render := func() string {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/navigation", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("dashboard: %d %s", response.Code, response.Body)
		}
		return response.Body.String()
	}
	if body := render(); !strings.Contains(body, "measurement freshness: stale") {
		t.Fatalf("stale measurement: %s", body)
	}
	if !freshness.Observe(now, time.Now()) {
		t.Fatal("recent sample was rejected")
	}
	if body := render(); !strings.Contains(body, "measurement freshness: fresh") {
		t.Fatalf("fresh measurement: %s", body)
	}
}
