package publicstatus

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// EnsureStateDir creates and returns the parent directory of StatePath. The
// existing runtimeDir must be owner-private. Every ancestor must be owned by
// root or the current user, and writable ancestors must have the sticky bit.
// Symlinks and existing non-private state directories are rejected. The caller
// must not replace any directory or lock while the detector is running.
func EnsureStateDir(runtimeDir string, cfg Config) (string, error) {
	path, err := StatePath(runtimeDir, cfg)
	if err != nil {
		return "", err
	}
	fd, err := openDirectory(runtimeDir)
	if err != nil {
		return "", fmt.Errorf("open runtime directory: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	for _, name := range []string{DirectoryName, filepath.Base(filepath.Dir(path))} {
		created := false
		err = unix.Mkdirat(fd, name, 0700)
		if err == nil {
			created = true
		} else if !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("create state directory: %w", err)
		}
		next, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return "", fmt.Errorf("open state directory: %w", err)
		}
		if created {
			err = unix.Fchmod(next, 0700)
		}
		var st unix.Stat_t
		if err == nil {
			err = unix.Fstat(next, &st)
		}
		if err == nil && (st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0) {
			err = errors.New("state directory must be owner-private")
		}
		if err == nil && created {
			err = unix.Fsync(next)
			if err == nil {
				err = unix.Fsync(fd)
			}
		}
		if err != nil {
			_ = unix.Close(next)
			return "", fmt.Errorf("validate state directory: %w", err)
		}
		_ = unix.Close(fd)
		fd = next
	}
	return filepath.Dir(path), nil
}
