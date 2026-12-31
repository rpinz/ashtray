package rrd

import (
	"errors"
	"math"
	"strings"
	"testing"
)

func TestSmokeHistorySingleRowRequestsRetry(t *testing.T) {
	_, err := parseSmokeHistory("uptime loss median ping1\n100: NaN 0 0.001 0.001\n", 1)
	if !errors.Is(err, errSingleSmokeSample) {
		t.Fatalf("single row did not request a wider window: %v", err)
	}
}

func TestParseSmokeHistory(t *testing.T) {
	raw := "uptime loss median ping1 ping2 ping3\n\n100: 3600 1 0.004 -nan 0.002 0.009\n110: -nan -nan -nan -nan -nan -nan\n"
	history, err := parseSmokeHistory(raw, 3)
	if err != nil {
		t.Fatal(err)
	}
	if history.From != 90 || history.Until != 110 || history.Step != 10 || len(history.Points) != 2 ||
		history.Points[0].Uptime != 3600 || history.Points[0].Loss != 1.0/3 || history.Points[0].Median != 4 ||
		!math.IsNaN(history.Points[0].Pings[0]) || history.Points[0].Pings[1] != 2 || history.Points[0].Pings[2] != 9 ||
		!math.IsNaN(history.Points[1].Uptime) || !math.IsNaN(history.Points[1].Loss) || !math.IsNaN(history.Points[1].Median) {
		t.Fatalf("unexpected history: %#v", history)
	}
	for _, invalid := range []string{
		strings.Replace(raw, "median ping1", "ping1 median", 1),
		strings.Replace(raw, "100: 3600 1 ", "100: 3600 4 ", 1),
		strings.Replace(raw, "0.002", "-0.002", 1),
		strings.Replace(raw, "110:", "100:", 1),
		strings.Replace(raw, "0.009", "+inf", 1),
	} {
		if _, err := parseSmokeHistory(invalid, 3); err == nil {
			t.Errorf("accepted invalid history: %q", invalid)
		}
	}
}
