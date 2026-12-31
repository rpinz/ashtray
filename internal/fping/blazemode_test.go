package fping

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSmokeBlazemodeDiscardsFirstAttempt(t *testing.T) {
	command := filepath.Join(t.TempDir(), "fping")
	script := `#!/bin/sh
if [ "$2" != "4" ]; then exit 3; fi
case "$7" in
  partial) printf 'partial : 99 5 - 2\n' >&2; exit 1 ;;
  lost) printf 'lost : 1 - - -\n' >&2; exit 1 ;;
  malformed) printf 'malformed : 1 2\n' >&2 ;;
esac
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := Probe{Name: "latency", Command: command, Count: 3, Period: 20, Interval: time.Second, SmokeMode: true, SmokeMedian: true, SmokeOptions: SmokeOptions{BlazeMode: true}}
	p.Hosts = []string{"partial"}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	row := msg.Data[0]
	if row["cnt"] != 3 || row["loss"] != 1.0/3 || row["median"] != 5.0 || !reflect.DeepEqual(row["data"], []float64{5, 2}) {
		t.Fatalf("unexpected blazemode data: %#v", row)
	}
	p.Hosts = []string{"lost"}
	msg, err = p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != 1.0 {
		t.Fatalf("unexpected all-loss result: %#v: %v", msg, err)
	}
	if _, ok := msg.Data[0]["median"]; ok {
		t.Fatal("discarded reply must not contribute a median")
	}
	p.Hosts = []string{"malformed"}
	if _, err := p.Once(context.Background()); err == nil {
		t.Fatal("accepted incorrect blazemode sample count")
	}
}
