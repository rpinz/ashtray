package smokeping

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigCommentsAndContinuations(t *testing.T) {
	input := strings.Replace(minimalConfig, "datadir = /data/smokeping", "datadir = /data/smokeping # storage", 1)
	input = strings.Replace(input, "menu = Site 1", "menu = Site \\\n   one", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DataDir != "/data/smokeping" || cfg.TargetNodes[0].Label != "Site  one" {
		t.Fatalf("unexpected normalized configuration: %#v", cfg)
	}
}

func TestConfigIncludes(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(dir, "config")
	mainText := strings.Replace(minimalConfig, "*** Probes ***\n+ FPing\nbinary = /usr/bin/fping", "@include sub/probes # probe settings", 1)
	for path, content := range map[string]string{
		main:                          mainText,
		filepath.Join(sub, "probes"):  "*** Probes ***\n@include binary\n",
		filepath.Join(sub, "binary"):  "+ FPing\nbinary = /usr/bin/fping\n",
		filepath.Join(sub, "invalid"): "bad = value\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := ParseFile(main)
	if err != nil || len(cfg.Targets) != 3 || cfg.Probes["FPing"].Binary != "/usr/bin/fping" {
		t.Fatalf("included configuration: %#v %v", cfg, err)
	}
	if err := os.WriteFile(filepath.Join(sub, "binary"), []byte("@include ../config\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseFile(main); err == nil || !strings.Contains(err.Error(), "include cycle") {
		t.Fatalf("include cycle: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sub, "binary"), []byte("unknown = value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseFile(main); err == nil || !strings.Contains(err.Error(), filepath.Join(sub, "binary")+":1") {
		t.Fatalf("include error location: %v", err)
	}
}

func TestConfigSizeLimit(t *testing.T) {
	if _, err := Parse(strings.NewReader(strings.Repeat("#", (4<<20)+1))); err == nil {
		t.Fatal("oversized configuration accepted")
	}
}

func TestConfigLiteralDefines(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "config")
	content := strings.Replace(minimalConfig, "/data/smokeping", "@ROOT@/data", 1)
	content = "@include definitions\n" + content
	if err := os.WriteFile(main, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "definitions"), []byte("@define @ROOT@ "+dir+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseFile(main)
	if err != nil || cfg.DataDir != filepath.Join(dir, "data") {
		t.Fatalf("defined path: %q, %v", cfg.DataDir, err)
	}
	if _, err := Parse(strings.NewReader("@define . wildcard\n" + minimalConfig)); err == nil {
		t.Fatal("regex define accepted")
	}
	if _, err := Parse(strings.NewReader("@define @ONE@ @TWO@\n" + minimalConfig)); err == nil {
		t.Fatal("nested define accepted")
	}
}
