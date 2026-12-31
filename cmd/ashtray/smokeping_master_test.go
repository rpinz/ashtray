package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSmokePingMasterDaemon(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dashboard, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dashboardAddress := dashboard.Addr().String()
	dashboard.Close()
	port, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := port.Addr().String()
	port.Close()
	dir := t.TempDir()
	binary := filepath.Join(dir, "ashtray")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}
	ping := filepath.Join(dir, "fping")
	if err := os.WriteFile(ping, []byte("#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ local
host = localhost
`, filepath.Join(dir, "data"), ping)
	configPath, secret := filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	secret2 := filepath.Join(dir, "secret2")
	if err := os.WriteFile(secret2, []byte("secret2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(rrdtool)+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := exec.Command(binary, "--smokeping-config", configPath, "--dashboard-listen", dashboardAddress, "--receiver-listen", address, "--allow-protocol2-http-receiver",
		"--slave-name", "agent1", "--shared-secret", secret, "--receiver-peer", "agent2="+secret2, "start")
	if output, err := start.CombinedOutput(); err != nil {
		t.Fatalf("start: %v: %s", err, output)
	}
	defer func() {
		cmd := exec.Command(binary, "--smokeping-config", configPath, "stop")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("stop: %v: %s", err, output)
		}
	}()
	data := fmt.Sprintf("/local\t%d\tU:0:0.005:0.005", time.Now().Unix())
	client := &http.Client{Timeout: 5 * time.Second}
	submit := func(peer [2]string) {
		t.Helper()
		mac := hmac.New(md5.New, []byte(peer[1]))
		_, _ = mac.Write([]byte(data))
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for _, field := range [][2]string{{"slave", peer[0]}, {"protocol", "2"}, {"config_time", "0"},
			{"key", hex.EncodeToString(mac.Sum(nil))}, {"data", data}} {
			if err := writer.WriteField(field[0], field[1]); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		response, err := client.Post("http://"+address+"/smokeping", writer.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s receiver status: %d", peer[0], response.StatusCode)
		}
		output, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "local~"+peer[0]+".rrd")).CombinedOutput()
		if err != nil || !strings.Contains(string(output), "U 0 0.005 0.005") {
			t.Fatalf("%s remote RRD: %s (%v)", peer[0], output, err)
		}
	}
	for _, peer := range [][2]string{{"agent1", "secret"}, {"agent2", "secret2"}} {
		submit(peer)
	}
	if output, err := exec.Command(binary, "--smokeping-config", configPath, "stop").CombinedOutput(); err != nil {
		t.Fatalf("stop explicit receiver: %v: %s", err, output)
	}
	shared := filepath.Join(dir, "master-secrets")
	if err := os.WriteFile(shared, []byte("agent1:secret\nagent2:secret2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	nativeSection := `*** Slaves ***
secrets = master-secrets
+ agent1
display_name = First
color = 112233
location = West & North
+ agent2
display_name = Second
color = 445566
`
	config = strings.Replace(config, "*** Targets ***", nativeSection+"*** Targets ***", 1)
	config = strings.Replace(config, "probe = FPing", "probe = FPing\nslaves = agent1 agent2\nnomasterpoll = yes", 1)
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	start = exec.Command(binary, "--smokeping-config", configPath, "--dashboard-listen", dashboardAddress, "--receiver-listen", address, "--allow-protocol2-http-receiver", "start")
	if output, err := start.CombinedOutput(); err != nil {
		t.Fatalf("start native receiver: %v: %s", err, output)
	}
	data = fmt.Sprintf("/local\t%d\tU:0:0.005:0.005", time.Now().Unix()+1)
	for _, peer := range [][2]string{{"agent1", "secret"}, {"agent2", "secret2"}} {
		submit(peer)
	}
	response, err := client.Get("http://" + dashboardAddress + "/fragments/navigation")
	if err != nil {
		t.Fatal(err)
	}
	page, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(page), "First history") || !strings.Contains(string(page), "Second history") ||
		!strings.Contains(string(page), `title="West &amp; North"`) {
		t.Fatalf("native sender labels: %d %s (%v)", response.StatusCode, page, err)
	}
	response, err = client.Get("http://" + dashboardAddress + "/fragments/live")
	if err != nil {
		t.Fatal(err)
	}
	page, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK ||
		!strings.Contains(string(page), "--target-color: #112233") || !strings.Contains(string(page), "--target-color: #445566") {
		t.Fatalf("native sender colors: %d %s (%v)", response.StatusCode, page, err)
	}
}
