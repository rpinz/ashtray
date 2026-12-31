package smokeping

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func bundledNativeExample(t *testing.T) string {
	t.Helper()
	requireSmokePing(t)
	input, err := os.ReadFile("../../SmokePing/etc/config.dist.in")
	if err != nil {
		t.Fatal(err)
	}
	return strings.NewReplacer("@prefix@", t.TempDir(), "@SENDMAIL@", "/usr/lib/sendmail").Replace(string(input))
}

func TestBundledNativeExample(t *testing.T) {
	cfg, err := Parse(strings.NewReader(bundledNativeExample(t)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SyslogFacility != "local0" || len(cfg.Charts) != 4 || len(cfg.Comparisons) != 1 ||
		len(cfg.Targets) != 1 || cfg.Targets[0].Path != "Test/James" || len(cfg.Slaves) != 2 {
		t.Fatalf("full example did not retain its measured/presentation contract: %+v", cfg)
	}
	references := cfg.Comparisons[0].References
	if len(references) != 2 || references[0] != (TargetReference{Path: "Test/James"}) || references[1] != (TargetReference{Path: "Test/James", Sender: "boomer"}) {
		t.Fatalf("local/remote comparison references: %+v", references)
	}
	filtered, err := FilterTargets(cfg, []string{"/Test/MultiHost$"})
	if err != nil || len(filtered.Targets) != 1 || len(filtered.Comparisons) != 1 {
		t.Fatalf("comparison filtering lost measured dependencies: %+v, %v", filtered, err)
	}
	selected := false
	for _, node := range filtered.TargetNodes {
		if node.Path == "Test/MultiHost" {
			selected = node.Measured
		}
	}
	if !selected {
		t.Fatal("comparison menu link was lost")
	}
	filtered, err = FilterTargets(cfg, []string{"/Test/James$"})
	if err != nil || len(filtered.Comparisons) != 0 {
		t.Fatalf("unselected comparisons survived filtering: %+v, %v", filtered.Comparisons, err)
	}
	filtered, err = FilterTargetsForSender(cfg, "boomer")
	if err != nil || len(filtered.Targets) != 1 || len(filtered.Comparisons) != 0 {
		t.Fatalf("sender received presentation-only targets: %+v, %v", filtered, err)
	}
}

func TestNativeMultihostColors(t *testing.T) {
	cfg, err := Parse(strings.NewReader("*** Presentation ***\n+ multihost\ncolors = 12abef f0e1d2\n" + minimalConfig))
	if err != nil || len(cfg.MultihostColors) != 2 || cfg.MultihostColors[0] != [3]byte{0x12, 0xab, 0xef} ||
		cfg.MultihostColors[1] != [3]byte{0xf0, 0xe1, 0xd2} {
		t.Fatalf("palette: %#v %v", cfg.MultihostColors, err)
	}
	for _, invalid := range []string{
		"colors = ",
		"colors = 123456  789abc",
		"colors = 123456\t789abc",
		"colors = 12345g",
		"colors = ABCDEF",
		"colors = #abcdef",
		"colors = 123456\ncolors = abcdef",
		"other = 123456",
		"colors = " + strings.TrimSpace(strings.Repeat("123456 ", 33)),
		"colors = 123456\n+ multihost\ncolors = abcdef",
	} {
		if _, err := Parse(strings.NewReader("*** Presentation ***\n+ multihost\n" + invalid + "\n" + minimalConfig)); err == nil {
			t.Errorf("accepted invalid palette %q", invalid)
		}
	}
}

func TestNativePresentationRejectsInvalidReferencesAndSorters(t *testing.T) {
	input := bundledNativeExample(t)
	for name, replacement := range map[string][2]string{
		"unknown measured source": {"host = /Test/James /Test/James~boomer", "host = /Test/Missing"},
		"nested comparison":       {"host = /Test/James /Test/James~boomer", "host = /Test/MultiHost"},
		"unknown sender":          {"host = /Test/James /Test/James~boomer", "host = /Test/James~unknown"},
		"duplicate":               {"host = /Test/James /Test/James~boomer", "host = /Test/James /Test/James"},
		"invalid path":            {"host = /Test/James /Test/James~boomer", "host = /Test/../James"},
		"mixed host types":        {"host = /Test/James /Test/James~boomer", "host = /Test/James localhost"},
		"measurement setting":     {"host = /Test/James /Test/James~boomer", "host = /Test/James\nrawlog = %F"},
		"too many references":     {"host = /Test/James /Test/James~boomer", "host = " + strings.Repeat("/Test/James ", 33)},
		"arbitrary sorter":        {"StdDev(entries=>4)", "Other(entries=>4)"},
		"sorter expression":       {"StdDev(entries=>4)", "StdDev(entries=>4); system()"},
		"too many entries":        {"StdDev(entries=>4)", "StdDev(entries=>1001)"},
		"invalid format":          {"format = Standard Deviation %f", "format = %s"},
		"multiple conversions":    {"format = Standard Deviation %f", "format = %f %f"},
		"missing sorter":          {"sorter = StdDev(entries=>4)", ""},
		"duplicate chart":         {"++ max", "++ stddev"},
		"unknown facility":        {"syslogfacility = local0", "syslogfacility = unknown"},
		"invalid priority":        {"syslogfacility = local0", "syslogfacility = local0\nsyslogpriority = unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			bad := strings.Replace(input, replacement[0], replacement[1], 1)
			if _, err := Parse(strings.NewReader(bad)); err == nil {
				t.Fatal("invalid presentation or native logging silently accepted")
			}
		})
	}
}

func TestNativeExampleIncludesUseSamePresentationContract(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(bundledNativeExample(t)), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseFile(path)
	if err != nil || len(cfg.Charts) != 4 || len(cfg.Comparisons) != 1 {
		t.Fatalf("file parser lost native presentation contract: %+v, %v", cfg, err)
	}
}
