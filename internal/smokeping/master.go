package smokeping

import (
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/rrd"
)

// MasterConfig configures one manually synchronized protocol-2 sender.
type MasterConfig struct {
	SlaveName, SecretFile string
	JournalFile           string
	Secret                []byte
	Targets               map[string]*rrd.SmokeOutput
	Pings                 map[string]int
	ProbeConfigs          map[string]*SenderProbeConfig
	// PerlExport opts this sender into receiving an executable probe configuration.
	PerlExport         *PerlExportConfig
	AllowProtocol2HTTP bool
	RawLogs            map[string]*RawLog
	OnUpdate           func(string, int64, []string) error
	// OnAccepted observes authenticated records after successful processing.
	// It also observes accepted retries, which may contain older timestamps.
	OnAccepted func(string, int64)
	// OnAcceptedData observes the corresponding accepted values. Like
	// OnAccepted, it can receive duplicate or older records on retries.
	OnAcceptedData func(string, int64, []string)
	// OnPersistence observes journaled processing attempts per target.
	OnPersistence func(string, error)
	// DurableUpdate runs before journal checkpoints, including already-applied
	// RRD records on replay. Errors prevent acknowledgement. Requires JournalFile.
	DurableUpdate func(string, int64, []string) error
}

// Master accepts authenticated samples and writes them to separate RRDs.
type Master struct {
	name               string
	secret             []byte
	targets            map[string]*rrd.SmokeOutput
	pings              map[string]int
	probeConfigs       map[string]*SenderProbeConfig
	rawLogs            map[string]*RawLog
	mu                 sync.Mutex
	senders            map[string]*Master
	onUpdate           func(string, int64, []string) error
	onAccepted         func(string, int64)
	onAcceptedData     func(string, int64, []string)
	onPersistence      func(string, error)
	journalFile        string
	durableUpdate      func(string, int64, []string) error
	maintenance        *receiverMaintenanceRuntime
	perlExport         *perlExport
	allowProtocol2HTTP bool
}

// NewMaster validates the sender and target allowlist.
func NewMaster(cfg MasterConfig) (*Master, error) {
	if !safeName.MatchString(cfg.SlaveName) || len(cfg.Targets) == 0 || len(cfg.Pings) != len(cfg.Targets) {
		return nil, errors.New("invalid SmokePing master sender or targets")
	}
	secret := cfg.Secret
	if secret != nil {
		if cfg.SecretFile != "" || !validSecret(secret) {
			return nil, errors.New("invalid SmokePing master secret")
		}
		secret = append([]byte(nil), secret...)
	} else {
		var err error
		secret, err = readSlaveSecret(cfg.SecretFile)
		if err != nil {
			return nil, err
		}
	}
	master := &Master{name: cfg.SlaveName, secret: secret, targets: make(map[string]*rrd.SmokeOutput), pings: make(map[string]int), probeConfigs: make(map[string]*SenderProbeConfig), rawLogs: make(map[string]*RawLog), onUpdate: cfg.OnUpdate, onAccepted: cfg.OnAccepted, onAcceptedData: cfg.OnAcceptedData, onPersistence: cfg.OnPersistence, journalFile: cfg.JournalFile, durableUpdate: cfg.DurableUpdate}
	master.allowProtocol2HTTP = cfg.AllowProtocol2HTTP
	if cfg.DurableUpdate != nil && cfg.JournalFile == "" {
		return nil, errors.New("durable SmokePing callbacks require a receiver journal")
	}
	if len(cfg.RawLogs) != 0 && cfg.JournalFile == "" {
		return nil, errors.New("SmokePing receiver raw logs require a receiver journal")
	}
	if cfg.JournalFile != "" && !filepath.IsAbs(cfg.JournalFile) {
		return nil, errors.New("SmokePing master journal path must be absolute")
	}
	for path, target := range cfg.Targets {
		pings := cfg.Pings[path]
		if !validSlavePath(path) || target == nil || pings < 1 || pings > 1000 {
			return nil, fmt.Errorf("invalid SmokePing master target %q", path)
		}
		master.targets[path], master.pings[path] = target, pings
		if probe := cfg.ProbeConfigs[path]; probe != nil {
			copy := *probe
			if probe.HostIntervalMillis != nil {
				value := *probe.HostIntervalMillis
				copy.HostIntervalMillis = &value
			}
			if probe.TimeoutMillis != nil {
				value := *probe.TimeoutMillis
				copy.TimeoutMillis = &value
			}
			if probe.AnotherDNS != nil {
				value := *probe.AnotherDNS
				copy.AnotherDNS = &value
			}
			if probe.AnotherSSH != nil {
				value := *probe.AnotherSSH
				copy.AnotherSSH = &value
			}
			if probe.SSH != nil {
				value := *probe.SSH
				copy.SSH = &value
			}
			if probe.TraceroutePing != nil {
				value := *probe.TraceroutePing
				copy.TraceroutePing = &value
			}
			if probe.IRTT != nil {
				value := *probe.IRTT
				copy.IRTT = &value
			}
			if probe.Qstat != nil {
				value := *probe.Qstat
				copy.Qstat = &value
			}
			if probe.SipSak != nil {
				value := *probe.SipSak
				copy.SipSak = &value
			}
			if probe.EchoPing != nil {
				value := *probe.EchoPing
				copy.EchoPing = &value
			}
			if probe.WebProxyFilter != nil {
				value := *probe.WebProxyFilter
				value.MoreHosts = append([]string(nil), value.MoreHosts...)
				copy.WebProxyFilter = &value
			}
			if probe.SendEmail != nil {
				value := *probe.SendEmail
				copy.SendEmail = &value
			}
			master.probeConfigs[path] = &copy
		}
	}
	for path, rawlog := range cfg.RawLogs {
		if master.targets[path] == nil || rawlog == nil || rawlog.config.Pings != master.pings[path] {
			return nil, fmt.Errorf("invalid SmokePing master rawlog target %q", path)
		}
		master.rawLogs[path] = rawlog
	}
	if cfg.PerlExport != nil {
		for path := range cfg.ProbeConfigs {
			if _, ok := cfg.Targets[path]; !ok {
				return nil, fmt.Errorf("Perl export probe settings for unknown target %q", path)
			}
		}
		export, err := buildPerlExport(*cfg.PerlExport, master.pings, master.probeConfigs)
		if err != nil {
			return nil, err
		}
		master.perlExport = export
	}
	return master, nil
}

// NewMasterGroup creates a receiver for multiple independently authenticated senders.
func NewMasterGroup(configs []MasterConfig) (*Master, error) {
	if len(configs) == 0 || len(configs) > 64 {
		return nil, errors.New("SmokePing master requires 1-64 senders")
	}
	group := &Master{senders: make(map[string]*Master, len(configs))}
	for _, cfg := range configs {
		if _, exists := group.senders[cfg.SlaveName]; exists {
			return nil, fmt.Errorf("duplicate SmokePing sender %q", cfg.SlaveName)
		}
		master, err := NewMaster(cfg)
		if err != nil {
			return nil, fmt.Errorf("SmokePing sender %q: %w", cfg.SlaveName, err)
		}
		for _, other := range group.senders {
			if (master.perlExport != nil || other.perlExport != nil) && hmac.Equal(master.secret, other.secret) {
				return nil, errors.New("Perl export sender must have a distinct shared secret")
			}
		}
		group.senders[cfg.SlaveName] = master
	}
	return group, nil
}

// ServeHTTP accepts SmokePing protocol 2 multipart POSTs.
func (m *Master) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/smokeping/maintenance" {
		if m.senders != nil && len(m.senders) == 1 {
			for _, sender := range m.senders {
				m = sender
			}
		}
		if m.maintenance == nil {
			http.NotFound(w, r)
			return
		}
		m.maintenance.control.ServeHTTP(w, r)
		return
	}
	if r.URL.Path == "/smokeping/assignments" {
		m.serveAssignments(w, r)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/smokeping" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, (16<<20)+(64<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "invalid multipart request", http.StatusBadRequest)
		return
	}
	fields := make(map[string]string)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			http.Error(w, "invalid multipart request", http.StatusBadRequest)
			return
		}
		name := part.FormName()
		limit := int64(4096)
		if name == "data" {
			limit = 16 << 20
		}
		if name != "data" && name != "slave" && name != "key" && name != "protocol" && name != "config_time" && name != "generation" || part.FileName() != "" {
			http.Error(w, "invalid multipart field", http.StatusBadRequest)
			return
		}
		if _, exists := fields[name]; exists {
			http.Error(w, "duplicate multipart field", http.StatusBadRequest)
			return
		}
		data, err := io.ReadAll(io.LimitReader(part, limit+1))
		if err != nil || int64(len(data)) > limit {
			http.Error(w, "multipart field too large", http.StatusBadRequest)
			return
		}
		fields[name] = string(data)
	}
	if !((len(fields) == 5 && fields["protocol"] == "2") ||
		(len(fields) == 6 && fields["protocol"] == "3" &&
			(fields["generation"] == "0" || fields["generation"] == "1"))) {
		http.Error(w, "invalid sender or protocol", http.StatusUnauthorized)
		return
	}
	if _, ok := fields["data"]; !ok {
		http.Error(w, "missing data", http.StatusBadRequest)
		return
	}
	if m.senders != nil {
		m = m.senders[fields["slave"]]
		if m == nil {
			http.Error(w, "invalid sender or protocol", http.StatusUnauthorized)
			return
		}
	}
	if fields["slave"] != m.name {
		http.Error(w, "invalid sender or protocol", http.StatusUnauthorized)
		return
	}
	if fields["protocol"] == "2" && r.TLS == nil && !m.allowProtocol2HTTP {
		http.Error(w, "protocol-2 requires TLS", http.StatusForbidden)
		return
	}
	configTime, err := strconv.ParseInt(fields["config_time"], 10, 64)
	if err != nil {
		http.Error(w, "invalid config_time", http.StatusBadRequest)
		return
	}
	signature, err := hex.DecodeString(fields["key"])
	var expected []byte
	if fields["protocol"] == "2" {
		mac := hmac.New(md5.New, m.secret)
		_, _ = mac.Write([]byte(fields["data"]))
		expected = mac.Sum(nil)
	} else if m.maintenance != nil && r.TLS != nil {
		expected = maintenanceSampleMAC(m.secret, m.name, fields["generation"], fields["data"])
	}
	if err != nil || expected == nil || !hmac.Equal(signature, expected) {
		http.Error(w, "authentication failed", http.StatusUnauthorized)
		return
	}
	export := fields["protocol"] == "2" && m.perlExport != nil && configTime < m.perlExport.generation
	if export && r.TLS == nil {
		http.Error(w, "Perl configuration export requires TLS", http.StatusForbidden)
		return
	}
	// Empty protocol-2 polls are permitted only for opted-in senders. An
	// up-to-date poll receives OK; all nonempty batches follow normal replay
	// and maintenance processing before any success response.
	if fields["data"] != "" || fields["protocol"] != "2" || m.perlExport == nil {
		updates, err := m.parseUpdates(fields["data"])
		if err != nil {
			http.Error(w, "invalid SmokePing data", http.StatusBadRequest)
			return
		}
		apply := func() error { return m.applyUpdates(fields["data"], updates) }
		if m.maintenance != nil {
			var generation uint64
			if fields["protocol"] == "3" && fields["generation"] == "1" {
				generation = 1
			}
			err = m.maintenance.apply(time.Now(), generation, updates, apply)
		} else {
			err = apply()
		}
		if err != nil {
			logging.Printf("ashtray.smokeping.master", "WARNING", "sender %q update failed: %v", m.name, err)
			http.Error(w, "SmokePing update failed", http.StatusConflict)
			return
		}
	}
	if export {
		mac := hmac.New(md5.New, m.secret)
		_, _ = mac.Write([]byte(m.perlExport.body))
		w.Header().Set("Content-Type", "application/smokeping-config")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Protocol", "2")
		w.Header().Set("Key", hex.EncodeToString(mac.Sum(nil)))
		_, _ = io.WriteString(w, m.perlExport.body)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	if fields["protocol"] == "3" {
		w.Header().Set("X-Ashtray-Sample-MAC", hex.EncodeToString(maintenanceSampleReplyMAC(m.secret, m.name, fields["generation"], fields["data"])))
	}
	_, _ = io.WriteString(w, "OK\n")
}

func (m *Master) applyUpdates(data string, updates []slaveRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.journalFile != "" {
		if err := m.applyJournaled(data, updates); err != nil {
			return err
		}
		m.accepted(updates)
		return nil
	}
	if len(updates) > 1 {
		checked := make(map[string]bool)
		for _, update := range updates {
			if checked[update.Path] {
				continue
			}
			if err := m.targets[update.Path].CheckRaw(update.Time, update.Values); err != nil {
				return fmt.Errorf("target %q preflight: %w", update.Path, err)
			}
			checked[update.Path] = true
		}
	}
	for _, update := range updates {
		applied, err := m.targets[update.Path].ApplyRaw(update.Time, update.Values)
		if err != nil {
			return fmt.Errorf("target %q: %w", update.Path, err)
		}
		if applied && m.onUpdate != nil {
			if err := m.onUpdate(update.Path, update.Time, update.Values); err != nil {
				logging.Printf("ashtray.smokeping.master", "WARNING", "sender %q target %q post-update processing failed: %v", m.name, update.Path, err)
			}
		}
	}
	m.accepted(updates)
	return nil
}

func (m *Master) accepted(updates []slaveRecord) {
	if m.onAccepted == nil && m.onAcceptedData == nil {
		return
	}
	for _, update := range updates {
		if m.onAccepted != nil {
			m.onAccepted(update.Path, update.Time)
		}
		if m.onAcceptedData != nil {
			m.onAcceptedData(update.Path, update.Time, append([]string(nil), update.Values...))
		}
	}
}

func (m *Master) parseUpdates(data string) ([]slaveRecord, error) {
	if data == "" {
		return nil, errors.New("no results")
	}
	if strings.Count(data, "\n") >= 10000 {
		return nil, errors.New("too many updates")
	}
	lines := strings.Split(data, "\n")
	updates := make([]slaveRecord, 0, len(lines))
	lastByTarget := make(map[string]int64)
	latestAllowed := time.Now().Add(5 * time.Minute).Unix()
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 || !strings.HasPrefix(fields[0], "/") {
			return nil, errors.New("invalid update")
		}
		path := strings.TrimPrefix(fields[0], "/")
		pings, ok := m.pings[path]
		if !ok {
			return nil, errors.New("unknown target")
		}
		timestamp, err := strconv.ParseInt(fields[1], 10, 64)
		record := slaveRecord{Path: path, Time: timestamp, Values: strings.Split(fields[2], ":")}
		if err != nil || !validSlaveRecord(record) || len(record.Values) != pings+3 || timestamp > latestAllowed || timestamp <= lastByTarget[path] {
			return nil, errors.New("invalid or out-of-order update")
		}
		if record.Values[1] != "U" {
			loss, err := strconv.Atoi(record.Values[1])
			if err != nil || loss < 0 || loss > pings {
				return nil, errors.New("invalid loss")
			}
		}
		lastByTarget[path] = timestamp
		updates = append(updates, record)
	}
	return updates, nil
}
