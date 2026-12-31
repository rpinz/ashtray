package smokeping

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigLinesAgainstPerlGrammar(t *testing.T) {
	lib := os.Getenv("PERL_GRAMMAR_LIB")
	if lib == "" {
		t.Skip("set PERL_GRAMMAR_LIB to Config::Grammar's Perl library directory")
	}
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	const script = `
use strict;
use warnings;
use Config::Grammar;
use JSON::PP;
my $p = Config::Grammar->new({_vars=>['value'], value=>{}});
my $cfg = $p->parse($ARGV[0]) or die $p->{err};
print encode_json($cfg->{value});
`
	for _, input := range []string{
		"value = alpha # comment\n",
		"value = alpha \\\n beta\n",
		"value = alpha\\\n beta # literal\n",
		" # skipped\nvalue=some text\n",
		"value =\n",
		"@define @VALUE@ test\nvalue=@VALUE@/suffix\n",
	} {
		path := filepath.Join(t.TempDir(), "config")
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(perl, "-e", script, path)
		cmd.Env = append(os.Environ(), "PERL5LIB="+lib)
		output, err := cmd.Output()
		if err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				t.Fatalf("Perl grammar: %v: %s", err, exit.Stderr)
			}
			t.Fatal(err)
		}
		var expected string
		if err := json.Unmarshal(output, &expected); err != nil {
			t.Fatal(err)
		}
		lines, err := readConfigLines(strings.NewReader(input), "")
		if err == nil {
			lines, err = expandDefines(lines)
		}
		if err != nil || len(lines) != 1 {
			t.Fatalf("input %q: %#v %v", input, lines, err)
		}
		_, value, ok := strings.Cut(lines[0].text, "=")
		if !ok || strings.TrimSpace(value) != expected {
			t.Errorf("%q: Go=%q Perl=%q", input, strings.TrimSpace(value), expected)
		}
	}
}
