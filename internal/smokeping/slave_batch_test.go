package smokeping

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSlavePersistsEachAcknowledgedRecord(t *testing.T) {
	var mu sync.Mutex
	available := false
	var submissions []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		data := r.FormValue("data")
		submissions = append(submissions, data)
		if !available || strings.Contains(data, "\t102\t") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("OK"))
	}))
	defer server.Close()
	cfg := slaveFixture(t, server.URL)
	sender, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Emit(slaveSample(101)); err != nil {
		t.Fatal(err)
	}
	if err := sender.Emit(slaveSample(102)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	available = true
	submissions = nil
	mu.Unlock()
	if err := sender.flush(); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(restarted.spool.Records) != 1 || restarted.spool.Records[0].Time != 102 {
		t.Fatalf("incorrect remaining spool: %+v", restarted.spool)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(submissions) != 2 || !strings.Contains(submissions[0], "\t101\t") || !strings.Contains(submissions[1], "\t102\t") {
		t.Fatalf("incorrect per-record submissions: %q", submissions)
	}
}
