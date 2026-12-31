package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSelectNodes(t *testing.T) {
	cfg := smokeping.Config{
		Pings: 20,
		Probes: map[string]*smokeping.ProbeConfig{
			"FPing": {Pings: 5},
			"other": {},
		},
		TargetNodes: []smokeping.TargetNode{
			{Path: "a"}, {Path: "a/child"}, {Path: "a/child/leaf"}, {Path: "a/dynamic"}, {Path: "b"},
		},
		Targets: []smokeping.Target{
			{Path: "a", Host: "host", Probe: "FPing", Slaves: []string{"s1", "s2"}},
			{Path: "a/child", Host: "host", Probe: "FPing", NoMasterPoll: true, Slaves: []string{"s2"}},
			{Path: "a/child/leaf", Host: "host", Probe: "FPing", Pings: 3},
			{Path: "a/dynamic", Host: "DYNAMIC/secret", Dynamic: true},
			{Path: "b", Host: "host", Probe: "other"},
		},
	}
	all := []infoNode{{"/a/child/leaf", 3}, {"/a/child~s2", 5}, {"/a", 5}, {"/a~s1", 5}, {"/a~s2", 5}, {"/b", 20}}
	for _, tc := range []struct {
		name, mode, filter string
		set                bool
		want               []infoNode
	}{
		{"all", "plain", "", false, all},
		{"plain", "plain", "/a", true, all[2:5]},
		{"recursive", "recursive", "/a", true, all[:5]},
		{"regexp", "regexp", `~s2$`, true, []infoNode{all[1], all[4]}},
		{"empty literal", "plain", "", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectNodes(cfg, options{mode: tc.mode, filter: tc.filter, filterSet: tc.set})
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, %v; want %#v", got, err, tc.want)
			}
		})
	}
	if _, err := selectNodes(cfg, options{mode: "regexp", filter: "(?=x)", filterSet: true}); err == nil {
		t.Fatal("accepted unsupported Perl regular expression")
	}
}

func TestOptionsBoundaries(t *testing.T) {
	for _, args := range [][]string{
		{"--format", "%s", "config"},
		{"--format", "%999f", "config"},
		{"--format", "%.16f", "config"},
		{"--mode", "invalid", "config"},
		{"--start"},
		{"--noaction", "config"},
	} {
		if _, err := parseOptions(args); err == nil {
			t.Errorf("accepted invalid options %q", args)
		}
	}
	opt, err := parseOptions([]string{"config", "--filter=/site", "--format=%.3le", "--no-head"})
	if err != nil || opt.format != "%.3e" || !opt.filterSet || !opt.noHead {
		t.Fatalf("unexpected options: %+v, %v", opt, err)
	}
	opt, err = parseOptions([]string{"--", "-config"})
	if err != nil || opt.config != "-config" {
		t.Fatalf("option terminator: %+v, %v", opt, err)
	}
	var help bytes.Buffer
	if err := run(context.Background(), []string{"config", "--help"}, &help); err != nil || !strings.HasPrefix(help.String(), "Usage:") {
		t.Fatalf("help after config: %q, %v", help.String(), err)
	}
}

func TestSmokeInfoAgainstPerl(t *testing.T) {
	perl, tool := os.Getenv("PERLRRD_PERL"), os.Getenv("REAL_RRDTOOL")
	if perl == "" || tool == "" || os.Getenv("PERL_CGI_LIB") == "" {
		t.Skip("set Perl and RRDtool oracle environment")
	}
	t.Setenv("LC_ALL", "C")
	dir := t.TempDir()
	for _, name := range []string{"cache", "data", "data/Test", "var", "etc"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"smokemail.dist", "tmail.dist", "basepage.html.dist", "smokeping_secrets.dist"} {
		data, err := os.ReadFile(filepath.Join("../../SmokePing/etc", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "etc", name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	dist, err := os.ReadFile("../../SmokePing/etc/config.dist.in")
	if err != nil {
		t.Fatal(err)
	}
	config := strings.NewReplacer("@prefix@", dir, "@SENDMAIL@", "/bin/true",
		"/usr/sbin/fping", "/bin/true", "james.address", "127.0.0.1").Replace(string(dist))
	config = strings.Replace(config, "++ MultiHost", "+++ Child\nmenu = Child\ntitle = Child\nhost = 127.0.0.2\nslaves = boomer\nnomasterpoll = yes\n\n++ MultiHost", 1)
	configPath := filepath.Join(dir, "config")
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	const base = int64(1700000100)
	if err := os.Mkdir(filepath.Join(dir, "data", "Test", "James"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"James", "James~boomer", "James~slave2", "James/Child~boomer"} {
		filename := filepath.Join(dir, "data", "Test", name+".rrd")
		runTool(t, tool, "create", filename, "--start", fmt.Sprint(base), "--step", "300",
			"DS:loss:GAUGE:600:0:20", "DS:median:GAUGE:600:0:U",
			"RRA:AVERAGE:0.5:1:100", "RRA:MIN:0.5:1:100", "RRA:MAX:0.5:1:100")
		runTool(t, tool, "update", filename,
			fmt.Sprintf("%d:0:0.01", base+300), fmt.Sprintf("%d:5:0.030123456", base+600),
			fmt.Sprintf("%d:10:0.02", base+900), fmt.Sprintf("%d:U:U", base+1200))
	}
	// Redirect only the reference implementation's hard-coded /tmp/dummy
	// graph destination; this does not change its RRD statistics.
	const wrapper = `use RRDs; my $graph = \&RRDs::graph; no warnings 'redefine'; *RRDs::graph = sub { my @args = @_; $args[0] = "/dev/null"; @_ = @args; goto &$graph }; do "./SmokePing/bin/smokeinfo"; die $@ if $@;`
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"default", nil},
		{"plain", []string{"--filter", "/Test/"}},
		{"recursive", []string{"--mode=recursive", "--filter=/Test"}},
		{"regexp", []string{"--mode=regexp", "--filter=~boomer$"}},
		{"format", []string{"--separator=,", "--format=%.3le", "--no-head"}},
		{"format flags", []string{"--format=%+012.3le"}},
		{"general format", []string{"--format=%g"}},
		{"unknown", []string{"--start=1699990000", "--end=1699993600"}},
		{"unknown format flags", []string{"--start=1699990000", "--end=1699993600", "--format=%+012.3le"}},
		{"unknown left aligned", []string{"--start=1699990000", "--end=1699993600", "--format=%-012.3le"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{configPath, "--start=1700000100", "--end=1700001300"}
			args = append(args, tc.args...)
			var got bytes.Buffer
			goArgs := append(append([]string{}, args...), "--rrdtool", tool)
			if err := run(context.Background(), goArgs, &got); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(perl, append([]string{"-I../../SmokePing/lib", "-e", wrapper, "--"}, args...)...)
			cmd.Dir = "../.."
			// The Perl include path is relative to cmd.Dir.
			cmd.Args[1] = "-ISmokePing/lib"
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			want, err := cmd.Output()
			if err != nil {
				t.Fatalf("Perl smokeinfo: %v: %s", err, stderr.String())
			}
			if got.String() != string(want) {
				t.Fatalf("Go:\n%s\nPerl:\n%s", got.String(), want)
			}
		})
	}
	t.Run("missing and incomplete archives", func(t *testing.T) {
		missing := filepath.Join(dir, "data", "Test", "James~boomer.rrd")
		if err := os.Remove(missing); err != nil {
			t.Fatal(err)
		}
		incomplete := filepath.Join(dir, "data", "Test", "James~slave2.rrd")
		if err := os.Remove(incomplete); err != nil {
			t.Fatal(err)
		}
		runTool(t, tool, "create", incomplete, "--start", fmt.Sprint(base), "--step", "300",
			"DS:loss:GAUGE:600:0:20", "DS:median:GAUGE:600:0:U", "RRA:AVERAGE:0.5:1:100")
		runTool(t, tool, "update", incomplete, fmt.Sprintf("%d:5:0.03", base+300), fmt.Sprintf("%d:10:0.02", base+600))
		args := []string{configPath, "--start=1700000100", "--end=1700001300"}
		var got bytes.Buffer
		err := run(context.Background(), append(append([]string{}, args...), "--rrdtool", tool), &got)
		if err == nil || !strings.Contains(err.Error(), "/Test/James~boomer") {
			t.Fatalf("missing archive errors not reported: %v", err)
		}
		cmd := exec.Command(perl, append([]string{"-ISmokePing/lib", "-e", wrapper, "--"}, args...)...)
		cmd.Dir = "../.."
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		want, err := cmd.Output()
		if err != nil {
			t.Fatalf("Perl smokeinfo: %v: %s", err, stderr.String())
		}
		if got.String() != string(want) || !strings.Contains(stderr.String(), "James~boomer") {
			t.Fatalf("Go:\n%s\nPerl:\n%s\nPerl stderr:\n%s", got.String(), want, stderr.String())
		}
	})
}

func runTool(t *testing.T, command string, args ...string) {
	t.Helper()
	output, err := exec.Command(command, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("rrdtool %s: %v: %s", args[0], err, output)
	}
}
