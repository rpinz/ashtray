package logging

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func parseTestConfig(t *testing.T, data string) *Config {
	t.Helper()
	var raw map[string]any
	if err := yaml.Unmarshal([]byte(data), &raw); err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestHandlersLevelsAndPropagation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.log")
	raw := `version: 1
formatters:
  simple: {format: "%% %(name)s %(levelname)s %(message)s"}
handlers:
  console: {class: logging.StreamHandler, stream: "ext://sys.stdout", level: WARNING, formatter: simple}
  file: {class: logging.FileHandler, filename: "` + path + `", level: DEBUG, formatter: simple}
loggers:
  ashtray: {level: DEBUG, handlers: [file], propagate: false}
root: {level: ERROR, handlers: [console]}
`
	cfg := parseTestConfig(t, raw)
	var stdout, stderr bytes.Buffer
	m, err := Open(cfg, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	restore := Install(m)
	Printf("ashtray.plugins.fping", "DEBUG", "debug %d", 3)
	Printf("ashtray.plugins.fping", "WARNING", "warning")
	Printf("other", "WARNING", "filtered")
	Printf("other", "ERROR", "error")
	restore()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "% ashtray.plugins.fping DEBUG debug 3\n% ashtray.plugins.fping WARNING warning\n" {
		t.Fatalf("unexpected file logs: %q", content)
	}
	if stdout.String() != "% other ERROR error\n" || stderr.Len() != 0 {
		t.Fatalf("unexpected stream logs: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestRejectUnsupportedConfigurations(t *testing.T) {
	for _, input := range []string{
		`version: 1
handlers: {rotating: {class: logging.handlers.RotatingFileHandler}}
`,
		`version: 1
formatters: {custom: {format: "%(filename)s %(message)s"}}
`,
		`version: 1
loggers: {ashtray: {handlers: [missing]}}
`,
		"version: 1\nincremental: true\n",
		"version: 1\ndisable_existing_loggers: false\n",
	} {
		var raw map[string]any
		if err := yaml.Unmarshal([]byte(input), &raw); err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(raw); err == nil {
			t.Errorf("expected unsupported logging error for %q", input)
		}
	}
}

func TestFileOpenFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "output.log")
	cfg := parseTestConfig(t, "version: 1\nhandlers:\n  file: {class: logging.FileHandler, filename: \""+path+"\"}\n")
	if _, err := Open(cfg, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "open logging handler") {
		t.Fatalf("expected file error, got %v", err)
	}

}

func TestLastResortAndHandlerThreshold(t *testing.T) {
	cfg := parseTestConfig(t, `version: 1
handlers: {console: {class: logging.StreamHandler, level: ERROR}}
loggers: {configured: {level: DEBUG, handlers: [console], propagate: false}}
`)
	var stdout, stderr bytes.Buffer
	m, err := Open(cfg, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	m.printf("configured.child", "WARNING", "filtered")
	m.printf("unknown", "WARNING", "fallback")
	if stderr.String() != "fallback\n" || stdout.Len() != 0 {
		t.Fatalf("unexpected fallback output: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSyslogHandlerUsesConfiguredFacilityAndUnixSocket(t *testing.T) {
	path, err := filepath.Abs(filepath.Join(".", fmt.Sprintf(".logging-test-%d.sock", os.Getpid())))
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path)
	packetConn, err := net.ListenPacket("unixgram", path)
	if err != nil {
		t.Fatal(err)
	}
	defer packetConn.Close()
	defer os.Remove(path)

	cfg := parseTestConfig(t, `version: 1
formatters: {simple: {format: "%(levelname)s %(message)s"}}
handlers:
  syslog: {class: logging.handlers.SysLogHandler, address: "`+path+`", facility: local0, formatter: simple}
root: {level: DEBUG, handlers: [syslog]}
`)
	m, err := Open(cfg, &bytes.Buffer{}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	restore := Install(m)
	Printf("ashtray", "WARNING", "warning")
	Printf("ashtray", "ERROR", "error")
	restore()

	if err := packetConn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 256)
	for _, want := range []string{"<132>WARNING warning\x00", "<131>ERROR error\x00"} {
		n, _, err := packetConn.ReadFrom(buf)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(buf[:n]); got != want {
			t.Fatalf("syslog packet = %q, want %q", got, want)
		}
	}
}

func TestNativeSyslogConfigUsesFixedPriorityWithoutOpeningSocket(t *testing.T) {
	cfg, err := NativeSyslogConfig("local0", "")
	if err != nil {
		t.Fatal(err)
	}
	spec := cfg.Handlers["native"]
	if spec.Address != "/dev/log" {
		t.Fatalf("native address = %v, want /dev/log", spec.Address)
	}
	path, err := filepath.Abs(filepath.Join(".", fmt.Sprintf(".native-syslog-test-%d.sock", os.Getpid())))
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path)
	packetConn, err := net.ListenPacket("unixgram", path)
	if err != nil {
		t.Fatal(err)
	}
	defer packetConn.Close()
	defer os.Remove(path)
	spec.Address = path
	cfg.Handlers["native"] = spec

	m, err := Open(cfg, &bytes.Buffer{}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	restore := Install(m)
	Printf("smokeping", "WARNING", "warning")
	Printf("smokeping", "ERROR", "error")
	restore()

	if err := packetConn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 256)
	for _, want := range []string{"<134>warning\x00", "<134>error\x00"} {
		n, _, err := packetConn.ReadFrom(buf)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(buf[:n]); got != want {
			t.Fatalf("native syslog packet = %q, want %q", got, want)
		}
	}
}

func TestNativeSyslogConfigRejectsInvalidSettings(t *testing.T) {
	for _, tc := range []struct {
		facility string
		priority string
	}{
		{"", "info"},
		{"unknown", "info"},
		{"local0", "warningg"},
	} {
		if _, err := NativeSyslogConfig(tc.facility, tc.priority); err == nil {
			t.Errorf("NativeSyslogConfig(%q, %q) succeeded", tc.facility, tc.priority)
		}
	}
}

func TestNativeSyslogPriorityNames(t *testing.T) {
	for priority, want := range map[string]int{
		"": 6, "info": 6, "emerg": 0, "alert": 1, "crit": 2,
		"err": 3, "warning": 4, "notice": 5, "debug": 7,
	} {
		cfg, err := NativeSyslogConfig("local0", priority)
		if err != nil {
			t.Fatalf("NativeSyslogConfig priority %q: %v", priority, err)
		}
		got := cfg.Handlers["native"].nativePriority
		if got == nil || *got != want {
			t.Errorf("priority %q = %v, want %d", priority, got, want)
		}
	}
}
