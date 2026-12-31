package prometheus

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestEmitAndScrape(t *testing.T) {
	output := New()
	msg := message.Message{Data: []map[string]any{
		{"host": "example.com", "min": json.Number("1.2"), "max": 2.5, "avg": 1.6, "cnt": uint32(5), "loss": 0.2},
		{"host": "offline", "cnt": 5, "loss": 1.0},
	}}
	if err := output.Emit(msg); err != nil {
		t.Fatal(err)
	}
	resp := httptest.NewRecorder()
	output.Handler().ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	for _, want := range []string{
		`minimum_latency_milliseconds_sum{host="example.com"} 1.2`,
		`average_latency_milliseconds_count{host="example.com"} 1`,
		`number_of_packets_sent_total{host="example.com"} 5`,
		`packet_loss{host="example.com"} 20`,
		`packet_loss{host="offline"} 100`,
	} {
		if !strings.Contains(resp.Body.String(), want) {
			t.Errorf("missing %q in %s", want, resp.Body.String())
		}
	}
}

func TestEmitRejectsInvalidRowsBeforeUpdating(t *testing.T) {
	output := New()
	err := output.Emit(message.Message{Data: []map[string]any{
		{"host": "good", "min": 1.0, "max": 1.0, "avg": 1.0, "cnt": 1, "loss": 0.0},
		{"host": "bad", "cnt": 1, "loss": -1.0},
	}})
	if err == nil {
		t.Fatal("expected invalid row error")
	}
	resp := httptest.NewRecorder()
	output.Handler().ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if strings.Contains(resp.Body.String(), `host="good"`) {
		t.Fatal("valid row was recorded despite invalid message")
	}
}
