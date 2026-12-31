package app

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/rrd"
)

func TestDynamicRegistrationDuringPollAndRRDUpdate(t *testing.T) {
	for _, replies := range []bool{true, false} {
		t.Run(fmt.Sprintf("replies=%v", replies), func(t *testing.T) {
			dir := t.TempDir()
			addressFile := filepath.Join(dir, "site", "router.adr")
			sum := md5.Sum([]byte("secret"))
			hash := base64.RawStdEncoding.EncodeToString(sum[:])
			handler := smokeDynamicAddressHandler(http.NotFoundHandler(), Config{
				SmokeDynamicDir: dir, SmokeDynamicTargets: map[string]string{"site/router": hash},
			})
			register := func(ip string) {
				t.Helper()
				req := httptest.NewRequest(http.MethodGet, "/?target=site.router&secret=secret", nil)
				req.RemoteAddr = ip + ":1234"
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, req)
				if response.Code != http.StatusOK {
					t.Fatalf("register %s: %d %s", ip, response.Code, response.Body.String())
				}
			}
			register("192.0.2.1")
			old := time.Now().Add(-120 * time.Second).Truncate(time.Second)
			if err := os.Chtimes(addressFile, old, old); err != nil {
				t.Fatal(err)
			}
			waitFile := func(path string) {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for {
					if _, err := os.Stat(path); err == nil {
						return
					}
					if time.Now().After(deadline) {
						t.Fatalf("timed out waiting for %s", path)
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
			t.Setenv("DYNAMIC_TEST_DIR", dir)
			reply := "- - -"
			if replies {
				reply = "1 2 3"
			}
			t.Setenv("DYNAMIC_TEST_REPLY", reply)
			ping := filepath.Join(dir, "fping")
			pingScript := `#!/bin/sh
for arg do host=$arg; done
printf '%s' "$host" > "$DYNAMIC_TEST_DIR/poll-started"
while [ ! -f "$DYNAMIC_TEST_DIR/poll-release" ]; do sleep 0.01; done
printf '%s : %s\n' "$host" "$DYNAMIC_TEST_REPLY" >&2
`
			if err := os.WriteFile(ping, []byte(pingScript), 0700); err != nil {
				t.Fatal(err)
			}
			probe := fping.Probe{Name: "source", Command: ping, Hosts: []string{"DYNAMIC/" + hash},
				Count: 3, Period: 20, Interval: time.Minute, SmokeMode: true,
				DynamicAddressFile: addressFile, DynamicTargetHost: "DYNAMIC/" + hash}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			type result struct {
				msg message.Message
				err error
			}
			done := make(chan result, 1)
			go func() { msg, err := probe.Once(ctx); done <- result{msg, err} }()
			waitFile(filepath.Join(dir, "poll-started"))
			data, err := os.ReadFile(filepath.Join(dir, "poll-started"))
			if err != nil || string(data) != "192.0.2.1" {
				t.Fatalf("probe address: %q, %v", data, err)
			}
			register("192.0.2.2")
			if err := os.WriteFile(filepath.Join(dir, "poll-release"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			poll := <-done
			if poll.err != nil {
				t.Fatal(poll.err)
			}
			rrdCommand := filepath.Join(dir, "rrdtool")
			script := `#!/bin/sh
case "$1" in
create) : > "$2" ;;
info)
  printf 'rrd_version = "0003"\nstep = 10\n'
  index=0
  for name in uptime loss median ping1 ping2 ping3; do
    max=NaN
    if [ "$name" = loss ]; then max=3.0; fi
    printf 'ds[%s].index = %s\nds[%s].type = "GAUGE"\nds[%s].minimal_heartbeat = 20\nds[%s].min = 0.0\nds[%s].max = %s\n' "$name" "$index" "$name" "$name" "$name" "$name" "$max"
    index=$((index+1))
  done ;;
update)
  : > "$DYNAMIC_TEST_DIR/rrd-started"
  while [ ! -f "$DYNAMIC_TEST_DIR/rrd-release" ]; do sleep 0.01; done
  printf '%s\n' "$3" > "$DYNAMIC_TEST_DIR/rrd-result" ;;
esac
`
			if err := os.WriteFile(rrdCommand, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			store, err := rrd.NewSmoke(ctx, rrd.SmokeConfig{Command: rrdCommand, Filename: filepath.Join(dir, "target.rrd"),
				Step: 10, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:100"}, DynamicAddressFile: addressFile})
			if err != nil {
				t.Fatal(err)
			}
			emitted := make(chan error, 1)
			go func() { emitted <- store.Emit(poll.msg) }()
			waitFile(filepath.Join(dir, "rrd-started"))
			register("192.0.2.3")
			if err := os.WriteFile(filepath.Join(dir, "rrd-release"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := <-emitted; err != nil {
				t.Fatal(err)
			}
			data, err = os.ReadFile(filepath.Join(dir, "rrd-result"))
			want := "U:3:U:U:U:U"
			if replies {
				want = fmt.Sprintf("%d:0:0.002:0.001:0.002:0.003", int64(poll.msg.TS)-old.Unix())
			}
			if err != nil || !strings.Contains(string(data), ":"+want) {
				t.Fatalf("RRD update: got %q, want %q (%v)", data, want, err)
			}
			data, err = os.ReadFile(addressFile)
			if err != nil || string(data) != "192.0.2.3\n" {
				t.Fatalf("newest registration lost: %q, %v", data, err)
			}
		})
	}
}
