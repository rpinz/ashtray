package smokeping

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/rrd"
	"golang.org/x/sys/unix"
)

// SlaveTarget identifies one locally configured master target.
type SlaveTarget struct {
	Path, Host string
	Pings      int
}

// SlaveConfig configures a manually managed SmokePing protocol 2 sender.
type SlaveConfig struct {
	MasterURL, SlaveName, SecretFile, CacheDir string
	Targets                                    map[string]SlaveTarget
	AllowProtocol2HTTP                         bool
}

type slaveRecord struct {
	Path       string   `json:"path"`
	Host       string   `json:"host"`
	Time       int64    `json:"time"`
	Values     []string `json:"values"`
	Generation uint64   `json:"generation,omitempty"`
}

type slaveSpool struct {
	Version              int              `json:"version"`
	Master               string           `json:"master"`
	Name                 string           `json:"name"`
	Records              []slaveRecord    `json:"records"`
	Last                 map[string]int64 `json:"last,omitempty"`
	PerlConfigGeneration int64            `json:"perl_config_generation,omitempty"`
	PerlConfigDigest     string           `json:"perl_config_digest,omitempty"`
}

// SlaveOutput persists and submits SmokePing protocol 2 updates.
type SlaveOutput struct {
	ctx                   context.Context
	config                SlaveConfig
	secret                []byte
	client                *http.Client
	mu                    sync.Mutex
	spool                 slaveSpool
	path                  string
	maintenanceGeneration uint64
	maintenanceEnabled    bool
}

const slaveSpoolLimit = 16 << 20

// NewSlaveOutput validates the destination, secret and existing spool.
func NewSlaveOutput(ctx context.Context, cfg SlaveConfig) (*SlaveOutput, error) {
	master, err := url.Parse(cfg.MasterURL)
	if err != nil || (master.Scheme != "http" && master.Scheme != "https") || master.Host == "" ||
		master.User != nil || master.Fragment != "" || !safeName.MatchString(cfg.SlaveName) || len(cfg.Targets) == 0 ||
		!filepath.IsAbs(cfg.CacheDir) {
		return nil, errors.New("invalid SmokePing slave destination or identity")
	}
	if master.Scheme != "https" && !cfg.AllowProtocol2HTTP {
		return nil, errors.New("SmokePing sender requires HTTPS; plaintext protocol-2 requires explicit opt-in")
	}
	secret, err := readSlaveSecret(cfg.SecretFile)
	if err != nil {
		return nil, err
	}
	targets := make(map[string]SlaveTarget, len(cfg.Targets))
	paths := make(map[string]bool, len(cfg.Targets))
	for source, target := range cfg.Targets {
		if source == "" || target.Host == "" || !validSlavePath(target.Path) || target.Pings < 1 || target.Pings > 1000 {
			return nil, fmt.Errorf("invalid SmokePing slave target %q", source)
		}
		if paths[target.Path] {
			return nil, fmt.Errorf("duplicate SmokePing slave target path %q", target.Path)
		}
		paths[target.Path] = true
		targets[source] = target
	}
	cfg.Targets = targets
	o := &SlaveOutput{
		ctx: ctx, config: cfg, secret: secret,
		path:  filepath.Join(cfg.CacheDir, "ashtray-smokeping-slave.spool"),
		spool: slaveSpool{Version: 1, Master: cfg.MasterURL, Name: cfg.SlaveName},
		client: &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
	if err := o.load(); err != nil {
		return nil, err
	}
	return o, nil
}

func readSlaveSecret(path string) ([]byte, error) {
	data, err := readSecretFile(path, 4096)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimSuffix(data, []byte("\n"))
	data = bytes.TrimSuffix(data, []byte("\r"))
	if !validSecret(data) {
		return nil, errors.New("invalid SmokePing shared secret")
	}
	return data, nil
}

func validSecret(data []byte) bool {
	return len(data) > 0 && len(data) <= 4096 && !bytes.ContainsAny(data, " \t\r\n\x00")
}

func readSecretFile(path string, limit int64) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open SmokePing shared secret: %w", err)
	}
	file := os.NewFile(uintptr(fd), "shared secret")
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat SmokePing shared secret: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("SmokePing shared secret must be a regular file accessible only to its owner")
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read SmokePing shared secret: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("SmokePing secret file exceeds %d bytes", limit)
	}
	return data, nil
}

// ReadMasterSecrets reads the native name:secret file without following symlinks.
func ReadMasterSecrets(path string) (map[string][]byte, error) {
	data, err := readSecretFile(path, 1<<20)
	if err != nil {
		return nil, err
	}
	secrets := make(map[string][]byte)
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		name, secret, ok := bytes.Cut(line, []byte(":"))
		if !ok || !safeName.Match(name) || !validSecret(secret) {
			return nil, errors.New("invalid SmokePing master secrets file entry")
		}
		if _, exists := secrets[string(name)]; exists || len(secrets) >= 1024 {
			return nil, errors.New("duplicate or excessive SmokePing master secrets")
		}
		secrets[string(name)] = append([]byte(nil), secret...)
	}
	return secrets, nil
}

func validSlavePath(path string) bool {
	if path == "" {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if !safeName.MatchString(part) {
			return false
		}
	}
	return true
}

func validSlaveRecord(record slaveRecord) bool {
	return validSlavePath(record.Path) && record.Time > 0 && record.Generation <= 1 && validRawValues(record.Values)
}

func validRawValues(values []string) bool {
	if len(values) < 4 || len(values) > 1003 {
		return false
	}
	for _, value := range values {
		if value == "U" {
			continue
		}
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return false
		}
	}
	return true
}

func (o *SlaveOutput) load() error {
	fd, err := unix.Open(o.path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open SmokePing slave spool: %w", err)
	}
	file := os.NewFile(uintptr(fd), "slave spool")
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat SmokePing slave spool: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > slaveSpoolLimit {
		return errors.New("invalid SmokePing slave spool permissions or size")
	}
	data, err := io.ReadAll(io.LimitReader(file, slaveSpoolLimit+1))
	if err != nil {
		return fmt.Errorf("read SmokePing slave spool: %w", err)
	}
	if len(data) > slaveSpoolLimit {
		return errors.New("SmokePing slave spool exceeds 16 MiB")
	}
	var spool slaveSpool
	if err := json.Unmarshal(data, &spool); err != nil {
		return fmt.Errorf("invalid SmokePing slave spool: %w", err)
	}
	if spool.Version != 1 || spool.Master != o.config.MasterURL || spool.Name != o.config.SlaveName {
		return errors.New("SmokePing slave spool belongs to a different master or slave")
	}
	digest, digestErr := hex.DecodeString(spool.PerlConfigDigest)
	if spool.PerlConfigGeneration < 0 ||
		(spool.PerlConfigGeneration == 0 && spool.PerlConfigDigest != "") ||
		(spool.PerlConfigGeneration > 0 && (digestErr != nil || len(digest) != sha256.Size)) {
		return errors.New("invalid Perl sender configuration generation in spool")
	}
	targetsByPath := make(map[string]SlaveTarget, len(o.config.Targets))
	for _, target := range o.config.Targets {
		targetsByPath[target.Path] = target
	}
	for _, record := range spool.Records {
		if !validSlaveRecord(record) {
			return errors.New("invalid SmokePing slave spool record")
		}
		target, ok := targetsByPath[record.Path]
		if !ok || record.Host != target.Host || len(record.Values) != target.Pings+3 {
			return fmt.Errorf("SmokePing slave spool target %q no longer matches local configuration", record.Path)
		}
	}
	if spool.Last == nil {
		spool.Last = make(map[string]int64)
	}
	for path, ts := range spool.Last {
		if !validSlavePath(path) || ts <= 0 {
			return errors.New("invalid SmokePing slave spool timestamp")
		}
	}
	for _, record := range spool.Records {
		if record.Time > spool.Last[record.Path] {
			spool.Last[record.Path] = record.Time
		}
	}
	o.spool = spool
	return nil
}

// AcceptPerlSenderConfig durably records an authenticated, locally validated
// configuration after the existing spool has been checked against its targets.
func (o *SlaveOutput) AcceptPerlSenderConfig(cfg PerlSenderConfiguration) error {
	if cfg.Generation <= 0 || len(cfg.Assignments) != len(o.config.Targets) {
		return errors.New("invalid Perl sender configuration")
	}
	targets := make(map[string]SlaveTarget, len(o.config.Targets))
	for _, target := range o.config.Targets {
		targets[target.Path] = target
	}
	seen := make(map[string]bool, len(cfg.Assignments))
	for _, assignment := range cfg.Assignments {
		target, ok := targets[assignment.Path]
		if !ok || seen[assignment.Path] || assignment.Config == nil ||
			target.Host != assignment.Config.Host || target.Pings != assignment.Pings {
			return errors.New("Perl sender configuration does not match local targets")
		}
		seen[assignment.Path] = true
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return errors.New("invalid Perl sender configuration")
	}
	digest := sha256.Sum256(data)
	digestText := hex.EncodeToString(digest[:])
	o.mu.Lock()
	defer o.mu.Unlock()
	if cfg.Generation < o.spool.PerlConfigGeneration {
		return errors.New("stale Perl sender configuration generation")
	}
	if cfg.Generation == o.spool.PerlConfigGeneration {
		if digestText != o.spool.PerlConfigDigest {
			return errors.New("conflicting Perl sender configuration generation")
		}
		return nil
	}
	oldGeneration, oldDigest := o.spool.PerlConfigGeneration, o.spool.PerlConfigDigest
	o.spool.PerlConfigGeneration, o.spool.PerlConfigDigest = cfg.Generation, digestText
	if err := o.save(); err != nil {
		o.spool.PerlConfigGeneration, o.spool.PerlConfigDigest = oldGeneration, oldDigest
		return err
	}
	return nil
}

func (o *SlaveOutput) save() error {
	data, err := json.Marshal(o.spool)
	if err != nil {
		return err
	}
	if len(data) > slaveSpoolLimit {
		return errors.New("SmokePing slave spool exceeds 16 MiB")
	}
	file, err := os.CreateTemp(o.config.CacheDir, ".ashtray-smokeping-spool-")
	if err != nil {
		return fmt.Errorf("create SmokePing slave spool: %w", err)
	}
	temp := file.Name()
	defer os.Remove(temp)
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write SmokePing slave spool: %w", err)
	}
	if err := os.Rename(temp, o.path); err != nil {
		return fmt.Errorf("replace SmokePing slave spool: %w", err)
	}
	dir, err := os.Open(o.config.CacheDir)
	if err != nil {
		return fmt.Errorf("open SmokePing slave spool directory: %w", err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("sync SmokePing slave spool directory: %w", err)
	}
	return nil
}

// Emit stores results before attempting delivery; failed submissions remain queued.
func (o *SlaveOutput) Emit(msg message.Message) error {
	target, ok := o.config.Targets[msg.Source]
	if !ok || msg.Type != "fping" || math.IsNaN(msg.TS) || math.IsInf(msg.TS, 0) ||
		msg.TS < 1 || msg.TS >= float64(math.MaxInt64) {
		return errors.New("invalid SmokePing slave message")
	}
	var records []slaveRecord
	for _, row := range msg.Data {
		if row == nil {
			continue
		}
		if host, ok := row["host"].(string); !ok || host != target.Host {
			return errors.New("SmokePing slave host does not match configured target")
		}
		values, err := rrd.SmokeValues(row, target.Pings)
		if err != nil {
			return fmt.Errorf("SmokePing slave sample: %w", err)
		}
		records = append(records, slaveRecord{Path: target.Path, Host: target.Host, Time: int64(msg.TS), Values: values})
	}
	if len(records) != 1 {
		return errors.New("SmokePing slave requires one sample per target")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.spool.Last == nil {
		o.spool.Last = make(map[string]int64)
	}
	record := records[0]
	record.Generation = o.maintenanceGeneration
	records[0] = record
	if record.Time <= o.spool.Last[record.Path] {
		return fmt.Errorf("SmokePing slave sample for %q is not newer than the last recorded sample", record.Path)
	}
	o.spool.Records = append(o.spool.Records, records...)
	o.spool.Last[record.Path] = record.Time
	if err := o.save(); err != nil {
		return err
	}
	return o.flush()
}

// LastTimestamp returns the latest persisted sample time for a configured source.
func (o *SlaveOutput) LastTimestamp(source string) (int64, bool) {
	target, ok := o.config.Targets[source]
	if !ok {
		return 0, false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	last, ok := o.spool.Last[target.Path]
	return last, ok
}

func (o *SlaveOutput) flush() error {
	for len(o.spool.Records) != 0 {
		if err := o.submit(o.spool.Records[0]); err != nil {
			if o.ctx.Err() != nil {
				return o.ctx.Err()
			}
			logging.Printf("ashtray.smokeping.slave", "WARNING", "submission failed; %d updates retained: %v", len(o.spool.Records), err)
			return nil
		}
		o.spool.Records = o.spool.Records[1:]
		if err := o.save(); err != nil {
			return err
		}
	}
	return nil
}

// Run retries queued results independently of probe scheduling.
func (o *SlaveOutput) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			o.mu.Lock()
			err := o.flush()
			o.mu.Unlock()
			if err != nil {
				return err
			}
			timer.Reset(30 * time.Second)
		}
	}
}

func (o *SlaveOutput) submit(record slaveRecord) error {
	data := "/" + record.Path + "\t" + strconv.FormatInt(record.Time, 10) + "\t" + strings.Join(record.Values, ":")
	protocol := "2"
	var signature []byte
	if record.Generation == 0 && !o.maintenanceEnabled {
		mac := hmac.New(md5.New, o.secret)
		_, _ = mac.Write([]byte(data))
		signature = mac.Sum(nil)
	} else {
		u, err := url.Parse(o.config.MasterURL)
		if err != nil || u.Scheme != "https" || len(o.secret) < 32 || record.Generation > 1 {
			return errors.New("invalid coordinated SmokePing sample destination or generation")
		}
		protocol = "3"
		signature = maintenanceSampleMAC(o.secret, o.config.SlaveName, strconv.FormatUint(record.Generation, 10), data)
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	fields := [][2]string{{"slave", o.config.SlaveName}, {"key", hex.EncodeToString(signature)},
		{"protocol", protocol}, {"data", data}, {"config_time", "9223372036854775807"}}
	if protocol == "3" {
		fields = append(fields, [2]string{"generation", strconv.FormatUint(record.Generation, 10)})
	}
	for _, field := range fields {
		if err := writer.WriteField(field[0], field[1]); err != nil {
			return err
		}
	}
	if err := writer.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(o.ctx, http.MethodPost, o.config.MasterURL, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("User-Agent", "smokeping-slave/1.0")
	response, err := o.client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("SmokePing master request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("SmokePing master returned HTTP %d", response.StatusCode)
	}
	contentType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || contentType != "text/plain" {
		return errors.New("SmokePing master returned unsupported configuration or content type")
	}
	responseData, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	if err != nil || len(responseData) > 4096 {
		return errors.New("invalid SmokePing master response")
	}
	if strings.TrimSpace(string(responseData)) != "OK" {
		return errors.New("SmokePing master did not acknowledge the update")
	}
	if protocol == "3" {
		if len(response.Header.Values("X-Ashtray-Sample-MAC")) != 1 {
			return errors.New("coordinated SmokePing acknowledgement is missing")
		}
		reply, err := hex.DecodeString(response.Header.Get("X-Ashtray-Sample-MAC"))
		if err != nil || !hmac.Equal(reply, maintenanceSampleReplyMAC(o.secret, o.config.SlaveName, strconv.FormatUint(record.Generation, 10), data)) {
			return errors.New("coordinated SmokePing acknowledgement is invalid")
		}
	}
	return nil
}
