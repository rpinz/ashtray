package web

import (
	"os"
	"testing"
)

func requireSmokePing(t *testing.T) {
	t.Helper()
	info, err := os.Stat("../../SmokePing")
	if os.IsNotExist(err) {
		t.Skip("SmokePing compatibility oracle requires the fixture tree")
	}
	if err != nil || !info.IsDir() {
		t.Fatalf("invalid SmokePing fixture tree: %v", err)
	}
}
