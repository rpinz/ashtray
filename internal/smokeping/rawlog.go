package smokeping

import (
	"bytes"
	"errors"
	"fmt"
	"math"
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

const rawLogTailLimit = (16 << 20) + (64 << 10)

// RawLogConfig configures a native SmokePing raw sample log.
type RawLogConfig struct {
	Base, Format, Source, Host string
	Pings                      int
}

// RawLog writes SmokePing-compatible tab-separated sample records.
type RawLog struct {
	config RawLogConfig
	mu     sync.Mutex
}

func rawLogSuffix(format string, when time.Time) (string, error) {
	if format == "" || len(format) > 256 {
		return "", errors.New("invalid rawlog format")
	}
	var result strings.Builder
	for i := 0; i < len(format); i++ {
		c := format[i]
		if c == '%' {
			i++
			if i == len(format) {
				return "", errors.New("incomplete rawlog format directive")
			}
			switch directive := format[i]; directive {
			case '%':
				result.WriteByte('%')
			case 'C':
				fmt.Fprintf(&result, "%02d", when.Year()/100)
			case 'j':
				fmt.Fprintf(&result, "%03d", when.YearDay())
			case 'u':
				fmt.Fprintf(&result, "%d", (int(when.Weekday())+6)%7+1)
			case 'w':
				fmt.Fprintf(&result, "%d", when.Weekday())
			case 'U', 'W':
				weekday := int(when.Weekday())
				if directive == 'W' {
					weekday = (weekday + 6) % 7
				}
				fmt.Fprintf(&result, "%02d", (when.YearDay()-1+7-weekday)/7)
			case 'G', 'g', 'V':
				year, week := when.ISOWeek()
				switch directive {
				case 'G':
					fmt.Fprintf(&result, "%04d", year)
				case 'g':
					fmt.Fprintf(&result, "%02d", year%100)
				case 'V':
					fmt.Fprintf(&result, "%02d", week)
				}
			default:
				layout := map[byte]string{
					'Y': "2006", 'y': "06", 'm': "01", 'd': "02", 'F': "2006-01-02",
					'H': "15", 'I': "03", 'M': "04", 'S': "05",
				}[directive]
				if layout == "" {
					return "", fmt.Errorf("unsupported rawlog format directive %%%c", directive)
				}
				result.WriteString(when.Format(layout))
			}
		} else if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			result.WriteByte(c)
		} else {
			return "", fmt.Errorf("unsupported rawlog filename character %q", c)
		}
		if result.Len() > 256 {
			return "", errors.New("rawlog filename suffix exceeds 256 bytes")
		}
	}
	return result.String(), nil
}

// NewRawLog validates the filename format and target metadata.
func NewRawLog(cfg RawLogConfig) (*RawLog, error) {
	if !filepath.IsAbs(cfg.Base) || cfg.Source == "" || cfg.Host == "" || cfg.Pings < 1 || cfg.Pings > 1000 {
		return nil, errors.New("invalid SmokePing rawlog configuration")
	}
	if _, err := rawLogSuffix(cfg.Format, time.Now()); err != nil {
		return nil, err
	}
	return &RawLog{config: cfg}, nil
}

// Emit appends the RRD-compatible fields for a single target.
func (o *RawLog) Emit(msg message.Message) error {
	if msg.Type != "fping" || msg.Source != o.config.Source || len(msg.Data) != 1 ||
		math.IsNaN(msg.TS) || math.IsInf(msg.TS, 0) ||
		msg.TS <= 0 || msg.TS >= float64(math.MaxInt64) {
		return errors.New("invalid SmokePing rawlog message")
	}
	host, ok := msg.Data[0]["host"].(string)
	if !ok || host != o.config.Host {
		return errors.New("invalid SmokePing rawlog host")
	}
	values, err := rrd.SmokeValues(msg.Data[0], o.config.Pings)
	if err != nil {
		return fmt.Errorf("invalid SmokePing rawlog values: %w", err)
	}
	return o.appendRaw(int64(msg.TS), values, false)
}

// EmitRaw appends and syncs a received sample before its journal checkpoint.
func (o *RawLog) EmitRaw(timestamp int64, values []string) error {
	if timestamp < 1 || len(values) != o.config.Pings+3 || !validRawValues(values) {
		return errors.New("invalid SmokePing rawlog sample")
	}
	if values[1] != "U" {
		loss, err := strconv.Atoi(values[1])
		if err != nil || loss < 0 || loss > o.config.Pings {
			return errors.New("invalid SmokePing rawlog loss")
		}
	}
	return o.appendRaw(timestamp, values, true)
}

func (o *RawLog) appendRaw(timestamp int64, values []string, durable bool) error {
	suffix, err := rawLogSuffix(o.config.Format, time.Unix(timestamp, 0).Local())
	if err != nil {
		return err
	}
	filename := o.config.Base + "." + suffix + ".csv"
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(filename), 0750); err != nil {
		return fmt.Errorf("create rawlog directory: %w", err)
	}
	fd, err := unix.Open(filename, unix.O_RDWR|unix.O_APPEND|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0640)
	if err != nil {
		return fmt.Errorf("open rawlog: %w", err)
	}
	file := os.NewFile(uintptr(fd), filename)
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("rawlog is not a regular file")
	}
	if err == nil {
		err = recoverRawLogTail(file, info.Size())
	}
	if err == nil {
		line := strconv.FormatInt(time.Now().Unix(), 10) + "\t" + strings.Join(values, "\t") + "\n"
		_, err = file.WriteString(line)
	}
	if err == nil && durable {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write rawlog: %w", err)
	}
	if durable {
		dir, err := os.Open(filepath.Dir(filename))
		if err != nil {
			return fmt.Errorf("open rawlog directory for sync: %w", err)
		}
		err = dir.Sync()
		if closeErr := dir.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return fmt.Errorf("sync rawlog directory: %w", err)
		}
	}
	return nil
}

func recoverRawLogTail(file *os.File, size int64) error {
	if size == 0 {
		return nil
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], size-1); err != nil {
		return fmt.Errorf("read rawlog tail: %w", err)
	}
	if last[0] == '\n' {
		return nil
	}
	var buffer [4096]byte
	minimum := max(size-rawLogTailLimit-1, int64(0))
	offset, end := size, int64(-1)
	for offset > minimum {
		length := min(int64(len(buffer)), offset-minimum)
		offset -= length
		if _, err := file.ReadAt(buffer[:length], offset); err != nil {
			return fmt.Errorf("read incomplete rawlog tail: %w", err)
		}
		if newline := bytes.LastIndexByte(buffer[:length], '\n'); newline >= 0 {
			end = offset + int64(newline) + 1
			break
		}
	}
	if end < 0 {
		if minimum != 0 || size > rawLogTailLimit {
			return errors.New("incomplete rawlog tail exceeds recovery limit")
		}
		end = 0
	}
	if size-end > rawLogTailLimit {
		return errors.New("incomplete rawlog tail exceeds recovery limit")
	}
	if err := file.Truncate(end); err != nil {
		return fmt.Errorf("truncate incomplete rawlog tail: %w", err)
	}
	logging.Printf("ashtray.smokeping.rawlog", "WARNING", "discarded %d incomplete bytes from rawlog %q", size-end, file.Name())
	return nil
}
