package smokeping

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestPerlAlternateHierarchyConstruction(t *testing.T) {
	perl := perlBaseforkFixture(t)
	const script = `
use strict; use warnings; use Smokeping; use JSON::PP;
{ package TestProbe;
  sub step { 300 }
  sub _pings { 3 }
}
$Smokeping::cgimode = 1;
my $p = bless {}, "TestProbe";
my $targets = {
  probe => "Test",
  first => { probe => "Test", host => "127.0.0.1", menu => "First", title => "First title",
             parents => "owner:/Group location:/" },
  branch => { probe => "Test", hide => "yes",
              child => { probe => "Test", host => "127.0.0.2", menu => "Child", title => "Child title",
                         hide => "no", parents => "owner:/Group/Nested" } }
};
my $cfg = {
  General => {datadir => $ARGV[0]}, Database => {_table => []},
  Presentation => {hierarchies => {owner => {title => "Owner"}, location => {title => "Location"}}},
  __hierarchies => {}
};
Smokeping::init_target_tree($cfg, {Test => $p}, $targets, $ARGV[0]);
my $group = $cfg->{__hierarchies}{owner}{Group};
my $first = $group->{first};
my $child = $group->{Nested}{child};
my $root = $cfg->{__hierarchies}{location}{first};
print encode_json({
  group_is_virtual => exists($group->{__tree_link}) ? 0 : 1,
  first_path => $first->{__real_path}, first_menu => $first->{__tree_link}{menu},
  child_path => $child->{__real_path}, child_hide => $child->{__tree_link}{hide},
  location_path => $root->{__real_path}
});
`
	output, err := exec.Command(perl, "-I../../SmokePing/lib", "-e", script, t.TempDir()).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl hierarchy fixture: %v: %s", err, output)
	}
	var result struct {
		GroupIsVirtual int      `json:"group_is_virtual"`
		FirstPath      []string `json:"first_path"`
		FirstMenu      string   `json:"first_menu"`
		ChildPath      []string `json:"child_path"`
		ChildHide      string   `json:"child_hide"`
		LocationPath   []string `json:"location_path"`
	}
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatal(err)
	}
	if result.GroupIsVirtual != 1 || result.FirstMenu != "First" ||
		len(result.FirstPath) != 1 || result.FirstPath[0] != "first" ||
		len(result.LocationPath) != 1 || result.LocationPath[0] != "first" ||
		len(result.ChildPath) != 2 || result.ChildPath[0] != "branch" || result.ChildPath[1] != "child" ||
		result.ChildHide != "no" {
		t.Fatalf("unexpected Perl hierarchy: %+v", result)
	}
}

func TestPerlAlternateHierarchyCollisionsAndUnknownNames(t *testing.T) {
	perl := perlBaseforkFixture(t)
	const script = `
use strict; use warnings; use Smokeping; use JSON::PP;
{ package TestProbe;
  sub step { 300 }
  sub _pings { 3 }
}
$Smokeping::cgimode = 1;
my $p = bless {}, "TestProbe";
my $cfg = {
  General => {datadir => $ARGV[0]}, Database => {_table => []},
  Presentation => {hierarchies => {owner => {title => "Owner"}}},
  __hierarchies => {}
};
my $targets = {
  probe => "Test",
  a => { probe => "Test", leaf => {probe => "Test", host => "127.0.0.1", parents => "owner:/G"} },
  b => { probe => "Test", leaf => {probe => "Test", host => "127.0.0.2", parents => "owner:/G"} },
  other => { probe => "Test", host => "127.0.0.3", parents => "owner:/G/leaf" }
};
Smokeping::init_target_tree($cfg, {Test => $p}, $targets, $ARGV[0]);
my $leaf = $cfg->{__hierarchies}{owner}{G}{leaf};
my $bad = {probe => "Test", bad => {probe => "Test", host => "127.0.0.4", parents => "unknown:/"}};
my $ok = eval { Smokeping::init_target_tree($cfg, {Test => $p}, $bad, $ARGV[0]); 1 };
my $error = $@;
print encode_json({winner => $leaf->{__real_path}, descendant => $leaf->{other}{__real_path},
                   unknown_rejected => $ok ? 0 : 1, error => $error});
`
	output, err := exec.Command(perl, "-I../../SmokePing/lib", "-e", script, t.TempDir()).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl hierarchy collision fixture: %v: %s", err, output)
	}
	var result struct {
		Winner          []string `json:"winner"`
		Descendant      []string `json:"descendant"`
		UnknownRejected int      `json:"unknown_rejected"`
		Error           string   `json:"error"`
	}
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Winner) != 2 || (result.Winner[0] != "a" && result.Winner[0] != "b") ||
		result.Winner[1] != "leaf" || len(result.Descendant) != 1 || result.Descendant[0] != "other" ||
		result.UnknownRejected != 1 || !strings.Contains(result.Error, "unknown hierarchy unknown") {
		t.Fatalf("unexpected Perl hierarchy collision behavior: %+v", result)
	}
}
