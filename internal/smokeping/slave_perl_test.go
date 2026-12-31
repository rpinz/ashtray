package smokeping

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSlaveWithPerlMaster(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	env := os.Environ()
	if lib := os.Getenv("PERL_HMAC_LIB"); lib != "" {
		env = append(env, "PERL5LIB="+lib)
	}
	check := exec.Command(perl, "-MDigest::HMAC_MD5", "-e", "1")
	check.Env = env
	if out, err := check.CombinedOutput(); err != nil {
		if os.Getenv("PERL_HMAC_LIB") != "" {
			t.Fatalf("Perl HMAC unavailable: %v: %s", err, out)
		}
		t.Skip("Perl HMAC unavailable")
	}
	dir := t.TempDir()
	secrets := filepath.Join(dir, "master-secrets")
	if err := os.WriteFile(secrets, []byte("agent1:secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	const master = `
use strict;
use warnings;
use JSON::PP;
use Smokeping::Master;
{ package FakeQuery; sub param { $_[0]->{$_[1]} } }
my $request = decode_json(do { local $/; <STDIN> });
my $q = bless $request, 'FakeQuery';
my $cfg = { General => { datadir => $ARGV[0] },
            Slaves => { secrets => $ARGV[1], agent1 => {} }, __last => 1 };
Smokeping::Master::answer_slave($cfg, $q);
`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse request: %v", err)
			w.WriteHeader(400)
			return
		}
		values := make(map[string]string)
		for _, name := range []string{"slave", "key", "protocol", "data", "config_time"} {
			values[name] = r.FormValue(name)
		}
		body, _ := json.Marshal(values)
		cmd := exec.Command(perl, "-I../../SmokePing/lib", "-e", master, dir, secrets)
		cmd.Env = env
		cmd.Stdin = strings.NewReader(string(body))
		result, err := cmd.Output()
		if err != nil {
			t.Errorf("Perl master: %v", err)
			w.WriteHeader(500)
			return
		}
		header, content, ok := strings.Cut(string(result), "\n\n")
		if !ok || !strings.HasPrefix(header, "Content-Type: ") {
			t.Errorf("invalid Perl response: %q", result)
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", strings.TrimPrefix(header, "Content-Type: "))
		fmt.Fprint(w, content)
	}))
	defer server.Close()
	cfg := slaveFixture(t, server.URL)
	output, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := output.Emit(slaveSample(1700000000)); err != nil {
		t.Fatal(err)
	}
	if len(output.spool.Records) != 0 {
		t.Fatal("Perl master did not acknowledge update")
	}
	cache := filepath.Join(dir, "site", "router.agent1.slave_cache")
	cmd := exec.Command(perl, "-MStorable=retrieve", "-MJSON::PP", "-e", `print encode_json(retrieve($ARGV[0]))`, cache)
	result, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("retrieve Perl master cache: %v: %s", err, result)
	}
	var records [][]string
	if err := json.Unmarshal(result, &records); err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || strings.Join(records[0], "|") != "agent1|1700000000|U:1:0.02:0.01:0.02:U" {
		t.Fatalf("unexpected Perl master cache: %s", result)
	}
}
