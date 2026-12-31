//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package app

import (
	"os"
	"testing"
)

func TestIncidentTraceLoaderRejectsNonPrivateConfig(t *testing.T) {
	cfg := incidentTestConfig(map[string]string{"router": "192.0.2.1"})
	path := incidentTestWrite(t, incidentTestMarshal(t, incidentTestJSON("/bin/true", "router")))
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadIncidentTraceConfig(path, cfg, "edge1"); err == nil {
		t.Fatal("accepted non-private local configuration")
	}
}
