// Package publicstatus validates public status configuration and tracks one
// explicitly selected measurement stream per durable detector. It performs no
// probing, routing, maintenance handling, or public rendering.
package publicstatus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	DefaultConfirmations = 3
	MaxConfirmations     = 100
	MaxAgeLimit          = 30 * 24 * time.Hour
	// DirectoryName is the subtree to back up with the runtime state.
	DirectoryName = "ashtray-public-status"
)

// Thresholds are inclusive lower bounds. Loss is a percentage from 0 to 100;
// latency is measured in milliseconds. Both pointers must be set, including
// when a threshold is zero.
type Thresholds struct {
	Warning  *float64 `json:"warning"`
	Critical *float64 `json:"critical"`
}

// Config selects exactly one source, target and sender/vantage. Alias is the
// only configured identity exposed by Snapshot; it must itself be public-safe.
// StreamBinding optionally holds a lowercase hexadecimal SHA-256 digest of
// additional private probe configuration. Changing it rejects the checkpoint
// without changing StatePath. Zero confirmation counts default to three.
// MaxAge is positive and at most MaxAgeLimit; samples become stale at MaxAge.
type Config struct {
	Alias, Source, Target, Sender string
	StreamBinding                 string `json:",omitempty"`
	Loss                          Thresholds
	Latency                       *Thresholds
	EntryConfirmations            int
	RecoveryConfirmations         int
	MaxAge                        time.Duration
}

func validText(s string, max int) bool {
	return s != "" && len(s) <= max && utf8.ValidString(s) &&
		strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func checkThresholds(t Thresholds, max float64) bool {
	return t.Warning != nil && t.Critical != nil &&
		!math.IsNaN(*t.Warning) && !math.IsNaN(*t.Critical) &&
		!math.IsInf(*t.Warning, 0) && !math.IsInf(*t.Critical, 0) &&
		*t.Warning >= 0 && *t.Warning < *t.Critical && *t.Critical <= max
}

func (c Config) normalized() (Config, error) {
	if !validText(c.Alias, 256) || !validText(c.Source, 1024) ||
		!validText(c.Target, 1024) || !validText(c.Sender, 1024) {
		return Config{}, errors.New("alias, source, target and sender are required")
	}
	if c.StreamBinding != "" {
		binding, err := hex.DecodeString(c.StreamBinding)
		if err != nil || len(binding) != sha256.Size || hex.EncodeToString(binding) != c.StreamBinding {
			return Config{}, errors.New("stream binding must be a lowercase hexadecimal SHA-256 digest")
		}
	}
	if !checkThresholds(c.Loss, 100) || (c.Latency != nil && !checkThresholds(*c.Latency, math.MaxFloat64)) {
		return Config{}, errors.New("invalid or missing warning/critical thresholds")
	}
	if c.MaxAge <= 0 || c.MaxAge > MaxAgeLimit {
		return Config{}, errors.New("max age must be positive and no greater than 30 days")
	}
	if c.EntryConfirmations == 0 {
		c.EntryConfirmations = DefaultConfirmations
	}
	if c.RecoveryConfirmations == 0 {
		c.RecoveryConfirmations = DefaultConfirmations
	}
	if c.EntryConfirmations < 1 || c.EntryConfirmations > MaxConfirmations ||
		c.RecoveryConfirmations < 1 || c.RecoveryConfirmations > MaxConfirmations {
		return Config{}, errors.New("confirmation counts out of bounds")
	}
	// Copy pointed-to values so subsequent caller mutation cannot change the
	// semantics after the checkpoint has been bound.
	lw, lc := *c.Loss.Warning, *c.Loss.Critical
	c.Loss = Thresholds{&lw, &lc}
	if c.Latency != nil {
		lw, lc := *c.Latency.Warning, *c.Latency.Critical
		c.Latency = &Thresholds{&lw, &lc}
	}
	return c, nil
}

// Validate checks a single operator configuration without opening state.
func (c Config) Validate() error {
	_, err := c.normalized()
	return err
}

// ValidateConfigs also rejects duplicate aliases and duplicate stream identities.
func ValidateConfigs(configs []Config) error {
	aliases := make(map[string]bool)
	streams := make(map[[3]string]bool)
	for i, c := range configs {
		if err := c.Validate(); err != nil {
			return fmt.Errorf("config %d: %w", i, err)
		}

		key := [3]string{c.Source, c.Target, c.Sender}
		if aliases[c.Alias] || streams[key] {
			return fmt.Errorf("config %d: duplicate alias or stream", i)
		}
		aliases[c.Alias], streams[key] = true, true
	}
	return nil
}

// StatePath returns the dedicated checkpoint path for a stream. EnsureStateDir
// can create its owner-private parent directories before Open.
// Back up the entire DirectoryName subtree, including its lock files. A change
// to other configuration does not change this path and is rejected on reopen.
func StatePath(runtimeDir string, cfg Config) (string, error) {
	if !filepath.IsAbs(runtimeDir) || filepath.Clean(runtimeDir) != runtimeDir {
		return "", errors.New("runtime directory must be a clean absolute path")
	}
	if err := cfg.Validate(); err != nil {
		return "", err
	}
	data, err := json.Marshal([3]string{cfg.Source, cfg.Target, cfg.Sender})
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return filepath.Join(runtimeDir, DirectoryName, hex.EncodeToString(hash[:]), "state.json"), nil
}
