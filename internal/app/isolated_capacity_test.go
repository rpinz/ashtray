package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func requireIsolatedSmokeCapacity(t *testing.T) {
	t.Helper()
	if os.Getenv("ASHTRAY_ISOLATED_SOAK") != "1" {
		t.Skip("set ASHTRAY_ISOLATED_SOAK=1 inside the constrained, network-isolated container")
	}
	for _, spec := range []struct {
		path string
		max  int64
	}{
		{"/sys/fs/cgroup/memory.max", 256 << 20},
		{"/sys/fs/cgroup/pids.max", 64},
	} {
		raw, err := os.ReadFile(spec.path)
		n, parseErr := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil || parseErr != nil || n <= 0 || n > spec.max {
			t.Fatalf("unsafe isolation limit %s: %q (%v, %v)", spec.path, raw, err, parseErr)
		}
	}
	rawCPU, err := os.ReadFile("/sys/fs/cgroup/cpu.max")
	fields := strings.Fields(string(rawCPU))
	if err != nil || len(fields) != 2 {
		t.Fatalf("unsafe CPU limit: %q (%v)", rawCPU, err)
	}
	quota, quotaErr := strconv.ParseInt(fields[0], 10, 64)
	period, periodErr := strconv.ParseInt(fields[1], 10, 64)
	if quotaErr != nil || periodErr != nil || quota <= 0 || period <= 0 || float64(quota)/float64(period) > 0.5 {
		t.Fatalf("unsafe CPU limit: %q", rawCPU)
	}
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) != 1 || interfaces[0].Flags&net.FlagLoopback == 0 {
		t.Fatalf("workload requires a loopback-only network namespace: %v (%v)", interfaces, err)
	}
}

func isolatedCPUUsage(t *testing.T) int64 {
	t.Helper()
	data, err := os.ReadFile("/sys/fs/cgroup/cpu.stat")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "usage_usec" {
			n, err := strconv.ParseInt(fields[1], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
	}
	t.Fatal("missing cgroup CPU usage")
	return 0
}

func TestIsolatedSmokeCapacity(t *testing.T) {
	requireIsolatedSmokeCapacity(t)
	ping, rrdtool := os.Getenv("REAL_FPING"), os.Getenv("REAL_RRDTOOL")
	if ping == "" || rrdtool == "" {
		t.Fatal("REAL_FPING and REAL_RRDTOOL are required")
	}
	startCPU, start := isolatedCPUUsage(t), time.Now()
	const targets = 8
	dir := t.TempDir()
	dataDir, configPath := filepath.Join(dir, "data"), filepath.Join(dir, "config")
	var config strings.Builder
	fmt.Fprintf(&config, `*** General ***
datadir = %s
offset = 0%%
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 60
*** Probes ***
+ FPing
binary = %s
hostinterval = .02
timeout = .5
*** Targets ***
probe = FPing
`, dataDir, ping)
	for i := 0; i < targets; i++ {
		fmt.Fprintf(&config, "+ target%02d\nhost = 127.0.0.1\n", i)
	}
	if err := os.WriteFile(configPath, []byte(config.String()), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, configPath)
	if err != nil {
		t.Fatal(err)
	}
	for name, output := range cfg.SmokeRRD {
		output.Command = rrdtool
		cfg.SmokeRRD[name] = output
	}
	startRuntime := func() (net.Listener, func()) {
		t.Helper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done, ready := make(chan error, 1), make(chan struct{})
		go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
		stopped := false
		stop := func() {
			t.Helper()
			if stopped {
				return
			}
			stopped = true
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("runtime shutdown: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Error("runtime did not stop")
			}
		}
		t.Cleanup(stop)
		select {
		case <-ready:
		case err := <-done:
			done <- err
			t.Fatalf("startup: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("startup timed out")
		}
		return listener, stop
	}
	listener, stop := startRuntime()
	client := &http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	startStamp := time.Now().Unix()
	soak := os.Getenv("ASHTRAY_ISOLATED_LONG_SOAK") == "1"
	duration := 8 * time.Second
	if soak {
		duration = 135 * time.Second
	}
	deadline := time.Now().Add(duration)
	var body []byte
	checks := 0
	for {
		delay := time.Until(deadline)
		if delay > 15*time.Second {
			delay = 15 * time.Second
		}
		if delay > 0 {
			time.Sleep(delay)
		}
		response, err := client.Get("http://" + listener.Addr().String() + "/fragments/targets")
		if err != nil {
			t.Fatal(err)
		}
		var readErr error
		body, readErr = io.ReadAll(response.Body)
		response.Body.Close()
		if readErr != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("dashboard: %d %v", response.StatusCode, readErr)
		}
		checks++
		if !time.Now().Before(deadline) {
			break
		}
	}
	stop()
	persisted, files := make(map[int]int64), make(map[int]os.FileInfo)
	for i := 0; i < targets; i++ {
		if !strings.Contains(string(body), fmt.Sprintf("target%02d", i)) {
			t.Fatalf("dashboard missing target %d", i)
		}
		path := filepath.Join(dataDir, fmt.Sprintf("target%02d.rrd", i))
		output, err := exec.Command(rrdtool, "lastupdate", path).Output()
		if err != nil {
			t.Fatalf("last update for target %d: %v", i, err)
		}
		lines := strings.Split(strings.TrimSpace(string(output)), "\n")
		values := strings.Fields(lines[len(lines)-1])
		if len(values) != 7 || values[2] != "0" || values[3] == "U" {
			t.Fatalf("target %d did not record successful replies: %s", i, output)
		}
		persisted[i], err = strconv.ParseInt(strings.TrimSuffix(values[0], ":"), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if persisted[i] < startStamp+5 {
			t.Fatalf("target %d did not advance across the observation window", i)
		}
		fetch, err := exec.Command(rrdtool, "fetch", path, "AVERAGE", "--start",
			strconv.FormatInt(startStamp-1, 10), "--end", strconv.FormatInt(persisted[i], 10)).CombinedOutput()
		if err != nil {
			t.Fatalf("fetch target %d: %v: %s", i, err, fetch)
		}
		known, expired, expiredKnown := 0, 0, 0
		for _, line := range strings.Split(string(fetch), "\n") {
			fields := strings.Fields(line)
			if len(fields) != 7 || !strings.HasSuffix(fields[0], ":") {
				continue
			}
			loss, lossErr := strconv.ParseFloat(fields[2], 64)
			median, medianErr := strconv.ParseFloat(fields[3], 64)
			valid := lossErr == nil && medianErr == nil && loss == 0 && !math.IsNaN(median)
			if valid {
				known++
			}
			ts, err := strconv.ParseInt(strings.TrimSuffix(fields[0], ":"), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			if ts >= startStamp+1 && ts <= persisted[i]-61 {
				expired++
				if medianErr == nil && !math.IsNaN(median) {
					expiredKnown++
				}
			}
		}
		if known < 4 {
			t.Fatalf("target %d has only %d successful intervals: %s", i, known, fetch)
		}
		if soak && (persisted[i] < startStamp+125 || checks < 9 || known < 40 || expired == 0 || expiredKnown != 0) {
			t.Fatalf("target %d retention did not span two cycles: last=%d start=%d checks=%d known=%d expired=%d retained=%d",
				i, persisted[i], startStamp, checks, known, expired, expiredKnown)
		}
		files[i], err = os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	_, stop = startRuntime()
	time.Sleep(3 * time.Second)
	stop()
	for i := 0; i < targets; i++ {
		path := filepath.Join(dataDir, fmt.Sprintf("target%02d.rrd", i))
		info, err := os.Stat(path)
		if err != nil || !os.SameFile(files[i], info) || files[i].Size() != info.Size() {
			t.Fatalf("target %d RRD was replaced: %v", i, err)
		}
		output, err := exec.Command(rrdtool, "last", path).CombinedOutput()
		if err != nil {
			t.Fatalf("read restarted target %d: %v: %s", i, err, output)
		}
		stamp, err := strconv.ParseInt(strings.TrimSpace(string(output)), 10, 64)
		if err != nil || stamp <= persisted[i] {
			t.Fatalf("target %d did not resume after restart: %q (%v)", i, output, err)
		}
	}
	peakBytes, err := os.ReadFile("/sys/fs/cgroup/memory.peak")
	if err != nil {
		t.Fatal(err)
	}
	peak, err := strconv.ParseInt(strings.TrimSpace(string(peakBytes)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d loopback targets observed for %s with %d dashboard checks and resumed after restart; retention soak=%t elapsed=%s cpu=%.3fs memory.peak=%d bytes (0.5 CPU/256 MiB/64 PID limits)",
		targets, duration, checks, soak, time.Since(start).Round(time.Millisecond), float64(isolatedCPUUsage(t)-startCPU)/1e6, peak)
}

func TestIsolatedSmokeSenderCapacity(t *testing.T) {
	requireIsolatedSmokeCapacity(t)
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Fatal("REAL_RRDTOOL is required")
	}
	const senders, samples, queued = 4, 6, 3
	start := time.Now()
	startCPU := isolatedCPUUsage(t)
	dir := t.TempDir()
	dataDir, configPath := filepath.Join(dir, "data"), filepath.Join(dir, "config")
	names := make([]string, senders)
	for i := range names {
		names[i] = fmt.Sprintf("agent%02d", i)
	}
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 60
*** Probes ***
+ FPing
binary = /not-used/fping
*** Targets ***
probe = FPing
+ target
host = 127.0.0.1
slaves = %s
nomasterpoll = yes
rawlog = %%Y%%m%%d%%H%%M%%S
`, dataDir, strings.Join(names, " "))
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, configPath)
	if err != nil {
		t.Fatal(err)
	}
	for name, output := range cfg.SmokeRRD {
		output.Command = command
		cfg.SmokeRRD[name] = output
	}
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reserved.Addr().String()
	if err := reserved.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.SmokeMaster = &SmokeMasterConfig{Listen: address, AllowProtocol2HTTP: true}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	outputs := make([]*smokeping.SlaveOutput, senders)
	source := smokeSourceID("target")
	for i, name := range names {
		secret := filepath.Join(dir, name+".secret")
		if err := os.WriteFile(secret, []byte("secret-"+name+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		cache := filepath.Join(dir, name)
		if err := os.Mkdir(cache, 0700); err != nil {
			t.Fatal(err)
		}
		cfg.SmokeMaster.Senders = append(cfg.SmokeMaster.Senders, SmokeMasterSender{Name: name, SecretFile: secret})
		outputs[i], err = smokeping.NewSlaveOutput(ctx, smokeping.SlaveConfig{
			MasterURL: "http://" + address + "/smokeping", SlaveName: name, SecretFile: secret,
			CacheDir: cache, Targets: cfg.SmokeTargets, AllowProtocol2HTTP: true,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	stamp := time.Now().Unix() - 30
	sample := func(ts int64) message.Message {
		return message.Message{Type: "fping", Source: source, TS: float64(ts), Data: []map[string]any{
			{"host": "127.0.0.1", "cnt": 3, "loss": 0.0, "data": []float64{1, 2, 3}},
		}}
	}
	spoolRecords := func(name string) []struct{ Time int64 } {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name, "ashtray-smokeping-slave.spool"))
		var spool struct {
			Records []struct{ Time int64 }
		}
		if err != nil {
			t.Fatalf("sender %s spool: %v", name, err)
		}
		if err := json.Unmarshal(data, &spool); err != nil {
			t.Fatalf("sender %s spool: %v", name, err)
		}
		return spool.Records
	}
	for _, output := range outputs {
		for i := int64(0); i < queued; i++ {
			if err := output.Emit(sample(stamp + i)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range names {
		records := spoolRecords(name)
		if len(records) != queued || records[0].Time != stamp || records[queued-1].Time != stamp+queued-1 {
			t.Fatalf("sender %s did not persist its offline sample: %+v", name, records)
		}
	}
	startReceiver := func() (net.Listener, func()) {
		t.Helper()
		dashboard, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		runCtx, stop := context.WithCancel(ctx)
		done, ready := make(chan error, 1), make(chan struct{})
		go func() { done <- RunReady(runCtx, dashboard, cfg, func() { close(ready) }) }()
		stopped := false
		closeReceiver := func() {
			if stopped {
				return
			}
			stopped = true
			stop()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("receiver shutdown: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Error("receiver did not stop")
			}
		}
		t.Cleanup(closeReceiver)
		select {
		case <-ready:
		case err := <-done:
			done <- err
			t.Fatalf("receiver startup: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("receiver startup timed out")
		}
		return dashboard, closeReceiver
	}
	dashboard, stop := startReceiver()
	errors := make(chan error, senders)
	for _, output := range outputs {
		go func(output *smokeping.SlaveOutput) {
			for i := int64(queued); i < samples; i++ {
				if err := output.Emit(sample(stamp + i)); err != nil {
					errors <- err
					return
				}
			}
			errors <- nil
		}(output)
	}
	for range outputs {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
	}
	client := &http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Get("http://" + dashboard.Addr().String() + "/fragments/targets")
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(response.Body)
	response.Body.Close()
	if readErr != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("dashboard: %d %v", response.StatusCode, readErr)
	}
	stop()
	files := make([]os.FileInfo, senders)
	for i, name := range names {
		path := filepath.Join(dataDir, "target~"+name+".rrd")
		files[i], err = os.Stat(path)
		if err != nil || !strings.Contains(string(body), name) {
			t.Fatalf("sender %s archive or dashboard unavailable: %v", name, err)
		}
		data, err := exec.Command(command, "lastupdate", path).CombinedOutput()
		if err != nil || !strings.Contains(string(data), fmt.Sprintf("%d: U 0 ", stamp+samples-1)) {
			t.Fatalf("sender %s did not replay and advance: %s (%v)", name, data, err)
		}
		fetch, err := exec.Command(command, "fetch", path, "AVERAGE", "--start",
			strconv.FormatInt(stamp-1, 10), "--end", strconv.FormatInt(stamp+samples, 10)).CombinedOutput()
		if err != nil {
			t.Fatalf("sender %s fetch: %s (%v)", name, fetch, err)
		}
		known := 0
		for _, line := range strings.Split(string(fetch), "\n") {
			fields := strings.Fields(line)
			if len(fields) != 7 || !strings.HasSuffix(fields[0], ":") {
				continue
			}
			loss, lossErr := strconv.ParseFloat(fields[2], 64)
			median, medianErr := strconv.ParseFloat(fields[3], 64)
			if lossErr == nil && medianErr == nil && loss == 0 && !math.IsNaN(median) {
				known++
			}
		}
		if known < 4 {
			t.Fatalf("sender %s has only %d known intervals: %s", name, known, fetch)
		}
		if records := spoolRecords(name); len(records) != 0 {
			t.Fatalf("sender %s did not drain its retry spool: %+v", name, records)
		}
	}
	for _, output := range outputs {
		for i := int64(0); i < queued; i++ {
			if err := output.Emit(sample(stamp + samples + i)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range names {
		records := spoolRecords(name)
		if len(records) != queued || records[0].Time != stamp+samples || records[queued-1].Time != stamp+samples+queued-1 {
			t.Fatalf("sender %s did not retain its outage sample: %+v", name, records)
		}
	}
	_, stop = startReceiver()
	for _, output := range outputs {
		if err := output.Emit(sample(stamp + samples + queued)); err != nil {
			t.Fatal(err)
		}
	}
	stop()
	for i, name := range names {
		path := filepath.Join(dataDir, "target~"+name+".rrd")
		info, err := os.Stat(path)
		if err != nil || !os.SameFile(files[i], info) {
			t.Fatalf("sender %s RRD was replaced: %v", name, err)
		}
		data, err := exec.Command(command, "last", path).CombinedOutput()
		if err != nil || strings.TrimSpace(string(data)) != strconv.FormatInt(stamp+samples+queued, 10) {
			t.Fatalf("sender %s did not resume: %s (%v)", name, data, err)
		}
		if records := spoolRecords(name); len(records) != 0 {
			t.Fatalf("sender %s did not drain its outage spool: %+v", name, records)
		}
		for offset := int64(0); offset < samples+queued+1; offset++ {
			ts := stamp + offset
			suffix := time.Unix(ts, 0).Local().Format("20060102150405")
			logPath := filepath.Join(dataDir, "target~"+name+"."+suffix+".csv")
			raw, err := os.ReadFile(logPath)
			fields := strings.Fields(string(raw))
			if err != nil || len(fields) != 7 || strings.Join(fields[1:], "\t") != "U\t0\t0.002\t0.001\t0.002\t0.003" ||
				strings.Count(string(raw), "\n") != 1 {
				t.Fatalf("sender %s rotated rawlog %s: %q (%v)", name, suffix, raw, err)
			}
			loggedAt, err := strconv.ParseInt(fields[0], 10, 64)
			if err != nil || loggedAt < ts || loggedAt > time.Now().Unix() {
				t.Fatalf("sender %s rawlog receipt time: %q (%v)", name, fields[0], err)
			}
		}
	}
	soak := os.Getenv("ASHTRAY_ISOLATED_LONG_SOAK") == "1"
	if soak {
		_, stop = startReceiver()
		ticker := time.NewTicker(time.Second)
		timer := time.NewTimer(135 * time.Second)
		soakStart := time.Now()
		first, last, emitted := int64(0), stamp+samples+queued, 0
		outage, outageCount := false, 0
		sampleTimes := make([]int64, 0, 140)
	soakLoop:
		for {
			select {
			case <-timer.C:
				ticker.Stop()
				break soakLoop
			case <-ticker.C:
				elapsed := time.Since(soakStart)
				if !outage && (outageCount == 0 && elapsed >= 35*time.Second || outageCount == 1 && elapsed >= 90*time.Second) {
					stop()
					outage = true
					outageCount++
				}
				if outage && (outageCount == 1 && elapsed >= 40*time.Second || outageCount == 2 && elapsed >= 95*time.Second) {
					for _, name := range names {
						if records := spoolRecords(name); len(records) < 3 {
							t.Fatalf("sender %s did not queue its long-soak outage: %+v", name, records)
						}
					}
					_, stop = startReceiver()
					outage = false
				}
				ts := time.Now().Unix()
				if ts <= last {
					continue
				}
				for _, output := range outputs {
					go func(output *smokeping.SlaveOutput) { errors <- output.Emit(sample(ts)) }(output)
				}
				for range outputs {
					if err := <-errors; err != nil {
						t.Fatal(err)
					}
				}
				if first == 0 {
					first = ts
				}
				last, emitted = ts, emitted+1
				sampleTimes = append(sampleTimes, ts)
			}
		}
		stop()
		if outage || outageCount != 2 || last-first < 125 || emitted < 100 {
			t.Fatalf("incomplete sender soak: first=%d last=%d emitted=%d outages=%d active=%t", first, last, emitted, outageCount, outage)
		}
		for i, name := range names {
			path := filepath.Join(dataDir, "target~"+name+".rrd")
			info, err := os.Stat(path)
			if err != nil || !os.SameFile(files[i], info) || files[i].Size() != info.Size() {
				t.Fatalf("sender %s archive changed during soak: %v", name, err)
			}
			data, err := exec.Command(command, "last", path).CombinedOutput()
			if err != nil || strings.TrimSpace(string(data)) != strconv.FormatInt(last, 10) {
				t.Fatalf("sender %s did not advance throughout soak: %s (%v)", name, data, err)
			}
			if records := spoolRecords(name); len(records) != 0 {
				t.Fatalf("sender %s did not drain its long-soak spool: %+v", name, records)
			}
			fetch, err := exec.Command(command, "fetch", path, "AVERAGE", "--start",
				strconv.FormatInt(first-1, 10), "--end", strconv.FormatInt(last, 10)).CombinedOutput()
			if err != nil {
				t.Fatalf("sender %s long-soak fetch: %s (%v)", name, fetch, err)
			}
			known, expired, expiredKnown := 0, 0, 0
			for _, line := range strings.Split(string(fetch), "\n") {
				fields := strings.Fields(line)
				if len(fields) != 7 || !strings.HasSuffix(fields[0], ":") {
					continue
				}
				ts, err := strconv.ParseInt(strings.TrimSuffix(fields[0], ":"), 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				loss, lossErr := strconv.ParseFloat(fields[2], 64)
				median, medianErr := strconv.ParseFloat(fields[3], 64)
				valid := lossErr == nil && medianErr == nil && loss == 0 && !math.IsNaN(median)
				if valid {
					known++
				}
				if ts >= first && ts <= last-61 {
					expired++
					if medianErr == nil && !math.IsNaN(median) {
						expiredKnown++
					}
				}
			}
			if known < 35 || expired == 0 || expiredKnown != 0 {
				t.Fatalf("sender %s retention: known=%d expired=%d retained=%d", name, known, expired, expiredKnown)
			}
			for _, ts := range sampleTimes {
				suffix := time.Unix(ts, 0).Local().Format("20060102150405")
				raw, err := os.ReadFile(filepath.Join(dataDir, "target~"+name+"."+suffix+".csv"))
				fields := strings.Fields(string(raw))
				if err != nil || len(fields) != 7 || strings.Join(fields[1:], "\t") != "U\t0\t0.002\t0.001\t0.002\t0.003" ||
					strings.Count(string(raw), "\n") != 1 {
					t.Fatalf("sender %s long-soak rawlog %s: %q (%v)", name, suffix, raw, err)
				}
			}
		}
		t.Logf("%d senders completed %d intervals across two retention cycles and two receiver outages", senders, emitted)
	}
	peak, err := os.ReadFile("/sys/fs/cgroup/memory.peak")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d senders replayed offline samples, sent %d intervals each with rawlog rotation and resumed after receiver restart; elapsed=%s cpu=%.3fs cgroup memory.peak=%s bytes (0.5 CPU/256 MiB/64 PID limits)",
		senders, samples+queued+1, time.Since(start).Round(time.Millisecond), float64(isolatedCPUUsage(t)-startCPU)/1e6, strings.TrimSpace(string(peak)))
}
