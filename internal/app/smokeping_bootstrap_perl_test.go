package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlSenderBootstrapUsesLocalControls(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "local.conf")
	local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /bin/true
process_timeout = 2
*** Targets ***
probe = FPing
+ local
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}

	remote := `$VAR1 = {
 '__last' => 100, 'General' => {'concurrentprobes' => 'yes'},
 'Database' => {'step' => '300', 'pings' => '3', '_table' => [['AVERAGE', '0.5', '1', '100']]},
 'Probes' => {'FPing' => {'binary' => '/remote/unsafe', 'step' => '42'}},
 'Targets' => {'probe' => 'FPing', 'region' => {'router' => {'host' => '192.0.2.1'}}}
};`
	decoded, err := smokeping.DecodePerlSenderConfig(remote)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", decoded)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Generation != 100 || len(cfg.Probes) != 1 || cfg.Probes[0].Command != "/bin/true" ||
		cfg.Probes[0].Hosts[0] != "192.0.2.1" || cfg.Probes[0].Interval != 42*time.Second || cfg.Probes[0].ProcessTimeout != 2*time.Second ||
		cfg.SmokeTargets[smokeSourceID("region/router")].Path != "region/router" {
		t.Fatalf("unexpected sender configuration: %+v", cfg.Probes)
	}
	overrideLocal := strings.Replace(local, "*** Targets ***", "*** Slaves ***\nsecrets = secrets\n+ agent\ndisplay_name = Agent\ncolor = 112233\n++ override\nProbes.FPing.binary = /bin/echo\n*** Targets ***", 1)
	if err := os.WriteFile(path, []byte(overrideLocal), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadSmokePingPerlSenderConfiguration(dir, path, "agent", decoded)
	if err != nil || len(cfg.Probes) != 1 || cfg.Probes[0].Command != "/bin/echo" {
		t.Fatalf("sender-local binary override was not preserved: %v", err)
	}
	mixedLocal := strings.Replace(local, "*** Targets ***", "+ FPing6\nbinary = /bin/echo\n*** Targets ***", 1)
	if err := os.WriteFile(path, []byte(mixedLocal), 0600); err != nil {
		t.Fatal(err)
	}
	mixedRemote := strings.Replace(remote, "'Probes' => {'FPing' =>", "'Probes' => {'FPing6' => {'binary' => '/remote/fping6'}, 'FPing' =>", 1)
	mixedRemote = strings.Replace(mixedRemote, "'router' => {'host' => '192.0.2.1'}", "'v6' => {'probe' => 'FPing6', 'host' => '2001:db8::1'}, 'router' => {'host' => '192.0.2.1'}", 1)
	mixed, err := smokeping.DecodePerlSenderConfig(mixedRemote)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadSmokePingPerlSenderConfiguration(dir, path, "agent", mixed)
	if err != nil || len(cfg.Probes) != 2 || cfg.SmokeTargets[smokeSourceID("region/v6")].Host != "2001:db8::1" {
		t.Fatalf("mixed FPing bootstrap failed: %v", err)
	}
	foundV6 := false
	for _, probe := range cfg.Probes {
		if len(probe.Hosts) == 1 && probe.Hosts[0] == "2001:db8::1" {
			foundV6 = true
			if probe.Command != "/bin/echo" || probe.SmokeOptions.Protocol != "6" {
				t.Fatal("FPing6 did not retain the local binary and IPv6 protocol")
			}
		}
	}
	if !foundV6 {
		t.Fatal("missing FPing6 probe")
	}
	serialRemote := strings.Replace(remote, "'concurrentprobes' => 'yes'", "'concurrentprobes' => 'no'", 1)
	serialDecoded, err := smokeping.DecodePerlSenderConfig(serialRemote)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", serialDecoded); err == nil {
		t.Fatal("accepted remote serial scheduling with concurrent local configuration")
	}
	serialLocal := strings.Replace(local, "*** Database ***", "concurrentprobes = no\n*** Database ***", 1)
	if err := os.WriteFile(path, []byte(serialLocal), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", decoded); err == nil {
		t.Fatal("accepted remote concurrent scheduling with serial local configuration")
	}
	cfg, err = LoadSmokePingPerlSenderConfiguration(dir, path, "agent", serialDecoded)
	if err != nil || cfg.SmokeSerialSchedule == nil || cfg.SmokeSerialSchedule.Step != 300*time.Second {
		t.Fatalf("compatible serial settings failed: %v", err)
	}
}

func TestPerlSenderBootstrapRemoteAndNFSControls(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "local.conf")
	local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ RemoteFPing
binary = /bin/true
rhost = local-shell.example
rbinary = /local/fping
ruser = local-user
rport = 2222
process_timeout = 4
+ NFSping
binary = /bin/echo
*** Targets ***
probe = RemoteFPing
+ local
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}

	remote := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'RemoteFPing'=>{'binary'=>'/bad/shell','rhost'=>'bad.example','rbinary'=>'/bad/fping','ruser'=>'bad','rport'=>'9999'},
            'NFSping'=>{'binary'=>'/bad/nfs','tcp'=>'true','timeout'=>'1.5'}},
 'Targets'=>{'remote'=>{'probe'=>'RemoteFPing','host'=>'target.example'},'nfs'=>{'probe'=>'NFSping','host'=>'nfs.example'}}
};`
	decoded, err := smokeping.DecodePerlSenderConfig(remote)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", decoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Probes) != 1 || cfg.Probes[0].Command != "/bin/true" || cfg.Probes[0].ProcessTimeout != 4*time.Second ||
		!reflect.DeepEqual(cfg.Probes[0].CommandArgs, []string{"-llocal-user", "-p2222", "local-shell.example", "/local/fping"}) ||
		len(cfg.SmokeNFSProbes) != 1 || cfg.SmokeNFSProbes[0].Command != "/bin/echo" || !cfg.SmokeNFSProbes[0].TCP {
		t.Fatal("sender-local RemoteFPing or NFSping controls were not retained")
	}
}

func TestPerlSenderBootstrapDNSControls(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "local.conf")
	dig := filepath.Join(dir, "dig")
	if err := os.WriteFile(dig, []byte("#!/bin/sh\nprintf 'Query time: 7 msec\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ DNS
binary = %s
*** Targets ***
probe = DNS
+ local
host = localhost
`, filepath.Join(dir, "data"), dig)
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	remote := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'DNS'=>{'binary'=>'/remote/dig'}},
 'Targets'=>{'probe'=>'DNS','region'=>{'lookup'=>'example.org','pings'=>4,'dns'=>{'host'=>'192.0.2.1','server'=>'192.0.2.2'}}}
};`
	decoded, err := smokeping.DecodePerlSenderConfig(remote)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", decoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeDNSProbes) != 1 || cfg.SmokeDNSProbes[0].Command != dig ||
		cfg.SmokeDNSProbes[0].Lookup != "example.org" || cfg.SmokeDNSProbes[0].Server != "192.0.2.2" ||
		cfg.SmokeDNSProbes[0].Count != 4 {
		t.Fatalf("DNS assignment did not preserve local controls: %+v", cfg.SmokeDNSProbes)
	}
	msg, err := cfg.SmokeDNSProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(7) {
		t.Fatalf("DNS probe did not execute local binary: %+v (%v)", msg, err)
	}
}

func TestPerlSenderBootstrapAnotherDNS(t *testing.T) {
	server, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := server.ReadFrom(buf)
			if err != nil {
				return
			}
			if n >= 12 {
				response := append([]byte(nil), buf[:n]...)
				response[2], response[3] = 0x81, 0x80
				_, _ = server.WriteTo(response, addr)
			}
		}
	}()
	dir := t.TempDir()
	path := filepath.Join(dir, "local.conf")
	local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ AnotherDNS
*** Targets ***
probe = AnotherDNS
+ local
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	remote := fmt.Sprintf(`$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'AnotherDNS'=>{}},
 'Targets'=>{'probe'=>'AnotherDNS','region'=>{'lookup'=>'example.org','pings'=>4,'dns'=>{'host'=>'127.0.0.1','port'=>%d,'timeout'=>2,'mininterval'=>0}}}
};`, server.LocalAddr().(*net.UDPAddr).Port)
	decoded, err := smokeping.DecodePerlSenderConfig(remote)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", decoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeAnotherDNSProbes) != 1 || cfg.SmokeAnotherDNSProbes[0].Options.Lookup != "example.org" ||
		cfg.SmokeAnotherDNSProbes[0].Options.Port != server.LocalAddr().(*net.UDPAddr).Port || cfg.SmokeAnotherDNSProbes[0].Count != 4 {
		t.Fatalf("unexpected AnotherDNS bootstrap: %+v", cfg.SmokeAnotherDNSProbes)
	}
	msg, err := cfg.SmokeAnotherDNSProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("AnotherDNS probe failed: %+v (%v)", msg, err)
	}
}

func TestPerlSenderBootstrapAnotherSSH(t *testing.T) {
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() {
		for {
			conn, err := server.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			_, _ = conn.Write([]byte("SSH-2.0-test\r\n"))
			buf := make([]byte, 1024)
			_, _ = conn.Read(buf)
			_ = conn.Close()
		}
	}()
	dir := t.TempDir()
	path := filepath.Join(dir, "local.conf")
	local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ AnotherSSH
*** Targets ***
probe = AnotherSSH
+ local
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	remote := fmt.Sprintf(`$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'AnotherSSH'=>{}},
 'Targets'=>{'probe'=>'AnotherSSH','region'=>{'pings'=>4,'ssh'=>{'host'=>'127.0.0.1','port'=>%d,'timeout'=>2,'mininterval'=>0,'greeting'=>'SSH-fixture','interval'=>'connect'}}}
};`, server.Addr().(*net.TCPAddr).Port)
	decoded, err := smokeping.DecodePerlSenderConfig(remote)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", decoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeAnotherSSHProbes) != 1 || cfg.SmokeAnotherSSHProbes[0].Options.Greeting != "SSH-fixture" ||
		cfg.SmokeAnotherSSHProbes[0].Count != 4 {
		t.Fatalf("unexpected AnotherSSH bootstrap: %+v", cfg.SmokeAnotherSSHProbes)
	}
	msg, err := cfg.SmokeAnotherSSHProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("AnotherSSH probe failed: %+v (%v)", msg, err)
	}
}

func TestPerlSenderBootstrapTCPPing(t *testing.T) {
	dir := t.TempDir()
	path, binary := filepath.Join(dir, "local.conf"), filepath.Join(dir, "tcpping")
	script := `#!/bin/sh
if [ "$3" = 1 ]; then
  printf '64 bytes, 2 ms received\nsummary\navg: 1\n'
else
  printf '%s : 2 4 6\n' "$4"
fi
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ TCPPing
binary = %s
*** Targets ***
probe = TCPPing
+ local
host = localhost
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	remote := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'TCPPing'=>{'binary'=>'/remote/tcpping'}},
 'Targets'=>{'probe'=>'TCPPing','region'=>{'port'=>443,'tcp'=>{'host'=>'127.0.0.1'}}}
};`
	decoded, err := smokeping.DecodePerlSenderConfig(remote)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", decoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeTCPProbes) != 1 || cfg.SmokeTCPProbes[0].Command != binary || cfg.SmokeTCPProbes[0].Port != 443 {
		t.Fatalf("TCPPing did not retain local binary: %+v", cfg.SmokeTCPProbes)
	}
	msg, err := cfg.SmokeTCPProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(8) {
		t.Fatalf("TCPPing probe failed: %+v (%v)", msg, err)
	}
}

func TestPerlSenderBootstrapTraceroutePing(t *testing.T) {
	dir := t.TempDir()
	path, binary := filepath.Join(dir, "local.conf"), filepath.Join(dir, "traceroute")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '5 192.0.2.1 3.5 ms\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ TraceroutePing
binary = %s
*** Targets ***
probe = TraceroutePing
desthost = 203.0.113.8
+ local
host = 192.0.2.1
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	remote := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'TraceroutePing'=>{'binary'=>'/remote/traceroute'}},
 'Targets'=>{'probe'=>'TraceroutePing','desthost'=>'203.0.113.8','minttl'=>5,'maxttl'=>12,'wait'=>0.5,'trace'=>{'host'=>'192.0.2.1'}}
};`
	decoded, err := smokeping.DecodePerlSenderConfig(remote)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", decoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeTraceroutePingProbes) != 1 || cfg.SmokeTraceroutePingProbes[0].Command != binary ||
		cfg.SmokeTraceroutePingProbes[0].DestHost != "203.0.113.8" {
		t.Fatalf("TraceroutePing did not retain local binary: %+v", cfg.SmokeTraceroutePingProbes)
	}
	msg, err := cfg.SmokeTraceroutePingProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(3.5) {
		t.Fatalf("TraceroutePing probe failed: %+v (%v)", msg, err)
	}
}

func TestPerlSenderBootstrapSSH(t *testing.T) {
	dir := t.TempDir()
	path, binary := filepath.Join(dir, "local.conf"), filepath.Join(dir, "ssh-keyscan")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '# localhost SSH-2.0-test\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ SSH
binary = %s
*** Targets ***
probe = SSH
+ local
host = localhost
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	remote := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'SSH'=>{'binary'=>'/remote/keyscan'}},
 'Targets'=>{'probe'=>'SSH','pings'=>4,'port'=>2222,'keytype'=>'ed25519','ssh_af'=>4,'ssh'=>{'host'=>'127.0.0.1'}}
};`
	decoded, err := smokeping.DecodePerlSenderConfig(remote)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", decoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeSSHProbes) != 1 || cfg.SmokeSSHProbes[0].Command != binary ||
		cfg.SmokeSSHProbes[0].Options.KeyType != "ed25519" || cfg.SmokeSSHProbes[0].Options.Port != 2222 ||
		cfg.SmokeSSHProbes[0].Count != 4 {
		t.Fatalf("SSH did not retain local binary: %+v", cfg.SmokeSSHProbes)
	}
	msg, err := cfg.SmokeSSHProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("SSH probe failed: %+v (%v)", msg, err)
	}
}
