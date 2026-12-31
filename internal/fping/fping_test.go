package fping

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/web"
)

func TestParseLine(t *testing.T) {
	row, err := ParseLine("10.130.133.2 : 100 - 50")
	if err != nil {
		t.Fatal(err)
	}
	if row["host"] != "10.130.133.2" || row["cnt"] != 3 || row["avg"] != 75.0 || row["last"] != 50.0 || row["loss"] != 1.0/3 {
		t.Fatalf("unexpected result: %#v", row)
	}
	row, err = ParseLine("10.130.133.2 : - - -")
	if err != nil || row["loss"] != 1.0 {
		t.Fatalf("unexpected all-loss result: %#v, %v", row, err)
	}
	if _, ok := row["avg"]; ok {
		t.Fatal("all-loss result should not contain a latency")
	}
	for _, line := range []string{"example.com: DNS failed", "host : ", "host : NaN", "host : -1"} {
		if _, err := ParseLine(line); err == nil {
			t.Errorf("expected error for %q", line)
		}
	}
}

func TestProbeToDashboard(t *testing.T) {
	command := filepath.Join(t.TempDir(), "fping")
	script := `#!/bin/sh
if [ "$#" -ne 5 ] || [ "$1" != "-u" ] || [ "$2" != "-C3" ] || [ "$3" != "-p20" ] || [ "$4" != "-e" ] || [ "$5" != "example.com" ]; then
  exit 3
fi
printf 'example.com : 100 - 50\n' >&2
exit 1
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := Probe{Name: "latency", Command: command, Hosts: []string{"example.com", "example.com"}, Count: 3, Period: 20, Interval: time.Second}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	dashboard, err := web.NewDashboard(10)
	if err != nil {
		t.Fatal(err)
	}
	if err := dashboard.Emit(msg); err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "example.com") ||
		!strings.Contains(recorder.Body.String(), "75.00 ms") || !strings.Contains(recorder.Body.String(), "33.3%") {
		t.Fatalf("unexpected dashboard response: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestSmokeModeArgumentsAndResults(t *testing.T) {
	command := filepath.Join(t.TempDir(), "fping")
	script := `#!/bin/sh
if [ "$#" -ne 7 ] || [ "$1" != "-C" ] || [ "$2" != "3" ] || [ "$3" != "-q" ] || [ "$4" != "-B1" ] || [ "$5" != "-r1" ] || [ "$6" != "-i10" ]; then
  exit 3
fi
case "$7" in
  good) printf 'good : 9 2 4\n' >&2 ;;
  partial) printf 'partial : 9 - 2\n' >&2; exit 1 ;;
  lost) printf 'lost : - - -\n' >&2; exit 1 ;;
  *) exit 3 ;;
esac
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host   string
		loss   float64
		median float64
	}{
		{"good", 0, 4},
		{"partial", 1.0 / 3, 9},
		{"lost", 1, 0},
	} {
		t.Run(tc.host, func(t *testing.T) {
			p := Probe{Name: "latency", Command: command, Hosts: []string{tc.host}, Count: 3, Period: 20, Interval: time.Second, SmokeMode: true, SmokeMedian: true}
			msg, err := p.Once(context.Background())
			if err != nil || len(msg.Data) != 1 {
				t.Fatalf("probe result: %#v: %v", msg, err)
			}
			row := msg.Data[0]
			if row["loss"] != tc.loss || row["cnt"] != 3 {
				t.Fatalf("incorrect loss/count: %#v", row)
			}
			median, ok := row["median"]
			if (tc.host == "lost" && ok) || (tc.host != "lost" && (!ok || median != tc.median)) {
				t.Fatalf("incorrect median: %#v", row)
			}
		})
	}
}

func TestRunStopsOnCancellation(t *testing.T) {
	command := filepath.Join(t.TempDir(), "fping")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'host : 1\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := Probe{Name: "latency", Command: command, Hosts: []string{"host"}, Count: 1, Period: 20, Interval: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	err := p.Run(ctx, func(message.Message) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context cancellation", err)
	}
}

func TestProbeContinuesAfterResolutionFailure(t *testing.T) {
	command := filepath.Join(t.TempDir(), "fping")
	script := "#!/bin/sh\nprintf '%s\\n' 'invalid.invalid: Name or service not known' 'localhost : 1 -' >&2\nexit 2\n"
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := Probe{Name: "latency", Command: command, Hosts: []string{"localhost", "invalid.invalid"}, Count: 2, Period: 20, Interval: time.Second}
	msg, err := p.Once(context.Background())
	if err != nil || len(msg.Data) != 2 || msg.Data[0] != nil || msg.Data[1]["host"] != "localhost" {
		t.Fatalf("unexpected result %#v: %v", msg, err)
	}
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'localhost : 1\\n' >&2\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Once(context.Background()); err == nil {
		t.Fatal("exit 2 without a host diagnostic must fail")
	}
}

func TestRealFpingResolutionFailure(t *testing.T) {
	command := os.Getenv("REAL_FPING")
	if command == "" {
		t.Skip("set REAL_FPING to an fping executable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := Probe{Name: "latency", Command: command, Hosts: []string{"localhost", "nonexistent.invalid"}, Count: 1, Period: 20, Interval: time.Second}
	msg, err := p.Once(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var missing, localhost bool
	for _, row := range msg.Data {
		missing = missing || row == nil
		localhost = localhost || row["host"] == "localhost"
	}
	if !missing || !localhost {
		t.Fatalf("unexpected fping results: %#v", msg.Data)
	}
}

func TestProbeFailures(t *testing.T) {
	p := Probe{Name: "latency", Command: "missing-ashtray-fping-command", Hosts: []string{"host"}, Count: 1, Period: 20, Interval: time.Second}
	if _, err := p.Once(context.Background()); err == nil {
		t.Fatal("missing executable should fail")
	}
	p.Hosts = []string{"-option"}
	if _, err := p.Once(context.Background()); err == nil {
		t.Fatal("option-shaped host should fail")
	}
}
