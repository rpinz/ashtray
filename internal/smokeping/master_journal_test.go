package smokeping

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestMasterJournalRecoversInterruptedBatch(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "rrdtool")
	t.Setenv("JOURNAL_RRDTOOL", command)
	flag := filepath.Join(dir, "fail-once")
	t.Setenv("JOURNAL_FLAG", flag)
	ts := time.Now().Unix() - 10
	t.Setenv("JOURNAL_FAIL_TIME", fmt.Sprint(ts+1))
	script := `#!/bin/sh
if [ "$1" = update ] && [ -f "$JOURNAL_FLAG" ]; then
  case "$3" in
    "$JOURNAL_FAIL_TIME":*)
      "$JOURNAL_RRDTOOL" "$@" || exit $?
      rm "$JOURNAL_FLAG"
      echo 'injected post-write failure' >&2
      exit 1
      ;;
  esac
fi
exec "$JOURNAL_RRDTOOL" "$@"
`
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flag, nil, 0600); err != nil {
		t.Fatal(err)
	}
	newStore := func(name string) *rrd.SmokeOutput {
		t.Helper()
		store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: wrapper,
			Filename: filepath.Join(dir, name+".rrd"), Step: 10, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	store, other := newStore("first"), newStore("second")
	calls := 0
	cfg := MasterConfig{SlaveName: "agent1", Secret: []byte("secret"), JournalFile: filepath.Join(dir, "journal"), AllowProtocol2HTTP: true,
		Targets: map[string]*rrd.SmokeOutput{"first": store, "second": other}, Pings: map[string]int{"first": 1, "second": 1},
		OnUpdate: func(string, int64, []string) error { calls++; return nil }}
	master, err := NewMaster(cfg)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(master)
	data := fmt.Sprintf("/first\t%d\tU:0:0.01:0.01\n/first\t%d\tU:0:0.02:0.02\n/second\t%d\tU:0:0.03:0.03", ts, ts+1, ts+2)
	if got := masterRequest(t, server.URL+"/smokeping", data, "secret"); got != http.StatusConflict || calls != 1 {
		t.Fatalf("interrupted batch status=%d callbacks=%d", got, calls)
	}
	server.Close()
	journal, err := os.OpenFile(cfg.JournalFile, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := journal.WriteString("2"); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	changed := cfg
	changed.Targets = map[string]*rrd.SmokeOutput{"first": newStore("changed"), "second": other}
	changedMaster, err := NewMaster(changed)
	if err != nil {
		t.Fatal(err)
	}
	changedServer := httptest.NewServer(changedMaster)
	if got := masterRequest(t, changedServer.URL+"/smokeping", data, "secret"); got != http.StatusConflict {
		t.Fatalf("changed RRD accepted pending journal: %d", got)
	}
	changedServer.Close()
	master, err = NewMaster(cfg)
	if err != nil {
		t.Fatal(err)
	}
	server = httptest.NewServer(master)
	defer server.Close()
	for i := 0; i < 2; i++ {
		if got := masterRequest(t, server.URL+"/smokeping", data, "secret"); got != http.StatusOK {
			t.Fatalf("retry %d: status %d", i, got)
		}
	}
	if calls != 2 {
		t.Fatalf("callbacks repeated or missing: %d", calls)
	}
	for _, check := range []struct{ file, value string }{{"first.rrd", "U 0 0.02 0.02"}, {"second.rrd", "U 0 0.03 0.03"}} {
		out, err := exec.Command(command, "lastupdate", filepath.Join(dir, check.file)).CombinedOutput()
		if err != nil || !strings.Contains(string(out), check.value) {
			t.Fatalf("%s: %s (%v)", check.file, out, err)
		}
	}
	next := fmt.Sprintf("/first\t%d\tU:0:0.04:0.04", ts+3)
	if got := masterRequest(t, server.URL+"/smokeping", next, "secret"); got != http.StatusOK {
		t.Fatalf("next batch: %d", got)
	}
	if got := masterRequest(t, server.URL+"/smokeping", data, "secret"); got != http.StatusConflict {
		t.Fatalf("stale batch accepted: %d", got)
	}
	t.Setenv("JOURNAL_FAIL_TIME", fmt.Sprint(ts+5))
	if err := os.WriteFile(flag, nil, 0600); err != nil {
		t.Fatal(err)
	}
	interrupted := fmt.Sprintf("/second\t%d\tU:0:0.06:0.06\n/second\t%d\tU:0:0.07:0.07", ts+4, ts+5)
	if got := masterRequest(t, server.URL+"/smokeping", interrupted, "secret"); got != http.StatusConflict {
		t.Fatalf("second interrupted batch: %d", got)
	}
	newer := fmt.Sprintf("/second\t%d\tU:0:0.08:0.08", ts+6)
	if got := masterRequest(t, server.URL+"/smokeping", newer, "secret"); got != http.StatusOK {
		t.Fatalf("new request failed to recover pending batch: %d", got)
	}
	server.Close()
	reconfigured := cfg
	reconfigured.Targets = map[string]*rrd.SmokeOutput{"new": newStore("new")}
	reconfigured.Pings = map[string]int{"new": 1}
	reconfiguredMaster, err := NewMaster(reconfigured)
	if err != nil {
		t.Fatal(err)
	}
	reconfiguredServer := httptest.NewServer(reconfiguredMaster)
	defer reconfiguredServer.Close()
	newData := fmt.Sprintf("/new\t%d\tU:0:0.05:0.05", ts+4)
	if got := masterRequest(t, reconfiguredServer.URL+"/smokeping", newData, "secret"); got != http.StatusOK {
		t.Fatalf("completed journal blocked reconfiguration: %d", got)
	}
}
