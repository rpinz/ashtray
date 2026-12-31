// Package logging implements a restricted subset of Python logging configuration.
package logging

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

type formatterConfig struct {
	Format string `yaml:"format"`
}

type handlerConfig struct {
	Class          string `yaml:"class"`
	Level          string `yaml:"level"`
	Formatter      string `yaml:"formatter"`
	Stream         string `yaml:"stream"`
	Filename       string `yaml:"filename"`
	Mode           string `yaml:"mode"`
	Encoding       string `yaml:"encoding"`
	Address        any    `yaml:"address"`
	Facility       any    `yaml:"facility"`
	Socktype       int    `yaml:"socktype"`
	nativePriority *int   `yaml:"-"`
}

type loggerConfig struct {
	Level     string   `yaml:"level"`
	Handlers  []string `yaml:"handlers"`
	Propagate *bool    `yaml:"propagate"`
}

// Config is a validated logging configuration. Unsupported Python features are
// rejected so callers can warn rather than silently misconfigure logging.
type Config struct {
	Version                int                        `yaml:"version"`
	DisableExistingLoggers *bool                      `yaml:"disable_existing_loggers"`
	Formatters             map[string]formatterConfig `yaml:"formatters"`
	Handlers               map[string]handlerConfig   `yaml:"handlers"`
	Loggers                map[string]loggerConfig    `yaml:"loggers"`
	Root                   *loggerConfig              `yaml:"root"`
}

func level(name string) (int, error) {
	switch name {
	case "", "NOTSET":
		return 0, nil
	case "DEBUG":
		return 10, nil
	case "INFO":
		return 20, nil
	case "WARNING", "WARN":
		return 30, nil
	case "ERROR":
		return 40, nil
	case "CRITICAL", "FATAL":
		return 50, nil
	default:
		return 0, fmt.Errorf("unsupported logging level %q", name)
	}
}

func validateFormat(format string) error {
	for i := 0; i < len(format); {
		if format[i] != '%' {
			i++
			continue
		}
		if i+1 < len(format) && format[i+1] == '%' {
			i += 2
			continue
		}
		end := strings.Index(format[i:], ")s")
		if !strings.HasPrefix(format[i:], "%(") || end < 0 {
			return fmt.Errorf("unsupported logging format %q", format)
		}
		switch format[i+2 : i+end] {
		case "message", "name", "levelname", "asctime":
		default:
			return fmt.Errorf("unsupported logging format field %q", format[i+2:i+end])
		}
		i += end + 2
	}
	return nil
}

// Parse validates the supported dictConfig subset without opening files.
func Parse(raw map[string]any) (*Config, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	data, err := yaml.Marshal(raw)
	if err != nil {
		return nil, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return nil, err
	}
	if cfg.Version != 1 {
		return nil, errors.New("logging version must be 1")
	}
	if cfg.DisableExistingLoggers != nil {
		return nil, errors.New("disable_existing_loggers is not supported")
	}
	for name, formatter := range cfg.Formatters {
		if err := validateFormat(formatter.Format); err != nil {
			return nil, fmt.Errorf("formatter %q: %w", name, err)
		}
	}
	for name, handler := range cfg.Handlers {
		if _, err := level(handler.Level); err != nil {
			return nil, fmt.Errorf("handler %q: %w", name, err)
		}
		if handler.Formatter != "" {
			if _, ok := cfg.Formatters[handler.Formatter]; !ok {
				return nil, fmt.Errorf("handler %q: unknown formatter %q", name, handler.Formatter)
			}
		}
		switch handler.Class {
		case "logging.StreamHandler":
			if handler.Stream != "" && handler.Stream != "ext://sys.stdout" && handler.Stream != "ext://sys.stderr" {
				return nil, fmt.Errorf("handler %q: unsupported stream %q", name, handler.Stream)
			}
			if handler.Filename != "" || handler.Mode != "" || handler.Encoding != "" {
				return nil, fmt.Errorf("handler %q: file options are not valid for a stream", name)
			}
		case "logging.FileHandler":
			if handler.Filename == "" || handler.Stream != "" || (handler.Mode != "" && handler.Mode != "a") ||
				(handler.Encoding != "" && !strings.EqualFold(handler.Encoding, "utf-8")) {
				return nil, fmt.Errorf("handler %q: unsupported file handler options", name)
			}
		case "logging.handlers.SysLogHandler":
			if err := validateSyslogHandler(name, handler); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("handler %q: unsupported class %q", name, handler.Class)
		}
	}
	validateLogger := func(name string, logger loggerConfig) error {
		if _, err := level(logger.Level); err != nil {
			return fmt.Errorf("logger %q: %w", name, err)
		}
		for _, handler := range logger.Handlers {
			if _, ok := cfg.Handlers[handler]; !ok {
				return fmt.Errorf("logger %q: unknown handler %q", name, handler)
			}
		}
		return nil
	}
	for name, logger := range cfg.Loggers {
		if name == "" || name == "root" {
			return nil, fmt.Errorf("unsupported logger name %q", name)
		}
		if err := validateLogger(name, logger); err != nil {
			return nil, err
		}
	}
	if cfg.Root != nil {
		if err := validateLogger("root", *cfg.Root); err != nil {
			return nil, err
		}
	}
	return &cfg, nil
}

type handler struct {
	writer io.Writer
	syslog *syslogSink
	level  int
	format string
}

type syslogSink struct {
	conn          net.Conn
	facility      int
	fixedPriority *int
}

var syslogFacilities = map[string]int{
	"kern": 0, "user": 1, "mail": 2, "daemon": 3, "auth": 4,
	"syslog": 5, "lpr": 6, "news": 7, "uucp": 8, "cron": 9,
	"authpriv": 10, "ftp": 11, "ntp": 12, "security": 13,
	"console": 14, "solaris-cron": 15, "local0": 16, "local1": 17,
	"local2": 18, "local3": 19, "local4": 20, "local5": 21,
	"local6": 22, "local7": 23, "audit": 13, "alert": 14, "clock": 15,
}

func parseSyslogFacility(value any) (int, error) {
	switch value := value.(type) {
	case nil:
		return syslogFacilities["user"], nil
	case string:
		facility, ok := syslogFacilities[value]
		if !ok {
			return 0, fmt.Errorf("unsupported syslog facility %q", value)
		}
		return facility, nil
	case int:
		if value < 0 || value > 23 {
			return 0, fmt.Errorf("unsupported syslog facility %d", value)
		}
		return value, nil
	default:
		return 0, fmt.Errorf("unsupported syslog facility %T", value)
	}
}

func parseNativeSyslogPriority(priority string) (int, error) {
	switch priority {
	case "", "info":
		return 6, nil
	case "emerg":
		return 0, nil
	case "alert":
		return 1, nil
	case "crit":
		return 2, nil
	case "err":
		return 3, nil
	case "warning":
		return 4, nil
	case "notice":
		return 5, nil
	case "debug":
		return 7, nil
	default:
		return 0, fmt.Errorf("unsupported native syslog priority %q", priority)
	}
}

func (h *handlerConfig) setNativePriority(priority int) {
	h.nativePriority = &priority
}

// NativeSyslogConfig builds a fixed-priority syslog configuration without
// opening a socket. The returned config connects to /dev/log when opened.
func NativeSyslogConfig(facility, priority string) (*Config, error) {
	if facility == "" {
		return nil, errors.New("native syslog facility is required")
	}
	if _, err := parseSyslogFacility(facility); err != nil {
		return nil, err
	}
	fixedPriority, err := parseNativeSyslogPriority(priority)
	if err != nil {
		return nil, err
	}
	cfg, err := Parse(map[string]any{
		"version": 1,
		"handlers": map[string]any{
			"native": map[string]any{
				"class":    "logging.handlers.SysLogHandler",
				"address":  "/dev/log",
				"facility": facility,
			},
		},
		"root": map[string]any{
			"level":    "DEBUG",
			"handlers": []any{"native"},
		},
	})
	if err != nil {
		return nil, err
	}
	handler := cfg.Handlers["native"]
	handler.setNativePriority(fixedPriority)
	cfg.Handlers["native"] = handler
	return cfg, nil
}

func validateSyslogHandler(name string, spec handlerConfig) error {
	if spec.Stream != "" || spec.Filename != "" || spec.Mode != "" || spec.Encoding != "" {
		return fmt.Errorf("handler %q: syslog options are not valid for this handler", name)
	}
	if spec.Socktype != 0 && spec.Socktype != syscall.SOCK_DGRAM && spec.Socktype != syscall.SOCK_STREAM {
		return fmt.Errorf("handler %q: unsupported syslog socket type %d", name, spec.Socktype)
	}
	if _, err := parseSyslogFacility(spec.Facility); err != nil {
		return fmt.Errorf("handler %q: %w", name, err)
	}
	if spec.nativePriority != nil && (*spec.nativePriority < 0 || *spec.nativePriority > 7) {
		return fmt.Errorf("handler %q: invalid native syslog priority", name)
	}
	switch address := spec.Address.(type) {
	case nil, string:
	case []any:
		if len(address) != 2 {
			return fmt.Errorf("handler %q: syslog network address must be [host, port]", name)
		}
		host, hostOK := address[0].(string)
		port, portOK := address[1].(int)
		if !hostOK || host == "" || !portOK || port < 1 || port > 65535 {
			return fmt.Errorf("handler %q: invalid syslog network address", name)
		}
	default:
		return fmt.Errorf("handler %q: unsupported syslog address %T", name, spec.Address)
	}
	return nil
}

func openSyslog(spec handlerConfig) (*syslogSink, error) {
	facility, err := parseSyslogFacility(spec.Facility)
	if err != nil {
		return nil, err
	}
	socktype := spec.Socktype
	if socktype == 0 {
		socktype = syscall.SOCK_DGRAM
	}
	network, address := "unixgram", "/dev/log"
	switch value := spec.Address.(type) {
	case string:
		if value != "" {
			address = value
		}
	case []any:
		host := value[0].(string)
		port := value[1].(int)
		network = "udp"
		if socktype == syscall.SOCK_STREAM {
			network = "tcp"
		}
		address = net.JoinHostPort(host, strconv.Itoa(port))
	}
	if network == "unixgram" && socktype == syscall.SOCK_STREAM {
		network = "unix"
	}
	conn, err := net.Dial(network, address)
	if err != nil {
		return nil, fmt.Errorf("connect syslog handler: %w", err)
	}
	return &syslogSink{conn: conn, facility: facility, fixedPriority: spec.nativePriority}, nil
}

func (s *syslogSink) write(severity int, text string) error {
	priority := 6
	switch severity {
	case 10:
		priority = 7
	case 30:
		priority = 4
	case 40:
		priority = 3
	case 50:
		priority = 2
	}
	if s.fixedPriority != nil {
		priority = *s.fixedPriority
	}
	packet := fmt.Sprintf("<%d>%s", s.facility*8+priority, text)
	if _, err := io.WriteString(s.conn, packet+"\x00"); err != nil {
		return err
	}
	return nil
}

// Manager routes log records to configured handlers.
type Manager struct {
	mu       sync.Mutex
	cfg      *Config
	handlers map[string]handler
	closers  []io.Closer
	stderr   io.Writer
}

// Open opens configured log files; stream handlers use the supplied streams.
func Open(cfg *Config, stdout, stderr io.Writer) (*Manager, error) {
	m := &Manager{cfg: cfg, handlers: make(map[string]handler), stderr: stderr}
	names := make([]string, 0, len(cfg.Handlers))
	for name := range cfg.Handlers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		spec := cfg.Handlers[name]
		threshold, _ := level(spec.Level)
		h := handler{level: threshold, format: "%(message)s"}
		if spec.Formatter != "" && cfg.Formatters[spec.Formatter].Format != "" {
			h.format = cfg.Formatters[spec.Formatter].Format
		}
		switch spec.Class {
		case "logging.StreamHandler":
			h.writer = stderr
			if spec.Stream == "ext://sys.stdout" {
				h.writer = stdout
			}
		case "logging.FileHandler":
			file, err := os.OpenFile(spec.Filename, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0666)
			if err != nil {
				return nil, errors.Join(fmt.Errorf("open logging handler %q: %w", name, err), m.Close())
			}
			m.closers = append(m.closers, file)
			h.writer = file
		case "logging.handlers.SysLogHandler":
			sink, err := openSyslog(spec)
			if err != nil {
				return nil, errors.Join(fmt.Errorf("open logging handler %q: %w", name, err), m.Close())
			}
			m.closers = append(m.closers, sink.conn)
			h.syslog = sink
		}
		m.handlers[name] = h
	}
	return m, nil
}

// Close closes all files opened by the manager.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var err error
	for _, closer := range m.closers {
		err = errors.Join(err, closer.Close())
	}
	m.closers = nil
	return err
}

func formatRecord(format, name, severity, text string, now time.Time) string {
	var out strings.Builder
	for i := 0; i < len(format); {
		if format[i] != '%' {
			out.WriteByte(format[i])
			i++
			continue
		}
		if format[i+1] == '%' {
			out.WriteByte('%')
			i += 2
			continue
		}
		end := strings.Index(format[i:], ")s")
		switch format[i+2 : i+end] {
		case "message":
			out.WriteString(text)
		case "name":
			out.WriteString(name)
		case "levelname":
			out.WriteString(severity)
		case "asctime":
			out.WriteString(now.Format("2006-01-02 15:04:05,000"))
		}
		i += end + 2
	}
	return out.String()
}

func (m *Manager) printf(name, severity, format string, args ...any) {
	numeric, err := level(severity)
	if err != nil {
		log.Printf("logging: %v", err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var chain []loggerConfig
	for current := name; current != ""; {
		if cfg, ok := m.cfg.Loggers[current]; ok {
			chain = append(chain, cfg)
		}
		index := strings.LastIndexByte(current, '.')
		if index < 0 {
			break
		}
		current = current[:index]
	}
	if m.cfg.Root != nil {
		chain = append(chain, *m.cfg.Root)
	}
	threshold := 30
	for _, logger := range chain {
		if n, _ := level(logger.Level); n != 0 {
			threshold = n
			break
		}
	}
	if numeric < threshold {
		return
	}
	text, now := fmt.Sprintf(format, args...), time.Now()
	found := false
	for _, logger := range chain {
		for _, handlerName := range logger.Handlers {
			found = true
			handler := m.handlers[handlerName]
			if numeric >= handler.level {
				record := formatRecord(handler.format, name, severity, text, now)
				var err error
				if handler.syslog != nil {
					err = handler.syslog.write(numeric, record)
				} else {
					_, err = fmt.Fprintln(handler.writer, record)
				}
				if err != nil {
					log.Printf("logging handler %q: %v", handlerName, err)
				}
			}
		}
		if logger.Propagate != nil && !*logger.Propagate {
			break
		}
	}
	if !found && numeric >= 30 {
		if _, err := fmt.Fprintln(m.stderr, text); err != nil {
			log.Printf("logging fallback: %v", err)
		}
	}
}

var active atomic.Pointer[Manager]

// Install activates a manager until the returned restore function is called.
func Install(manager *Manager) func() {
	previous := active.Swap(manager)
	return func() { active.Store(previous) }
}

// Printf writes a named, leveled record, or uses Go's default logger.
func Printf(name, severity, format string, args ...any) {
	if manager := active.Load(); manager != nil {
		manager.printf(name, severity, format, args...)
	} else {
		log.Printf(format, args...)
	}
}
