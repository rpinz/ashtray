package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestMVPMixedProbesRealTools(t *testing.T) {
	if os.Getenv("REAL_MVP_TOOLS") != "1" {
		t.Skip("set REAL_MVP_TOOLS=1 to run with real fping, dig, curl and rrdtool")
	}
	for _, tool := range []string{"fping", "dig", "curl", "rrdtool"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is required: %v", tool, err)
		}
	}
	dns, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dns.Close()
	var emptyDNS atomic.Bool
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := dns.ReadFrom(buf)
			if err != nil {
				return
			}
			var query dnsmessage.Message
			if query.Unpack(buf[:n]) != nil || len(query.Questions) == 0 {
				continue
			}
			response := dnsmessage.Message{
				Header:    dnsmessage.Header{ID: query.Header.ID, Response: true, RecursionDesired: query.Header.RecursionDesired, RecursionAvailable: true},
				Questions: query.Questions,
			}
			if !emptyDNS.Load() {
				response.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: query.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
					Body:   &dnsmessage.AResource{A: [4]byte{127, 0, 0, 1}},
				}}
			}
			wire, err := response.Pack()
			if err != nil {
				t.Errorf("pack DNS response: %v", err)
				return
			}
			_, _ = dns.WriteTo(wire, addr)
		}
	}()
	var failHTTP atomic.Bool
	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if failHTTP.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ready"))
	}))
	defer httpTarget.Close()

	dir := t.TempDir()
	wrapper := filepath.Join(dir, "dig")
	tcpWrapper := filepath.Join(dir, "tcpping")
	traceWrapper := filepath.Join(dir, "traceroute")
	script := fmt.Sprintf("#!/bin/sh\nexec /usr/bin/dig -p %d \"$@\"\n", dns.LocalAddr().(*net.UDPAddr).Port)
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tcpWrapper, []byte("#!/bin/sh\nprintf '127.0.0.1 : 1 1 1\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(traceWrapper, []byte("#!/bin/sh\nprintf '1 127.0.0.1 0.1 ms\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../examples/go_mvp/smokeping.conf")
	if err != nil {
		t.Fatal(err)
	}
	config := string(data)
	config = strings.ReplaceAll(config, "datadir = /ashtray/data", "datadir = "+filepath.Join(dir, "data"))
	config = strings.ReplaceAll(config, "binary = /usr/bin/dig", "binary = "+wrapper)
	config = strings.ReplaceAll(config, "binary = /opt/ashtray/tcpping", "binary = "+tcpWrapper)
	config = strings.ReplaceAll(config, "binary = /usr/bin/traceroute", "binary = "+traceWrapper)
	config = strings.Replace(config, "binary = "+wrapper+"\nstep = 60", "binary = "+wrapper+"\nstep = 2", 1)
	config = strings.Replace(config, "binary = /usr/bin/curl\nstep = 60", "binary = /usr/bin/curl\nstep = 2", 1)
	config = strings.ReplaceAll(config, "host = 1.1.1.1", "host = 127.0.0.1")
	config = strings.ReplaceAll(config, "host = 8.8.8.8", "host = 127.0.0.1")
	for _, target := range []struct{ name, host string }{
		{"ronpinz", "ronpinz.com"}, {"ronpi", "ronpi.nz"}, {"beanops", "beanops.net"}, {"hi3", "hi3.me"},
	} {
		original := "++ " + target.name + "\nhost = " + target.host + "\n"
		if !strings.Contains(config, original) {
			t.Fatalf("missing ICMP target %s in example", target.name)
		}
		config = strings.Replace(config, original, "++ "+target.name+"\nhost = 127.0.0.1\n", 1)
	}
	config = strings.ReplaceAll(config, "urlformat = https://%host%/", "urlformat = "+httpTarget.URL+"/")
	path := filepath.Join(dir, "smokeping.conf")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	// Publish live samples only after their RRD update completes.
	for source, outputs := range cfg.ProbeOutputs {
		rrd, vodka, extras := "", "", []string(nil)
		for _, output := range outputs {
			switch {
			case strings.HasPrefix(output, "rrd_"):
				rrd = output
			case output == "vodka":
				vodka = output
			default:
				extras = append(extras, output)
			}
		}
		if rrd == "" || vodka == "" {
			t.Fatalf("unexpected outputs for %s: %v", source, outputs)
		}
		ordered := append([]string{rrd}, extras...)
		ordered = append(ordered, vodka)
		cfg.ProbeOutputs[source] = ordered
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, listener, cfg) }()
	stopped := false
	defer func() {
		if !stopped {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("runtime shutdown: %v", err)
			}
		}
	}()
	client := &http.Client{Timeout: time.Second}
	waitGraph := func(name, want string, deadline time.Time) {
		t.Helper()
		endpoint := "http://" + listener.Addr().String() + "/graph_data?source=" + url.QueryEscape(smokeSourceID(name)+".targets") + "&targets=all"
		for {
			response, err := client.Get(endpoint)
			if err == nil {
				data, readErr := io.ReadAll(response.Body)
				_ = response.Body.Close()
				if readErr == nil && response.StatusCode == http.StatusOK && strings.Contains(string(data), want) {
					return
				}
			}
			select {
			case err := <-done:
				done <- err
				t.Fatalf("runtime stopped while waiting for %s: %v", name, err)
			default:
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s did not produce live data containing %s", name, want)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	deadline := time.Now().Add(20 * time.Second)
	for _, name := range []string{"Pings/cloudflare", "Pings/google", "Pings/ronpinz", "Pings/ronpi", "Pings/beanops", "Pings/hi3",
		"DNS/cloudflare_dns", "DNS/google_dns", "tcp_probe", "trace_probe", "websites/ronpinz", "websites/ronpi", "websites/beanops", "websites/hi3"} {
		waitGraph(name, `"loss":0`, deadline)
	}
	for _, target := range []struct{ name, host string }{
		{"Pings/ronpinz", "127.0.0.1"},
		{"DNS/cloudflare_dns", "127.0.0.1"},
		{"websites/ronpinz", "ronpinz.com"},
	} {
		checkSmokeHistoryEndpoints(t, listener, smokeSourceID(target.name), target.host)
	}
	emptyDNS.Store(true)
	failHTTP.Store(true)
	deadline = time.Now().Add(10 * time.Second)
	for _, name := range []string{"DNS/cloudflare_dns", "DNS/google_dns", "websites/ronpinz", "websites/ronpi", "websites/beanops", "websites/hi3"} {
		waitGraph(name, `"loss":1`, deadline)
	}
	cancel()
	err = <-done
	stopped = true
	if err != nil {
		t.Fatalf("runtime shutdown: %v", err)
	}
	for _, name := range []string{"Pings/cloudflare", "Pings/google", "Pings/ronpinz", "Pings/ronpi", "Pings/beanops", "Pings/hi3",
		"DNS/cloudflare_dns", "DNS/google_dns", "tcp_probe", "trace_probe", "websites/ronpinz", "websites/ronpi", "websites/beanops", "websites/hi3"} {
		output, err := exec.Command("rrdtool", "lastupdate", filepath.Join(dir, "data", name+".rrd")).CombinedOutput()
		if err != nil {
			t.Fatalf("%s RRD: %s (%v)", name, output, err)
		}
		if strings.HasPrefix(name, "DNS/") || strings.HasPrefix(name, "websites/") {
			if !strings.Contains(string(output), "U 3 U U U U") {
				t.Fatalf("%s RRD did not record failed samples: %s", name, output)
			}
		} else {
			lines := strings.Split(strings.TrimSpace(string(output)), "\n")
			fields := strings.Fields(lines[len(lines)-1])
			if len(fields) < 4 || fields[2] != "0" || fields[3] == "U" {
				t.Fatalf("%s RRD did not record successful samples: %s", name, output)
			}
		}
	}
}
