package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/whisper"
)

func TestSmokePingStoppedStateMigration(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to a real rrdtool executable")
	}
	dir := t.TempDir()
	home, archive := filepath.Join(dir, "state"), filepath.Join(dir, "backup.tar.gz")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Unix() - 20
	rrdCfg := rrd.SmokeConfig{BaseDir: home, Command: command, Filename: filepath.Join(home, "data", "target.rrd"), Step: 1, Pings: 3,
		Archives: []string{"RRA:AVERAGE:0.5:1:100", "RRA:MIN:0.5:1:100", "RRA:MAX:0.5:1:100"}, CreateDirs: true}
	local, err := rrd.NewSmoke(context.Background(), rrdCfg)
	if err != nil {
		t.Fatal(err)
	}
	values := []string{"U", "1", "0.002", "0.001", "0.002", "U"}
	if err := local.UpdateRaw(ts, values); err != nil {
		t.Fatal(err)
	}
	if err := local.UpdateRaw(ts+1, values); err != nil {
		t.Fatal(err)
	}
	before, err := local.GetSmoke(context.Background(), rrdCfg.Filename, ts-1, ts+4)
	if err != nil {
		t.Fatal(err)
	}
	remoteCfg := rrdCfg
	remoteCfg.Filename = filepath.Join(home, "data", "target~agent.rrd")
	remote, err := rrd.NewSmoke(context.Background(), remoteCfg)
	if err != nil {
		t.Fatal(err)
	}
	rawCfg := smokeping.RawLogConfig{Base: strings.TrimSuffix(remoteCfg.Filename, ".rrd"), Format: "%F", Source: "remote", Host: "127.0.0.1", Pings: 3}
	rawlog, err := smokeping.NewRawLog(rawCfg)
	if err != nil {
		t.Fatal(err)
	}
	pattern, err := smokeping.CompilePattern("loss", ">0%")
	if err != nil {
		t.Fatal(err)
	}
	alertCfg := smokeping.AlertOutputConfig{
		Target:     smokeping.Target{Path: "target", Host: "127.0.0.1", Alerts: []string{"loss"}},
		Alerts:     map[string]smokeping.Alert{"loss": {Name: "loss", Type: "loss", Pattern: pattern, EdgeTrigger: true}},
		Recipients: []smokeping.AlertRecipient{{Command: "/bin/true"}}, Sender: "agent", StateFile: smokeping.AlertStateFile(home, "agent", "target"),
	}
	alert, err := smokeping.NewAlertOutput(context.Background(), alertCfg)
	if err != nil {
		t.Fatal(err)
	}
	masterCfg := smokeping.MasterConfig{SlaveName: "agent", Secret: []byte("fixture-secret"),
		JournalFile: filepath.Join(home, "ashtray-smokeping-master-agent.journal"),
		Targets:     map[string]*rrd.SmokeOutput{"target": remote}, Pings: map[string]int{"target": 3},
		RawLogs: map[string]*smokeping.RawLog{"target": rawlog}}
	masterCfg.DurableUpdate = func(_ string, timestamp int64, raw []string) error {
		msg, err := smokeping.RemoteAlertMessage("remote", "127.0.0.1", timestamp, raw)
		if err != nil {
			return err
		}
		return alert.Emit(msg)
	}
	submit := func(config smokeping.MasterConfig, timestamp int64, raw []string) {
		t.Helper()
		master, err := smokeping.NewMaster(config)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewTLSServer(master)
		defer server.Close()
		data := "/target\t" + fmt.Sprint(timestamp) + "\t" + strings.Join(raw, ":")
		mac := hmac.New(md5.New, config.Secret)
		_, _ = mac.Write([]byte(data))
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for name, value := range map[string]string{"slave": "agent", "key": hex.EncodeToString(mac.Sum(nil)), "protocol": "2", "data": data, "config_time": "1"} {
			if err := writer.WriteField(name, value); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		client := server.Client()
		client.Timeout = 5 * time.Second
		defer client.CloseIdleConnections()
		response, err := client.Post(server.URL+"/smokeping", writer.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		result, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || strings.TrimSpace(string(result)) != "OK" {
			t.Fatalf("receiver checkpoint: %d %s, %v", response.StatusCode, result, err)
		}
	}
	submit(masterCfg, ts+2, values)
	whisperCfg := whisper.Config{BaseDir: home, Filename: "{source}-{host}-{field}.wsp", Field: "avg", Retention: []string{"1s:1d"},
		AggregationMethod: "average", XFilesFactor: .5}
	whisperOutput, err := whisper.New(whisperCfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := whisperOutput.Emit(message.Message{Source: "ashtray", TS: float64(ts), Data: []map[string]any{{"host": "localhost", "avg": 12.5}}}); err != nil {
		t.Fatal(err)
	}
	rawFile := rawCfg.Base + "." + time.Unix(ts+2, 0).Local().Format("2006-01-02") + ".csv"
	files := []string{rrdCfg.Filename, remoteCfg.Filename, rawFile, alertCfg.StateFile, masterCfg.JournalFile, filepath.Join(home, "ashtray-localhost-avg.wsp")}
	snapshots := make(map[string][]byte)
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		snapshots[file] = data
	}
	runTransfer := func(args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", append([]string{"../../Ctl/maintenance/state-transfer.sh"}, args...)...)
		cmd.Env = append(os.Environ(), "ASHTRAY_STOPPED=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("stopped-state transfer: %v: %s", err, out)
		}
	}
	runTransfer("backup", home, archive)
	runTransfer("restore", archive, home)
	for file, expected := range snapshots {
		got, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(got, expected) {
			t.Fatalf("backup/restore altered persisted state %s: %v", filepath.Base(file), err)
		}
	}
	restoredLocal, err := rrd.NewSmoke(context.Background(), rrdCfg)
	if err != nil {
		t.Fatal(err)
	}
	after, err := restoredLocal.GetSmoke(context.Background(), rrdCfg.Filename, ts-1, ts+4)
	if err != nil || before.From != after.From || before.Until != after.Until || before.Step != after.Step || len(before.Points) != len(after.Points) {
		t.Fatalf("restored RRD history: %v", err)
	}
	same := func(a, b float64) bool { return a == b || (math.IsNaN(a) && math.IsNaN(b)) }
	for i, point := range before.Points {
		got := after.Points[i]
		if !same(point.Median, got.Median) || !same(point.Loss, got.Loss) || len(point.Pings) != len(got.Pings) {
			t.Fatalf("restored interval %d changed", i)
		}
		for rank, value := range point.Pings {
			if !same(value, got.Pings[rank]) {
				t.Fatalf("restored interval %d rank %d changed", i, rank)
			}
		}
	}
	if series, err := whisperOutput.Get(filepath.Join(home, "ashtray-localhost-avg.wsp"), ts-1, ts+2); err != nil {
		t.Fatal(err)
	} else {
		found := false
		for _, value := range series.Values {
			found = found || value == 12.5
		}
		if !found {
			t.Fatal("restored Whisper data is unreadable")
		}
	}
	alert, err = smokeping.NewAlertOutput(context.Background(), alertCfg)
	if err != nil {
		t.Fatal(err)
	}
	remote, err = rrd.NewSmoke(context.Background(), remoteCfg)
	if err != nil {
		t.Fatal(err)
	}
	masterCfg.Targets["target"] = remote
	rawlog, err = smokeping.NewRawLog(rawCfg)
	if err != nil {
		t.Fatal(err)
	}
	masterCfg.RawLogs["target"] = rawlog
	submit(masterCfg, ts+2, values)
	if data, err := os.ReadFile(rawFile); err != nil || !bytes.Equal(data, snapshots[rawFile]) {
		t.Fatal("restored completed journal duplicated raw records")
	}
	submit(masterCfg, ts+3, []string{"U", "0", "0.003", "0.002", "0.003", "0.004"})
	if data, err := os.ReadFile(rawFile); err != nil || bytes.Count(data, []byte{'\n'}) != 2 {
		t.Fatal("restored receiver did not continue raw logging")
	}
	for _, change := range []string{"step", "pings"} {
		incompatible := rrdCfg
		raw := values
		if change == "step" {
			incompatible.Step = 2
		} else {
			incompatible.Pings = 5
			raw = []string{"U", "1", "0.002", "0.001", "0.002", "U", "U", "U"}
		}
		store, err := rrd.NewSmoke(context.Background(), incompatible)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateRaw(ts+4, raw); err == nil {
			t.Fatalf("unsafe in-place %s migration accepted", change)
		}
		incompatible.Filename = filepath.Join(home, "new-schema-"+change+".rrd")
		store, err = rrd.NewSmoke(context.Background(), incompatible)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateRaw(ts+4, raw); err != nil {
			t.Fatalf("new-schema %s migration: %v", change, err)
		}
	}
	if data, err := os.ReadFile(rrdCfg.Filename); err != nil || !bytes.Equal(data, snapshots[rrdCfg.Filename]) {
		t.Fatal("schema migration modified the original rollback RRD")
	}
}
