package smokeping

import (
	"reflect"
	"testing"
)

func TestLiveMessage(t *testing.T) {
	msg, err := LiveMessage("source", "host", 123, []string{"U", "1", "0.02", "0.01", "0.02", "U"})
	if err != nil {
		t.Fatal(err)
	}
	row := msg.Data[0]
	if msg.Source != "source" || msg.TS != 123 || row["loss"] != 1.0/3 || row["min"] != 10.0 ||
		row["max"] != 20.0 || row["avg"] != 15.0 || row["median"] != 20.0 ||
		!reflect.DeepEqual(row["data"], []float64{10, 20}) {
		t.Fatalf("unexpected live sample: %+v", msg)
	}
	noReply, err := LiveMessage("source", "host", 124, []string{"U", "3", "U", "U", "U", "U"})
	if err != nil || noReply.Data[0]["loss"] != 1.0 || noReply.Data[0]["median"] != nil {
		t.Fatalf("lost sample: %+v (%v)", noReply, err)
	}
	for _, values := range [][]string{
		{"U", "U", "U", "U"}, {"U", "0", "0.01", "U"}, {"U", "0", "0.01", "1e308"},
		{"U", "1", "0.01", "U"}, {"U", "0", "0.02", "0.01"},
	} {
		if _, err := LiveMessage("source", "host", 123, values); err == nil {
			t.Fatalf("accepted invalid live sample %q", values)
		}
	}
}
