package fping

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/dynamicaddr"
)

func TestDynamicSmokePingAddress(t *testing.T) {
	dir := t.TempDir()
	addressFile := filepath.Join(dir, "target.adr")
	target := "DYNAMIC/abc"
	command := filepath.Join(dir, "fping")
	script := "#!/bin/sh\nfor host do last=$host; done\nprintf '%s : 1 2 3\\n' \"$last\" >&2\n"
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	probe := Probe{
		Name: "dynamic", Command: command, Hosts: []string{target}, Count: 3, Period: 20,
		Interval: time.Minute, SmokeMode: true, DynamicAddressFile: addressFile, DynamicTargetHost: target,
	}
	msg, err := probe.Once(context.Background())
	if err != nil || len(msg.Data) != 0 {
		t.Fatalf("missing address should skip the target: message=%+v err=%v", msg, err)
	}
	if err := os.WriteFile(addressFile, []byte("192.0.2.45\n"), 0600); err != nil {
		t.Fatal(err)
	}
	msg, err = probe.Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["host"] != target {
		t.Fatalf("dynamic address result: message=%+v err=%v", msg, err)
	}
	info, err := os.Stat(addressFile)
	if err != nil || msg.Data[0][dynamicaddr.ModTimeField] != info.ModTime().Unix() {
		t.Fatalf("dynamic address timestamp: message=%+v stat=%v", msg, err)
	}
	if err := os.WriteFile(addressFile, []byte("not-an-address\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := probe.Once(context.Background()); err == nil {
		t.Fatal("accepted invalid dynamic address")
	}
	if err := os.WriteFile(addressFile, []byte("192.0.2.45\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dynamicaddr.SNMPFile(addressFile), []byte("identity\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := probe.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "SNMP identity") {
		t.Fatalf("accepted native sibling SNMP identity: %v", err)
	}
}
