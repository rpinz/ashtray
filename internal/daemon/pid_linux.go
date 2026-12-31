// Package daemon provides Linux PID-file locking and safe process control.
package daemon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type Lock struct {
	file *os.File
	path string
}

func openFile(path string, create bool) (*os.File, error) {
	flags := unix.O_RDWR | unix.O_CLOEXEC | unix.O_NOFOLLOW
	if create {
		flags |= unix.O_CREAT
	}
	fd, err := unix.Open(path, flags, 0644)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("pidfile must be a regular file")
	}
	return file, nil
}

func sameFile(file *os.File, path string) bool {
	a, err := file.Stat()
	if err != nil {
		return false
	}
	b, err := os.Stat(path)
	return err == nil && os.SameFile(a, b)
}

func readPID(file *os.File) (int, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	data, err := io.ReadAll(io.LimitReader(file, 64))
	if err != nil {
		return 0, err
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return 0, nil
	}
	pid, err := strconv.Atoi(text)
	if err != nil || pid < 1 {
		return 0, fmt.Errorf("invalid pidfile contents %q", text)
	}
	return pid, nil
}

// Acquire owns the PID file until Close; a live stale PID is never overwritten.
func Acquire(path string) (*Lock, error) {
	for {
		file, err := openFile(path, true)
		if err != nil {
			return nil, fmt.Errorf("open pidfile: %w", err)
		}
		if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			file.Close()
			return nil, fmt.Errorf("pidfile already locked: %w", err)
		}
		if !sameFile(file, path) {
			file.Close()
			continue
		}
		pid, err := readPID(file)
		if err != nil {
			file.Close()
			return nil, err
		}
		// An unlocked PID 1 file may survive a container restart. The new
		// namespace's PID 1 is us, not the instance that wrote the file.
		if pid != 0 && !(pid == 1 && os.Getpid() == 1) {
			err := unix.Kill(pid, 0)
			if err == nil || errors.Is(err, unix.EPERM) {
				file.Close()
				return nil, fmt.Errorf("pidfile refers to running process %d", pid)
			}
			if !errors.Is(err, unix.ESRCH) {
				file.Close()
				return nil, fmt.Errorf("check pidfile process: %w", err)
			}
		}
		if err := file.Truncate(0); err != nil {
			file.Close()
			return nil, err
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			file.Close()
			return nil, err
		}
		if _, err := fmt.Fprintf(file, "%d\n", os.Getpid()); err != nil {
			file.Close()
			return nil, err
		}
		return &Lock{file: file, path: path}, nil
	}
}

func (l *Lock) Close() error {
	var err error
	if sameFile(l.file, l.path) {
		err = os.Remove(l.path)
	}
	return errors.Join(err, l.file.Close())
}

// Stop only signals an instance of the same executable holding the PID file.
func Stop(path string, timeout time.Duration) error {
	if timeout <= 0 {
		return errors.New("stop timeout must be positive")
	}
	file, err := openFile(path, false)
	if err != nil {
		return fmt.Errorf("open pidfile: %w", err)
	}
	defer file.Close()
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == nil {
		return errors.New("pidfile is not locked; no Go instance is running")
	} else if !errors.Is(err, unix.EWOULDBLOCK) {
		return fmt.Errorf("check pidfile lock: %w", err)
	}
	pid, err := readPID(file)
	if err != nil || pid == 0 {
		return fmt.Errorf("read pidfile: invalid or missing PID: %v", err)
	}
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return fmt.Errorf("open process handle: %w", err)
	}
	defer unix.Close(fd)
	current, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err := os.Stat(current)
	if err != nil {
		return err
	}
	target, err := os.Stat(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		return fmt.Errorf("inspect pidfile process: %w", err)
	}
	if !os.SameFile(exe, target) {
		return fmt.Errorf("pidfile process %d is not this executable; refusing to signal it", pid)
	}
	// Verify that the process has the locked file open before sending a signal.
	fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		return fmt.Errorf("inspect process file descriptors: %w", err)
	}
	matches := false
	for _, entry := range fds {
		info, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid), "fd", entry.Name()))
		if err == nil {
			held, statErr := file.Stat()
			if statErr == nil && os.SameFile(info, held) {
				matches = true
				break
			}
		}
	}
	if !matches || !sameFile(file, path) {
		return errors.New("pidfile process does not hold this pidfile; refusing to signal it")
	}
	if err := unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0); err != nil {
		return fmt.Errorf("signal process: %w", err)
	}
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, err := unix.Poll(poll, int(timeout.Milliseconds()))
	if err != nil {
		return fmt.Errorf("wait for process: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("process %d did not stop within %s", pid, timeout)
	}
	return nil
}
