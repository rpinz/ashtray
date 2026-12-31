package main

import (
	"strings"
	"testing"
)

func TestPerlSenderExportRequiresReceiverMode(t *testing.T) {
	t.Setenv("ASHTRAY_PERL_SENDER_EXPORT_CONFIG", "/tmp/export.json")
	for _, args := range [][]string{
		{"--smokeping-config", "unused", "start"},
		{"--smokeping-config", "unused", "--check"},
		{"serve"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "Perl sender export requires") {
			t.Errorf("run(%v): got %v", args, err)
		}
	}
}
