package smokeping

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEchoPingVariants(t *testing.T) {
	config := `*** General ***
datadir = /tmp/data
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ PROBE
*** Targets ***
probe = PROBE
+ site
host = localhost
`
	dir := t.TempDir()
	path := filepath.Join(dir, "args")
	t.Setenv("ECHO_ARGS_FILE", path)
	binary := filepath.Join(dir, "echoping")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ECHO_ARGS_FILE\"\nprintf 'Elapsed time: 0.1 seconds\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	perl, _ := exec.LookPath("perl")
	for _, tt := range []struct{ mode, flag string }{
		{"EchoPingChargen", "-c"},
		{"EchoPingDiscard", "-d"},
	} {
		t.Run(tt.mode, func(t *testing.T) {
			input := strings.ReplaceAll(config, "PROBE", tt.mode)
			cfg, err := Parse(strings.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			opts := cfg.Targets[0].EchoPing
			p := EchoPingProbe{Name: "echo", Host: "localhost", Command: binary, Count: 1, Interval: time.Second, Options: opts}
			if _, err := p.Once(context.Background()); err != nil {
				t.Fatal(err)
			}
			args, err := os.ReadFile(path)
			if err != nil || !strings.Contains("\n"+string(args), "\n"+tt.flag+"\n") {
				t.Fatalf("missing protocol flag %s: %q %v", tt.flag, args, err)
			}
			if perl != "" && smokePingAvailable(t) {
				const oracle = `
my $source = shift;
open my $fh, '<', $source or die $!;
my $text = do { local $/; <$fh> };
my ($method) = $text =~ /(sub proto_args \{.*?\n\})\n\nsub ProbeDesc/s or die "missing proto_args";
{ package Oracle; sub udp_arg { return () } }
eval "package Oracle; $method"; die $@ if $@;
my $obj = bless {}, 'Oracle'; print join(' ', $obj->proto_args({vars=>{}}));
`
				cmd := exec.Command(perl, "-e", oracle, "../../SmokePing/lib/Smokeping/probes/"+tt.mode+".pm")
				result, err := cmd.CombinedOutput()
				if err != nil || string(result) != tt.flag {
					t.Fatalf("Perl protocol flags: %q %v", result, err)
				}
			}
			udp := strings.Replace(input, "+ site", "udp = yes\n+ site", 1)
			if _, err := Parse(strings.NewReader(udp)); err == nil {
				t.Fatal("accepted unsupported UDP")
			}
		})
	}
}
