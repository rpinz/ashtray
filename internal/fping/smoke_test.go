package fping

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSmokeMedianIsOptIn(t *testing.T) {
	command := filepath.Join(t.TempDir(), "fping")
	script := "#!/bin/sh\nprintf '%s\\n' 'odd : 9 2 4 - -' 'even : 4 1 - 2 9' 'offline : - - - - -' >&2\nexit 1\n"
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := Probe{Name: "latency", Command: command, Hosts: []string{"odd", "even", "offline"}, Count: 5, Period: 20, Interval: time.Second}
	baseline, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range baseline.Data {
		if _, ok := row["median"]; ok {
			t.Fatalf("median must not alter default messages: %#v", row)
		}
	}
	p.SmokeMedian = true
	result, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Data[0]["median"] != 4.0 || result.Data[1]["median"] != 4.0 {
		t.Fatalf("expected upper median of replies: %#v", result.Data)
	}
	if _, ok := result.Data[2]["median"]; ok {
		t.Fatal("all-loss result must not contain a median")
	}
	for i := range result.Data {
		delete(result.Data[i], "median")
		if !reflect.DeepEqual(result.Data[i], baseline.Data[i]) {
			t.Fatalf("median changed existing result %d: %#v vs %#v", i, result.Data[i], baseline.Data[i])
		}
	}
}
