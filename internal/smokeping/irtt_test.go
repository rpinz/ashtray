package smokeping

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const irttFixture = `{"round_trips":[
{"lost":"false","delay":{"rtt":12000000,"send":-2000000,"receive":14000000},"ipdv":{}},
{"lost":"up","delay":{"rtt":90000000}},
{"lost":"false","delay":{"rtt":4000000,"send":1000000,"receive":3000000},"ipdv":{"rtt":-8000000,"send":-3000000,"receive":4000000}},
{"lost":"false","delay":{"rtt":8000000,"send":2000000,"receive":6000000},"ipdv":{"rtt":4000000,"send":1000000,"receive":-2000000}}
]}`

func TestIRTTMetricsAndPerlOracle(t *testing.T) {
	dir := t.TempDir()
	binary, argsFile := filepath.Join(dir, "irtt"), filepath.Join(dir, "args")
	t.Setenv("IRTT_ARGS", argsFile)
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$IRTT_ARGS\"\ncat <<'EOF'\n" + irttFixture + "\nEOF\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	perl, _ := exec.LookPath("perl")
	const oracle = `
use strict; use warnings; use JSON::PP qw(encode_json);
my ($source, $binary, $metric) = @ARGV;
open my $f, '<', $source or die $!;
my $text = do { local $/; <$f> };
my ($methods) = $text =~ /(sub run_irtt \(\$\$\) \{.*?sub pingone \(\$\$\) \{.*?\n\})\n\n1;/s or die "missing methods";
eval "package Oracle; use IPC::Open2 qw(open2); use JSON::PP qw(decode_json); use Symbol qw(gensym); use Scalar::Util qw(looks_like_number); use Time::HiRes qw(usleep); $methods"; die $@ if $@;
sub Oracle::pings { 4 }
sub Oracle::do_debug {}
my $self = bless {properties => {binary => $binary}}, 'Oracle';
my @values = $self->pingone({addr => 'localhost:2112', vars => {metric => $metric, interval => 0.25}});
print encode_json(\@values);
`
	wants := map[string][]float64{
		"rtt": {4, 8, 12}, "send": {0, 1, 2}, "receive": {3, 6, 14},
		"ipdv": {4, 6, 8}, "send_ipdv": {1, 2, 3}, "receive_ipdv": {2, 3, 4},
	}
	for metric, want := range wants {
		t.Run(metric, func(t *testing.T) {
			p := IRTTProbe{Name: "irtt", Command: binary, Host: "localhost:2112", Count: 4, Interval: 30 * time.Second,
				Options: IRTTOptions{Metric: metric, SampleInterval: 250 * time.Millisecond}}
			msg, err := p.Once(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			got := msg.Data[0]["data"].([]float64)
			if !reflect.DeepEqual(got, want) || msg.Data[0]["loss"] != 0.25 {
				t.Fatalf("samples: %#v", msg.Data)
			}
			clock := "monotonic"
			if strings.Contains(metric, "send") || strings.Contains(metric, "receive") {
				clock = "wall"
			}
			raw, err := os.ReadFile(argsFile)
			wantArgs := []string{"client", "-i", "0.25s", "-d", "1s", "-Q", "--clock=" + clock, "--tstamp=midpoint", "--stats=none", "-o", "-", "localhost:2112"}
			if err != nil || !reflect.DeepEqual(strings.Split(strings.TrimSpace(string(raw)), "\n"), wantArgs) {
				t.Fatalf("arguments: %q, %v", raw, err)
			}
			if perl != "" && smokePingAvailable(t) {
				out, err := exec.Command(perl, "-e", oracle, "../../SmokePing/lib/Smokeping/probes/IRTT.pm", binary, metric).CombinedOutput()
				if err != nil {
					t.Fatalf("Perl oracle: %s (%v)", out, err)
				}
				var seconds []float64
				if err := json.Unmarshal(out, &seconds); err != nil || len(seconds) != len(got) {
					t.Fatalf("Perl output: %s (%v)", out, err)
				}
				for i := range got {
					if math.Abs(seconds[i]*1000-got[i]) > 1e-9 {
						t.Fatalf("Perl output %v differs from %v", seconds, got)
					}
				}
				raw, err = os.ReadFile(argsFile)
				if err != nil || !reflect.DeepEqual(strings.Split(strings.TrimSpace(string(raw)), "\n"), wantArgs) {
					t.Fatalf("Perl arguments: %q, %v", raw, err)
				}
			}
		})
	}
}

func TestIRTTConfigInheritanceAndRejections(t *testing.T) {
	config := `*** General ***
datadir = /data
*** Database ***
step = 30
pings = 5
AVERAGE 0.5 1 10
*** Probes ***
+ IRTT
step = 20
pings = 4
offset = 25%
*** Targets ***
probe = IRTT
interval = 0.25
metric = send
+ group
++ a
host = localhost:2112
pings = 3
++ b
host = localhost
metric = ipdv
interval = 1.5
`
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := Parse(strings.NewReader(strings.NewReplacer("interval = 0.25\n", "", "metric = send\n", "").Replace(config)))
	if err != nil || defaults.Targets[0].IRTT != (IRTTOptions{Metric: "rtt", SampleInterval: time.Second}) {
		t.Fatalf("bad defaults: %#v %v", defaults.Targets, err)
	}
	if cfg.Probes["IRTT"].Binary != "/usr/bin/irtt" || cfg.Probes["IRTT"].Step != 20 || cfg.Probes["IRTT"].Pings != 4 ||
		cfg.Probes["IRTT"].Offset != "25%" || len(cfg.Targets) != 2 || cfg.Targets[0].Pings != 3 ||
		cfg.Targets[0].IRTT != (IRTTOptions{Metric: "send", SampleInterval: 250 * time.Millisecond}) ||
		cfg.Targets[1].IRTT != (IRTTOptions{Metric: "ipdv", SampleInterval: 1500 * time.Millisecond}) {
		t.Fatalf("bad inheritance: %#v", cfg)
	}
	for _, invalid := range []string{"metric = nope", "interval = 0", "interval = -1", "interval = 86401", "interval = 0.0000000001", "interval = 1.0000000001", "readfrom = x", "writeto = x", "extraargs = --ttl=1", "ipversion = 7", "timeout = 5", "fill = pattern:xyz", "dscp = 256", "dscp = 0b10", "length = 65508"} {
		bad := strings.Replace(config, "metric = send", invalid, 1)
		if _, err := Parse(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	if _, err := Parse(strings.NewReader(strings.Replace(config, "step = 20", "tmpdir = /data", 1))); err == nil {
		t.Error("accepted tmpdir")
	}
}

func TestIRTTFailureAndOutputValidation(t *testing.T) {
	for _, test := range []struct {
		name, output string
		count        int
		wantErr      bool
	}{
		{"empty", "", 3, true}, {"invalid JSON", "{", 3, true},
		{"missing trips", "{}", 3, true}, {"missing loss", `{"round_trips":[{}]}`, 3, true},
		{"all lost", `{"round_trips":[{"lost":"true"}]}`, 3, false},
		{"too many", `{"round_trips":[{"lost":"false","delay":{"rtt":1}},{"lost":"false","delay":{"rtt":2}}]}`, 1, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := irttSamples([]byte(test.output), "rtt", test.count)
			if (err != nil) != test.wantErr {
				t.Fatalf("error: %v", err)
			}
		})
	}
	single, err := irttSamples([]byte(`{"round_trips":[{"lost":"false","ipdv":{"rtt":-5000000}}]}`), "ipdv", 3)
	if err != nil || !reflect.DeepEqual(single, []float64{5, 5}) {
		t.Fatalf("single IPDV sample: %v %v", single, err)
	}
	empty, err := irttSamples([]byte(`{"round_trips":[{"lost":"false","ipdv":{}}]}`), "ipdv", 3)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty IPDV samples: %v %v", empty, err)
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "irtt")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho failed >&2\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := IRTTProbe{Name: "irtt", Command: binary, Host: "localhost", Count: 3, Interval: time.Second, Options: IRTTOptions{Metric: "rtt", SampleInterval: time.Second}}
	if _, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("expected command error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Once(ctx); err != context.Canceled {
		t.Fatalf("cancel: %v", err)
	}
	p.Host = "-bad"
	if _, err := p.Once(context.Background()); err == nil {
		t.Fatal("accepted unsafe host")
	}
}
