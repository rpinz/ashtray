package smokeping

import (
	"os"
	"testing"
)

func smokePingAvailable(t *testing.T) bool {
	t.Helper()
	info, err := os.Stat("../../SmokePing")
	if os.IsNotExist(err) {
		t.Log("SmokePing compatibility oracle not exercised: fixture tree is absent")
		return false
	}
	if err != nil || !info.IsDir() {
		t.Fatalf("invalid SmokePing fixture tree: %v", err)
	}
	return true
}

func requireSmokePing(t *testing.T) {
	t.Helper()
	if !smokePingAvailable(t) {
		t.Skip("SmokePing compatibility oracle requires the fixture tree")
	}
}
