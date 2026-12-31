package prometheus

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSenderFreshnessMetrics(t *testing.T) {
	now := time.Now()
	freshness, err := smokeping.NewSenderFreshness(now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	output := New()
	if err := output.ConfigureSenderFreshness([]SenderFreshnessTarget{{Sender: "edge", Target: "site/router", Freshness: freshness}}); err != nil {
		t.Fatal(err)
	}
	scrape := func() string {
		recorder := httptest.NewRecorder()
		output.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
		data, err := io.ReadAll(recorder.Result().Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if got := scrape(); !strings.Contains(got, `ashtray_sender_measurement_freshness{sender="edge",state="unknown",target="site/router"} 1`) {
		t.Fatalf("unknown freshness metric: %s", got)
	}
	freshness.Observe(now, time.Now())
	if got := scrape(); !strings.Contains(got, `ashtray_sender_measurement_freshness{sender="edge",state="fresh",target="site/router"} 1`) {
		t.Fatalf("freshness metric: %s", got)
	}
}
