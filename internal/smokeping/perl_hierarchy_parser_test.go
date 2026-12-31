package smokeping

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPerlParsedAlternateHierarchies(t *testing.T) {
	perl := perlBaseforkFixture(t)
	dir := t.TempDir()
	for _, name := range []string{"cache", "data", "var", "etc"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"smokemail.dist", "tmail.dist", "basepage.html.dist", "smokeping_secrets.dist"} {
		data, err := os.ReadFile(filepath.Join("../../SmokePing/etc", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "etc", name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	example, err := os.ReadFile("../../SmokePing/etc/config.dist.in")
	if err != nil {
		t.Fatal(err)
	}
	config := strings.NewReplacer("@prefix@", dir, "@SENDMAIL@", "/bin/true",
		"/usr/sbin/fping", "/bin/true", "james.address", "127.0.0.1",
		"#+ hierarchies\n#++ owner\n#title = Host Owner\n#++ location\n#title = Location",
		"+ hierarchies\n++ owner\ntitle = Host Owner\n++ location\ntitle = Location",
		"menu = James", "parents = owner:/Team location:/\nmenu = James").Replace(string(example))
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	const script = `
use strict; use warnings; use Smokeping; use JSON::PP;
my $cfg = Smokeping::get_config(Smokeping::get_parser(), $ARGV[0]);
print encode_json({owner => $cfg->{Presentation}{hierarchies}{owner}{title},
                   location => $cfg->{Presentation}{hierarchies}{location}{title},
                   parents => $cfg->{Targets}{Test}{James}{parents}});
`
	output, err := exec.Command(perl, "-I../../SmokePing/lib", "-e", script, path).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl parsed hierarchies: %v: %s", err, output)
	}
	var result struct {
		Owner, Location, Parents string
	}
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	if result.Owner != cfg.Hierarchies[0].Title || result.Location != cfg.Hierarchies[1].Title ||
		result.Parents != "owner:/Team location:/" || len(cfg.Hierarchies[0].Nodes) != 2 ||
		cfg.Hierarchies[0].Nodes[1].RealPath != "Test/James" ||
		cfg.Hierarchies[1].Nodes[0].RealPath != "Test/James" {
		t.Fatalf("Perl/Go hierarchy mismatch: Perl=%+v Go=%+v", result, cfg.Hierarchies)
	}
}
