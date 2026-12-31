package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestMaintenanceStateTransfer(t *testing.T) {
	run := func(t *testing.T, args ...string) ([]byte, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", append([]string{"../../Ctl/maintenance/state-transfer.sh"}, args...)...)
		cmd.Env = append(os.Environ(), "ASHTRAY_STOPPED=1")
		return cmd.CombinedOutput()
	}

	t.Run("restore checkpoints and private modes", func(t *testing.T) {
		dir := t.TempDir()
		home, archive := filepath.Join(dir, "state"), filepath.Join(dir, "backup.tar.gz")
		if err := os.Mkdir(home, 0700); err != nil {
			t.Fatal(err)
		}
		start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
		cfg := smokeping.ReceiverMaintenanceBarrierConfig{
			Sender: "agent1", Target: "site/router", Window: "upgrade",
			Host: "192.0.2.1", Start: start, End: start.Add(time.Hour),
			Generation: 1, Binding: strings.Repeat("a", 64),
		}
		checkpoints := []string{
			"ashtray-sender-maintenance/sender.json",
			"ashtray-receiver-maintenance/receiver.json",
		}
		for _, name := range checkpoints {
			path := filepath.Join(home, name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			barrier, err := smokeping.OpenReceiverMaintenanceBarrier(path, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := barrier.Begin(start, func(smokeping.ReceiverMaintenanceBarrierConfig) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if err := barrier.Acknowledge(start, cfg.Generation); err != nil {
				t.Fatal(err)
			}
			if err := barrier.Close(); err != nil {
				t.Fatal(err)
			}
		}
		local := filepath.Join(home, "ashtray-local-maintenance", "ashtray-smokeping-alerts")
		if err := os.MkdirAll(local, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"state.json", "state.json.lock"} {
			if err := os.WriteFile(filepath.Join(local, name), []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		publicStatus := filepath.Join(home, "ashtray-public-status")
		publicStream := filepath.Join(publicStatus, strings.Repeat("a", 64))
		if err := os.MkdirAll(publicStream, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"state.json", ".publicstatus.lock"} {
			if err := os.WriteFile(filepath.Join(publicStream, name), []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		spool := filepath.Join(home, "ashtray-smokeping-slave.spool")
		if err := os.WriteFile(spool, []byte("sender spool"), 0600); err != nil {
			t.Fatal(err)
		}
		privateDirs := []string{
			filepath.Join(home, "ashtray-sender-maintenance"),
			filepath.Join(home, "ashtray-receiver-maintenance"),
			filepath.Join(home, "ashtray-local-maintenance"),
			local, publicStatus, publicStream,
		}
		privateFiles := []string{
			filepath.Join(home, checkpoints[0]), filepath.Join(home, checkpoints[0]+".lock"),
			filepath.Join(home, checkpoints[1]), filepath.Join(home, checkpoints[1]+".lock"),
			filepath.Join(local, "state.json"), filepath.Join(local, "state.json.lock"), spool,
			filepath.Join(publicStream, "state.json"), filepath.Join(publicStream, ".publicstatus.lock"),
		}
		for _, path := range append(append([]string{}, privateDirs...), privateFiles...) {
			mode := os.FileMode(0644)
			for _, dir := range privateDirs {
				if path == dir {
					mode = 0755
				}
			}
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
		}
		for _, args := range [][]string{{"backup", home, archive}, {"restore", archive, home}} {
			if out, err := run(t, args...); err != nil {
				t.Fatalf("state transfer: %v: %s", err, out)
			}
		}
		for _, check := range []struct {
			paths []string
			mode  os.FileMode
		}{{privateDirs, 0700}, {privateFiles, 0600}} {
			for _, path := range check.paths {
				info, err := os.Stat(path)
				if err != nil || info.Mode().Perm() != check.mode {
					t.Errorf("%s: mode = %v, error = %v; want %04o", path, info, err, check.mode)
				}
			}
		}
		for _, name := range checkpoints {
			barrier, err := smokeping.OpenReceiverMaintenanceBarrier(filepath.Join(home, name), cfg)
			if err != nil {
				t.Fatalf("restored checkpoint %s: %v", name, err)
			}
			if err := barrier.ApplySample(cfg.End, 0, func() error { return nil }); err == nil {
				t.Fatalf("restored checkpoint %s accepted an old generation", name)
			}
			if err := barrier.Resume(cfg.End, func(smokeping.ReceiverMaintenanceBarrierConfig) error { return nil }); err != nil {
				t.Fatalf("restored checkpoint %s lost its acknowledged pause: %v", name, err)
			}
			if err := barrier.ApplySample(cfg.End, cfg.Generation, func() error { return nil }); err != nil {
				t.Fatalf("restored checkpoint %s could not resume: %v", name, err)
			}
			if err := barrier.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if contents, err := os.ReadFile(spool); err != nil || string(contents) != "sender spool" {
			t.Fatalf("restored sender spool changed: %q, %v", contents, err)
		}
	})

	for _, tc := range []struct {
		name string
		path string
	}{
		{"checkpoint directory", "ashtray-sender-maintenance"},
		{"checkpoint child", "ashtray-sender-maintenance/sender.json"},
		{"sender spool", "ashtray-smokeping-slave.spool"},
		{"status directory", "ashtray-public-status"},
		{"status checkpoint", "ashtray-public-status/state.json"},
		{"status lock", "ashtray-public-status/.publicstatus.lock"},
	} {
		t.Run("reject symlink "+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			home, archive := filepath.Join(dir, "state"), filepath.Join(dir, "backup.tar.gz")
			outside := filepath.Join(dir, "outside")
			if err := os.Mkdir(home, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(outside, 0755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(home, tc.path)
			if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Fatal(err)
			}
			if out, err := run(t, "backup", home, archive); err != nil {
				t.Fatalf("backup: %v: %s", err, out)
			}
			out, err := run(t, "restore", archive, filepath.Join(dir, "restored"))
			if err == nil || !strings.Contains(string(out), "symlink") {
				t.Fatalf("restore accepted checkpoint symlink: %v: %s", err, out)
			}
			info, err := os.Stat(outside)
			if err != nil || info.Mode().Perm() != 0755 {
				t.Fatalf("restore modified symlink target: %v, %v", info, err)
			}
		})
	}
	t.Run("reject non-file sender spool", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "home")
		if err := os.MkdirAll(filepath.Join(home, "ashtray-smokeping-slave.spool"), 0700); err != nil {
			t.Fatal(err)
		}
		archive := filepath.Join(base, "state.tar.gz")
		if out, err := run(t, "backup", home, archive); err != nil {
			t.Fatalf("backup: %v: %s", err, out)
		}
		out, err := run(t, "restore", archive, filepath.Join(base, "restored"))
		if err == nil || !strings.Contains(string(out), "not a regular file") {
			t.Fatalf("unexpected restore result: %v: %s", err, out)
		}
	})
}
