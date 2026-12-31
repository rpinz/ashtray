package whisper

import (
	"math"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestFetchHistory(t *testing.T) {
	dir := t.TempDir()
	output, err := New(Config{BaseDir: dir, Filename: "{host}.wsp", Field: "avg", Retention: []string{"1s:1d"}, AggregationMethod: "average", XFilesFactor: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Unix() - 10
	if err := output.Emit(message.Message{TS: float64(ts), Data: []map[string]any{{"host": "host", "avg": 12.5}}}); err != nil {
		t.Fatal(err)
	}
	series, err := output.Get("host.wsp", ts-3, ts+3)
	if err != nil {
		t.Fatal(err)
	}
	valueFound, gapFound := false, false
	for _, value := range series.Values {
		valueFound = valueFound || value == 12.5
		gapFound = gapFound || math.IsNaN(value)
	}
	if series.Step != 1 || !valueFound || !gapFound {
		t.Fatalf("unexpected series: %#v", series)
	}
	if _, err := output.Get("host.wsp", ts+3, ts-3); err == nil {
		t.Fatal("invalid range accepted")
	}
}
