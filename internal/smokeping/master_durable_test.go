package smokeping

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestMasterRawLogDurableReplay(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command,
		Filename: filepath.Join(dir, "target~agent1.rrd"), Step: 10, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	rawCfg := RawLogConfig{Base: filepath.Join(dir, "target~agent1"), Format: "%F", Source: "remote", Host: "localhost", Pings: 1}
	rawlog, err := NewRawLog(rawCfg)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Unix() - 10
	filename := rawCfg.Base + "." + time.Unix(stamp, 0).Local().Format("2006-01-02") + ".csv"
	fail := true
	accepted := make(chan int64, 2)
	acceptedData := make(chan []string, 2)
	persistence := make(chan error, 4)
	mcfg := MasterConfig{SlaveName: "agent1", Secret: []byte("secret"), JournalFile: filepath.Join(dir, "journal"), AllowProtocol2HTTP: true,
		Targets: map[string]*rrd.SmokeOutput{"site/router": store}, Pings: map[string]int{"site/router": 1},
		OnAccepted: func(_ string, timestamp int64) { accepted <- timestamp },
		OnAcceptedData: func(path string, timestamp int64, values []string) {
			if path != "site/router" || timestamp != stamp {
				t.Errorf("unexpected accepted data identity: %q %d", path, timestamp)
			}
			acceptedData <- values
		},
		OnPersistence: func(path string, err error) {
			if path != "site/router" {
				t.Errorf("unexpected persistence path %q", path)
			}
			persistence <- err
		},
		RawLogs: map[string]*RawLog{"site/router": rawlog}, DurableUpdate: func(_ string, _ int64, _ []string) error {
			content, err := os.ReadFile(filename)
			if err != nil || !strings.Contains(string(content), "\tU\t0\t0.01\t0.01\n") {
				t.Errorf("rawlog not committed before durable callback: %s (%v)", content, err)
			}
			if fail {
				return errors.New("injected failure before checkpoint")
			}
			return nil
		}}
	master, err := NewMaster(mcfg)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(master)
	t.Cleanup(server.Close)
	data := fmt.Sprintf("/site/router\t%d\tU:0:0.01:0.01", stamp)
	if got := masterRequest(t, server.URL+"/smokeping", data, "secret"); got != http.StatusConflict {
		t.Fatalf("acknowledged pre-checkpoint failure: %d", got)
	}
	if err := <-persistence; err == nil {
		t.Fatal("failed durable update was not observed")
	}
	_, _, next, err := master.loadJournal()
	if err != nil || next != 0 {
		t.Fatalf("checkpoint advanced after failure: %d (%v)", next, err)
	}
	server.Close()
	rawCfg.Format = "%G-W%V"
	changed, err := NewRawLog(rawCfg)
	if err != nil {
		t.Fatal(err)
	}
	mcfg.RawLogs["site/router"] = changed
	master, err = NewMaster(mcfg)
	if err != nil {
		t.Fatal(err)
	}
	server = httptest.NewServer(master)
	t.Cleanup(server.Close)
	if got := masterRequest(t, server.URL+"/smokeping", data, "secret"); got != http.StatusConflict {
		t.Fatalf("changed rawlog configuration accepted pending journal: %d", got)
	}
	if err := <-persistence; err == nil {
		t.Fatal("invalid pending journal was not observed")
	}
	select {
	case timestamp := <-accepted:
		t.Fatalf("failed updates were observed as accepted: %d", timestamp)
	default:
	}
	select {
	case values := <-acceptedData:
		t.Fatalf("failed update data was observed as accepted: %v", values)
	default:
	}
	server.Close()
	fail = false
	mcfg.RawLogs["site/router"] = rawlog
	master, err = NewMaster(mcfg)
	if err != nil {
		t.Fatal(err)
	}
	server = httptest.NewServer(master)
	defer server.Close()
	for range 2 {
		if got := masterRequest(t, server.URL+"/smokeping", data, "secret"); got != http.StatusOK {
			t.Fatalf("receiver recovery: %d", got)
		}
		select {
		case timestamp := <-accepted:
			if timestamp != stamp {
				t.Fatalf("accepted timestamp: %d", timestamp)
			}
		default:
			t.Fatal("accepted sample was not observed")
		}
		select {
		case values := <-acceptedData:
			if strings.Join(values, ":") != "U:0:0.01:0.01" {
				t.Fatalf("unexpected accepted data: %v", values)
			}
		default:
			t.Fatal("accepted sample data was not observed")
		}
	}
	select {
	case err := <-persistence:
		if err != nil {
			t.Fatalf("replayed persistence was not successful: %v", err)
		}
	default:
		t.Fatal("replayed persistence was not observed")
	}
	select {
	case err := <-persistence:
		t.Fatalf("completed retry fabricated a persistence observation: %v", err)
	default:
	}
	content, err := os.ReadFile(filename)
	if err != nil || strings.Count(string(content), "\n") != 2 {
		t.Fatalf("at-least-once replay or completed-batch deduplication failed: %s (%v)", content, err)
	}
	_, _, next, err = master.loadJournal()
	if err != nil || next != 1 {
		t.Fatalf("recovery not checkpointed: %d (%v)", next, err)
	}
}

func TestMasterDurableJournalRecoversAppliedSample(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	cfg, _ := durableAlertFixture(t, ">0%")
	dir := filepath.Dir(filepath.Dir(cfg.StateFile))
	ts := time.Now().Unix() - 10
	t.Setenv("DURABLE_RRDTOOL", command)
	t.Setenv("DURABLE_FAIL_TIME", fmt.Sprint(ts+1))
	flag := filepath.Join(dir, "fail-write")
	t.Setenv("DURABLE_FAIL_FLAG", flag)
	wrapper := filepath.Join(dir, "rrdtool")
	script := `#!/bin/sh
if [ "$1" = update ] && [ -f "$DURABLE_FAIL_FLAG" ]; then
  case "$3" in
    "$DURABLE_FAIL_TIME":*)
      "$DURABLE_RRDTOOL" "$@" || exit $?
      rm "$DURABLE_FAIL_FLAG"
      exit 1
      ;;
  esac
fi
exec "$DURABLE_RRDTOOL" "$@"
`
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flag, nil, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: wrapper,
		Filename: filepath.Join(dir, "target.rrd"), Step: 10, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	alert := openTestAlert(t, cfg)
	calls := 0
	mcfg := MasterConfig{SlaveName: "agent1", Secret: []byte("secret"), JournalFile: filepath.Join(dir, "journal"), AllowProtocol2HTTP: true,
		Targets: map[string]*rrd.SmokeOutput{cfg.Target.Path: store}, Pings: map[string]int{cfg.Target.Path: 1},
		DurableUpdate: func(path string, timestamp int64, values []string) error {
			calls++
			msg, err := RemoteAlertMessage("remote", cfg.Target.Host, timestamp, values)
			if err != nil {
				return err
			}
			return alert.Emit(msg)
		}}
	master, err := NewMaster(mcfg)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(master)
	data := fmt.Sprintf("/site/router\t%d\tU:0:0.01:0.01\n/site/router\t%d\tU:1:U:U\n/site/router\t%d\tU:0:0.01:0.01", ts, ts+1, ts+2)
	if got := masterRequest(t, server.URL+"/smokeping", data, "secret"); got != http.StatusConflict || calls != 1 {
		t.Fatalf("partial commit: status=%d calls=%d", got, calls)
	}
	server.Close()
	alert = openTestAlert(t, cfg)
	master, err = NewMaster(mcfg)
	if err != nil {
		t.Fatal(err)
	}
	server = httptest.NewServer(master)
	defer server.Close()
	for i := 0; i < 2; i++ {
		if got := masterRequest(t, server.URL+"/smokeping", data, "secret"); got != http.StatusOK {
			t.Fatalf("recovery: %d", got)
		}
	}
	if calls != 3 || len(alert.durable.state.Jobs) != 2 || alert.durable.state.Last != ts+2 {
		t.Fatalf("lost/repeated evaluation: calls=%d state=%+v", calls, alert.durable.state)
	}
}

func TestMasterDurableCheckpointWaitsForAlertState(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	cfg, _ := durableAlertFixture(t, ">0%")
	dir := filepath.Dir(filepath.Dir(cfg.StateFile))
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command,
		Filename: filepath.Join(dir, "target.rrd"), Step: 10, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	alert := openTestAlert(t, cfg)
	stateDir := filepath.Dir(cfg.StateFile)
	if err := os.Rename(stateDir, stateDir+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateDir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Unix() - 10
	calls := 0
	failAfterState := false
	mcfg := MasterConfig{SlaveName: "agent1", Secret: []byte("secret"), JournalFile: filepath.Join(dir, "journal"), AllowProtocol2HTTP: true,
		Targets: map[string]*rrd.SmokeOutput{cfg.Target.Path: store}, Pings: map[string]int{cfg.Target.Path: 1},
		DurableUpdate: func(_ string, timestamp int64, _ []string) error {
			calls++
			if err := alert.Emit(durableSample(timestamp, 1)); err != nil {
				return err
			}
			if failAfterState {
				return errors.New("injected crash before receiver checkpoint")
			}
			return nil
		}}
	master, err := NewMaster(mcfg)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(master)
	defer server.Close()
	data := fmt.Sprintf("/site/router\t%d\tU:1:U:U", ts)
	if got := masterRequest(t, server.URL+"/smokeping", data, "secret"); got != http.StatusConflict {
		t.Fatalf("state failure acknowledged: %d", got)
	}
	_, _, next, err := master.loadJournal()
	if err != nil || next != 0 {
		t.Fatalf("state failure checkpointed: next=%d (%v)", next, err)
	}
	if err := os.Remove(stateDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(stateDir+".saved", stateDir); err != nil {
		t.Fatal(err)
	}
	alert = openTestAlert(t, cfg)
	failAfterState = true
	if got := masterRequest(t, server.URL+"/smokeping", data, "secret"); got != http.StatusConflict {
		t.Fatalf("pre-checkpoint failure acknowledged: %d", got)
	}
	if len(alert.durable.state.Jobs) != 1 {
		t.Fatal("alert state not committed before callback returned")
	}
	// Restart after durable alert state but before the receiver checkpoint.
	alert = openTestAlert(t, cfg)
	master, err = NewMaster(mcfg)
	if err != nil {
		t.Fatal(err)
	}
	restarted := httptest.NewServer(master)
	defer restarted.Close()
	failAfterState = false
	if got := masterRequest(t, restarted.URL+"/smokeping", data, "secret"); got != http.StatusOK {
		t.Fatalf("recovery: %d", got)
	}
	if calls != 3 || len(alert.durable.state.Jobs) != 1 {
		t.Fatalf("restart repeated detector evaluation: calls=%d jobs=%d", calls, len(alert.durable.state.Jobs))
	}
}
