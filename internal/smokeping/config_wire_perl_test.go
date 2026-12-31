package smokeping

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
)

const configWireMaster = `
use strict;
use warnings;
use JSON::PP;
use Smokeping::Master;
{ package FakeQuery; sub param { $_[0]->{$_[1]} } }
my $request = decode_json(do { local $/; <STDIN> });
my ($dir, $secrets, $last) = @ARGV;
my $cfg = {
 General => { datadir => $dir, mailpass => "fixture-master-secret", concurrentprobes => "yes" },
 Database => { step => 300, pings => 3, _table => [["AVERAGE", "0.5", "1", "100"]] },
 Probes => {
  FPing => { binary => "/master/fping", step => 300, pings => 3, offset => "20%" },
  Curl => { binary => "/master/curl", urlformat => "https://%host%/private", timeout => 5 },
  DeferredProbe => { arbitrary => "deferred-module-setting" },
 },
 Targets => {
  probe => "FPing", region => {
   assigned => { host => "assigned.example", slaves => "agent1 agent2", nomasterpoll => "yes", title => "A 'quoted' target", alerts => ["someloss"], fetchlength => 4 },
   curl => { host => "curl.example", slaves => "agent1", probe => "Curl" },
   other => { host => "other.example", slaves => "agent2" },
   dynamic => { host => "DYNAMIC", slaves => "agent1" },
   multi => { host => "/region/assigned /region/curl", slaves => "agent1" },
  },
 },
 Slaves => {
  secrets => $secrets,
  agent1 => { override => { "Probes.FPing.binary" => "/sender/fping", "Probes.FPing.step" => 42, "General.fixture" => "override-value" } },
  agent2 => {},
  agent3 => {},
 },
 __last => 0+$last,
};
Smokeping::Master::answer_slave($cfg, bless($request, 'FakeQuery'));
`

func configWirePerl(t *testing.T) string {
	t.Helper()
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	if lib := os.Getenv("PERL_HMAC_LIB"); lib != "" {
		t.Setenv("PERL5LIB", lib+string(os.PathListSeparator)+os.Getenv("PERL5LIB"))
	}
	check := exec.Command(perl, "-MDigest::HMAC_MD5", "-MLWP::UserAgent", "-e", "1")
	if output, err := check.CombinedOutput(); err != nil {
		if os.Getenv("PERL_HMAC_LIB") != "" {
			t.Fatalf("Perl wire fixture dependencies unavailable: %v: %s", err, output)
		}
		t.Skip("Perl wire fixture dependencies unavailable")
	}
	return perl
}

func senderOracleLib(t *testing.T) string {
	t.Helper()
	lib := os.Getenv("SMOKEPING_SENDER_ORACLE_LIB")
	if lib == "" {
		return "../../SmokePing/lib"
	}
	for _, name := range []string{"Smokeping.pm", "Smokeping/Slave.pm", "Smokeping/probes/FPing.pm"} {
		if _, err := os.Stat(filepath.Join(lib, name)); err != nil {
			t.Fatalf("sender oracle library missing %s: %v", name, err)
		}
	}
	t.Logf("using SmokePing sender oracle from %s", lib)
	return lib
}

func configWireSenderPerl(t *testing.T) string {
	t.Helper()
	if os.Getenv("PERL_CGI_LIB") == "" {
		t.Skip("set retained Perl/RRD fixture paths for the full sender oracle")
	}
	perl := configWirePerl(t)
	for _, name := range []string{"PERL_GRAMMAR_LIB", "PERL_HMAC_LIB", "PERL_DNS_LIB", "RRDS_PERL_LIB", "RRDTOOL_LIB_DIR"} {
		if os.Getenv(name) == "" {
			t.Fatalf("set %s for the full sender oracle", name)
		}
	}
	t.Setenv("PERL5LIB", strings.Join([]string{os.Getenv("PERL_CGI_LIB"), os.Getenv("PERL_GRAMMAR_LIB"),
		os.Getenv("PERL_HMAC_LIB"), os.Getenv("PERL_DNS_LIB"), os.Getenv("RRDS_PERL_LIB"), os.Getenv("PERL5LIB")}, string(os.PathListSeparator)))
	t.Setenv("LD_LIBRARY_PATH", os.Getenv("RRDTOOL_LIB_DIR")+string(os.PathListSeparator)+os.Getenv("LD_LIBRARY_PATH"))
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")
	return perl
}

func TestGoConfigWireBoundaries(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: "/bin/true", BaseDir: dir,
		Filename: "test.rrd", Step: 10, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	master, err := NewMaster(MasterConfig{SlaveName: "agent1", Secret: []byte("fixture-secret"), AllowProtocol2HTTP: true,
		Targets: map[string]*rrd.SmokeOutput{"region/assigned": store}, Pings: map[string]int{"region/assigned": 3}})
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range map[string]string{
		"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0",
	} {
		if err := writer.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/smokeping", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	master.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "invalid SmokePing data") {
		t.Fatalf("empty Perl bootstrap unexpectedly accepted: %d %q", response.Code, response.Body.String())
	}

	handler := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			http.Error(w, "bad fixture request", http.StatusBadRequest)
			return
		}
		if r.FormValue("config_time") != "9223372036854775807" {
			t.Errorf("Go sender requested an unexpected config_time: %q", r.FormValue("config_time"))
		}
		fields := map[string]string{"slave": r.FormValue("slave"), "key": r.FormValue("key"),
			"protocol": r.FormValue("protocol"), "data": r.FormValue("data"), "config_time": "0"}
		headers, body, err := configWireAnswer(perl, dir, secrets, 100, fields)
		if err != nil {
			t.Error(err)
			http.Error(w, "fixture failed", http.StatusInternalServerError)
			return
		}
		for key, values := range headers {
			w.Header()[key] = values
		}
		_, _ = io.WriteString(w, body)
	}))
	defer handler.Close()
	cfg := slaveFixture(t, handler.URL)
	if err := os.WriteFile(cfg.SecretFile, []byte("fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	sender, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Emit(slaveSample(1700000000)); err != nil {
		t.Fatal(err)
	}
	if len(sender.spool.Records) != 1 {
		t.Fatal("Go sender acknowledged unsupported Perl configuration response")
	}
}

func configWireAnswer(perl, dir, secrets string, last int, fields map[string]string) (http.Header, string, error) {
	return configWireAnswerWithScript(perl, dir, secrets, last, fields, configWireMaster)
}

func configWireAnswerWithScript(perl, dir, secrets string, last int, fields map[string]string, script string) (http.Header, string, error) {
	payload, err := json.Marshal(fields)
	if err != nil {
		return nil, "", err
	}
	cmd := exec.Command(perl, "-I../../SmokePing/lib", "-e", script, dir, secrets, strconv.Itoa(last))
	cmd.Stdin = strings.NewReader(string(payload))
	output, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return nil, "", fmt.Errorf("Perl master: %w: %s", err, exit.Stderr)
		}
		return nil, "", err
	}
	head, body, ok := strings.Cut(string(output), "\n\n")
	if !ok {
		return nil, "", fmt.Errorf("invalid Perl master response: %q", output)
	}
	headers := make(http.Header)
	for _, line := range strings.Split(head, "\n") {
		name, value, ok := strings.Cut(line, ": ")
		if !ok {
			return nil, "", fmt.Errorf("invalid Perl master response header: %q", line)
		}
		headers.Add(name, value)
	}
	return headers, body, nil
}

func configWireKey(data string) string {
	mac := hmac.New(md5.New, []byte("fixture-secret"))
	_, _ = io.WriteString(mac, data)
	return hex.EncodeToString(mac.Sum(nil))
}

func assertPerlConfigMatchesJSON(t *testing.T, serialized string, data []byte) {
	t.Helper()
	got, err := parsePerlConfigData(serialized)
	if err != nil {
		t.Fatalf("parse Perl configuration: %v", err)
	}
	var want map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&want); err != nil {
		t.Fatalf("decode trusted Perl fixture: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("data-only parser differs from the trusted Perl result")
	}
}

func TestPerlConfigDataParserAgainstPerl(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fields := map[string]string{"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0"}
	_, body, err := configWireAnswer(perl, dir, secrets, 100, fields)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(perl, "-MSafe", "-MJSON::PP", "-e",
		`my $input = do { local $/; <STDIN> }; my $v = Safe->new->reval($input); die $@ if $@; print encode_json($v);`)
	cmd.Stdin = strings.NewReader(body)
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("trusted Perl fixture failed: %v", err)
	}
	assertPerlConfigMatchesJSON(t, body, output)
}

func TestPerlConfigDataParserStringsAgainstPerl(t *testing.T) {
	perl := configWirePerl(t)
	const script = `
use strict; use warnings; use Data::Dumper; use JSON::PP; use Safe;
my $v = { text => "line\n\t" . chr(0) . chr(0x263a) . '$@' . "\\\"",
          quote => "single' and backslash\\", array => [undef, 1, -7, 1.25] };
my $serialized = Dumper($v);
my $parsed = Safe->new->reval($serialized);
die $@ if $@;
print encode_json({serialized => $serialized, parsed => $parsed});
`
	output, err := exec.Command(perl, "-e", script).Output()
	if err != nil {
		t.Fatalf("trusted Perl string fixture failed: %v", err)
	}
	var result struct {
		Serialized string
		Parsed     json.RawMessage
	}
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatal(err)
	}
	assertPerlConfigMatchesJSON(t, result.Serialized, result.Parsed)
}

func TestFetchPerlSenderConfigAgainstPerl(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(configWireMaster, `, fetchlength => 4`, "", 1)
	script = strings.Replace(script, `host => "curl.example", slaves => "agent1"`, `host => "curl.example", slaves => "agent2"`, 1)
	var last atomic.Int64
	last.Store(100)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			http.Error(w, "bad fixture request", http.StatusBadRequest)
			return
		}
		fields := map[string]string{"slave": r.FormValue("slave"), "key": r.FormValue("key"),
			"protocol": r.FormValue("protocol"), "data": r.FormValue("data"), "config_time": r.FormValue("config_time")}
		headers, body, err := configWireAnswerWithScript(perl, dir, secrets, int(last.Load()), fields, script)
		if err != nil {
			t.Error(err)
			http.Error(w, "fixture failed", http.StatusInternalServerError)
			return
		}
		for key, values := range headers {
			w.Header()[key] = values
		}
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	cfg, err := fetchPerlSenderConfig(context.Background(), server.Client(), server.URL, "agent1", secret)
	if err != nil || cfg.Generation != 100 || len(cfg.Assignments) != 1 ||
		cfg.Assignments[0].Path != "region/assigned" || cfg.Assignments[0].Config.Step != 42 ||
		cfg.Assignments[0].Config.Host != "assigned.example" {
		t.Fatalf("real Perl bootstrap failed: %v", err)
	}
	unchanged, err := fetchPerlSenderUpdate(context.Background(), server.Client(), server.URL, "agent1", secret, 100)
	if err != nil || unchanged != nil {
		t.Fatalf("real Perl no-change response failed: %v", err)
	}
	last.Store(101)
	updated, err := fetchPerlSenderUpdate(context.Background(), server.Client(), server.URL, "agent1", secret, 100)
	if err != nil || updated == nil || updated.Generation != 101 {
		t.Fatalf("real Perl refresh failed: %v", err)
	}
}

func TestPerlMasterConfigWireContract(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\nagent2:other-secret\nagent3:fixture-secret\nunassigned:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fields := map[string]string{"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0"}
	answer := func(fields map[string]string) (http.Header, string) {
		t.Helper()
		headers, body, err := configWireAnswer(perl, dir, secrets, 100, fields)
		if err != nil {
			t.Fatal(err)
		}
		return headers, body
	}
	headers, body := answer(fields)
	if headers.Get("Content-Type") != "application/smokeping-config" || headers.Get("Protocol") != "2" ||
		headers.Get("Key") != configWireKey(body) || !strings.HasPrefix(body, "$VAR1 = {") || !strings.HasSuffix(body, ";\n") {
		t.Fatalf("unexpected signed config response: headers=%v body=%q", headers, body)
	}
	for _, required := range []string{"'Database'", "'General'", "'Probes'", "'Targets'", "'__last' => 100",
		"'assigned.example'", "'curl.example'", "'Curl'", "'/sender/fping'", "'step' => 42", "'override-value'",
		"'fixture-master-secret'", "'https://%host%/private'", "'DeferredProbe'", "A \\'quoted\\' target",
		"'dynamic' => undef", "'multi' => undef", "'other' => undef"} {
		if !strings.Contains(body, required) {
			t.Errorf("serialized configuration missing %q:\n%s", required, body)
		}
	}
	for _, excluded := range []string{"other.example", "'DYNAMIC'", "/region/assigned /region/curl", "'Slaves'"} {
		if strings.Contains(body, excluded) {
			t.Errorf("serialized configuration unexpectedly contains %q:\n%s", excluded, body)
		}
	}
	for _, stamp := range []string{"100", "101"} {
		fields["config_time"] = stamp
		headers, body := answer(fields)
		if headers.Get("Content-Type") != "text/plain" || body != "OK\n" || headers.Get("Key") != "" {
			t.Fatalf("config_time=%s: %v %q", stamp, headers, body)
		}
	}
	for _, tc := range []struct {
		name, field, value, warning string
	}{
		{"wrong protocol", "protocol", "1", "expected protocol 2"},
		{"wrong signature", "key", strings.Repeat("0", 32), "does not match"},
		{"missing sender", "slave", "missing", "No secret found"},
		{"unassigned sender", "slave", "unassigned", "don't know the slave"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := make(map[string]string, len(fields))
			for key, value := range fields {
				request[key] = value
			}
			request[tc.field] = tc.value
			headers, body := answer(request)
			if headers.Get("Content-Type") != "text/plain" || !strings.Contains(body, tc.warning) || headers.Get("Key") != "" {
				t.Fatalf("unexpected rejection: %v %q", headers, body)
			}
		})
	}
	fields["slave"], fields["key"], fields["config_time"] = "agent2", configWireKey(""), "0"
	mac := hmac.New(md5.New, []byte("other-secret"))
	fields["key"] = hex.EncodeToString(mac.Sum(nil))
	headers, body = answer(fields)
	if headers.Get("Content-Type") != "application/smokeping-config" ||
		!strings.Contains(body, "other.example") || strings.Contains(body, "curl.example") {
		t.Fatalf("per-sender target filtering: %v %q", headers, body)
	}
	fields["slave"], fields["key"] = "agent3", configWireKey("")
	headers, body = answer(fields)
	if headers.Get("Content-Type") != "text/plain" || !strings.Contains(body, "No targets found for slave 'agent3'") {
		t.Fatalf("missing targets: %v %q", headers, body)
	}
}

func TestPerlMasterOverrideExtraction(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	const overrides = `
   "Targets.region.assigned.host" => "override.example",
   "Targets.region.assigned.timeout" => "1.5",
   "Targets.region.other.host" => "revived.example",
   "Probes.FPing.protocol" => "6",
   "Probes.FPing.offset" => "50%",
   "Probes.RemoteFPing.rhost" => "remote.example",
   "Probes.Curl.urlformat" => "https://fixture.invalid/private",
   "Probes.SendEmail.to" => "fixture\@example.invalid",
   "General.mailpass" => "fixture-override-secret",
   "NewSection.fixture" => "created",
`
	script := strings.Replace(configWireMaster, `override => { "Probes.FPing.binary"`,
		`override => { `+overrides+` "Probes.FPing.binary"`, 1)
	if script == configWireMaster {
		t.Fatal("override fixture was not inserted")
	}
	fields := map[string]string{"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0"}
	headers, body, err := configWireAnswerWithScript(perl, dir, secrets, 100, fields, script)
	if err != nil || headers.Get("Content-Type") != "application/smokeping-config" || headers.Get("Key") != configWireKey(body) {
		t.Fatalf("Perl override extraction failed: %v", err)
	}
	root, err := parsePerlConfigData(body)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path []string
		want string
	}{
		{[]string{"Targets", "region", "assigned", "host"}, "override.example"},
		{[]string{"Targets", "region", "assigned", "timeout"}, "1.5"},
		{[]string{"Targets", "region", "other", "host"}, "revived.example"},
		{[]string{"Probes", "FPing", "protocol"}, "6"},
		{[]string{"Probes", "FPing", "offset"}, "50%"},
		{[]string{"Probes", "RemoteFPing", "rhost"}, "remote.example"},
		{[]string{"Probes", "Curl", "urlformat"}, "https://fixture.invalid/private"},
		{[]string{"Probes", "SendEmail", "to"}, "fixture@example.invalid"},
		{[]string{"General", "mailpass"}, "fixture-override-secret"},
		{[]string{"NewSection", "fixture"}, "created"},
	} {
		var value any = root
		for _, part := range tc.path {
			node, ok := value.(map[string]any)
			if !ok {
				t.Fatalf("override path %v is not a hash", tc.path)
			}
			value = node[part]
		}
		if value != tc.want {
			t.Errorf("override path %v did not survive extraction", tc.path)
		}
	}
}

func TestPerlFPing6ConfigAgainstPerl(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(configWireMaster, `Probes => {`, `Probes => { FPing6 => { binary => "/master/fping6", step => 45 },`, 1)
	script = strings.Replace(script, `host => "assigned.example", slaves => "agent1 agent2"`,
		`host => "2001:db8::1", probe => "FPing6", slaves => "agent1 agent2"`, 1)
	script = strings.Replace(script, `, fetchlength => 4`, "", 1)
	script = strings.Replace(script, `host => "curl.example", slaves => "agent1"`,
		`host => "curl.example", slaves => "agent2"`, 1)
	fields := map[string]string{"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0"}
	headers, body, err := configWireAnswerWithScript(perl, dir, secrets, 100, fields, script)
	if err != nil || headers.Get("Content-Type") != "application/smokeping-config" || headers.Get("Key") != configWireKey(body) {
		t.Fatalf("Perl FPing6 extraction failed: %v", err)
	}
	cfg, err := DecodePerlSenderConfig(body)
	if err != nil || len(cfg.Assignments) != 1 {
		t.Fatalf("Perl FPing6 mapping failed: %v", err)
	}
	a := cfg.Assignments[0]
	if a.Path != "region/assigned" || a.Config.Probe != "FPing6" || a.Config.Host != "2001:db8::1" ||
		a.Config.Protocol != "6" || a.Config.Step != 45 || a.Pings != 3 {
		t.Fatalf("unexpected Perl FPing6 assignment: %+v", a)
	}
}

func TestPerlRemoteAndNFSConfigAgainstPerl(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(configWireMaster, `Probes => {`,
		`Probes => { RemoteFPing => { binary => "/master/shell", rhost => "master.example", rbinary => "/master/fping", ruser => "master", rport => 22 }, NFSping => { binary => "/master/nfs", tcp => "true" },`, 1)
	script = strings.Replace(script, `host => "assigned.example", slaves => "agent1 agent2"`,
		`host => "assigned.example", probe => "RemoteFPing", slaves => "agent1 agent2"`, 1)
	script = strings.Replace(script, `, fetchlength => 4`, "", 1)
	script = strings.Replace(script, `host => "curl.example", slaves => "agent1"`,
		`host => "curl.example", slaves => "agent2"`, 1)
	script = strings.Replace(script, `other => { host => "other.example"`,
		`nfs => { host => "nfs.example", probe => "NFSping", slaves => "agent1" }, other => { host => "other.example"`, 1)
	fields := map[string]string{"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0"}
	headers, body, err := configWireAnswerWithScript(perl, dir, secrets, 100, fields, script)
	if err != nil || headers.Get("Content-Type") != "application/smokeping-config" || headers.Get("Key") != configWireKey(body) {
		t.Fatalf("Perl RemoteFPing/NFSping extraction failed: %v", err)
	}
	cfg, err := DecodePerlSenderConfig(body)
	if err != nil || len(cfg.Assignments) != 2 || cfg.Assignments[0].Config.Probe != "RemoteFPing" ||
		cfg.Assignments[1].Config.Probe != "NFSping" || !cfg.Assignments[1].Config.NFSTCP {
		t.Fatalf("Perl RemoteFPing/NFSping mapping failed: %v", err)
	}
}

func TestPerlDNSConfigAgainstPerl(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(configWireMaster, `Probes => {`,
		`Probes => { DNS => { binary => "/master/dig", step => 60 },`, 1)
	script = strings.Replace(script, `host => "assigned.example", slaves => "agent1 agent2"`,
		`host => "assigned.example", probe => "DNS", lookup => "example.org", server => "resolver.example", pings => 4, slaves => "agent1 agent2"`, 1)
	script = strings.Replace(script, `, fetchlength => 4`, "", 1)
	script = strings.Replace(script, `host => "curl.example", slaves => "agent1"`,
		`host => "curl.example", slaves => "agent2"`, 1)
	script = strings.Replace(script, `host => "other.example", slaves => "agent2"`,
		`host => "other.example", slaves => "agent1"`, 1)
	fields := map[string]string{"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0"}
	headers, body, err := configWireAnswerWithScript(perl, dir, secrets, 100, fields, script)
	if err != nil || headers.Get("Content-Type") != "application/smokeping-config" || headers.Get("Key") != configWireKey(body) {
		t.Fatalf("Perl DNS extraction failed: %v", err)
	}
	cfg, err := DecodePerlSenderConfig(body)
	if err != nil || len(cfg.Assignments) != 2 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.Probe != "DNS" || cfg.Assignments[0].Config.Step != 60 ||
		cfg.Assignments[0].Config.DNSLookup != "example.org" || cfg.Assignments[0].Config.DNSServer != "resolver.example" ||
		cfg.Assignments[1].Config.Probe != "FPing" {
		t.Fatalf("Perl DNS mapping failed: %v", err)
	}
}

func TestPerlAnotherDNSConfigAgainstPerl(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(configWireMaster, `Probes => {`,
		`Probes => { AnotherDNS => { step => 60 },`, 1)
	script = strings.Replace(script, `host => "assigned.example", slaves => "agent1 agent2"`,
		`host => "assigned.example", probe => "AnotherDNS", lookup => "example.org", port => 5353, pings => 4, slaves => "agent1 agent2"`, 1)
	script = strings.Replace(script, `, fetchlength => 4`, "", 1)
	script = strings.Replace(script, `host => "curl.example", slaves => "agent1"`,
		`host => "curl.example", slaves => "agent2"`, 1)
	fields := map[string]string{"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0"}
	headers, body, err := configWireAnswerWithScript(perl, dir, secrets, 100, fields, script)
	if err != nil || headers.Get("Content-Type") != "application/smokeping-config" || headers.Get("Key") != configWireKey(body) {
		t.Fatalf("Perl AnotherDNS extraction failed: %v", err)
	}
	cfg, err := DecodePerlSenderConfig(body)
	if err != nil || len(cfg.Assignments) != 1 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.Probe != "AnotherDNS" || cfg.Assignments[0].Config.Step != 60 ||
		cfg.Assignments[0].Config.AnotherDNS == nil || cfg.Assignments[0].Config.AnotherDNS.Lookup != "example.org" ||
		cfg.Assignments[0].Config.AnotherDNS.Port != 5353 {
		t.Fatalf("Perl AnotherDNS mapping failed: %v", err)
	}
}

func TestPerlAnotherSSHConfigAgainstPerl(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(configWireMaster, `Probes => {`,
		`Probes => { AnotherSSH => { step => 60 },`, 1)
	script = strings.Replace(script, `host => "assigned.example", slaves => "agent1 agent2"`,
		`host => "assigned.example", probe => "AnotherSSH", port => 2222, greeting => "SSH-fixture", interval => "connect", pings => 4, slaves => "agent1 agent2"`, 1)
	script = strings.Replace(script, `, fetchlength => 4`, "", 1)
	script = strings.Replace(script, `host => "curl.example", slaves => "agent1"`,
		`host => "curl.example", slaves => "agent2"`, 1)
	fields := map[string]string{"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0"}
	headers, body, err := configWireAnswerWithScript(perl, dir, secrets, 100, fields, script)
	if err != nil || headers.Get("Content-Type") != "application/smokeping-config" || headers.Get("Key") != configWireKey(body) {
		t.Fatalf("Perl AnotherSSH extraction failed: %v", err)
	}
	cfg, err := DecodePerlSenderConfig(body)
	if err != nil || len(cfg.Assignments) != 1 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.Probe != "AnotherSSH" || cfg.Assignments[0].Config.Step != 60 ||
		cfg.Assignments[0].Config.AnotherSSH == nil || cfg.Assignments[0].Config.AnotherSSH.Port != 2222 ||
		cfg.Assignments[0].Config.AnotherSSH.Greeting != "SSH-fixture" || cfg.Assignments[0].Config.AnotherSSH.Interval != "connect" {
		t.Fatalf("Perl AnotherSSH mapping failed: %v", err)
	}
}

func TestPerlTCPPingConfigAgainstPerl(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(configWireMaster, `Probes => {`,
		`Probes => { TCPPing => { binary => "/master/tcpping", step => 60 },`, 1)
	script = strings.Replace(script, `host => "assigned.example", slaves => "agent1 agent2"`,
		`host => "assigned.example", probe => "TCPPing", port => 443, pings => 4, slaves => "agent1 agent2"`, 1)
	script = strings.Replace(script, `, fetchlength => 4`, "", 1)
	script = strings.Replace(script, `host => "curl.example", slaves => "agent1"`,
		`host => "curl.example", slaves => "agent2"`, 1)
	fields := map[string]string{"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0"}
	headers, body, err := configWireAnswerWithScript(perl, dir, secrets, 100, fields, script)
	if err != nil || headers.Get("Content-Type") != "application/smokeping-config" || headers.Get("Key") != configWireKey(body) {
		t.Fatalf("Perl TCPPing extraction failed: %v", err)
	}
	cfg, err := DecodePerlSenderConfig(body)
	if err != nil || len(cfg.Assignments) != 1 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.Probe != "TCPPing" || cfg.Assignments[0].Config.Step != 60 ||
		cfg.Assignments[0].Config.TCPPort != 443 {
		t.Fatalf("Perl TCPPing mapping failed: %v", err)
	}
}

func TestPerlTraceroutePingConfigAgainstPerl(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(configWireMaster, `Probes => {`,
		`Probes => { TraceroutePing => { binary => "/master/traceroute", binaryv6 => "/master/traceroute6", step => 60 },`, 1)
	script = strings.Replace(script, `host => "assigned.example", slaves => "agent1 agent2"`,
		`host => "192.0.2.1", probe => "TraceroutePing", desthost => "203.0.113.8", minttl => 5, maxttl => 12, wait => 0.5, pings => 4, slaves => "agent1 agent2"`, 1)
	script = strings.Replace(script, `, fetchlength => 4`, "", 1)
	script = strings.Replace(script, `host => "curl.example", slaves => "agent1"`,
		`host => "curl.example", slaves => "agent2"`, 1)
	fields := map[string]string{"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0"}
	headers, body, err := configWireAnswerWithScript(perl, dir, secrets, 100, fields, script)
	if err != nil || headers.Get("Content-Type") != "application/smokeping-config" || headers.Get("Key") != configWireKey(body) {
		t.Fatalf("Perl TraceroutePing extraction failed: %v", err)
	}
	cfg, err := DecodePerlSenderConfig(body)
	if err != nil || len(cfg.Assignments) != 1 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.Probe != "TraceroutePing" || cfg.Assignments[0].Config.Step != 60 ||
		cfg.Assignments[0].Config.TraceroutePing == nil || cfg.Assignments[0].Config.TraceroutePing.DestHost != "203.0.113.8" ||
		cfg.Assignments[0].Config.TraceroutePing.MinTTL != 5 || cfg.Assignments[0].Config.TraceroutePing.MaxTTL != 12 {
		t.Fatalf("Perl TraceroutePing mapping failed: %v", err)
	}
}

func TestPerlSSHConfigAgainstPerl(t *testing.T) {
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(configWireMaster, `Probes => {`,
		`Probes => { SSH => { binary => "/master/keyscan", step => 60 },`, 1)
	script = strings.Replace(script, `host => "assigned.example", slaves => "agent1 agent2"`,
		`host => "assigned.example", probe => "SSH", port => 2222, keytype => "ed25519", ssh_af => 4, pings => 4, slaves => "agent1 agent2"`, 1)
	script = strings.Replace(script, `, fetchlength => 4`, "", 1)
	script = strings.Replace(script, `host => "curl.example", slaves => "agent1"`,
		`host => "curl.example", slaves => "agent2"`, 1)
	fields := map[string]string{"slave": "agent1", "key": configWireKey(""), "protocol": "2", "data": "", "config_time": "0"}
	headers, body, err := configWireAnswerWithScript(perl, dir, secrets, 100, fields, script)
	if err != nil || headers.Get("Content-Type") != "application/smokeping-config" || headers.Get("Key") != configWireKey(body) {
		t.Fatalf("Perl SSH extraction failed: %v", err)
	}
	cfg, err := DecodePerlSenderConfig(body)
	if err != nil || len(cfg.Assignments) != 1 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.Probe != "SSH" || cfg.Assignments[0].Config.Step != 60 ||
		cfg.Assignments[0].Config.SSH == nil || cfg.Assignments[0].Config.SSH.Port != 2222 ||
		cfg.Assignments[0].Config.SSH.KeyType != "ed25519" || cfg.Assignments[0].Config.SSH.AddressFamily != "4" {
		t.Fatalf("Perl SSH mapping failed: %v", err)
	}
}

func TestPerlSenderBootstrapRunsDistributedBinary(t *testing.T) {
	perl := configWireSenderPerl(t)
	t.Setenv("LC_ALL", "C")
	t.Setenv("SERVER_SOFTWARE", "")
	dir := t.TempDir()
	binary, marker, secret := filepath.Join(dir, "fping"), filepath.Join(dir, "invoked"), filepath.Join(dir, "secret")
	t.Setenv("FPING_FIXTURE_MARKER", marker)
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf 'invoked\\n' >> \"$FPING_FIXTURE_MARKER\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`$VAR1 = {'__last'=>100,'General'=>{'datadir'=>%q},'Database'=>{'step'=>300,'pings'=>3},
		'Probes'=>{'FPing'=>{'binary'=>%q}},'Targets'=>{'probe'=>'FPing','node'=>{'probe'=>'FPing','host'=>'127.0.0.1'}}};`, dir, binary)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil || r.FormValue("slave") != "agent1" ||
			r.FormValue("data") != "" || r.FormValue("config_time") != "0" ||
			r.FormValue("key") != configWireKey("") {
			t.Error("invalid Perl bootstrap request")
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		requests.Add(1)
		w.Header().Set("Content-Type", "application/smokeping-config")
		w.Header().Set("Protocol", "2")
		w.Header().Set("Key", configWireKey(body))
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	const script = `
use strict; use warnings; use Smokeping;
my ($url, $dir, $secret) = @ARGV;
my $cfg = Smokeping::load_cfg_slave({
 'master-url' => $url, 'cache-dir' => $dir, 'shared-secret' => $secret,
 'slave-name' => 'agent1', 'pid-dir' => $dir
});
die "sender bootstrap failed" unless $cfg->{slave_name} eq 'agent1';
`
	cmd := exec.Command(perl, "-I", senderOracleLib(t), "-e", script, server.URL, dir, secret)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Perl sender bootstrap failed: %v: %s", err, output)
	}
	if _, err := os.Stat(marker); err != nil || requests.Load() != 1 {
		t.Fatalf("distributed binary was not invoked during Perl bootstrap: %v", err)
	}
}

func TestPerlSenderBootstrapRejectedByGoReceiver(t *testing.T) {
	perl := configWireSenderPerl(t)
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: "/bin/true", BaseDir: dir,
		Filename: "test.rrd", Step: 10, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	master, err := NewMaster(MasterConfig{SlaveName: "agent1", Secret: []byte("fixture-secret"), AllowProtocol2HTTP: true,
		Targets: map[string]*rrd.SmokeOutput{"node": store}, Pings: map[string]int{"node": 3}})
	if err != nil {
		t.Fatal(err)
	}
	var status atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := httptest.NewRecorder()
		master.ServeHTTP(response, r)
		status.Store(int32(response.Code))
		if response.Code == http.StatusBadRequest && strings.TrimSpace(response.Body.String()) != "invalid SmokePing data" {
			t.Errorf("unexpected receiver rejection: %q", response.Body.String())
		}
		for name, values := range response.Header() {
			w.Header()[name] = values
		}
		w.WriteHeader(response.Code)
		_, _ = w.Write(response.Body.Bytes())
	}))
	defer server.Close()
	const script = `
use strict; use warnings; use Smokeping;
my ($url, $dir, $secret) = @ARGV;
my $ok = eval { Smokeping::load_cfg_slave({
 'master-url' => $url, 'cache-dir' => $dir, 'shared-secret' => $secret,
 'slave-name' => 'agent1', 'pid-dir' => $dir
}); 1 };
die "bootstrap unexpectedly succeeded" if $ok;
die $@ unless $@ =~ /we did not get config from the master/;
`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, perl, "-I", senderOracleLib(t), "-e", script, server.URL+"/smokeping", dir, secret)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Perl sender rejection fixture failed: %v: %s", err, output)
	}
	if status.Load() != http.StatusBadRequest {
		t.Fatalf("Perl bootstrap returned HTTP %d, want 400", status.Load())
	}
}

func TestPerlSenderResponseAndRetryContract(t *testing.T) {
	perl := configWireSenderPerl(t)
	const body = `$VAR1 = {'__last'=>50,'General'=>{'piddir'=>'remote'},'Targets'=>{}};`
	const cached = "/node\t10\tU:0:0.1:0.1"
	for _, tc := range []struct {
		name, contentType, protocol, key string
		status                           int
		wantConfig, wantCache            bool
	}{
		{"signed-older-generation", "application/smokeping-config", "2", configWireKey(body), 200, true, false},
		{"wrong-key", "application/smokeping-config", "2", configWireKey("other"), 200, false, false},
		{"wrong-protocol", "application/smokeping-config", "1", configWireKey(body), 200, false, false},
		{"plain-ok", "text/plain", "2", configWireKey(body), 200, false, false},
		{"http-failure", "text/plain", "2", "", 503, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseMultipartForm(1 << 20); err != nil || r.FormValue("slave") != "agent1" ||
					r.FormValue("data") != cached || r.FormValue("key") != configWireKey(cached) ||
					r.FormValue("config_time") != "100" || r.FormValue("protocol") != "2" {
					t.Error("invalid Perl sender request")
					http.Error(w, "bad request", http.StatusBadRequest)
					return
				}
				requests.Add(1)
				w.Header().Set("Content-Type", tc.contentType)
				w.Header().Set("Protocol", tc.protocol)
				w.Header().Set("Key", tc.key)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()
			const script = `
use strict; use warnings; use Smokeping::Slave; use Storable qw(nstore retrieve); use JSON::PP;
my ($url, $dir, $cached) = @ARGV;
nstore [$cached], "$dir/data.cache";
my $out = Smokeping::Slave::submit_results({master_url=>$url, cache_dir=>$dir, pid_dir=>"$dir/local",
 shared_secret=>'fixture-secret', slave_name=>'agent1'}, {__last=>100, Targets=>{}});
my $saved = -f "$dir/data.cache" ? retrieve("$dir/data.cache") : [];
print encode_json({config=>$out, saved=>$saved});
`
			dir := t.TempDir()
			output, err := exec.Command(perl, "-I", senderOracleLib(t), "-e", script, server.URL, dir, cached).Output()
			if err != nil {
				t.Fatalf("Perl response fixture: %v", err)
			}
			var result struct {
				Config *struct {
					Last    int `json:"__last"`
					General struct {
						PIDDir string `json:"piddir"`
					}
				}
				Saved []string
			}
			if err := json.Unmarshal(output, &result); err != nil || requests.Load() != 1 ||
				(result.Config != nil) != tc.wantConfig || (len(result.Saved) > 0) != tc.wantCache {
				t.Fatalf("unexpected Perl response: %s (%v)", output, err)
			}
			if tc.wantConfig && (result.Config.Last != 50 || result.Config.General.PIDDir != filepath.Join(dir, "local")) {
				t.Fatalf("unexpected Perl generation or local pid directory: %+v", result.Config)
			}
			if tc.wantCache && (len(result.Saved) != 1 || result.Saved[0] != cached) {
				t.Fatalf("Perl retry cache changed: %+v", result.Saved)
			}
		})
	}
}

func TestPerlParsedExampleConfigWire(t *testing.T) {
	cgi := os.Getenv("PERL_CGI_LIB")
	if cgi == "" {
		t.Skip("set PERL_CGI_LIB and retained Perl/RRD fixture paths for the full parser wire oracle")
	}
	perl := configWirePerl(t)
	for _, name := range []string{"PERL_GRAMMAR_LIB", "PERL_HMAC_LIB", "PERL_DNS_LIB", "RRDS_PERL_LIB", "RRDTOOL_LIB_DIR"} {
		if os.Getenv(name) == "" {
			t.Fatalf("set %s for the full parser wire oracle", name)
		}
	}
	t.Setenv("PERL5LIB", strings.Join([]string{cgi, os.Getenv("PERL_GRAMMAR_LIB"), os.Getenv("PERL_HMAC_LIB"),
		os.Getenv("PERL_DNS_LIB"), os.Getenv("RRDS_PERL_LIB"), os.Getenv("PERL5LIB")}, string(os.PathListSeparator)))
	t.Setenv("LD_LIBRARY_PATH", os.Getenv("RRDTOOL_LIB_DIR")+string(os.PathListSeparator)+os.Getenv("LD_LIBRARY_PATH"))
	t.Setenv("LC_ALL", "C")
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
		"/usr/sbin/fping", "/bin/true", "james.address", "127.0.0.1").Replace(string(example))
	config = strings.Replace(config, "*** Presentation ***", "*** Presentation ***\ncolortext = 123456\ncolorborder = abcdef\ncolorbackground = f0e1d2", 1)
	config = strings.Replace(config, "+ overview\n", "+ overview\nmax_rtt = 0.8\nmedian_color = 12abef\nstrftime = %F %H:%M\n", 1)
	config = strings.Replace(config, "+ detail\n", "+ detail\nmax_rtt = 0.9\nstrftime = %F %H:%M\nnodata_color = f0e1d2\nloss_background = yes\nlogarithmic = yes\n", 1)
	config = strings.Replace(config, `"Last 360 Days"   360d`, "\"Last 360 Days\"   360d\n++ loss_colors\n0 12abef \"No loss\"\n1.5 ff0000 \"Some loss\"\n++ uptime_colors\n3600 00ff00 \"Under an hour\"\n1000000000000 ffff00 \"Long uptime\"\n", 1)
	config = strings.Replace(config, "*** Probes ***", "+ multihost\ncolors = 12abef f0e1d2\n\n*** Probes ***", 1)
	config = strings.Replace(config, "+slave2\n", "++ override\nProbes.FPing.offset = 50%\nProbes.FPing.step = 60\n\n+slave2\n", 1)
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	const script = `
use strict; use warnings; use Smokeping; use Smokeping::Graphs; use Safe; use JSON::PP;
my $cfg = Smokeping::get_config(Smokeping::get_parser(), $ARGV[0]);
$cfg->{__last} = 100;
my $serialized = Smokeping::Master::extract_config($cfg, "boomer");
die "missing config" unless defined $serialized;
my $value = Safe->new->reval($serialized);
die "fixture config eval failed: $@" if $@;
my $target = $value->{Targets}{Test}{James};
print encode_json({
 serialized => $serialized, parsed => $value,
 host => $target->{host}, probe => $target->{probe}, slaves => $target->{slaves},
 nomasterpoll => $target->{nomasterpoll}, order => $target->{_order}, varlist => $target->{_varlist},
 multi => $value->{Targets}{Test}{MultiHost},
 archive => $value->{Database}{_table}, pings => $value->{Database}{pings},
 step => $value->{Database}{step}, binary => $value->{Probes}{FPing}{binary},
 mininterval => $value->{Probes}{FPing}{mininterval}, last => $value->{__last},
 overview_color => $cfg->{Presentation}{overview}{median_color},
 overview_max_rtt => $cfg->{Presentation}{overview}{max_rtt}, detail_max_rtt => $cfg->{Presentation}{detail}{max_rtt},
 overview_time => $cfg->{Presentation}{overview}{strftime}, detail_time => $cfg->{Presentation}{detail}{strftime},
 nodata_color => $cfg->{Presentation}{detail}{nodata_color},
 loss_background => $cfg->{Presentation}{detail}{loss_background},
 logarithmic => $cfg->{Presentation}{detail}{logarithmic},
 multihost_colors => $cfg->{Presentation}{multihost}{colors},
 loss_colors => $cfg->{Presentation}{detail}{loss_colors}{_table},
 uptime_colors => $cfg->{Presentation}{detail}{uptime_colors}{_table},
 graph_colors => [Smokeping::Graphs::get_colors($cfg)],
 borderless_default => [Smokeping::Graphs::get_colors({Presentation => {graphborders => "no"}})],
 borderless_text => [Smokeping::Graphs::get_colors({Presentation => {graphborders => "no", colortext => "123456"}})],
});
`
	output, err := exec.Command(perl, "-I../../SmokePing/lib", "-e", script, path).CombinedOutput()
	if err != nil {
		t.Fatalf("bundled Perl parser/extractor: %v: %s", err, output)
	}
	var result struct {
		Host, Probe, Slaves, Nomasterpoll, Pings, Step, Binary, Mininterval string
		OverviewColor                                                       string     `json:"overview_color"`
		OverviewMaxRTT                                                      string     `json:"overview_max_rtt"`
		DetailMaxRTT                                                        string     `json:"detail_max_rtt"`
		OverviewTime                                                        string     `json:"overview_time"`
		DetailTime                                                          string     `json:"detail_time"`
		NoDataColor                                                         string     `json:"nodata_color"`
		LossBackground                                                      string     `json:"loss_background"`
		Logarithmic                                                         string     `json:"logarithmic"`
		MultihostColors                                                     string     `json:"multihost_colors"`
		LossColors                                                          [][]string `json:"loss_colors"`
		UptimeColors                                                        [][]string `json:"uptime_colors"`
		GraphColors                                                         []string   `json:"graph_colors"`
		BorderlessDefault                                                   []string   `json:"borderless_default"`
		BorderlessText                                                      []string   `json:"borderless_text"`
		Serialized                                                          string
		Parsed                                                              json.RawMessage
		Order, Last                                                         int
		Varlist                                                             []string
		Multi                                                               any
		Archive                                                             [][]string
	}
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatalf("invalid bundled parser fixture output: %v: %s", err, output)
	}
	native, err := Parse(strings.NewReader(config))
	if err != nil || native.Slaves["boomer"].ProbeOffsetOverrides["FPing"] != "50%" || native.Slaves["boomer"].ProbeStepOverrides["FPing"] != 60 ||
		len(native.DetailLossColors) != 2 || native.DetailLossColors[1].Threshold != 1.5 ||
		native.DetailLossColors[1].Label != "Some loss" || native.DetailLossColors[1].Color != [3]byte{255, 0, 0} {
		t.Fatalf("Go loss colors: %#v %v", native.DetailLossColors, err)
	}
	if len(native.DetailUptimeColors) != 2 || native.DetailUptimeColors[1] != (DetailUptimeColor{
		Threshold: 1e12, Color: [3]byte{255, 255, 0}, Label: "Long uptime",
	}) {
		t.Fatalf("Go uptime colors: %#v", native.DetailUptimeColors)
	}
	if native.GraphTextColor == nil || *native.GraphTextColor != [3]byte{0x12, 0x34, 0x56} ||
		native.GraphBorderColor == nil || *native.GraphBorderColor != [3]byte{0xab, 0xcd, 0xef} ||
		native.GraphBackgroundColor == nil || *native.GraphBackgroundColor != [3]byte{0xf0, 0xe1, 0xd2} ||
		!strings.Contains(strings.Join(result.GraphColors, "|"), "FONT#123456") ||
		!strings.Contains(strings.Join(result.GraphColors, "|"), "FRAME#abcdef") ||
		!strings.Contains(strings.Join(result.GraphColors, "|"), "CANVAS#f0e1d2") ||
		strings.Join(result.BorderlessDefault, "|") != "--border|0|--color|BACK#ffffff00|--color|CANVAS#ffffff00" ||
		strings.Join(result.BorderlessText, "|") != "--border|0|--color|FONT#123456" {
		t.Fatalf("graph colors differ from Perl: %+v %#v", native, result.GraphColors)
	}
	assertPerlConfigMatchesJSON(t, result.Serialized, result.Parsed)
	mapped, err := DecodePerlSenderConfig(result.Serialized)
	if err != nil || mapped.Generation != 100 || len(mapped.Assignments) != 1 ||
		mapped.Assignments[0].Path != "Test/James" || mapped.Assignments[0].Config.Host != "127.0.0.1" ||
		mapped.Assignments[0].Pings != 20 || mapped.Assignments[0].Config.Step != 60 || mapped.Assignments[0].Config.Offset != "50%" {
		t.Fatalf("bundled example mapping failed: %v", err)
	}
	if result.Host != "127.0.0.1" || result.Probe != "FPing" || result.Slaves != "boomer slave2" ||
		result.Nomasterpoll != "no" || result.Order != 0 || result.Multi != nil ||
		strings.Join(result.Varlist, ",") != "menu,title,alerts,slaves,host" ||
		result.Pings != "20" || result.Step != "300" || result.Binary != "/bin/true" || result.Mininterval != "0.01" ||
		result.Last != 100 || result.OverviewMaxRTT != "0.8" || result.DetailMaxRTT != "0.9" || result.OverviewColor != "12abef" || result.OverviewTime != "%F %H:%M" || result.DetailTime != "%F %H:%M" || result.NoDataColor != "f0e1d2" || result.LossBackground != "yes" || result.Logarithmic != "yes" || result.MultihostColors != "12abef f0e1d2" ||
		len(result.LossColors) != 2 || strings.Join(result.LossColors[1], "|") != "1.5|ff0000|Some loss" ||
		len(result.UptimeColors) != 2 || strings.Join(result.UptimeColors[0], "|") != "3600|00ff00|Under an hour" ||
		len(result.Archive) != 7 || strings.Join(result.Archive[0], "|") != "AVERAGE|0.5|1|28800" {
		t.Fatalf("unexpected parsed and extracted configuration: %+v", result)
	}
	invalidColor := strings.Replace(config, "median_color = 12abef", "median_color = 12ABEF", 1)
	if err := os.WriteFile(path, []byte(invalidColor), 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command(perl, "-I../../SmokePing/lib", "-e", script, path).CombinedOutput(); err == nil {
		t.Fatalf("bundled Perl parser accepted uppercase median color: %s", output)
	}
	dnsConfig := strings.Replace(config, "+ FPing", "+ DNS", 1)
	dnsConfig = strings.Replace(dnsConfig, "probe = FPing", "probe = DNS", 1)
	dnsConfig = strings.Replace(dnsConfig, "Probes.FPing.offset", "Probes.DNS.offset", 1)
	dnsConfig = strings.Replace(dnsConfig, "Probes.FPing.step", "Probes.DNS.step", 1)
	if dnsConfig == config {
		t.Fatal("failed to prepare DNS example")
	}
	if err := os.WriteFile(path, []byte(dnsConfig), 0600); err != nil {
		t.Fatal(err)
	}
	const dnsScript = `
use strict; use warnings; use Smokeping; use Safe; use JSON::PP;
my $cfg = Smokeping::get_config(Smokeping::get_parser(), $ARGV[0]);
$cfg->{__last} = 100;
my $serialized = Smokeping::Master::extract_config($cfg, "boomer");
die "missing config" unless defined $serialized;
my $value = Safe->new->reval($serialized);
die "fixture config eval failed: $@" if $@;
delete $cfg->{Probes}{DNS}{forks};
delete $cfg->{Probes}{DNS}{timeout};
my $without_fork_controls = Smokeping::Master::extract_config($cfg, "boomer");
print encode_json({ serialized => $serialized, forks => $value->{Probes}{DNS}{forks},
                    timeout => $value->{Probes}{DNS}{timeout}, without_fork_controls => $without_fork_controls });
`
	output, err = exec.Command(perl, "-I../../SmokePing/lib", "-e", dnsScript, path).CombinedOutput()
	if err != nil {
		t.Fatalf("bundled DNS parser/extractor: %v: %s", err, output)
	}
	var dnsResult struct {
		Serialized          string
		WithoutForkControls string `json:"without_fork_controls"`
		Forks               int
		Timeout             int
	}
	if err := json.Unmarshal(output, &dnsResult); err != nil || dnsResult.Forks != 5 || dnsResult.Timeout != 5 {
		t.Fatalf("unexpected parsed DNS fork defaults: %v %s", err, output)
	}
	if cfg, err := DecodePerlSenderConfig(dnsResult.Serialized); err != nil ||
		cfg.ForkControls["DNS"] != (PerlForkControl{Forks: 5, TimeoutSeconds: 5}) || len(cfg.Assignments) != 1 {
		t.Fatalf("parsed DNS example with fork controls failed: %v", err)
	}
	if cfg, err := DecodePerlSenderConfig(dnsResult.WithoutForkControls); err != nil ||
		len(cfg.Assignments) != 1 || cfg.Assignments[0].Config.Probe != "DNS" {
		t.Fatalf("parsed DNS example without fork controls failed: %v", err)
	}
}

func TestPerlSenderConfigWireContract(t *testing.T) {
	requireSmokePing(t)
	perl := configWirePerl(t)
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	if err := os.WriteFile(secrets, []byte("agent1:fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	handler := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
			t.Errorf("invalid Perl sender request: %s %s", r.Method, r.Header.Get("Content-Type"))
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse Perl sender: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		fields := make(map[string]string)
		for _, name := range []string{"slave", "key", "protocol", "data", "config_time"} {
			if len(r.MultipartForm.Value[name]) != 1 {
				t.Errorf("unexpected multipart field %s: %q", name, r.MultipartForm.Value[name])
			}
			fields[name] = r.FormValue(name)
		}
		if len(r.MultipartForm.Value) != 5 || len(r.MultipartForm.File) != 0 ||
			fields["slave"] != "agent1" || fields["protocol"] != "2" || fields["key"] != configWireKey(fields["data"]) {
			t.Errorf("unexpected authenticated request: %#v", fields)
		}
		n := requests.Add(1)
		expectedTime := "0"
		if n >= 2 {
			expectedTime = "100"
		}
		if n >= 3 {
			expectedTime = "101"
		}
		if fields["config_time"] != expectedTime {
			t.Errorf("request %d config_time=%q want %q", n, fields["config_time"], expectedTime)
		}
		entry := "/region/assigned\t1700000000\tU:1:0.02:0.01:0.02:U"
		if n == 1 || n == 3 || n == 4 || n == 5 {
			if fields["data"] != "" {
				t.Errorf("request %d unexpectedly sent data: %q", n, fields["data"])
			}
		} else if fields["data"] != entry {
			t.Errorf("request %d data=%q want %q", n, fields["data"], entry)
		}
		switch n {
		case 4, 5:
			headers, body, err := configWireAnswer(perl, dir, secrets, 102, fields)
			if err != nil {
				t.Error(err)
				http.Error(w, "fixture failed", http.StatusInternalServerError)
				return
			}
			for key, values := range headers {
				w.Header()[key] = values
			}
			if n == 4 {
				w.Header().Set("Key", strings.Repeat("0", 32))
			} else {
				w.Header().Set("Protocol", "1")
			}
			_, _ = io.WriteString(w, body)
		case 6:
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "WARNING: rejected by fixture\n")
		case 7:
			http.Error(w, "fixture unavailable", http.StatusServiceUnavailable)
		default:
			last := 100
			if n >= 2 {
				last = 101
			}
			headers, body, err := configWireAnswer(perl, dir, secrets, last, fields)
			if err != nil {
				t.Error(err)
				http.Error(w, "fixture failed", http.StatusInternalServerError)
				return
			}
			for key, values := range headers {
				w.Header()[key] = values
			}
			_, _ = io.WriteString(w, body)
		}
	}))
	defer handler.Close()
	const sender = `
use strict;
use warnings;
use Data::Dumper;
use Storable qw(nstore retrieve);
use Digest::HMAC_MD5 qw(hmac_md5_hex);
use LWP::UserAgent;
use Safe;
my ($source, $url, $dir) = @ARGV;
open my $fh, '<', $source or die $!;
my $text = do { local $/; <$fh> };
my ($method) = $text =~ /(sub submit_results \{.*?\n\})\n\n1;/s or die "missing submit_results";
our $PROTOCOL = "2";
our $entry = "";
sub get_results { return $entry eq "" ? [] : [$entry] }
{ package Smokeping; sub do_debuglog {} sub do_log {} }
eval $method; die $@ if $@;
my $local = { cache_dir => $dir, master_url => $url, slave_name => "agent1",
              shared_secret => "fixture-secret", pid_dir => "/sender/pid" };
my $cfg = submit_results($local, {}, undef, {});
die "bootstrap failed" unless $cfg && $cfg->{__last} == 100
 && $cfg->{General}{piddir} eq "/sender/pid"
 && $cfg->{General}{mailpass} eq "fixture-master-secret"
 && $cfg->{General}{fixture} eq "override-value"
 && $cfg->{Probes}{FPing}{binary} eq "/sender/fping"
 && $cfg->{Probes}{FPing}{step} == 42
 && $cfg->{Probes}{Curl}{urlformat} eq "https://%host%/private"
 && $cfg->{Targets}{region}{assigned}{host} eq "assigned.example"
 && $cfg->{Targets}{region}{assigned}{nomasterpoll} eq "no"
 && $cfg->{Targets}{region}{assigned}{alerts}[0] eq "someloss"
 && !defined($cfg->{Targets}{region}{other})
 && !defined($cfg->{Targets}{region}{dynamic})
 && !defined($cfg->{Targets}{region}{multi});
$entry = "/region/assigned\t1700000000\tU:1:0.02:0.01:0.02:U";
$cfg = submit_results($local, $cfg, undef, {}) or die "refresh failed";
die "wrong generation" unless $cfg->{__last} == 101;
$entry = "";
die "same generation should not replace" if submit_results($local, $cfg, undef, {});
die "wrong signature accepted" if submit_results($local, $cfg, undef, {});
die "wrong protocol accepted" if submit_results($local, $cfg, undef, {});
$entry = "/region/assigned\t1700000000\tU:1:0.02:0.01:0.02:U";
die "warning produced config" if submit_results($local, $cfg, undef, {});
die "200 warning was cached" if -e "$dir/data.cache";
die "HTTP failure produced config" if submit_results($local, $cfg, undef, {});
my $cache = retrieve("$dir/data.cache");
die "HTTP failure did not preserve data" unless @$cache == 1 && $cache->[0] eq $entry;
$entry = "";
die "unexpected config on successful retry" if submit_results($local, $cfg, undef, {});
die "successful retry left cache" if -e "$dir/data.cache";
`
	cmd := exec.Command(perl, "-e", sender, "../../SmokePing/lib/Smokeping/Slave.pm", handler.URL, dir)
	cmd.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Perl sender wire fixture: %v: %s", err, output)
	}
	if requests.Load() != 8 {
		t.Fatalf("expected 8 Perl requests, got %d; output=%s", requests.Load(), output)
	}
	cache := filepath.Join(dir, "region", "assigned.agent1.slave_cache")
	cmd = exec.Command(perl, "-MStorable=retrieve", "-MJSON::PP", "-e", `print encode_json(retrieve($ARGV[0]))`, cache)
	output, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Perl master sample cache: %v: %s", err, output)
	}
	var samples [][]string
	if err := json.Unmarshal(output, &samples); err != nil || len(samples) != 2 {
		t.Fatalf("expected one initial update and one replay: %v %s", err, output)
	}
	for _, sample := range samples {
		if strings.Join(sample, "|") != "agent1|1700000000|U:1:0.02:0.01:0.02:U" {
			t.Fatalf("unexpected cached sample: %v", sample)
		}
	}
}
