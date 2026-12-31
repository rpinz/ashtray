package main

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestReceiverTLSArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--receiver-tls-cert"},
		{"--receiver-tls-key="},
		{"--receiver-tls-cert", "cert", "start"},
		{"--smokeping-config", "unused", "--receiver-listen", "127.0.0.1:0", "--receiver-tls-cert", "cert", "start"},
		{"--smokeping-config", "unused", "--receiver-listen", "127.0.0.1:0", "--receiver-tls-key", "key", "start"},
	} {
		if err := run(args); err == nil || !strings.Contains(strings.ToLower(err.Error()), "tls") {
			t.Errorf("arguments %q: expected TLS error, got %v", args, err)
		}
	}
}

func TestReceiverTLSAutoConfigDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "FPing")
}

func TestReceiverTLSAutoConfigDNSDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "DNS")
}

func TestReceiverTLSAutoConfigAnotherDNSDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "AnotherDNS")
}

func TestReceiverTLSAutoConfigAnotherSSHDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "AnotherSSH")
}

func TestReceiverTLSAutoConfigSSHDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "SSH")
}

func TestReceiverTLSAutoConfigTCPPingDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "TCPPing")
}

func TestReceiverTLSAutoConfigNFSpingDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "NFSping")
}

func TestReceiverTLSAutoConfigTraceroutePingDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "TraceroutePing")
}

func TestReceiverTLSAutoConfigIRTTDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "IRTT")
}

func TestReceiverTLSAutoConfigQstatDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "Qstat")
}

func TestReceiverTLSAutoConfigSipSakDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "SipSak")
}

func TestReceiverTLSAutoConfigWebProxyFilterDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "WebProxyFilter")
}

func TestReceiverTLSAutoConfigSendEmailDaemon(t *testing.T) {
	testReceiverTLSAutoConfigDaemon(t, "SendEmail")
}

func TestReceiverTLSAutoConfigEchoPingDaemon(t *testing.T) {
	for _, probe := range []string{"EchoPing", "EchoPingChargen", "EchoPingDiscard", "EchoPingSmtp"} {
		t.Run(probe, func(t *testing.T) {
			testReceiverTLSAutoConfigDaemon(t, probe)
		})
	}
}

func testReceiverTLSAutoConfigDaemon(t *testing.T, probe string) {
	t.Helper()
	rrdtool, err := exec.LookPath("rrdtool")
	if err != nil {
		t.Skip("rrdtool is not installed")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "ashtray")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}
	fixture := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	certDER := fixture.TLS.Certificates[0].Certificate[0]
	keyDER, err := x509.MarshalPKCS8PrivateKey(fixture.TLS.Certificates[0].PrivateKey)
	fixture.Close()
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath, secretPath, ping := filepath.Join(dir, "cert"), filepath.Join(dir, "key"), filepath.Join(dir, "secret"), filepath.Join(dir, "fping")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	script := "#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n"
	if probe == "DNS" {
		script = "#!/bin/sh\nprintf 'Query time: 5 msec\\n'\n"
	} else if probe == "SSH" {
		script = "#!/bin/sh\nprintf '# localhost SSH-2.0-test\\n' >&2\n"
	} else if probe == "TCPPing" {
		script = "#!/bin/sh\nif [ \"$4\" = localhost ]; then printf '64 bytes, 1 ms received\\nsummary\\navg: 1\\n'; else printf '%s : 5\\n' \"$4\"; fi\n"
	} else if probe == "NFSping" {
		script = "#!/bin/sh\nif [ \"$3\" = localhost ]; then printf 'reply 1 ms received\\nsummary\\navg: 1\\n'; else printf '127.0.0.1 : 5\\n' >&2; fi\n"
	} else if probe == "TraceroutePing" {
		script = "#!/bin/sh\nprintf '1 127.0.0.1 5 ms\\n'\n"
	} else if probe == "IRTT" {
		script = "#!/bin/sh\nif [ \"$1\" = version ]; then echo 'irtt version: 0.9.0'; else echo '{\"round_trips\":[{\"lost\":\"false\",\"delay\":{\"rtt\":5000000}}]}'; fi\n"
	} else if probe == "Qstat" {
		script = "#!/bin/sh\nprintf '<ping>5</ping>\\n'\n"
	} else if probe == "SipSak" {
		script = "#!/bin/sh\nprintf '** reply provisional received after 5 ms \\n'\n"
	} else if strings.HasPrefix(probe, "EchoPing") {
		script = "#!/bin/sh\nprintf 'Elapsed time: 0.005 seconds\\n'\n"
	}
	files := map[string][]byte{
		certPath:   certPEM,
		keyPath:    pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		secretPath: []byte("secret\n"),
		ping:       []byte(script),
	}
	for path, data := range files {
		mode := os.FileMode(0600)
		if path == ping {
			mode = 0700
		}
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
	}
	receiverDir, senderDir := filepath.Join(dir, "receiver"), filepath.Join(dir, "sender")
	for _, home := range []string{receiverDir, senderDir} {
		if err := os.Mkdir(home, 0700); err != nil {
			t.Fatal(err)
		}
	}
	host, targetOptions, binaryOption, expected := "localhost", "", "binary = "+ping+"\n", "U 0 0.005 0.005"
	var mailSeen <-chan string
	if probe == "AnotherDNS" {
		socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer socket.Close()
		go func() {
			buf := make([]byte, 4096)
			for {
				n, address, err := socket.ReadFrom(buf)
				if err != nil {
					return
				}
				if n >= 12 {
					response := append([]byte(nil), buf[:n]...)
					response[2], response[3] = 0x81, 0x80
					_, _ = socket.WriteTo(response, address)
				}
			}
		}()
		host, binaryOption, expected = "127.0.0.1", "", "U 0 "
		targetOptions = fmt.Sprintf("lookup = example.test\nport = %d\nmininterval = 0\n", socket.LocalAddr().(*net.UDPAddr).Port)
	} else if probe == "AnotherSSH" {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				_ = conn.SetDeadline(time.Now().Add(time.Second))
				_, _ = conn.Write([]byte("SSH-2.0-test\r\n"))
				buf := make([]byte, 1024)
				_, _ = conn.Read(buf)
				conn.Close()
			}
		}()
		host, binaryOption, expected = "127.0.0.1", "", "U 0 "
		targetOptions = fmt.Sprintf("port = %d\nmininterval = 0\n", listener.Addr().(*net.TCPAddr).Port)
	} else if probe == "SSH" {
		expected = "U 0 "
	} else if probe == "TCPPing" {
		host, targetOptions = "127.0.0.1", "port = 443\n"
	} else if probe == "NFSping" {
		host = "127.0.0.1"
	} else if probe == "TraceroutePing" {
		host, targetOptions = "127.0.0.1", "desthost = 127.0.0.1\n"
	} else if probe == "WebProxyFilter" {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, "access denied")
		}))
		defer server.Close()
		host, binaryOption, expected = strings.TrimPrefix(server.URL, "http://"), "deny_re = denied\nmin_interval = 0\n", "U 0 "
	} else if probe == "SendEmail" {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		messages := make(chan string, 1)
		mailSeen = messages
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				func() {
					defer conn.Close()
					_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
					reader := bufio.NewReader(conn)
					_, _ = fmt.Fprint(conn, "220 mock\r\n")
					var message strings.Builder
					for {
						line, err := reader.ReadString('\n')
						if err != nil {
							return
						}
						switch {
						case strings.HasPrefix(line, "EHLO"):
							_, _ = fmt.Fprint(conn, "250 mock\r\n")
						case strings.HasPrefix(line, "MAIL"), strings.HasPrefix(line, "RCPT"):
							message.WriteString(line)
							_, _ = fmt.Fprint(conn, "250 ok\r\n")
						case strings.HasPrefix(line, "DATA"):
							_, _ = fmt.Fprint(conn, "354 go\r\n")
							for {
								line, err = reader.ReadString('\n')
								if err != nil {
									return
								}
								if line == ".\r\n" {
									break
								}
								message.WriteString(line)
							}
							select {
							case messages <- message.String():
							default:
							}
							_, _ = fmt.Fprint(conn, "250 accepted\r\n")
						case strings.HasPrefix(line, "QUIT"):
							_, _ = fmt.Fprint(conn, "221 bye\r\n")
							return
						}
					}
				}()
			}
		}()
		host, binaryOption, expected = "127.0.0.1", "from = source@example.test\nto = target@example.test\nsubject = daemon test\n", "U 0 "
		targetOptions = fmt.Sprintf("port = %d\n", listener.Addr().(*net.TCPAddr).Port)
	}
	makeConfig := func(home, target string) string {
		t.Helper()
		path := filepath.Join(home, "smokeping.conf")
		config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 2
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ %s
%s
*** Targets ***
probe = %s
slaves = agent1
nomasterpoll = yes
%s
+ %s
host = %s
`, filepath.Join(home, "data"), probe, binaryOption, probe, targetOptions, target, host)
		if err := os.WriteFile(path, []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	receiverConfig := makeConfig(receiverDir, "remote")
	senderConfig := makeConfig(senderDir, "local-placeholder")
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reserved.Addr().String()
	reserved.Close()
	start := exec.Command(binary, "--home", receiverDir, "--smokeping-config", receiverConfig,
		"--dashboard-listen", "127.0.0.1:0", "--receiver-listen", address,
		"--receiver-tls-cert", certPath, "--receiver-tls-key", keyPath, "--receiver-peer", "agent1="+secretPath, "start")
	if output, err := start.CombinedOutput(); err != nil {
		t.Fatalf("receiver start: %v: %s", err, output)
	}
	stop := func(home, config string) {
		t.Helper()
		cmd := exec.Command(binary, "--home", home, "--smokeping-config", config, "stop")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("stop %s: %v: %s", home, err, output)
		}
	}
	defer stop(receiverDir, receiverConfig)
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		t.Fatal("invalid fixture certificate")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}, Timeout: time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Get("https://" + address + "/smokeping")
	if err != nil {
		t.Fatalf("receiver TLS: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unexpected receiver response: %d", response.StatusCode)
	}
	start = exec.Command(binary, "--home", senderDir, "--smokeping-config", senderConfig, "--master-url", "https://"+address+"/smokeping",
		"--slave-name", "agent1", "--shared-secret", secretPath, "--auto-config", "start")
	start.Env = append(os.Environ(), "SSL_CERT_FILE="+certPath)
	if output, err := start.CombinedOutput(); err != nil {
		t.Fatalf("sender start: %v: %s", err, output)
	}
	defer stop(senderDir, senderConfig)
	rrdPath := filepath.Join(receiverDir, "data", "remote~agent1.rrd")
	deadline := time.Now().Add(8 * time.Second)
	for {
		output, err := exec.Command(rrdtool, "lastupdate", rrdPath).CombinedOutput()
		if err == nil {
			after := strings.SplitN(string(output), expected, 2)
			if len(after) == 2 {
				if expected != "U 0 " {
					break
				}
				fields := strings.Fields(after[1])
				if len(fields) > 0 {
					if _, err := strconv.ParseFloat(fields[0], 64); err == nil {
						break
					}
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("remote sample missing: %s (%v)", output, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if mailSeen != nil {
		select {
		case message := <-mailSeen:
			if !strings.Contains(message, "RCPT TO:<target@example.test>") || !strings.Contains(message, "Subject: daemon test\r\n") {
				t.Fatalf("unexpected SMTP message: %q", message)
			}
		default:
			t.Fatal("auto-configured sender did not send SMTP message")
		}
	}
}
