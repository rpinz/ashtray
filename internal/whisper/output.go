// Package whisper writes standard Whisper database files.
package whisper

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	gowhisper "github.com/go-graphite/go-whisper"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/timeseries"
)

var filesMu sync.Mutex

// Config contains Whisper archive settings.
type Config struct {
	BaseDir           string
	Filename          string
	Field             string
	Retention         []string
	AggregationMethod string
	XFilesFactor      float32
	Sparse            bool
}

// Output writes to standard Whisper files.
type Output struct {
	config     Config
	retentions gowhisper.Retentions
	method     gowhisper.AggregationMethod
}

// New validates archive settings.
func New(cfg Config) (*Output, error) {
	if cfg.Filename == "" || cfg.Field == "" || len(cfg.Retention) == 0 || math.IsNaN(float64(cfg.XFilesFactor)) || cfg.XFilesFactor < 0 || cfg.XFilesFactor > 1 {
		return nil, errors.New("whisper requires filename, field, retention and x_files_factor between 0 and 1")
	}
	retentions, err := gowhisper.ParseRetentionDefs(strings.Join(cfg.Retention, ","))
	if err != nil {
		return nil, fmt.Errorf("invalid Whisper retention: %w", err)
	}
	method := gowhisper.ParseAggregationMethod(cfg.AggregationMethod)
	if method == gowhisper.Unknown {
		return nil, fmt.Errorf("invalid Whisper aggregation method %q", cfg.AggregationMethod)
	}
	return &Output{config: cfg, retentions: retentions, method: method}, nil
}

// Get reads a time range from an existing Whisper database.
func (o *Output) Get(filename string, from, until int64) (timeseries.Series, error) {
	if from > until || int64(int(from)) != from || int64(int(until)) != until {
		return timeseries.Series{}, errors.New("invalid Whisper time range")
	}
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(o.config.BaseDir, filename)
	}
	filesMu.Lock()
	defer filesMu.Unlock()
	db, err := gowhisper.Open(filename)
	if err != nil {
		return timeseries.Series{}, fmt.Errorf("open Whisper %q: %w", filename, err)
	}
	data, fetchErr := db.Fetch(int(from), int(until))
	closeErr := db.Close()
	if fetchErr != nil || closeErr != nil {
		return timeseries.Series{}, errors.Join(fetchErr, closeErr)
	}
	if data == nil {
		return timeseries.Series{}, errors.New("Whisper range is outside retention")
	}
	return timeseries.Series{
		From: int64(data.FromTime()), Until: int64(data.UntilTime()), Step: int64(data.Step()),
		Values: data.Values(),
	}, nil
}

// Emit creates missing databases and updates each nonempty field value.
func (o *Output) Emit(msg message.Message) error {
	if math.IsNaN(msg.TS) || math.IsInf(msg.TS, 0) || msg.TS >= float64(math.MaxInt64) || msg.TS <= float64(math.MinInt64) {
		return errors.New("invalid Whisper timestamp")
	}
	if int64(int(int64(msg.TS))) != int64(msg.TS) {
		return errors.New("Whisper timestamp is outside the platform integer range")
	}
	filesMu.Lock()
	defer filesMu.Unlock()
	for _, row := range msg.Data {
		if row == nil {
			continue
		}
		filename, err := timeseries.Filename(o.config.Filename, o.config.Field, msg, row)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(filename) {
			filename = filepath.Join(o.config.BaseDir, filename)
		}
		var db *gowhisper.Whisper
		_, statErr := os.Stat(filename)
		if errors.Is(statErr, os.ErrNotExist) {
			db, err = gowhisper.CreateWithOptions(filename, o.retentions, o.method, o.config.XFilesFactor, &gowhisper.Options{Sparse: o.config.Sparse})
		} else if statErr == nil {
			db, err = gowhisper.Open(filename)
		} else {
			err = statErr
		}
		if err != nil {
			return fmt.Errorf("open Whisper %q: %w", filename, err)
		}
		value := row[o.config.Field]
		if value != nil {
			number, err := message.NumberOrBool(value)
			if errors.Is(err, message.ErrNotNumeric) {
				return errors.Join(fmt.Errorf("Whisper field %q is not numeric", o.config.Field), db.Close())
			}
			if err != nil {
				return errors.Join(fmt.Errorf("Whisper field %q is not finite", o.config.Field), db.Close())
			}
			err = db.Update(number, int(msg.TS))
		}
		closeErr := db.Close()
		if err != nil {
			return errors.Join(fmt.Errorf("update Whisper %q: %w", filename, err), closeErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close Whisper %q: %w", filename, closeErr)
		}
	}
	return nil
}
