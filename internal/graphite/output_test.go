package graphite

import (
	"bufio"
	"context"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestEmitCarbonProtocol(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	lines := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			lines <- ""
			return
		}
		defer conn.Close()
		line, _ := bufio.NewReader(conn).ReadString('\n')
		lines <- line
	}()
	output := Output{Address: listener.Addr().String(), Prefix: "ashtray", Filename: "{source}-{host}-{field}", Field: "avg"}
	err = output.Emit(message.Message{Type: "fping", Source: "latency", TS: 42.6, Data: []map[string]any{
		{"host": "8.8.8.8", "avg": json.Number("12.5")},
		{"host": "offline"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if line := <-lines; line != "ashtray.latency.8_8_8_8.avg 12.5 43\n" {
		t.Fatalf("unexpected Carbon message %q", line)
	}
}

func TestEmitRejectsInvalidFilename(t *testing.T) {
	output := Output{Address: "unused", Filename: "{missing}", Field: "avg"}
	err := output.Emit(message.Message{Data: []map[string]any{{"avg": 1.0}}})
	if err == nil || !strings.Contains(err.Error(), "unknown filename field") {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestEmitBooleanValues(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	lines := make(chan string, 2)
	go func() {
		for i := 0; i < 2; i++ {
			conn, err := listener.Accept()
			if err != nil {
				lines <- ""
				return
			}
			line, _ := bufio.NewReader(conn).ReadString('\n')
			_ = conn.Close()
			lines <- line
		}
	}()
	output := Output{Address: listener.Addr().String(), Filename: "flag", Field: "flag"}
	for i, value := range []bool{true, false} {
		if err := output.Emit(message.Message{TS: float64(i + 1), Data: []map[string]any{{"flag": value}}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"flag 1 1\n", "flag 0 2\n"} {
		if got := <-lines; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestGetGraphiteSeries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/render/" || r.URL.Query().Get("target") != "ashtray.latency.8_8_8_8.avg" ||
			r.URL.Query().Get("from") != "-1h" || r.URL.Query().Get("format") != "raw" {
			t.Errorf("unexpected request %s", r.URL)
		}
		_, _ = w.Write([]byte("metric,100,130,10|1.5,None,2.5\n"))
	}))
	defer server.Close()
	output := Output{HTTPURL: server.URL, Prefix: "ashtray"}
	got, err := output.Get(context.Background(), "latency-8.8.8.8-avg", "-1h")
	if err != nil || got.From != 100 || got.Until != 130 || got.Step != 10 ||
		len(got.Values) != 3 || got.Values[0] != 1.5 || !math.IsNaN(got.Values[1]) || got.Values[2] != 2.5 {
		t.Fatalf("unexpected series %#v: %v", got, err)
	}
}
