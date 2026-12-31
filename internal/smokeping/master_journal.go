package smokeping

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/rpinz/ashtray/internal/logging"
	"golang.org/x/sys/unix"
)

const masterJournalLimit = (16 << 20) + (1 << 20)

type masterJournal struct {
	Version int               `json:"version"`
	Sender  string            `json:"sender"`
	Data    string            `json:"data"`
	Count   int               `json:"count"`
	Targets map[string]string `json:"targets"`
}

func (m *Master) journalTargetIdentity(path string) (string, error) {
	identity, err := m.targets[path].RawIdentity()
	if err != nil {
		return "", err
	}
	if rawlog := m.rawLogs[path]; rawlog != nil {
		cfg := rawlog.config
		identity += fmt.Sprintf("\x00rawlog:%q:%q:%d", cfg.Base, cfg.Format, cfg.Pings)
	}
	return identity, nil
}

func (m *Master) journalTargets(updates []slaveRecord) (map[string]string, error) {
	targets := make(map[string]string)
	for _, update := range updates {
		if _, ok := targets[update.Path]; ok {
			continue
		}
		identity, err := m.journalTargetIdentity(update.Path)
		if err != nil {
			return nil, err
		}
		targets[update.Path] = identity
	}
	return targets, nil
}

func sameJournalTargets(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for path, identity := range a {
		if b[path] != identity {
			return false
		}
	}
	return true
}

func (m *Master) loadJournal() (masterJournal, []slaveRecord, int, error) {
	var journal masterJournal
	fd, err := unix.Open(m.journalFile, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return journal, nil, 0, nil
	}
	if err != nil {
		return journal, nil, 0, fmt.Errorf("open receiver journal: %w", err)
	}
	file := os.NewFile(uintptr(fd), m.journalFile)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return journal, nil, 0, fmt.Errorf("stat receiver journal: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return journal, nil, 0, errors.New("receiver journal must be an owner-only regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, masterJournalLimit+1))
	if err != nil {
		return journal, nil, 0, fmt.Errorf("read receiver journal: %w", err)
	}
	if len(data) > masterJournalLimit {
		return journal, nil, 0, errors.New("receiver journal is too large")
	}
	headerEnd := bytes.IndexByte(data, '\n')
	if headerEnd < 0 || json.Unmarshal(data[:headerEnd], &journal) != nil || journal.Version != 1 || journal.Sender != m.name ||
		journal.Count < 1 || journal.Count > 10000 || journal.Data == "" || strings.Count(journal.Data, "\n")+1 != journal.Count {
		return journal, nil, 0, errors.New("invalid receiver journal header")
	}
	progress := data[headerEnd+1:]
	complete := bytes.LastIndexByte(progress, '\n') + 1
	if complete != len(progress) {
		if err := file.Truncate(int64(headerEnd + 1 + complete)); err != nil {
			return journal, nil, 0, fmt.Errorf("truncate incomplete receiver checkpoint: %w", err)
		}
		if err := file.Sync(); err != nil {
			return journal, nil, 0, fmt.Errorf("sync receiver journal: %w", err)
		}
	}
	next := 0
	if complete > 0 {
		for _, line := range bytes.Split(progress[:complete-1], []byte("\n")) {
			index, err := strconv.Atoi(string(line))
			if err != nil || index != next+1 || index > journal.Count {
				return journal, nil, 0, errors.New("invalid receiver journal checkpoint")
			}
			next = index
		}
	}
	current := make(map[string]string, len(journal.Targets))
	for path := range journal.Targets {
		if !validSlavePath(path) {
			return journal, nil, 0, errors.New("invalid receiver journal target")
		}
		_, ok := m.targets[path]
		if !ok {
			continue
		}
		identity, err := m.journalTargetIdentity(path)
		if err != nil {
			return journal, nil, 0, err
		}
		current[path] = identity
	}
	if !sameJournalTargets(journal.Targets, current) {
		if next < journal.Count {
			return journal, nil, 0, errors.New("pending receiver journal does not match configured RRDs or raw logs")
		}
		logging.Printf("ashtray.smokeping.master", "WARNING", "sender %q: completed receiver journal no longer matches configured RRDs or raw logs", m.name)
		return masterJournal{}, nil, 0, nil
	}
	updates, err := m.parseUpdates(journal.Data)
	if err != nil {
		return journal, nil, 0, fmt.Errorf("invalid receiver journal data: %w", err)
	}
	targets, err := m.journalTargets(updates)
	if err != nil || !sameJournalTargets(journal.Targets, targets) {
		return journal, nil, 0, errors.New("invalid receiver journal targets")
	}
	return journal, updates, next, nil
}

func (m *Master) startJournal(data string, targets map[string]string) error {
	header, err := json.Marshal(masterJournal{Version: 1, Sender: m.name, Data: data, Count: strings.Count(data, "\n") + 1, Targets: targets})
	if err != nil {
		return err
	}
	if len(header)+1 > masterJournalLimit {
		return errors.New("receiver journal exceeds size limit")
	}
	dir := filepath.Dir(m.journalFile)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create receiver journal directory: %w", err)
	}
	file, err := os.CreateTemp(dir, ".smokeping-master-*")
	if err != nil {
		return fmt.Errorf("create receiver journal: %w", err)
	}
	name := file.Name()
	defer os.Remove(name)
	_, err = file.Write(append(header, '\n'))
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write receiver journal: %w", err)
	}
	if err := os.Rename(name, m.journalFile); err != nil {
		return fmt.Errorf("replace receiver journal: %w", err)
	}
	directory, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open receiver journal directory: %w", err)
	}
	defer directory.Close()
	if err := directory.Sync(); err != nil {
		return fmt.Errorf("sync receiver journal directory: %w", err)
	}
	return nil
}

func (m *Master) checkpointJournal(next int) error {
	fd, err := unix.Open(m.journalFile, unix.O_WRONLY|unix.O_APPEND|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("open receiver checkpoint: %w", err)
	}
	file := os.NewFile(uintptr(fd), m.journalFile)
	info, err := file.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0) {
		err = errors.New("receiver journal must be an owner-only regular file")
	}
	if err == nil {
		_, err = file.WriteString(strconv.Itoa(next) + "\n")
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write receiver checkpoint: %w", err)
	}
	return nil
}

func (m *Master) replayJournal(updates []slaveRecord, next int) error {
	for i := next; i < len(updates); i++ {
		update := updates[i]
		applied, err := m.targets[update.Path].ApplyRaw(update.Time, update.Values)
		if err != nil {
			m.observePersistence(update.Path, err)
			return fmt.Errorf("target %q: %w", update.Path, err)
		}
		if err := m.targets[update.Path].SyncRaw(); err != nil {
			m.observePersistence(update.Path, err)
			return fmt.Errorf("target %q: %w", update.Path, err)
		}
		if rawlog := m.rawLogs[update.Path]; rawlog != nil {
			if err := rawlog.EmitRaw(update.Time, update.Values); err != nil {
				m.observePersistence(update.Path, err)
				return fmt.Errorf("target %q rawlog: %w", update.Path, err)
			}
		}
		if m.durableUpdate != nil {
			if err := m.durableUpdate(update.Path, update.Time, update.Values); err != nil {
				m.observePersistence(update.Path, err)
				return fmt.Errorf("target %q durable processing: %w", update.Path, err)
			}
		}
		if err := m.checkpointJournal(i + 1); err != nil {
			m.observePersistence(update.Path, err)
			return err
		}
		m.observePersistence(update.Path, nil)
		if applied && m.onUpdate != nil {
			if err := m.onUpdate(update.Path, update.Time, update.Values); err != nil {
				logging.Printf("ashtray.smokeping.master", "WARNING", "sender %q target %q post-update processing failed: %v", m.name, update.Path, err)
			}
		}
	}
	return nil
}

func (m *Master) observePersistence(path string, err error) {
	if m.onPersistence != nil {
		m.onPersistence(path, err)
	}
}

func (m *Master) applyJournaled(data string, updates []slaveRecord) error {
	journal, previous, next, err := m.loadJournal()
	if err != nil {
		for _, update := range updates {
			m.observePersistence(update.Path, err)
		}
		return err
	}
	if len(previous) != 0 {
		if err := m.replayJournal(previous, next); err != nil {
			return err
		}
		if journal.Data == data {
			return nil
		}
	}
	checked := make(map[string]bool)
	for _, update := range updates {
		if !checked[update.Path] {
			if err := m.targets[update.Path].CheckRaw(update.Time, update.Values); err != nil {
				return fmt.Errorf("target %q preflight: %w", update.Path, err)
			}
			checked[update.Path] = true
		}
	}
	targets, err := m.journalTargets(updates)
	if err != nil {
		for _, update := range updates {
			m.observePersistence(update.Path, err)
		}
		return err
	}
	if err := m.startJournal(data, targets); err != nil {
		for path := range targets {
			m.observePersistence(path, err)
		}
		return err
	}
	return m.replayJournal(updates, 0)
}
