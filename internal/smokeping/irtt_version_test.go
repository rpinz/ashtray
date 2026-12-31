package smokeping

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestIRTTVersionCheck(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "irtt")
	script := "#!/bin/sh\n[ \"$1\" = version ] || exit 1\nprintf '%s\\n' \"$IRTT_VERSION\"\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := IRTTProbe{Command: path}
	for _, test := range []struct {
		version string
		valid   bool
	}{
		{"irtt version: 0.8.9", false},
		{"irtt version: 0.9.0", true},
		{"irtt version: 1.0.0", true},
		{"unrecognized", false},
		{"irtt version: 999999999999999999999999.0.0", false},
	} {
		t.Setenv("IRTT_VERSION", test.version)
		err := p.CheckVersion(context.Background())
		if (err == nil) != test.valid {
			t.Errorf("%q: %v", test.version, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.CheckVersion(ctx); err == nil {
		t.Fatal("accepted cancelled version check")
	}
}
