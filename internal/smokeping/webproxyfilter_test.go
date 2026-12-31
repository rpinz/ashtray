package smokeping

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testWebProxyFilterProbe(host string, count int) WebProxyFilterProbe {
	re, _ := compileWebProxyFilterRE("access\\s+denied")
	return WebProxyFilterProbe{
		Name: "wpf", Host: host, Count: count, Interval: time.Second,
		Options: WebProxyFilterOptions{
			DenyRE: re, DenyREText: "access\\s+denied", Timeout: time.Second,
			MinInterval: 0, UserAgent: "test-agent", MaxSize: 2000,
		},
	}
}

func TestWebProxyFilterRequestsRotateAndMatchContent(t *testing.T) {
	var mu sync.Mutex
	var order []string
	makeServer := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.UserAgent(); got != "test-agent" {
				t.Errorf("User-Agent = %q", got)
			}
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			_, _ = fmt.Fprint(w, "Access\nDENIED")
		}))
	}
	first, second, third := makeServer("first"), makeServer("second"), makeServer("third")
	defer first.Close()
	defer second.Close()
	defer third.Close()

	probe := testWebProxyFilterProbe(strings.TrimPrefix(first.URL, "http://"), 4)
	probe.Options.MoreHosts = []string{
		strings.TrimPrefix(second.URL, "http://"),
		strings.TrimPrefix(third.URL, "http://"),
	}
	msg, err := probe.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := msg.Data[0]["loss"]; got != float64(0) {
		t.Fatalf("loss = %v", got)
	}
	if got := len(msg.Data[0]["data"].([]float64)); got != 4 {
		t.Fatalf("successful timings = %d", got)
	}
	want := []string{"first", "second", "third", "first"}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("request order = %v, want %v", order, want)
	}
}

func TestWebProxyFilterEnforcesMinimumRequestInterval(t *testing.T) {
	starts := make(chan time.Time, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		starts <- time.Now()
		_, _ = fmt.Fprint(w, "access denied")
	}))
	defer server.Close()
	probe := testWebProxyFilterProbe(strings.TrimPrefix(server.URL, "http://"), 3)
	probe.Options.MinInterval = 30 * time.Millisecond
	if _, err := probe.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	times := []time.Time{<-starts, <-starts, <-starts}
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap < 25*time.Millisecond {
			t.Fatalf("request starts separated by %s, want at least 25ms", gap)
		}
	}
}

func TestWebProxyFilterCountsHTTPContentAndNetworkFailuresAsLoss(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = fmt.Fprint(w, "access denied")
	}))
	defer server.Close()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadHost := strings.TrimPrefix("http://"+closed.Addr().String(), "http://")
	_ = closed.Close()

	probe := testWebProxyFilterProbe(strings.TrimPrefix(server.URL, "http://"), 3)
	probe.Options.MoreHosts = []string{deadHost, strings.TrimPrefix(server.URL, "http://")}
	msg, err := probe.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := msg.Data[0]["loss"]; got != float64(2)/float64(3) {
		t.Fatalf("loss = %v, want 2/3", got)
	}
	if got := len(msg.Data[0]["data"].([]float64)); got != 1 {
		t.Fatalf("successful timings = %d, want 1 after continuing past network failure", got)
	}
	if calls.Load() != 2 {
		t.Fatalf("HTTP attempts = %d, want 2; failed network slot should not stop the cycle", calls.Load())
	}
}

func TestWebProxyFilterIntervalAfterNetworkFailure(t *testing.T) {
	firstFinished := make(chan time.Time, 1)
	thirdStarted := make(chan time.Time, 1)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			time.Sleep(200 * time.Millisecond)
			firstFinished <- time.Now()
		} else {
			thirdStarted <- time.Now()
		}
		_, _ = fmt.Fprint(w, "access denied")
	}))
	defer server.Close()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadHost := closed.Addr().String()
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	probe := testWebProxyFilterProbe(strings.TrimPrefix(server.URL, "http://"), 3)
	probe.Options.MoreHosts = []string{deadHost}
	probe.Options.MinInterval = 150 * time.Millisecond
	if _, err := probe.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gap := (<-thirdStarted).Sub(<-firstFinished); gap < 120*time.Millisecond {
		t.Fatalf("request after failure started too soon: %s", gap)
	}
}

func TestWebProxyFilterAttemptTimeoutAndCancellation(t *testing.T) {
	started := make(chan struct{}, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()

	probe := testWebProxyFilterProbe(strings.TrimPrefix(server.URL, "http://"), 2)
	probe.Options.Timeout = 40 * time.Millisecond
	start := time.Now()
	msg, err := probe.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 500*time.Millisecond || msg.Data[0]["loss"] != float64(1) {
		t.Fatalf("timed requests did not continue as loss: elapsed=%s row=%v", time.Since(start), msg.Data[0])
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("timed request was not made")
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancelProbe := testWebProxyFilterProbe(strings.TrimPrefix(server.URL, "http://"), 2)
	cancelProbe.Options.Timeout = time.Second
	done := make(chan error, 1)
	go func() {
		_, err := cancelProbe.Once(ctx)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("cancellable request was not made")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled probe error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("probe did not stop after cancellation")
	}
}

func TestWebProxyFilterEnforcesResponseLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "Access Prohibited")
	}))
	defer server.Close()
	probe := testWebProxyFilterProbe(strings.TrimPrefix(server.URL, "http://"), 3)
	probe.Options.DenyRE, _ = compileWebProxyFilterRE("access prohibited")
	probe.Options.MaxSize = 4
	msg, err := probe.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["loss"] != float64(1) {
		t.Fatalf("truncated matching response was not counted as loss: %+v", msg.Data[0])
	}
}

func TestWebProxyFilterDoesNotDrainPastResponseLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "Access Denied")
		flusher.Flush()
		chunk := strings.Repeat("x", 1024)
		for {
			if _, err := fmt.Fprint(w, chunk); err != nil {
				return
			}
			flusher.Flush()
			select {
			case <-r.Context().Done():
				return
			default:
			}
		}
	}))
	defer server.Close()
	probe := testWebProxyFilterProbe(strings.TrimPrefix(server.URL, "http://"), 3)
	probe.Options.DenyRE, _ = compileWebProxyFilterRE("access denied")
	probe.Options.MaxSize = int64(len("Access Denied"))
	probe.Options.Timeout = 500 * time.Millisecond
	start := time.Now()
	msg, err := probe.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 400*time.Millisecond || msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("probe drained or timed out past maxsize: elapsed=%s row=%v", time.Since(start), msg.Data[0])
	}
}

func TestWebProxyFilterDoesNotFollowCrossOriginRedirect(t *testing.T) {
	redirected := make(chan struct{}, 1)
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected <- struct{}{}
		_, _ = fmt.Fprint(w, "access denied")
	}))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	defer source.Close()

	probe := testWebProxyFilterProbe(strings.TrimPrefix(source.URL, "http://"), 1)
	msg, err := probe.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-redirected:
		t.Fatal("cross-origin redirect was followed")
	default:
	}
	if msg.Data[0]["loss"] != float64(1) {
		t.Fatalf("cross-origin redirect was not counted as loss: %v", msg.Data[0])
	}
}

func TestWebProxyFilterRegexCompatibility(t *testing.T) {
	for _, expression := range []string{
		`(?<=firewall) denied`, `(?=denied)access`, `(blocked)\1`, `(?<word>blocked)\k<word>`,
	} {
		if _, err := compileWebProxyFilterRE(expression); err == nil || !strings.Contains(err.Error(), "Go RE2") {
			t.Fatalf("regex %q error = %v; want explicit Go RE2 limitation", expression, err)
		}
	}
	if _, err := compileWebProxyFilterRE(`[(?=]`); err != nil {
		t.Fatalf("literal look-around characters were misidentified: %v", err)
	}
}

func TestWebProxyFilterRejectsUnsafeAuthorities(t *testing.T) {
	for _, host := range []string{
		"https://example.test", "example.test/path", "user@example.test",
		"example.test?", "example.test:", "bad host",
	} {
		t.Run(host, func(t *testing.T) {
			probe := testWebProxyFilterProbe(host, 3)
			if _, err := probe.Once(context.Background()); err == nil {
				t.Fatalf("unsafe host %q was accepted", host)
			}
		})
	}
}
