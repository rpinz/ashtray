package smokeping

import (
	"strings"
	"testing"
)

func TestRemoteFPingConfig(t *testing.T) {
	input := strings.ReplaceAll(minimalConfig, "FPing", "RemoteFPing")
	input = strings.Replace(input, "binary = /usr/bin/fping", "binary = /usr/bin/ssh\nrbinary = /usr/bin/fping\nrhost = probe.example.net\nruser = operator\nrport = 2222\nblazemode = true", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	probe := cfg.Probes["RemoteFPing"]
	if probe.RemoteBinary != "/usr/bin/fping" || probe.RemoteHost != "probe.example.net" ||
		probe.RemoteUser != "operator" || probe.RemotePort != 2222 || !probe.BlazeMode {
		t.Fatalf("remote probe: %+v", probe)
	}
	for _, invalid := range []string{
		strings.Replace(input, "rbinary = /usr/bin/fping\n", "", 1),
		strings.Replace(input, "rhost = probe.example.net\n", "", 1),
		strings.Replace(input, "/usr/bin/fping", "/usr/bin/fping;id", 1),
		strings.Replace(input, "probe.example.net", "probe.example.net;id", 1),
		strings.Replace(input, "router.example.net", "router.example.net;id", 1),
		strings.Replace(input, "ruser = operator", "ruser = -oProxyCommand=id", 1),
		strings.Replace(input, "rport = 2222", "rport = 65536", 1),
		strings.Replace(input, "blazemode = true", "interface = lo", 1),
		strings.Replace(input, "host = router.example.net", "host = router.example.net\npings = 4", 1),
	} {
		if _, err := Parse(strings.NewReader(invalid)); err == nil {
			t.Fatalf("accepted unsafe or unsupported RemoteFPing config:\n%s", invalid)
		}
	}
}
