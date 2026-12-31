package rrd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/rpinz/ashtray/internal/dynamicaddr"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/timeseries"
)

// SmokeConfig defines an opt-in SmokePing-compatible RRD output.
type SmokeConfig struct {
	BaseDir            string
	Command            string
	Filename           string
	Step               int
	Pings              int
	Archives           []string
	CreateDirs         bool
	DynamicAddressFile string
}

// SmokeOutput writes one multi-data-source RRD per target.
type SmokeOutput struct {
	config SmokeConfig
	ctx    context.Context
	mu     sync.Mutex
}

// NewSmoke validates a SmokePing-compatible output.
func NewSmoke(ctx context.Context, cfg SmokeConfig) (*SmokeOutput, error) {
	if cfg.Command == "" || cfg.Filename == "" || cfg.Step <= 0 || cfg.Step > math.MaxInt32/2 ||
		cfg.Pings < 1 || cfg.Pings > 1000 || len(cfg.Archives) == 0 {
		return nil, errors.New("smokeping_rrd requires a command, filename, positive step, 1-1000 pings and archives")
	}
	for _, archive := range cfg.Archives {
		if !strings.HasPrefix(archive, "RRA:") {
			return nil, fmt.Errorf("invalid RRD archive %q", archive)
		}
	}
	if _, err := exec.LookPath(cfg.Command); err != nil {
		return nil, fmt.Errorf("rrdtool not found: %w", err)
	}
	cfg.Archives = append([]string(nil), cfg.Archives...)
	return &SmokeOutput{config: cfg, ctx: ctx}, nil
}

// Get reads a SmokePing median or loss history, converted to Ashtray units.
func (o *SmokeOutput) Get(ctx context.Context, filename, field string, from, until int64) (timeseries.Series, error) {
	if from >= until || (field != "median" && field != "loss") {
		return timeseries.Series{}, errors.New("invalid SmokePing history request")
	}
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(o.config.BaseDir, filename)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	info, err := o.info(ctx, filename)
	if err != nil {
		return timeseries.Series{}, err
	}
	if err := validateSmokeInfo(info, o.config.Step, o.config.Pings); err != nil {
		return timeseries.Series{}, fmt.Errorf("RRD %q: %w", filename, err)
	}
	series, err := fetchRRD(ctx, o.config.Command, filename, field, from, until)
	if err != nil {
		return timeseries.Series{}, err
	}
	for i, value := range series.Values {
		if field == "median" {
			series.Values[i] = value * 1000
		} else {
			series.Values[i] = value / float64(o.config.Pings)
		}
		if math.IsInf(series.Values[i], 0) {
			return timeseries.Series{}, fmt.Errorf("RRD %s value overflow", field)
		}
	}
	return series, nil
}

// LastUpdate reads the latest timestamp of an existing compatible RRD.
func (o *SmokeOutput) LastUpdate(ctx context.Context, filename string) (int64, bool, error) {
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(o.config.BaseDir, filename)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	info, exists, err := o.existingSmokeInfo(ctx, filename)
	if err != nil || !exists {
		return 0, exists, err
	}
	ts, err := smokeLastTimestamp(info, filename)
	return ts, err == nil, err
}

func (o *SmokeOutput) existingSmokeInfo(ctx context.Context, filename string) (string, bool, error) {
	if stat, err := os.Stat(filename); errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	} else if err != nil {
		return "", false, fmt.Errorf("stat RRD %q: %w", filename, err)
	} else if !stat.Mode().IsRegular() {
		return "", false, fmt.Errorf("RRD %q is not a regular file", filename)
	}
	info, err := o.info(ctx, filename)
	if err != nil {
		return "", false, err
	}
	if err := validateSmokeInfo(info, o.config.Step, o.config.Pings); err != nil {
		return "", false, fmt.Errorf("RRD %q: %w", filename, err)
	}
	return info, true, nil
}

func smokeLastTimestamp(info, filename string) (int64, error) {
	for _, line := range strings.Split(info, "\n") {
		if value, ok := strings.CutPrefix(line, "last_update = "); ok {
			ts, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return 0, fmt.Errorf("RRD %q: invalid last_update", filename)
			}
			return ts, nil
		}
	}
	return 0, fmt.Errorf("RRD %q: missing last_update", filename)
}

func smokeNames(pings int) []string {
	names := []string{"uptime", "loss", "median"}
	for i := 1; i <= pings; i++ {
		names = append(names, "ping"+strconv.Itoa(i))
	}
	return names
}

func (o *SmokeOutput) createArgs(filename string, ts int64) []string {
	args := []string{"create", filename, "--no-overwrite", "--start", strconv.FormatInt(ts-1, 10), "--step", strconv.Itoa(o.config.Step)}
	for _, name := range smokeNames(o.config.Pings) {
		maximum := "U"
		if name == "loss" {
			maximum = strconv.Itoa(o.config.Pings)
		}
		args = append(args, fmt.Sprintf("DS:%s:GAUGE:%d:0:%s", name, 2*o.config.Step, maximum))
	}
	return append(args, o.config.Archives...)
}

// SmokeValues converts one fping row into SmokePing's RRD update fields.
func SmokeValues(row map[string]any, pings int) ([]string, error) {
	count, err := message.Number(row["cnt"])
	if err != nil || count != float64(pings) {
		return nil, fmt.Errorf("expected %d ping attempts", pings)
	}
	raw, err := json.Marshal(row["data"])
	if err != nil {
		return nil, fmt.Errorf("encode ping samples: %w", err)
	}
	var data []json.Number
	if err := json.Unmarshal(raw, &data); err != nil || data == nil || len(data) > pings {
		return nil, errors.New("invalid ping samples")
	}
	values := make([]float64, len(data))
	for i, value := range data {
		n, err := value.Float64()
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
			return nil, fmt.Errorf("invalid ping sample %d", i)
		}
		values[i] = n / 1000
	}
	loss, err := message.Number(row["loss"])
	if err != nil || loss < 0 || loss > 1 || math.Abs(loss-float64(pings-len(values))/float64(pings)) > 1e-9 {
		return nil, errors.New("packet loss does not match ping samples")
	}
	sort.Float64s(values)
	result := []string{"U", strconv.Itoa(pings - len(values)), "U"}
	if len(values) > 0 {
		result[2] = strconv.FormatFloat(values[len(values)/2], 'g', -1, 64)
	}
	padding := (pings - len(values)) / 2
	for i := 0; i < pings; i++ {
		if i >= padding && i-padding < len(values) {
			result = append(result, strconv.FormatFloat(values[i-padding], 'g', -1, 64))
		} else {
			result = append(result, "U")
		}
	}
	return result, nil
}

// Emit validates each target's schema before writing SmokePing-format samples.
func (o *SmokeOutput) Emit(msg message.Message) error {
	if msg.Type != "fping" || msg.Source == "" || math.IsNaN(msg.TS) || math.IsInf(msg.TS, 0) ||
		msg.TS >= float64(math.MaxInt64) || msg.TS <= float64(math.MinInt64)+1 {
		return errors.New("smokeping_rrd requires an fping message with source and finite timestamp")
	}
	type update struct {
		filename string
		values   []string
	}
	var updates []update
	seen := make(map[string]bool)
	for i, row := range msg.Data {
		if row == nil {
			continue
		}
		if host, ok := row["host"].(string); !ok || host == "" {
			return fmt.Errorf("row %d: missing host", i)
		}
		values, err := SmokeValues(row, o.config.Pings)
		if err != nil {
			return fmt.Errorf("row %d: %w", i, err)
		}
		if o.config.DynamicAddressFile != "" {
			mtime, ok := row[dynamicaddr.ModTimeField].(int64)
			if !ok {
				return fmt.Errorf("row %d: missing dynamic address snapshot", i)
			}
			if values[2] != "U" && int64(msg.TS) >= mtime {
				values[0] = strconv.FormatUint(uint64(int64(msg.TS))-uint64(mtime), 10)
			}
		}
		filename, err := timeseries.Filename(o.config.Filename, "", msg, row)
		if err != nil || filename == "" {
			return fmt.Errorf("row %d: invalid filename: %v", i, err)
		}
		if !filepath.IsAbs(filename) {
			filename = filepath.Join(o.config.BaseDir, filename)
		}
		filename = filepath.Clean(filename)
		if seen[filename] {
			return fmt.Errorf("row %d: duplicate RRD filename %q", i, filename)
		}
		seen[filename] = true
		updates = append(updates, update{filename: filename, values: values})
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, update := range updates {
		if _, err := os.Stat(update.filename); errors.Is(err, os.ErrNotExist) {
			if o.config.CreateDirs {
				if err := os.MkdirAll(filepath.Dir(update.filename), 0750); err != nil {
					return fmt.Errorf("create RRD directory: %w", err)
				}
			}
			if err := o.run(o.createArgs(update.filename, int64(msg.TS))); err != nil {
				return err
			}
		} else if err != nil {
			return fmt.Errorf("stat RRD %q: %w", update.filename, err)
		}
		info, err := o.info(o.ctx, update.filename)
		if err != nil {
			return err
		}
		if err := validateSmokeInfo(info, o.config.Step, o.config.Pings); err != nil {
			return fmt.Errorf("RRD %q: %w", update.filename, err)
		}
	}
	for _, update := range updates {
		point := strconv.FormatInt(int64(msg.TS), 10) + ":" + strings.Join(update.values, ":")
		if err := o.run([]string{"update", update.filename, point}); err != nil {
			return err
		}
	}
	return nil
}

// UpdateRaw writes one already encoded SmokePing update. Repeating the latest
// identical update is safe, but older updates cannot be verified from an RRD.
func (o *SmokeOutput) UpdateRaw(timestamp int64, values []string) error {
	_, err := o.ApplyRaw(timestamp, values)
	return err
}

// ApplyRaw reports whether the update was newly written rather than a retry.
func (o *SmokeOutput) ApplyRaw(timestamp int64, values []string) (bool, error) {
	if err := o.validateRaw(timestamp, values); err != nil {
		return false, err
	}
	filename := o.rawFilename()
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, err := os.Stat(filename); errors.Is(err, os.ErrNotExist) {
		if o.config.CreateDirs {
			if err := os.MkdirAll(filepath.Dir(filename), 0750); err != nil {
				return false, fmt.Errorf("create RRD directory: %w", err)
			}
		}
		if err := o.createRawAtomic(filename, timestamp); err != nil {
			return false, err
		}
	} else if err != nil {
		return false, fmt.Errorf("stat RRD %q: %w", filename, err)
	}
	applied, err := o.checkRawExisting(filename, timestamp, values)
	if err != nil || applied {
		return false, err
	}
	if err := o.run([]string{"update", filename, strconv.FormatInt(timestamp, 10) + ":" + strings.Join(values, ":")}); err != nil {
		return false, err
	}
	return true, nil
}

func (o *SmokeOutput) createRawAtomic(filename string, timestamp int64) error {
	dir, err := os.MkdirTemp(filepath.Dir(filename), ".ashtray-rrd-")
	if err != nil {
		return fmt.Errorf("create temporary RRD directory: %w", err)
	}
	defer os.Remove(dir)
	temp := filepath.Join(dir, "pending.rrd")
	defer os.Remove(temp)
	if err := o.run(o.createArgs(temp, timestamp)); err != nil {
		return err
	}
	info, err := o.info(o.ctx, temp)
	if err != nil {
		return err
	}
	if err := validateSmokeInfo(info, o.config.Step, o.config.Pings); err != nil {
		return fmt.Errorf("new RRD: %w", err)
	}
	if err := os.Link(temp, filename); err != nil {
		return fmt.Errorf("publish new RRD: %w", err)
	}
	return nil
}

// CheckRaw verifies an update against an existing RRD without writing it.
func (o *SmokeOutput) CheckRaw(timestamp int64, values []string) error {
	if err := o.validateRaw(timestamp, values); err != nil {
		return err
	}
	filename := o.rawFilename()
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, err := os.Stat(filename); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat RRD %q: %w", filename, err)
	}
	_, err := o.checkRawExisting(filename, timestamp, values)
	return err
}

func (o *SmokeOutput) validateRaw(timestamp int64, values []string) error {
	if timestamp < 1 || len(values) != o.config.Pings+3 {
		return errors.New("invalid raw SmokePing update")
	}
	for _, value := range values {
		if value == "U" {
			continue
		}
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return errors.New("invalid raw SmokePing value")
		}
	}
	return nil
}

func (o *SmokeOutput) rawFilename() string {
	filename := o.config.Filename
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(o.config.BaseDir, filename)
	}
	return filename
}

// RawIdentity identifies the RRD configuration used for raw receiver updates.
func (o *SmokeOutput) RawIdentity() (string, error) {
	filename, err := filepath.Abs(o.rawFilename())
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s\x00%d\x00%d", filename, o.config.Step, o.config.Pings), nil
}

// SyncRaw flushes a receiver update and its containing directory.
func (o *SmokeOutput) SyncRaw() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	filename := o.rawFilename()
	file, err := os.Open(filename)
	if err != nil {
		return fmt.Errorf("open RRD for sync: %w", err)
	}
	err = file.Sync()
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("sync RRD: %w", err)
	}
	dir, err := os.Open(filepath.Dir(filename))
	if err != nil {
		return fmt.Errorf("open RRD directory for sync: %w", err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("sync RRD directory: %w", err)
	}
	return nil
}

// checkRawExisting reports whether the last RRD update already matches.
func (o *SmokeOutput) checkRawExisting(filename string, timestamp int64, values []string) (bool, error) {
	info, err := o.info(o.ctx, filename)
	if err != nil {
		return false, err
	}
	if err := validateSmokeInfo(info, o.config.Step, o.config.Pings); err != nil {
		return false, fmt.Errorf("RRD %q: %w", filename, err)
	}
	raw, err := readRRDOutput(o.ctx, o.config.Command, 4<<20, "lastupdate", filename)
	if err != nil {
		return false, err
	}
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) < 2 {
		return false, errors.New("invalid rrdtool lastupdate output")
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) != len(values)+1 {
		return false, errors.New("invalid rrdtool lastupdate fields")
	}
	last, err := strconv.ParseInt(strings.TrimSuffix(fields[0], ":"), 10, 64)
	if err != nil {
		return false, errors.New("invalid rrdtool lastupdate timestamp")
	}
	if timestamp < last {
		return false, errors.New("raw SmokePing update is older than the last RRD update")
	}
	if timestamp == last {
		for i, value := range values {
			if value == "U" && fields[i+1] == "U" {
				continue
			}
			a, aErr := strconv.ParseFloat(value, 64)
			b, bErr := strconv.ParseFloat(fields[i+1], 64)
			if aErr != nil || bErr != nil || a != b {
				return false, errors.New("raw SmokePing update conflicts with the last RRD update")
			}
		}
		return true, nil
	}
	return false, nil
}

func (o *SmokeOutput) run(args []string) error {
	if args[0] == "update" {
		return runUpdate(o.ctx, o.config.Command, args)
	}
	data, err := exec.CommandContext(o.ctx, o.config.Command, args...).CombinedOutput()
	if err != nil {
		if o.ctx.Err() != nil {
			return o.ctx.Err()
		}
		return fmt.Errorf("rrdtool %s: %w: %s", args[0], err, strings.TrimSpace(string(data)))
	}
	return nil
}

func (o *SmokeOutput) info(ctx context.Context, filename string) (string, error) {
	return readRRDOutput(ctx, o.config.Command, 4<<20, "info", filename)
}

func validateSmokeInfo(info string, step, pings int) error {
	properties := make(map[string]string)
	for _, line := range strings.Split(info, "\n") {
		key, value, found := strings.Cut(line, " = ")
		if found {
			if _, duplicate := properties[key]; duplicate {
				return fmt.Errorf("duplicate RRD metadata %q", key)
			}
			properties[key] = value
		}
	}
	version := strings.Trim(properties["rrd_version"], `"`)
	if (version != "0001" && version != "0003") || properties["step"] != strconv.Itoa(step) {
		return errors.New("incompatible RRD version or step")
	}
	names := smokeNames(pings)
	indexCount := 0
	for key := range properties {
		if strings.HasPrefix(key, "ds[") && strings.HasSuffix(key, "].index") {
			indexCount++
		}
	}
	if indexCount != len(names) {
		return errors.New("incompatible RRD data source count")
	}
	for i, name := range names {
		prefix := "ds[" + name + "]."
		minimum, minErr := strconv.ParseFloat(properties[prefix+"min"], 64)
		maximum, maxErr := strconv.ParseFloat(properties[prefix+"max"], 64)
		maxOK := name == "loss" && maximum == float64(pings) || name != "loss" && math.IsNaN(maximum)
		if properties[prefix+"index"] != strconv.Itoa(i) || properties[prefix+"type"] != `"GAUGE"` ||
			properties[prefix+"minimal_heartbeat"] != strconv.Itoa(2*step) ||
			minErr != nil || minimum != 0 || maxErr != nil || !maxOK {
			return fmt.Errorf("incompatible RRD data source %q", name)
		}
	}
	return nil
}
