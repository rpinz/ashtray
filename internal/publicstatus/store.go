package publicstatus

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const lockName = ".publicstatus.lock"

type checkpoint struct {
	Version int           `json:"version"`
	Binding string        `json:"binding"`
	LockID  string        `json:"lock_id"`
	State   detectorState `json:"state"`
}

type store struct {
	dir, lock *os.File
	name      string
	binding   string
	lockID    string
}

func openDirectory(path string) (int, error) {
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	var parts []string
	if path != "/" {
		parts = strings.Split(strings.TrimPrefix(path, "/"), "/")
	}
	for i := 0; ; i++ {
		var st unix.Stat_t
		err = unix.Fstat(fd, &st)
		if err == nil && st.Uid != 0 && st.Uid != uint32(os.Geteuid()) {
			err = errors.New("directory must be owned by root or current user")
		}
		if err == nil && st.Mode&0022 != 0 && st.Mode&unix.S_ISVTX == 0 {
			err = errors.New("writable directory must have sticky bit")
		}
		if err != nil {
			unix.Close(fd)
			return -1, err
		}
		if i == len(parts) {
			if st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 {
				unix.Close(fd)
				return -1, errors.New("checkpoint directory must be owner-private")
			}
			return fd, nil
		}
		next, err := unix.Openat(fd, parts[i], unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
}

func privateFile(fd int) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0077 != 0 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 {
		return errors.New("checkpoint file must be an owner-private regular file with one link")
	}
	return nil
}

func openStore(path string, cfg Config) (*store, detectorState, error) {
	return openStoreWithDirectory(path, cfg, openDirectory)
}

func openStoreWithDirectory(path string, cfg Config, openDir func(string) (int, error)) (*store, detectorState, error) {
	empty := detectorState{Stable: Unknown}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Base(path) == "/" || filepath.Base(path) == lockName {
		return nil, empty, errors.New("checkpoint requires a clean absolute path")
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, empty, err
	}
	hash := sha256.Sum256(data)
	fd, err := openDir(filepath.Dir(path))
	if err != nil {
		return nil, empty, fmt.Errorf("open checkpoint directory: %w", err)
	}
	s := &store{dir: os.NewFile(uintptr(fd), filepath.Dir(path)), name: filepath.Base(path), binding: hex.EncodeToString(hash[:])}
	fail := func(err error) (*store, detectorState, error) {
		s.close()
		return nil, empty, err
	}
	lockFD, err := unix.Openat(fd, lockName, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	created := err == nil
	if errors.Is(err, os.ErrExist) {
		lockFD, err = unix.Openat(fd, lockName, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	}
	if err != nil {
		return fail(fmt.Errorf("open checkpoint lock: %w", err))
	}
	s.lock = os.NewFile(uintptr(lockFD), lockName)
	if created {
		if err := unix.Fchmod(lockFD, 0600); err != nil {
			return fail(err)
		}
	}
	if err := privateFile(lockFD); err != nil {
		return fail(err)
	}
	if err := unix.Flock(lockFD, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fail(fmt.Errorf("checkpoint already owned: %w", err))
	}
	if created {
		var id [32]byte
		if _, err := rand.Read(id[:]); err != nil {
			return fail(err)
		}
		s.lockID = hex.EncodeToString(id[:])
		if _, err := s.lock.WriteString(s.lockID); err != nil {
			return fail(err)
		}
		if err := s.lock.Sync(); err != nil {
			return fail(err)
		}
	} else {
		id, err := io.ReadAll(io.LimitReader(s.lock, 65))
		if err != nil || len(id) != 64 {
			return fail(errors.New("invalid checkpoint lock identity"))
		}
		raw, err := hex.DecodeString(string(id))
		if err != nil || len(raw) != 32 || hex.EncodeToString(raw) != string(id) {
			return fail(errors.New("invalid checkpoint lock identity"))
		}
		s.lockID = string(id)
	}
	stateFD, err := unix.Openat(fd, s.name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		if !created {
			return fail(errors.New("checkpoint missing with existing lock"))
		}
		if err := s.save(empty); err != nil {
			return fail(fmt.Errorf("initialize checkpoint: %w", err))
		}
		return s, empty, nil
	}
	if err != nil {
		return fail(fmt.Errorf("open checkpoint: %w", err))
	}
	file := os.NewFile(uintptr(stateFD), s.name)
	defer file.Close()
	if created {
		return fail(errors.New("checkpoint exists without its original lock"))
	}
	if err := privateFile(stateFD); err != nil {
		return fail(err)
	}
	data, err = io.ReadAll(io.LimitReader(file, 16385))
	if err != nil || len(data) > 16384 {
		return fail(errors.New("invalid checkpoint size or read"))
	}
	var cp checkpoint
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cp) != nil || decoder.Decode(new(any)) != io.EOF ||
		cp.Version != 1 || cp.Binding != s.binding || cp.LockID != s.lockID || !validState(cp.State, cfg) {
		return fail(errors.New("invalid or incompatible checkpoint"))
	}
	return s, cp.State, nil
}

func validState(s detectorState, cfg Config) bool {
	if s.Stable != Unknown && rank(s.Stable) < 0 {
		return false
	}
	if s.Visible && (s.Stable == Unknown || s.Last.IsZero()) {
		return false
	}
	if s.Last.IsZero() != s.LastNow.IsZero() || (!s.Last.IsZero() && s.Last.After(s.LastNow)) {
		return false
	}
	if s.Count == 0 {
		return s.Pending == ""
	}
	if rank(s.Pending) < 0 || s.Count < 0 || s.Last.IsZero() || (s.Visible && s.Pending == s.Stable) {
		return false
	}
	required := cfg.EntryConfirmations
	if s.Pending == Healthy || (rank(s.Stable) >= 0 && rank(s.Pending) < rank(s.Stable)) {
		required = cfg.RecoveryConfirmations
	}
	return s.Count < required
}

func (s *store) save(state detectorState) error {
	data, err := json.Marshal(checkpoint{Version: 1, Binding: s.binding, LockID: s.lockID, State: state})
	if err != nil {
		return err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	name := ".publicstatus-" + hex.EncodeToString(random[:])
	fd, err := unix.Openat(int(s.dir.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(int(s.dir.Fd()), name, 0)
	file := os.NewFile(uintptr(fd), name)
	if err = unix.Fchmod(fd, 0600); err == nil {
		err = privateFile(fd)
	}
	if err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = unix.Renameat(int(s.dir.Fd()), name, int(s.dir.Fd()), s.name)
	}
	if err == nil {
		err = s.dir.Sync()
	}
	if err != nil {
		return fmt.Errorf("persist checkpoint (reopen required): %w", err)
	}
	return nil
}

func (s *store) close() error {
	var err error
	if s.lock != nil {
		err = s.lock.Close()
		s.lock = nil
	}
	if s.dir != nil {
		if e := s.dir.Close(); err == nil {
			err = e
		}
		s.dir = nil
	}
	return err
}
