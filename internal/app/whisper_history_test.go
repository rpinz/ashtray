package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/web"
	"github.com/rpinz/ashtray/internal/whisper"
)

func TestWhisperHistoryDashboard(t *testing.T) {
	wcfg := whisper.Config{BaseDir: t.TempDir(), Filename: "{host}.wsp", Field: "avg", Retention: []string{"10s:1d"}, AggregationMethod: "average", XFilesFactor: 0.5}
	output, err := whisper.New(wcfg)
	if err != nil {
		t.Fatal(err)
	}
	msg := message.Message{Type: "fping", Source: "latency", TS: float64(time.Now().Unix() - 20), Data: []map[string]any{
		{"host": "example.com", "avg": 12.5, "min": 12.5, "max": 12.5, "loss": 0.0},
	}}
	if err := output.Emit(msg); err != nil {
		t.Fatal(err)
	}
	dashboard, _ := web.NewDashboard(10)
	configureHistory(dashboard, Config{
		Probes: []fping.Probe{{Name: "latency"}}, ProbeOutputs: map[string][]string{"latency": {"whisper"}},
		Whisper: map[string]whisper.Config{"whisper": wcfg},
	}, map[string]*whisper.Output{"whisper": output}, nil, nil, nil)
	if err := dashboard.Emit(msg); err != nil {
		t.Fatal(err)
	}
	q := url.Values{"source": {"latency"}, "host": {"example.com"}, "field": {"avg"}, "range": {"1h"}}
	r := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?"+q.Encode(), nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "<polyline") {
		t.Fatalf("unexpected Whisper history: %d %s", r.Code, r.Body.String())
	}
}
