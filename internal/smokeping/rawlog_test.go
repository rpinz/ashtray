package smokeping

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestRawLogRepairsIncompleteTail(t *testing.T) {
	complete := "100\tU\t0\t0.001\t0.001\n"
	for _, remote := range []bool{false, true} {
		for _, tc := range []struct {
			name, seed, prefix string
		}{
			{"empty", "", ""},
			{"complete", complete, complete},
			{"partial-first", "private-fragment", ""},
			{"partial-after-complete", complete + "private-fragment", complete},
			{"spanning-read-chunks", complete + strings.Repeat("private-fragment", 1000), complete},
		} {
			t.Run(strconv.FormatBool(remote)+"/"+tc.name, func(t *testing.T) {
				cfg := RawLogConfig{Base: filepath.Join(t.TempDir(), "target"), Format: "%F", Source: "s", Host: "h", Pings: 1}
				rawlog, err := NewRawLog(cfg)
				if err != nil {
					t.Fatal(err)
				}
				stamp := time.Date(2021, 1, 1, 12, 0, 0, 0, time.Local).Unix()
				filename := cfg.Base + ".2021-01-01.csv"
				if err := os.WriteFile(filename, []byte(tc.seed), 0640); err != nil {
					t.Fatal(err)
				}
				var warnings bytes.Buffer
				previous := log.Writer()
				log.SetOutput(&warnings)
				defer log.SetOutput(previous)
				if remote {
					err = rawlog.EmitRaw(stamp, []string{"U", "0", "0.01", "0.01"})
				} else {
					err = rawlog.Emit(message.Message{Type: "fping", Source: "s", TS: float64(stamp), Data: []map[string]any{
						{"host": "h", "cnt": 1, "loss": 0.0, "data": []float64{10}},
					}})
				}
				if err != nil {
					t.Fatal(err)
				}
				content, err := os.ReadFile(filename)
				if err != nil || !strings.HasPrefix(string(content), tc.prefix) ||
					!strings.HasSuffix(string(content), "\tU\t0\t0.01\t0.01\n") || strings.Contains(string(content), "private-fragment") ||
					strings.Count(string(content), "\n") != strings.Count(tc.prefix, "\n")+1 {
					t.Fatalf("incomplete tail was not repaired (first 128 bytes): %q (%v)", content[:min(len(content), 128)], err)
				}
				if strings.Contains(tc.seed, "private-fragment") {
					if !strings.Contains(warnings.String(), "incomplete") || strings.Contains(warnings.String(), "private-fragment") {
						t.Fatalf("repair warning missing or exposes sample contents: %s", warnings.String())
					}
				} else if warnings.Len() != 0 {
					t.Fatalf("unmodified rawlog produced warning: %s", warnings.String())
				}
			})
		}
	}
}

func TestRawLogOversizedTailIsUnchanged(t *testing.T) {
	cfg := RawLogConfig{Base: filepath.Join(t.TempDir(), "target"), Format: "%F", Source: "s", Host: "h", Pings: 1}
	rawlog, err := NewRawLog(cfg)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2021, 1, 1, 12, 0, 0, 0, time.Local).Unix()
	filename := cfg.Base + ".2021-01-01.csv"
	content := []byte("100\tU\t0\t0.001\t0.001\n" + strings.Repeat("x", 17<<20))
	if err := os.WriteFile(filename, content, 0640); err != nil {
		t.Fatal(err)
	}
	if err := rawlog.EmitRaw(stamp, []string{"U", "0", "0.01", "0.01"}); err == nil {
		t.Fatal("accepted an oversized unterminated tail")
	}
	after, err := os.ReadFile(filename)
	if err != nil || !bytes.Equal(after, content) {
		t.Fatal("oversized tail was modified")
	}
}

func TestRawLogTailBoundaryAndRotation(t *testing.T) {
	cfg := RawLogConfig{Base: filepath.Join(t.TempDir(), "target"), Format: "%F", Source: "s", Host: "h", Pings: 1}
	rawlog, err := NewRawLog(cfg)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2021, 1, 1, 12, 0, 0, 0, time.Local).Unix()
	first := cfg.Base + ".2021-01-01.csv"
	complete := []byte("100\tU\t0\t0.001\t0.001\n")
	if err := os.WriteFile(first, append(complete, bytes.Repeat([]byte("x"), rawLogTailLimit)...), 0640); err != nil {
		t.Fatal(err)
	}
	values := []string{"U", "0", "0.01", "0.01"}
	if err := rawlog.EmitRaw(stamp, values); err != nil {
		t.Fatalf("tail at the recovery limit was rejected: %v", err)
	}
	before, err := os.ReadFile(first)
	if err != nil || !bytes.HasPrefix(before, complete) || bytes.Count(before, []byte("\n")) != 2 {
		t.Fatal("tail repair lost complete records")
	}
	second := cfg.Base + ".2021-01-02.csv"
	if err := os.WriteFile(second, []byte("interrupted"), 0640); err != nil {
		t.Fatal(err)
	}
	next := time.Date(2021, 1, 2, 12, 0, 0, 0, time.Local).Unix()
	if err := rawlog.EmitRaw(next, values); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(first)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("rotated append modified an earlier log")
	}
	content, err := os.ReadFile(second)
	if err != nil || bytes.Contains(content, []byte("interrupted")) ||
		!bytes.HasSuffix(content, []byte("\tU\t0\t0.01\t0.01\n")) || bytes.Count(content, []byte("\n")) != 1 {
		t.Fatalf("rotated partial log was not repaired: %q (%v)", content, err)
	}
}

func TestRawLog(t *testing.T) {
	dir := t.TempDir()
	cfg := RawLogConfig{Base: filepath.Join(dir, "site", "router"), Format: "%G-W%V-%u_%j_%I", Source: "source", Host: "router", Pings: 3}
	log, err := NewRawLog(cfg)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2021, 1, 1, 0, 0, 0, 0, time.Local)
	msg := message.Message{Type: "fping", Source: "source", TS: float64(stamp.Unix()), Data: []map[string]any{
		{"host": "router", "cnt": 3, "loss": float64(1.0 / 3), "data": []float64{8, 2}},
	}}
	for i := 0; i < 2; i++ {
		if err := log.Emit(msg); err != nil {
			t.Fatal(err)
		}
	}
	filename := cfg.Base + ".2020-W53-5_001_12.csv"
	content, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	if len(lines) != 2 {
		t.Fatalf("wrong rawlog records: %q", content)
	}
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) != 7 || strings.Join(fields[1:], "\t") != "U\t1\t0.008\t0.002\t0.008\tU" {
			t.Fatalf("incorrect rawlog record: %q", line)
		}
		if _, err := strconv.ParseInt(fields[0], 10, 64); err != nil {
			t.Fatalf("invalid record timestamp %q", fields[0])
		}
	}
	msg.Data[0]["host"] = []string{"router"}
	if err := log.Emit(msg); err == nil {
		t.Fatal("accepted invalid host")
	}
}

func TestRawLogValidation(t *testing.T) {
	for _, format := range []string{"", "../escape", "%", "%n", "%t", "%Z", "%D", "%T", "%R", "a/b", strings.Repeat("%F", 30)} {
		if _, err := NewRawLog(RawLogConfig{Base: filepath.Join(t.TempDir(), "target"), Format: format, Source: "s", Host: "h", Pings: 3}); err == nil {
			t.Errorf("accepted unsafe rawlog format %q", format)
		}
	}
	dir := t.TempDir()
	cfg := RawLogConfig{Base: filepath.Join(dir, "target"), Format: "%Y", Source: "s", Host: "h", Pings: 3}
	log, err := NewRawLog(cfg)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2024, 1, 1, 12, 0, 0, 0, time.Local)
	if err := os.Symlink(filepath.Join(dir, "other"), cfg.Base+".2024.csv"); err != nil {
		t.Fatal(err)
	}
	msg := message.Message{Type: "fping", Source: "s", TS: float64(stamp.Unix()), Data: []map[string]any{
		{"host": "h", "cnt": 3, "loss": 1.0, "data": []float64{}},
	}}
	if err := log.Emit(msg); err == nil {
		t.Fatal("followed a rawlog symlink")
	}
}

func TestRawLogReceivedSamples(t *testing.T) {
	cfg := RawLogConfig{Base: filepath.Join(t.TempDir(), "target~agent1"), Format: "%F", Source: "remote", Host: "router", Pings: 2}
	rawlog, err := NewRawLog(cfg)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2021, 1, 1, 12, 0, 0, 0, time.Local).Unix()
	values := []string{"U", "1", "0.123000", "0.123000", "U"}
	before := time.Now().Unix()
	if err := rawlog.EmitRaw(stamp, values); err != nil {
		t.Fatal(err)
	}
	if err := rawlog.EmitRaw(stamp+1, []string{"U", "U", "U", "U", "U"}); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(cfg.Base + ".2021-01-01.csv")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "\tU\t1\t0.123000\t0.123000\tU") ||
		!strings.HasSuffix(lines[1], "\tU\tU\tU\tU\tU") {
		t.Fatalf("received values changed: %s", content)
	}
	emitted, err := strconv.ParseInt(strings.Split(lines[0], "\t")[0], 10, 64)
	if err != nil || emitted < before || emitted > time.Now().Unix() {
		t.Fatalf("invalid receipt timestamp: %s", lines[0])
	}
	for _, invalid := range []struct {
		stamp  int64
		values []string
	}{
		{0, values}, {stamp, nil}, {stamp, []string{"U", "3", "U", "U", "U"}},
		{stamp, []string{"U", "0.5", "U", "U", "U"}},
		{stamp, []string{"U", "0", "NaN", "U", "U"}},
		{stamp, []string{"U", "0", "0.1\ninjected", "U", "U"}},
	} {
		if err := rawlog.EmitRaw(invalid.stamp, invalid.values); err == nil {
			t.Errorf("accepted invalid received sample: %+v", invalid)
		}
	}
	contentAfter, err := os.ReadFile(cfg.Base + ".2021-01-01.csv")
	if err != nil || string(contentAfter) != string(content) {
		t.Fatalf("invalid sample modified log: %s (%v)", contentAfter, err)
	}
}

func TestRawLogTargetConfig(t *testing.T) {
	input := strings.Replace(minimalConfig, "++ router\nhost = router.example.net\nmenu", "++ router\nhost = router.example.net\nrawlog = %G-W%V-%u\nmenu", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil || cfg.Targets[0].RawLog != "%G-W%V-%u" || cfg.Targets[1].RawLog != "" {
		t.Fatalf("incorrect rawlog config: %+v %v", cfg.Targets, err)
	}

	if _, err := Parse(strings.NewReader(strings.Replace(input, "%G-W%V-%u", "../bad", 1))); err == nil {
		t.Fatal("accepted invalid rawlog format")
	}
}

func TestRawLogFormatAgainstPerl(t *testing.T) {
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	for _, stamp := range []time.Time{
		time.Date(1969, 12, 31, 23, 59, 59, 0, time.UTC),
		time.Date(1999, 12, 31, 12, 34, 56, 0, time.UTC),
		time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2016, 1, 1, 1, 0, 0, 0, time.UTC),
		time.Date(2017, 1, 1, 12, 0, 0, 0, time.UTC),
		time.Date(2018, 1, 1, 13, 0, 0, 0, time.UTC),
		time.Date(2018, 12, 31, 23, 0, 0, 0, time.UTC),
		time.Date(2020, 2, 29, 12, 34, 56, 0, time.UTC),
		time.Date(2020, 12, 31, 12, 34, 56, 0, time.UTC),
		time.Date(2021, 1, 1, 12, 34, 56, 0, time.UTC),
		time.Date(2021, 1, 4, 12, 34, 56, 0, time.UTC),
	} {
		for _, format := range []string{
			"%Y-%m-%d_%H-%M-%S",
			"%C-%y_%F_%j_%I",
			"%G-%g-W%V-%u_%w_%U_%W_%%",
		} {
			t.Run(stamp.Format(time.RFC3339)+"/"+format, func(t *testing.T) {
				got, err := rawLogSuffix(format, stamp)
				if err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(perl, "-MPOSIX=strftime", "-e", `print strftime($ARGV[0], gmtime($ARGV[1]))`, format, strconv.FormatInt(stamp.Unix(), 10))
				cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
				want, err := cmd.CombinedOutput()
				if err != nil || got != string(want) {
					t.Fatalf("format %q: Go %q, Perl %q (%v)", format, got, want, err)
				}
			})
		}
	}
}
