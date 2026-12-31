package smokeping

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

const perlSenderFixture = `$VAR1 = {
  '__last' => 100,
  'General' => {'concurrentprobes' => 'yes', 'offset' => '20%'},
  'Database' => {'step' => '300', 'pings' => '3', '_table' => [['AVERAGE', '0.5', '1', '100']]},
  'Probes' => {'FPing' => {'binary' => '/remote/unsafe', 'mininterval' => '0.01',
     'step' => '42', 'pings' => '4', 'timeout' => '1.5', 'blazemode' => 'true'}},
  'Targets' => {'probe' => 'FPing', 'region' => {'_order' => 0, 'filtered' => undef,
    'z' => {'host' => '192.0.2.2'}, 'a' => {'host' => '192.0.2.1', 'alerts' => ['loss'],
      '_varlist' => ['host', 'alerts']}}}
};`

func TestDecodePerlSenderConfig(t *testing.T) {
	cfg, err := DecodePerlSenderConfig(perlSenderFixture)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Generation != 100 || cfg.Serial || len(cfg.Assignments) != 2 {
		t.Fatalf("unexpected configuration: %+v", cfg)
	}
	a, b := cfg.Assignments[0], cfg.Assignments[1]
	if a.Path != "region/a" || b.Path != "region/z" || a.Pings != 4 ||
		a.Config.Host != "192.0.2.1" || a.Config.Step != 42 || a.Config.Offset != "20%" ||
		a.Config.MinIntervalMillis != 10 || a.Config.TimeoutMillis == nil ||
		*a.Config.TimeoutMillis != 1500 || !a.Config.BlazeMode {
		t.Fatalf("unexpected assignments: %+v %+v", a, b)
	}
}

func TestDecodePerlSenderConfigDNS(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'DNS'=>{'binary'=>'/remote/dig','step'=>60}},
 'Targets'=>{'probe'=>'DNS','lookup'=>'example.org','pings'=>4,'region'=>{
   'a'=>{'host'=>'192.0.2.1','server'=>'192.0.2.2','timeout'=>'2','require_noerror'=>'1','require_answers'=>'1'},
   'b'=>{'host'=>'192.0.2.3','lookup'=>'other.example','pings'=>5}}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Assignments) != 2 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.DNSLookup != "example.org" || cfg.Assignments[0].Config.DNSServer != "192.0.2.2" ||
		cfg.Assignments[0].Config.DNSTimeout != 2*time.Second || !cfg.Assignments[0].Config.DNSRequireNoError ||
		cfg.Assignments[0].Config.DNSRequireAnswers != 1 || cfg.Assignments[0].Config.Step != 60 ||
		cfg.Assignments[1].Pings != 5 || cfg.Assignments[1].Config.DNSLookup != "other.example" ||
		cfg.Assignments[1].Config.DNSServer != "192.0.2.3" {
		t.Fatalf("unexpected DNS assignments: %+v", cfg.Assignments)
	}
	withForks := strings.Replace(input, "'binary'=>'/remote/dig','step'=>60", "'binary'=>'/remote/dig','step'=>60,'forks'=>2,'timeout'=>1", 1)
	forked, err := DecodePerlSenderConfig(withForks)
	if err != nil || forked.ForkTargetTimeouts["region/a"] != 2*time.Second || len(forked.ForkTargetTimeouts) != 1 {
		t.Fatalf("explicit fork target timeout not preserved: %+v %v", forked.ForkTargetTimeouts, err)
	}
	for _, invalid := range [][2]string{
		{"'lookup'=>'example.org'", "'lookup'=>'-bad'"},
		{"'pings'=>4", "'pings'=>2"},
		{"'timeout'=>'2'", "'timeout'=>'-1'"},
		{"'require_noerror'=>'1'", "'require_noerror'=>'yes'"},
		{"'server'=>'192.0.2.2'", "'server'=>[]"},
		{"'server'=>'192.0.2.2'", "'server'=>'192.0.2.2','transport'=>'dot'"},
		{"'server'=>'192.0.2.2'", "'server'=>'192.0.2.2','endpoint'=>'https://resolver.example/dns-query'"},
		{"'server'=>'192.0.2.2'", "'server'=>'192.0.2.2','tls_server_name'=>'resolver.example'"},
		{"'probe'=>'DNS','lookup'", "'probe'=>'FPing','lookup'"},
	} {
		changed := strings.Replace(input, invalid[0], invalid[1], 1)
		if changed == input {
			t.Fatal("invalid fixture replacement")
		}
		if _, err := DecodePerlSenderConfig(changed); err == nil {
			t.Fatalf("accepted invalid DNS setting %q", invalid[1])
		}
	}
}

func TestDecodePerlSenderConfigForkControls(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'DNS'=>{'binary'=>'/remote/dig','forks'=>5,'timeout'=>5}},
 'Targets'=>{'probe'=>'DNS','dns'=>{'host'=>'192.0.2.1'}}
};`
	for _, value := range []string{
		input,
		strings.Replace(input, ",'forks'=>5", "", 1),
		strings.Replace(input, ",'timeout'=>5", "", 1),
	} {
		cfg, err := DecodePerlSenderConfig(value)
		if err != nil || cfg.ForkControls["DNS"] != (PerlForkControl{Forks: 5, TimeoutSeconds: 5}) {
			t.Fatalf("invalid fork defaults: %+v %v", cfg.ForkControls, err)
		}
	}
	for _, change := range [][2]string{
		{"'forks'=>5", "'forks'=>0"},
		{"'forks'=>5", "'forks'=>65"},
		{"'forks'=>5", "'forks'=>'1.5'"},
		{"'timeout'=>5", "'timeout'=>86401"},
		{"'timeout'=>5", "'timeout'=>'-1'"},
	} {
		if _, err := DecodePerlSenderConfig(strings.Replace(input, change[0], change[1], 1)); err == nil {
			t.Fatalf("accepted invalid fork control %q", change[1])
		}
	}
}

func TestDecodePerlSenderConfigCurlLocalControls(t *testing.T) {
	for _, family := range []string{"Curl", "AnotherCurl"} {
		t.Run(family, func(t *testing.T) {
			input := fmt.Sprintf(`$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>2,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'%s'=>{'binary'=>'/remote/curl','forks'=>2,'timeout'=>70,'extrare'=>'/ /','follow_redirects'=>'yes'}},
 'Targets'=>{'probe'=>'%s','region'=>{'urlformat'=>'http://untrusted.invalid/%%host%%','timeout'=>20,
   'a'=>{'host'=>'127.0.0.1','agent'=>'remote-agent','insecure_ssl'=>'1'}}}
};`, family, family)
			cfg, err := DecodePerlSenderConfig(input)
			if err != nil || len(cfg.Assignments) != 1 || cfg.Assignments[0].Path != "region/a" ||
				cfg.ForkControls[family] != (PerlForkControl{Forks: 2}) || len(cfg.ForkTargetTimeouts) != 0 {
				t.Fatalf("Curl mapping: %+v %v", cfg, err)
			}
			wire, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{"untrusted.invalid", "/remote/curl", "remote-agent"} {
				if strings.Contains(string(wire), secret) {
					t.Fatal("remote local-only Curl setting escaped into assignments")
				}
			}
			for _, change := range [][2]string{
				{"'extrare'=>'/ /'", "'extrare'=>'/secret/'"},
				{"'extrare'=>'/ /'", "'extraargs'=>'-k'"},
				{"'agent'=>'remote-agent'", "'extraargs'=>'--insecure'"},
				{"'timeout'=>20", "'timeout'=>-1"},
				{"'timeout'=>20", "'timeout'=>'+1'"},
				{"'insecure_ssl'=>'1'", "'insecure_ssl'=>[]"},
				{"'urlformat'=>'http://untrusted.invalid/%host%'", "'urlformat'=>'--insecure'"},
			} {
				if _, err := DecodePerlSenderConfig(strings.Replace(input, change[0], change[1], 1)); err == nil {
					t.Fatalf("accepted unsupported Curl setting %q", change[1])
				}
			}
			unsupported := "'expect'=>'value'"
			if family == "Curl" {
				unsupported = "'write_out'=>'time_total'"
			}
			if _, err := DecodePerlSenderConfig(strings.Replace(input, "'agent'=>'remote-agent'", unsupported, 1)); err == nil {
				t.Fatal("accepted setting from the other Curl family")
			}
			if family == "AnotherCurl" {
				if _, err := DecodePerlSenderConfig(strings.Replace(input, "'agent'=>'remote-agent'", "'write_out'=>'unsupported'", 1)); err == nil {
					t.Fatal("accepted unsupported Curl timing selector")
				}
			}
		})
	}
}

func TestDecodePerlSenderConfigQstat(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>2,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'Qstat'=>{'binary'=>'/remote/qstat','forks'=>2,'game'=>'q3s','port'=>27970,
   'timeout'=>7,'mininterval'=>0.5,'sourceaddress'=>'127.0.0.1','sourceport'=>'1234-1236'}},
 'Targets'=>{'probe'=>'Qstat','region'=>{'pings'=>3,'a'=>{'host'=>'127.0.0.1'}}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil || len(cfg.Assignments) != 1 || cfg.Assignments[0].Pings != 3 ||
		cfg.ForkControls["Qstat"] != (PerlForkControl{Forks: 2, TimeoutSeconds: 7}) {
		t.Fatalf("Qstat mapping: %+v %v", cfg, err)
	}
	options := cfg.Assignments[0].Config.Qstat
	if options == nil || options.Game != "q3s" || options.Port != "27970" || options.Timeout != "7" ||
		options.SourceAddress != "127.0.0.1" || options.SourcePort != "1234-1236" {
		t.Fatalf("Qstat options: %+v", options)
	}
	wire, err := json.Marshal(cfg)
	if err != nil || strings.Contains(string(wire), "/remote/qstat") {
		t.Fatalf("remote binary escaped into assignments: %v", err)
	}
	for _, change := range [][2]string{
		{"'game'=>'q3s'", "'game'=>'-bad'"},
		{"'sourceport'=>'1234-1236'", "'sourceport'=>'1236-1234'"},
		{"'timeout'=>7", "'timeout'=>86401"},
		{"'mininterval'=>0.5", "'mininterval'=>'-1'"},
		{"'pings'=>3", "'port'=>1234"},
		{"'game'=>'q3s'", "'extraargs'=>'-unsafe'"},
	} {
		if _, err := DecodePerlSenderConfig(strings.Replace(input, change[0], change[1], 1)); err == nil {
			t.Fatalf("accepted invalid Qstat setting %q", change[1])
		}
	}
}

func TestDecodePerlSenderConfigSipSak(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>2,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'SipSak'=>{'binary'=>'/remote/sipsak','forks'=>2,'timeout'=>5,'sipsak_timeout'=>2}},
 'Targets'=>{'probe'=>'SipSak','region'=>{'user'=>'alice','port'=>5060,'keep_second'=>'yes',
   'a'=>{'host'=>'127.0.0.1'},'b'=>{'host'=>'127.0.0.2','sipsak_timeout'=>1.5,'pings'=>3}}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil || len(cfg.Assignments) != 2 || cfg.ForkControls["SipSak"] != (PerlForkControl{Forks: 2, TimeoutSeconds: 5}) {
		t.Fatalf("SipSak mapping: %+v %v", cfg, err)
	}
	a, b := cfg.Assignments[0], cfg.Assignments[1]
	if a.Config.SipSak == nil || b.Config.SipSak == nil || a.Config.SipSak.User != "alice" ||
		a.Config.SipSak.Port != 5060 || !a.Config.SipSak.KeepSecond || a.Config.SipSak.Timeout != 2*time.Second ||
		b.Config.SipSak.Timeout != 1500*time.Millisecond || b.Pings != 3 {
		t.Fatalf("SipSak inheritance: %+v %+v", a, b)
	}
	wire, err := json.Marshal(cfg)
	if err != nil || strings.Contains(string(wire), "/remote/sipsak") {
		t.Fatalf("remote binary escaped into assignments: %v", err)
	}
	for _, change := range [][2]string{
		{"'user'=>'alice'", "'user'=>'-invalid user'"},
		{"'port'=>5060", "'port'=>65536"},
		{"'keep_second'=>'yes'", "'keep_second'=>'maybe'"},
		{"'sipsak_timeout'=>1.5", "'sipsak_timeout'=>0"},
		{"'user'=>'alice'", "'params'=>'--password=secret'"},
		{"'forks'=>2", "'forks'=>65"},
	} {
		if _, err := DecodePerlSenderConfig(strings.Replace(input, change[0], change[1], 1)); err == nil {
			t.Fatalf("accepted invalid SipSak setting %q", change[1])
		}
	}
}

func TestDecodePerlSenderConfigIRTT(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'IRTT'=>{'binary'=>'/remote/irtt','forks'=>2,'timeout'=>5,'interval'=>1,
   'metric'=>'rtt','tmpdir'=>'/tmp/smokeping-irtt','readfrompollinterval'=>5}},
 'Targets'=>{'probe'=>'IRTT','region'=>{'dscp'=>'0x2e','length'=>100,'fill'=>'rand',
   'a'=>{'host'=>'127.0.0.1'},'b'=>{'host'=>'127.0.0.2','metric'=>'send','interval'=>0.25}}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil || len(cfg.Assignments) != 2 || cfg.ForkControls["IRTT"] != (PerlForkControl{Forks: 2, TimeoutSeconds: 5}) {
		t.Fatalf("IRTT mapping: %+v %v", cfg, err)
	}
	a, b := cfg.Assignments[0].Config.IRTT, cfg.Assignments[1].Config.IRTT
	if a == nil || b == nil || a.Metric != "rtt" || a.SampleInterval != time.Second ||
		a.DSCP != "0x2e" || a.Length != 100 || a.Fill != "rand" ||
		b.Metric != "send" || b.SampleInterval != 250*time.Millisecond {
		t.Fatalf("IRTT inheritance: %+v %+v", a, b)
	}
	wire, err := json.Marshal(cfg)
	if err != nil || strings.Contains(string(wire), "/remote/irtt") {
		t.Fatalf("remote binary escaped into assignments: %v", err)
	}
	for _, change := range [][2]string{
		{"'tmpdir'=>'/tmp/smokeping-irtt'", "'tmpdir'=>'/remote/other'"},
		{"'readfrompollinterval'=>5", "'readfrompollinterval'=>1"},
		{"'metric'=>'send'", "'readfrom'=>'shared'"},
		{"'metric'=>'send'", "'writeto'=>'shared'"},
		{"'metric'=>'send'", "'hmac'=>'secret'"},
		{"'interval'=>0.25", "'interval'=>0"},
		{"'dscp'=>'0x2e'", "'dscp'=>256"},
		{"'fill'=>'rand'", "'extraargs'=>'--unsafe'"},
	} {
		if _, err := DecodePerlSenderConfig(strings.Replace(input, change[0], change[1], 1)); err == nil {
			t.Fatalf("accepted invalid or unsupported IRTT setting %q", change[1])
		}
	}
}

func TestDecodePerlSenderConfigEchoPing(t *testing.T) {
	for _, family := range []string{"EchoPing", "EchoPingChargen", "EchoPingDiscard", "EchoPingSmtp"} {
		t.Run(family, func(t *testing.T) {
			input := fmt.Sprintf(`$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'%s'=>{'binary'=>'/remote/echo','forks'=>2,'timeout'=>1.25,'waittime'=>0.1}},
 'Targets'=>{'probe'=>'%s','region'=>{'priority'=>2,
   'a'=>{'host'=>'127.0.0.1'},'b'=>{'host'=>'127.0.0.2','timeout'=>2.5}}}
};`, family, family)
			cfg, err := DecodePerlSenderConfig(input)
			if err != nil || len(cfg.Assignments) != 2 || cfg.ForkControls[family] != (PerlForkControl{Forks: 2, Timeout: 1250 * time.Millisecond}) ||
				cfg.ForkTargetTimeouts["region/a"] != 1250*time.Millisecond || cfg.ForkTargetTimeouts["region/b"] != 2500*time.Millisecond {
				t.Fatalf("EchoPing mapping: %+v %v", cfg, err)
			}
			a, b := cfg.Assignments[0].Config.EchoPing, cfg.Assignments[1].Config.EchoPing
			if a == nil || b == nil || a.Timeout != "1.25" || a.WaitTime != "0.1" || a.Priority != "2" || b.Timeout != "2.5" {
				t.Fatalf("EchoPing inheritance: %+v %+v", a, b)
			}
			wire, err := json.Marshal(cfg)
			if err != nil || strings.Contains(string(wire), "/remote/echo") {
				t.Fatalf("remote binary escaped into assignments: %v", err)
			}
			for _, change := range [][2]string{
				{"'priority'=>2", "'extraopts'=>'-unsafe'"},
				{"'timeout'=>1.25", "'timeout'=>300.1"},
				{"'timeout'=>2.5", "'timeout'=>0.0000000001"},
				{"'waittime'=>0.1", "'waittime'=>'-1'"},
			} {
				if _, err := DecodePerlSenderConfig(strings.Replace(input, change[0], change[1], 1)); err == nil {
					t.Fatalf("accepted invalid EchoPing setting %q", change[1])
				}
			}
		})
	}
}

func TestDecodePerlSenderConfigWebProxyFilter(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'WebProxyFilter'=>{'forks'=>2,'timeout'=>2,'deny_re'=>'BLOCKED',
   'min_interval'=>0.1,'useragent'=>'fixture-agent','maxsize'=>1000}},
 'Targets'=>{'probe'=>'WebProxyFilter','region'=>{'more_hosts'=>'127.0.0.2',
   'a'=>{'host'=>'127.0.0.1'},'b'=>{'host'=>'127.0.0.3','timeout'=>3,'deny_re'=>'DENIED'}}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil || len(cfg.Assignments) != 2 || cfg.ForkControls["WebProxyFilter"] != (PerlForkControl{Forks: 2, TimeoutSeconds: 2}) ||
		cfg.ForkTargetTimeouts["region/a"] != 2*time.Second || cfg.ForkTargetTimeouts["region/b"] != 3*time.Second {
		t.Fatalf("WebProxyFilter mapping: %+v %v", cfg, err)
	}
	a, b := cfg.Assignments[0].Config.WebProxyFilter, cfg.Assignments[1].Config.WebProxyFilter
	if a == nil || b == nil || a.DenyREText != "BLOCKED" || a.Timeout != 2*time.Second ||
		a.MinInterval != 100*time.Millisecond || a.UserAgent != "fixture-agent" || a.MaxSize != 1000 ||
		len(a.MoreHosts) != 1 || a.MoreHosts[0] != "127.0.0.2" || b.DenyREText != "DENIED" || b.Timeout != 3*time.Second {
		t.Fatalf("WebProxyFilter inheritance: %+v %+v", a, b)
	}
	for _, change := range [][2]string{
		{"'deny_re'=>'BLOCKED'", "'deny_re'=>'(?=unsupported)'"},
		{"'maxsize'=>1000", "'maxsize'=>0"},
		{"'timeout'=>3", "'timeout'=>0"},
		{"'more_hosts'=>'127.0.0.2'", "'more_hosts'=>'http://unsafe/'"},
		{"'forks'=>2", "'binary'=>'/remote/unsafe'"},
		{"'deny_re'=>'DENIED'", "'extraargs'=>'unsafe'"},
	} {
		if _, err := DecodePerlSenderConfig(strings.Replace(input, change[0], change[1], 1)); err == nil {
			t.Fatalf("accepted invalid WebProxyFilter setting %q", change[1])
		}
	}
}

func TestDecodePerlSenderConfigLocalEchoPing(t *testing.T) {
	for _, family := range []string{"EchoPingHttp", "EchoPingHttps", "EchoPingIcp"} {
		t.Run(family, func(t *testing.T) {
			input := fmt.Sprintf(`$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'%s'=>{'binary'=>'/remote/echo','forks'=>2,'timeout'=>1.25,'url'=>'http://remote.invalid/private'}},
 'Targets'=>{'probe'=>'%s','region'=>{'a'=>{'host'=>'127.0.0.1','timeout'=>2.5,'url'=>'/remote-private'}}}
};`, family, family)
			cfg, err := DecodePerlSenderConfig(input)
			if err != nil || len(cfg.Assignments) != 1 || cfg.Assignments[0].Config.EchoPing != nil ||
				cfg.ForkControls[family] != (PerlForkControl{Forks: 2}) || len(cfg.ForkTargetTimeouts) != 0 {
				t.Fatalf("local EchoPing mapping: %+v %v", cfg, err)
			}
			wire, err := json.Marshal(cfg)
			if err != nil || strings.Contains(string(wire), "remote") {
				t.Fatalf("receiver request settings escaped: %s (%v)", wire, err)
			}
			for _, change := range [][2]string{
				{"'timeout'=>1.25", "'timeout'=>301"},
				{"'timeout'=>2.5", "'timeout'=>'-1'"},
				{"'url'=>'/remote-private'", "'extraopts'=>'-unsafe'"},
				{"'forks'=>2", "'forks'=>65"},
			} {
				if _, err := DecodePerlSenderConfig(strings.Replace(input, change[0], change[1], 1)); err == nil {
					t.Fatalf("accepted invalid %s setting %q", family, change[1])
				}
			}
		})
	}
}

func TestDecodePerlSenderConfigLocalEchoPlugin(t *testing.T) {
	for _, tc := range []struct{ family, request string }{
		{"EchoPingPlugin", "'plugin'=>'remote-plugin'"},
		{"EchoPingDNS", "'dns_request'=>'remote.example','dns_type'=>'AAAA','dns_tcp'=>'yes'"},
		{"EchoPingLDAP", "'ldap_request'=>'remote-filter','ldap_base'=>'remote-base','ldap_scope'=>'sub'"},
		{"EchoPingWhois", "'whois_request'=>'remote.example'"},
	} {
		t.Run(tc.family, func(t *testing.T) {
			input := fmt.Sprintf(`$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'%s'=>{'binary'=>'/remote/echo','forks'=>2,'timeout'=>1.25}},
 'Targets'=>{'probe'=>'%s','site'=>{'host'=>'127.0.0.1',%s}}
};`, tc.family, tc.family, tc.request)
			cfg, err := DecodePerlSenderConfig(input)
			if err != nil || len(cfg.Assignments) != 1 || cfg.Assignments[0].Config.EchoPing != nil ||
				cfg.ForkControls[tc.family] != (PerlForkControl{Forks: 2}) || len(cfg.ForkTargetTimeouts) != 0 {
				t.Fatalf("local EchoPing plugin mapping: %+v %v", cfg, err)
			}
			wire, err := json.Marshal(cfg)
			if err != nil || strings.Contains(string(wire), "remote") {
				t.Fatalf("receiver plugin settings escaped: %s (%v)", wire, err)
			}
			for _, change := range [][2]string{
				{tc.request, "'pluginargs'=>'-unsafe'"},
				{"'timeout'=>1.25", "'timeout'=>301"},
				{tc.request, "'url'=>'/wrong-family'"},
			} {
				if _, err := DecodePerlSenderConfig(strings.Replace(input, change[0], change[1], 1)); err == nil {
					t.Fatalf("accepted invalid %s setting %q", tc.family, change[1])
				}
			}
		})
	}
}

func TestDecodePerlSenderConfigSendEmail(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'SendEmail'=>{'forks'=>2,'timeout'=>5,'from'=>'sender@example.test','to'=>'recipient@example.test',
   'subject'=>'Fixture message','bodysize'=>64,'port'=>25}},
 'Targets'=>{'probe'=>'SendEmail','region'=>{'a'=>{'host'=>'127.0.0.1'},'b'=>{'host'=>'127.0.0.2','port'=>2525}}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil || len(cfg.Assignments) != 2 || cfg.ForkControls["SendEmail"] != (PerlForkControl{Forks: 2, TimeoutSeconds: 5}) {
		t.Fatalf("SendEmail mapping: %+v %v", cfg, err)
	}
	a, b := cfg.Assignments[0].Config.SendEmail, cfg.Assignments[1].Config.SendEmail
	if a == nil || b == nil || a.Port != 25 || b.Port != 2525 || a.Options.From != "sender@example.test" ||
		a.Options.To != "recipient@example.test" || a.Options.Subject != "Fixture message" || a.Options.BodySize != 64 {
		t.Fatalf("SendEmail inheritance: %+v %+v", a, b)
	}
	for _, change := range [][2]string{
		{"'from'=>'sender@example.test'", "'from'=>'not-an-address'"},
		{"'to'=>'recipient@example.test'", "'to'=>'recipient@example.test\\nBcc: other@example.test'"},
		{"'bodysize'=>64", "'bodysize'=>1048577"},
		{"'port'=>2525", "'port'=>65536"},
		{"'subject'=>'Fixture message'", "'password'=>'secret'"},
		{"'forks'=>2", "'binary'=>'/remote/unsafe'"},
	} {
		if _, err := DecodePerlSenderConfig(strings.Replace(input, change[0], change[1], 1)); err == nil {
			t.Fatalf("accepted invalid SendEmail setting %q", change[1])
		}
	}
}

func TestDecodePerlNetworkForkDefaultsAndOverrides(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'AnotherDNS'=>{'forks'=>2,'timeout'=>5,'port'=>5353,'recordtype'=>'AAAA'},
            'AnotherSSH'=>{'forks'=>3,'timeout'=>7,'port'=>2222}},
 'Targets'=>{'probe'=>'AnotherDNS','parent'=>{'host'=>'127.0.0.1','timeout'=>3,
    'child'=>{'probe'=>'AnotherSSH','host'=>'127.0.0.1','timeout'=>4}},
    'default'=>{'host'=>'127.0.0.1'}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Assignments) != 3 {
		t.Fatalf("unexpected assignments: %+v", cfg.Assignments)
	}
	dnsDefault, dnsParent, sshChild := cfg.Assignments[0], cfg.Assignments[1], cfg.Assignments[2]
	if dnsDefault.Path != "default" || dnsDefault.Config.AnotherDNS.Timeout != 5*time.Second ||
		dnsDefault.Config.AnotherDNS.Port != 5353 ||
		dnsParent.Path != "parent" || dnsParent.Config.AnotherDNS.Timeout != 3*time.Second ||
		sshChild.Path != "parent/child" || sshChild.Config.AnotherSSH.Timeout != 4*time.Second ||
		sshChild.Config.AnotherSSH.Port != 2222 ||
		cfg.ForkTargetTimeouts["default"] != 5*time.Second ||
		cfg.ForkTargetTimeouts["parent"] != 3*time.Second ||
		cfg.ForkTargetTimeouts["parent/child"] != 4*time.Second {
		t.Fatalf("incorrect defaults or inherited overrides: %+v, %+v", cfg.Assignments, cfg.ForkTargetTimeouts)
	}
}

func TestDecodePerlSenderConfigFPing6(t *testing.T) {
	input := strings.Replace(perlSenderFixture, "'Probes' => {'FPing' =>", "'Probes' => {'FPing6' => {'binary' => '/remote/fping6', 'step' => '60'}, 'FPing' =>", 1)
	input = strings.Replace(input, "'z' => {'host' => '192.0.2.2'}", "'v6' => {'probe' => 'FPing6', 'host' => '2001:db8::1'}, 'z' => {'host' => '192.0.2.2'}", 1)
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Assignments) != 3 || cfg.Assignments[1].Path != "region/v6" ||
		cfg.Assignments[1].Config.Probe != "FPing6" || cfg.Assignments[1].Config.Protocol != "6" ||
		cfg.Assignments[1].Config.Host != "2001:db8::1" || cfg.Assignments[1].Config.Step != 60 ||
		cfg.Assignments[1].Pings != 3 {
		t.Fatalf("unexpected mixed-probe assignment: %+v", cfg.Assignments)
	}
}

func TestDecodePerlSenderConfigRemoteAndNFS(t *testing.T) {
	input := strings.Replace(perlSenderFixture, "'Probes' => {'FPing' =>", `'Probes' => {
		'RemoteFPing' => {'binary' => '/remote/shell', 'rhost' => 'remote-shell.example',
			'rbinary' => '/remote/fping', 'ruser' => 'remote-user', 'rport' => '2222', 'step' => '20'},
		'NFSping' => {'binary' => '/remote/nfs', 'tcp' => 'true', 'timeout' => '1.5'},
		'FPing' =>`, 1)
	input = strings.Replace(input, "'z' => {'host' => '192.0.2.2'}",
		"'remote' => {'probe' => 'RemoteFPing', 'host' => 'remote-target.example'}, 'nfs' => {'probe' => 'NFSping', 'host' => 'nfs.example'}, 'z' => {'host' => '192.0.2.2'}", 1)
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Assignments) != 4 || cfg.Assignments[1].Config.Probe != "NFSping" ||
		!cfg.Assignments[1].Config.NFSTCP || cfg.Assignments[1].Config.TimeoutMillis == nil ||
		*cfg.Assignments[1].Config.TimeoutMillis != 1500 || cfg.Assignments[2].Config.Probe != "RemoteFPing" ||
		cfg.Assignments[2].Config.Step != 20 {
		t.Fatalf("unexpected RemoteFPing/NFSping mapping: %+v", cfg.Assignments)
	}
	wire, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, localOnly := range []string{"remote-shell.example", "/remote/fping", "remote-user", "2222", "/remote/nfs"} {
		if strings.Contains(string(wire), localOnly) {
			t.Fatal("remote executable or shell setting escaped into assignments")
		}
	}
	for _, invalid := range []string{
		strings.Replace(input, "'tcp' => 'true'", "'protocol' => '6'", 1),
		strings.Replace(input, "'rhost' => 'remote-shell.example'", "'rhost' => []", 1),
		strings.Replace(input, "'rhost' => 'remote-shell.example'", "'usestdout' => 'true'", 1),
	} {
		if _, err := DecodePerlSenderConfig(invalid); err == nil {
			t.Fatal("accepted invalid RemoteFPing or NFSping setting")
		}
	}
}

func TestDecodePerlSenderConfigAnotherDNS(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'AnotherDNS'=>{'step'=>60}},
 'Targets'=>{'probe'=>'AnotherDNS','lookup'=>'example.org','pings'=>4,'region'=>{
   'a'=>{'host'=>'127.0.0.1','port'=>5353,'recordtype'=>'AAAA','mininterval'=>0,'timeout'=>2,'require_noerror'=>1},
   'b'=>{'host'=>'127.0.0.2','lookup'=>'other.example','pings'=>5}}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Assignments) != 2 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.AnotherDNS == nil || cfg.Assignments[0].Config.AnotherDNS.Lookup != "example.org" ||
		cfg.Assignments[0].Config.AnotherDNS.Port != 5353 || cfg.Assignments[0].Config.AnotherDNS.Timeout != 2*time.Second ||
		cfg.Assignments[0].Config.AnotherDNS.MinInterval != 0 || !cfg.Assignments[0].Config.AnotherDNS.RequireNoError ||
		cfg.Assignments[1].Pings != 5 || cfg.Assignments[1].Config.AnotherDNS.Lookup != "other.example" {
		t.Fatalf("unexpected AnotherDNS assignments: %+v", cfg.Assignments)
	}
	for _, invalid := range [][2]string{
		{"'port'=>5353", "'port'=>0"},
		{"'recordtype'=>'AAAA'", "'recordtype'=>'unknown'"},
		{"'mininterval'=>0", "'protocol'=>'tcp'"},
		{"'lookup'=>'example.org'", "'server'=>'resolver.example'"},
		{"'require_noerror'=>1", "'expect_text'=>'unsafe'"},
	} {
		changed := strings.Replace(input, invalid[0], invalid[1], 1)
		if changed == input {
			t.Fatal("invalid fixture replacement")
		}
		if _, err := DecodePerlSenderConfig(changed); err == nil {
			t.Fatalf("accepted invalid AnotherDNS setting %q", invalid[1])
		}
	}
}

func TestDecodePerlSenderConfigAnotherSSH(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'AnotherSSH'=>{'step'=>60}},
 'Targets'=>{'probe'=>'AnotherSSH','pings'=>4,'region'=>{
   'a'=>{'host'=>'127.0.0.1','port'=>2222,'greeting'=>'SSH-fixture','interval'=>'connect','mininterval'=>0,'timeout'=>2},
   'b'=>{'host'=>'127.0.0.2','pings'=>5}}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Assignments) != 2 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.AnotherSSH == nil || cfg.Assignments[0].Config.AnotherSSH.Port != 2222 ||
		cfg.Assignments[0].Config.AnotherSSH.Greeting != "SSH-fixture" || cfg.Assignments[0].Config.AnotherSSH.Interval != "connect" ||
		cfg.Assignments[0].Config.AnotherSSH.Timeout != 2*time.Second || cfg.Assignments[1].Pings != 5 {
		t.Fatalf("unexpected AnotherSSH assignments: %+v", cfg.Assignments)
	}
	for _, invalid := range [][2]string{
		{"'port'=>2222", "'port'=>0"},
		{"'interval'=>'connect'", "'interval'=>'invalid'"},
		{"'mininterval'=>0", "'mininterval'=>-1"},
		{"'greeting'=>'SSH-fixture'", "'lookup'=>'invalid.example'"},
		{"'step'=>60", "'binary'=>'/remote/unsafe'"},
	} {
		changed := strings.Replace(input, invalid[0], invalid[1], 1)
		if changed == input {
			t.Fatal("invalid fixture replacement")
		}
		if _, err := DecodePerlSenderConfig(changed); err == nil {
			t.Fatalf("accepted invalid AnotherSSH setting %q", invalid[1])
		}
	}
}

func TestDecodePerlSenderConfigTCPPing(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'TCPPing'=>{'binary'=>'/remote/tcpping','step'=>60}},
 'Targets'=>{'probe'=>'TCPPing','pings'=>4,'port'=>443,'region'=>{
   'a'=>{'host'=>'127.0.0.1'},'b'=>{'host'=>'127.0.0.2','pings'=>5,'port'=>80}}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Assignments) != 2 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.TCPPort != 443 || cfg.Assignments[0].Config.Step != 60 ||
		cfg.Assignments[1].Pings != 5 || cfg.Assignments[1].Config.TCPPort != 80 {
		t.Fatalf("unexpected TCPPing assignments: %+v", cfg.Assignments)
	}
	for _, invalid := range [][2]string{
		{"'port'=>443", "'port'=>65536"},
		{"'pings'=>4", "'pings'=>2"},
		{"'port'=>443", "'timeout'=>2"},
		{"'binary'=>'/remote/tcpping'", "'binary'=>[]"},
	} {
		changed := strings.Replace(input, invalid[0], invalid[1], 1)
		if changed == input {
			t.Fatal("invalid fixture replacement")
		}
		if _, err := DecodePerlSenderConfig(changed); err == nil {
			t.Fatalf("accepted invalid TCPPing setting %q", invalid[1])
		}
	}
}

func TestDecodePerlSenderConfigTraceroutePing(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'TraceroutePing'=>{'binary'=>'/remote/traceroute','binaryv6'=>'/remote/traceroute6','step'=>60}},
 'Targets'=>{'probe'=>'TraceroutePing','pings'=>4,'desthost'=>'203.0.113.8','minttl'=>5,'maxttl'=>12,'wait'=>0.5,'region'=>{
   'a'=>{'host'=>'192.0.2.1'},'b'=>{'host'=>'192.0.2.2','pings'=>5,'desthost'=>'203.0.113.9'}}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Assignments) != 2 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.TraceroutePing == nil || cfg.Assignments[0].Config.TraceroutePing.DestHost != "203.0.113.8" ||
		cfg.Assignments[0].Config.TraceroutePing.MinTTL != 5 || cfg.Assignments[0].Config.TraceroutePing.MaxTTL != 12 ||
		cfg.Assignments[0].Config.TraceroutePing.Wait != 0.5 || cfg.Assignments[1].Pings != 5 ||
		cfg.Assignments[1].Config.TraceroutePing.DestHost != "203.0.113.9" {
		t.Fatalf("unexpected TraceroutePing assignments: %+v", cfg.Assignments)
	}
	for _, invalid := range [][2]string{
		{"'minttl'=>5", "'minttl'=>13"},
		{"'desthost'=>'203.0.113.8'", "'desthost'=>'example.org'"},
		{"'wait'=>0.5", "'wait'=>0"},
		{"'binaryv6'=>'/remote/traceroute6'", "'binaryv6'=>[]"},
		{"'wait'=>0.5", "'port'=>80"},
	} {
		changed := strings.Replace(input, invalid[0], invalid[1], 1)
		if changed == input {
			t.Fatal("invalid fixture replacement")
		}
		if _, err := DecodePerlSenderConfig(changed); err == nil {
			t.Fatalf("accepted invalid TraceroutePing setting %q", invalid[1])
		}
	}
}

func TestDecodePerlSenderConfigSSH(t *testing.T) {
	input := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'SSH'=>{'binary'=>'/remote/keyscan','step'=>60}},
 'Targets'=>{'probe'=>'SSH','pings'=>4,'port'=>2222,'keytype'=>'ed25519','ssh_af'=>4,'region'=>{
   'a'=>{'host'=>'192.0.2.1'},'b'=>{'host'=>'192.0.2.2','pings'=>5,'port'=>22}}}
};`
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Assignments) != 2 || cfg.Assignments[0].Pings != 4 ||
		cfg.Assignments[0].Config.SSH == nil || cfg.Assignments[0].Config.SSH.Port != 2222 ||
		cfg.Assignments[0].Config.SSH.KeyType != "ed25519" || cfg.Assignments[0].Config.SSH.AddressFamily != "4" ||
		cfg.Assignments[1].Pings != 5 || cfg.Assignments[1].Config.SSH.Port != 22 {
		t.Fatalf("unexpected SSH assignments: %+v", cfg.Assignments)
	}
	withForks := strings.Replace(input, "'step'=>60", "'step'=>60,'forks'=>2,'timeout'=>1", 1)
	forked, err := DecodePerlSenderConfig(withForks)
	if err != nil || forked.ForkControls["SSH"] != (PerlForkControl{Forks: 2, TimeoutSeconds: 1}) {
		t.Fatalf("SSH fork settings: %+v %v", forked.ForkControls, err)
	}
	for _, invalid := range [][2]string{
		{"'port'=>2222", "'port'=>0"},
		{"'keytype'=>'ed25519'", "'keytype'=>'invalid'"},
		{"'ssh_af'=>4", "'ssh_af'=>7"},
		{"'step'=>60", "'init_host'=>'127.0.0.1;bad'"},
		{"'step'=>60", "'init_host'=>'-bad'"},
		{"'step'=>60", "'init_host'=>[]"},
		{"'port'=>2222", "'timeout'=>2"},
	} {
		changed := strings.Replace(input, invalid[0], invalid[1], 1)
		if changed == input {
			t.Fatal("invalid fixture replacement")
		}
		if _, err := DecodePerlSenderConfig(changed); err == nil {
			t.Fatalf("accepted invalid or unsupported SSH setting %q", invalid[1])
		}
	}
}

func TestDecodePerlSenderConfigTargetLimit(t *testing.T) {
	var targets strings.Builder
	for i := 0; i < 1001; i++ {
		fmt.Fprintf(&targets, "'host%d' => {'host' => '192.0.2.1'},", i)
	}
	input := `$VAR1 = {'__last'=>1,'General'=>{},'Database'=>{'step'=>300,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},` +
		`'Probes'=>{'FPing'=>{}},'Targets'=>{'probe'=>'FPing',` + targets.String() + `}};`
	if _, err := DecodePerlSenderConfig(input); err == nil {
		t.Fatal("accepted more than 1000 targets")
	}
}

func TestDecodePerlSenderConfigRejectsUnsupported(t *testing.T) {
	for name, replace := range map[string][2]string{
		"generation":            {"'__last' => 100", "'__last' => 0"},
		"generation overflow":   {"'__last' => 100", "'__last' => 9223372036854775808"},
		"missing section":       {"'Database' =>", "'NotDatabase' =>"},
		"unknown section":       {"'__last' => 100", "'__last' => 100, 'Other' => {}"},
		"invalid mode":          {"'concurrentprobes' => 'yes'", "'concurrentprobes' => 'maybe'"},
		"unsafe step":           {"'step' => '300'", "'step' => '300\nbinary = bad'"},
		"invalid probe timeout": {"'timeout' => '1.5'", "'timeout' => '-1'"},
		"invalid archive":       {"'AVERAGE', '0.5', '1', '100'", "'AVERAGE', '2', '1', '100'"},
		"missing archive":       {"'_table' => [['AVERAGE', '0.5', '1', '100']]", "'_table' => []"},
		"unsupported probe opt": {"'blazemode' => 'true'", "'extra' => 'true'"},
		"unsupported target":    {"'host' => '192.0.2.1'", "'probe' => 'Curl', 'host' => '192.0.2.1'"},
		"unknown target field":  {"'host' => '192.0.2.1'", "'host' => '192.0.2.1', 'timeout' => '1'"},
		"hidden assigned node":  {"'alerts' => ['loss']", "'alerts' => {'host' => '192.0.2.4'}"},
		"unsafe host":           {"'192.0.2.1'", "'-oDanger'"},
		"multihost":             {"'192.0.2.1'", "'/a /b'"},
		"dynamic host":          {"'192.0.2.1'", "'DYNAMIC'"},
		"unsafe path":           {"'region' =>", "'..' =>"},
		"empty targets":         {"'region' => {", "'region' => undef, 'ignored' => {"},
	} {
		t.Run(name, func(t *testing.T) {
			input := strings.Replace(perlSenderFixture, replace[0], replace[1], 1)
			if input == perlSenderFixture {
				t.Fatal("invalid fixture replacement")
			}
			if name == "empty targets" {
				input = strings.Replace(input, "'z' => {'host' => '192.0.2.2'}", "'z' => undef", 1)
				input = strings.Replace(input, "'a' => {'host' => '192.0.2.1', 'alerts' => ['loss'],\n      '_varlist' => ['host', 'alerts']}", "'a' => undef", 1)
			}
			if _, err := DecodePerlSenderConfig(input); err == nil {
				t.Fatal("invalid or unsupported configuration accepted")
			}
		})
	}
}

func TestDecodePerlSenderConfigSerial(t *testing.T) {
	input := strings.Replace(perlSenderFixture, "'concurrentprobes' => 'yes'", "'concurrentprobes' => 'no'", 1)
	cfg, err := DecodePerlSenderConfig(input)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Serial || cfg.Assignments[0].Config.Step != 300 || cfg.Assignments[0].Config.Offset != "20%" {
		t.Fatalf("serial scheduling was not preserved: %+v", cfg)
	}
}
