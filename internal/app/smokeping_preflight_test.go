package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokeProbeExecutablePreflightWithoutFPing(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{"DNS", Config{SmokeDNSProbes: []smokeping.DNSProbe{{Name: "dns", Command: "/missing/dig"}}}, "dig executable"},
		{"Qstat", Config{SmokeQstatProbes: []smokeping.QstatProbe{{Name: "qstat", Command: "/missing/qstat"}}}, "qstat executable"},
		{"SipSak", Config{SmokeSipSakProbes: []smokeping.SipSakProbe{{Name: "sip", Command: "/missing/sipsak"}}}, "sipsak executable"},
		{"IRTT", Config{SmokeIRTTProbes: []smokeping.IRTTProbe{{Name: "irtt", Command: "/missing/irtt"}}}, "irtt executable"},
		{"NFSping", Config{SmokeNFSProbes: []smokeping.NFSpingProbe{{Name: "nfs", Command: "/missing/nfsping"}}}, "nfsping executable"},
		{"Curl", Config{SmokeCurlProbes: []smokeping.CurlProbe{{Name: "curl", Command: "/missing/curl"}}}, "curl executable"},
		{"TCPPing", Config{SmokeTCPProbes: []smokeping.TCPPingProbe{{Name: "tcp", Command: "/missing/tcpping"}}}, "TCPPing executable"},
		{"TraceroutePing", Config{SmokeTraceroutePingProbes: []smokeping.TraceroutePingProbe{{Name: "route", Command: "/missing/traceroute"}}}, "traceroute executable"},
		{"EchoPing", Config{SmokeEchoPingProbes: []smokeping.EchoPingProbe{{Name: "echo", Command: "/missing/echoping"}}}, "echoping executable"},
		{"SSH", Config{SmokeSSHProbes: []smokeping.SSHProbe{{Name: "ssh", Command: "/missing/ssh-keyscan"}}}, "ssh-keyscan executable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, check := range []func() error{
				func() error { return PreflightProbes(context.Background(), tt.cfg) },
				func() error { return Run(context.Background(), nil, tt.cfg) },
			} {
				err := check()
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("expected %q error, got %v", tt.want, err)
				}
			}
		})
	}
}

func TestPreflightProbesChecksIRTTVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "irtt")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'irtt version: 0.8.0'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{SmokeIRTTProbes: []smokeping.IRTTProbe{{Name: "irtt", Command: path}}}
	if err := PreflightProbes(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "unsupported irtt version") {
		t.Fatalf("expected unsupported version error, got %v", err)
	}
}
