package publicstatus

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func secureRuntimeDir(t *testing.T) string {
	t.Helper()
	dir := testDir(t)
	fd, err := openDirectory(dir)
	if err != nil {
		if os.Getenv("PUBLICSTATUS_EXPECT_SECURE") != "" {
			t.Fatalf("secure test root required: %v", err)
		}
		t.Skipf("test directory has unsafe ancestors: %v", err)
	}
	_ = unix.Close(fd)
	return dir
}

func makePrivateDir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureStateDirAndPublicOpen(t *testing.T) {
	runtime := secureRuntimeDir(t)
	cfg := config()
	path, err := StatePath(runtime, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		dir, err := EnsureStateDir(runtime, cfg)
		if err != nil || dir != filepath.Dir(path) {
			t.Fatalf("ensure: %q, %v", dir, err)
		}
	}
	for _, path := range []string{filepath.Join(runtime, DirectoryName), filepath.Dir(path)} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("not private: %v %v", info, err)
		}
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	d, err := Open(path, cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		observe(t, d, now.Add(time.Duration(i)*time.Second), number(0), nil)
	}
	wantStatus(t, d, now.Add(3*time.Second), Healthy)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d, err = Open(path, cfg, now.Add(4*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	wantStatus(t, d, now.Add(4*time.Second), Unknown)
}

func TestEnsureStateDirRejectsSymlinksAndUnsafeDirs(t *testing.T) {
	cfg := config()
	t.Run("runtime symlink", func(t *testing.T) {
		runtime := secureRuntimeDir(t)
		link := filepath.Join(runtime, "link")
		if err := os.Symlink(runtime, link); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureStateDir(link, cfg); err == nil {
			t.Fatal("runtime symlink accepted")
		}
	})
	t.Run("subtree symlink", func(t *testing.T) {
		runtime := secureRuntimeDir(t)
		target := filepath.Join(runtime, "target")
		makePrivateDir(t, target)
		if err := os.Symlink(target, filepath.Join(runtime, DirectoryName)); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureStateDir(runtime, cfg); err == nil {
			t.Fatal("subtree symlink accepted")
		}
		entries, err := os.ReadDir(target)
		if err != nil || len(entries) != 0 {
			t.Fatalf("symlink target changed: %v, %v", entries, err)
		}
	})
	t.Run("stream symlink", func(t *testing.T) {
		runtime := secureRuntimeDir(t)
		target := filepath.Join(runtime, "target")
		makePrivateDir(t, target)
		makePrivateDir(t, filepath.Join(runtime, DirectoryName))
		path, err := StatePath(runtime, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Dir(path)); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureStateDir(runtime, cfg); err == nil {
			t.Fatal("stream symlink accepted")
		}
		if _, err := Open(path, cfg, time.Now()); err == nil {
			t.Fatal("Open accepted stream symlink")
		}
	})
	t.Run("non-private subtree", func(t *testing.T) {
		runtime := secureRuntimeDir(t)
		dir := filepath.Join(runtime, DirectoryName)
		makePrivateDir(t, dir)
		if err := os.Chmod(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureStateDir(runtime, cfg); err == nil {
			t.Fatal("non-private directory accepted")
		}
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm()&0077 == 0 {
			t.Fatalf("existing directory unexpectedly modified: %v %v", info, err)
		}
	})
	t.Run("unsafe ancestor", func(t *testing.T) {
		base := secureRuntimeDir(t)
		parent := filepath.Join(base, "unsafe")
		makePrivateDir(t, parent)
		runtime := filepath.Join(parent, "runtime")
		makePrivateDir(t, runtime)
		if err := os.Chmod(parent, 0777); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureStateDir(runtime, cfg); err == nil {
			t.Fatal("unsafe ancestor accepted")
		}
	})
	t.Run("non-private runtime", func(t *testing.T) {
		runtime := secureRuntimeDir(t)
		if err := os.Chmod(runtime, 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureStateDir(runtime, cfg); err == nil {
			t.Fatal("non-private runtime accepted")
		}
	})
	t.Run("missing runtime", func(t *testing.T) {
		runtime := secureRuntimeDir(t)
		if _, err := EnsureStateDir(filepath.Join(runtime, "missing"), cfg); err == nil {
			t.Fatal("missing runtime accepted")
		}
	})
	t.Run("checkpoint symlink", func(t *testing.T) {
		runtime := secureRuntimeDir(t)
		dir, err := EnsureStateDir(runtime, cfg)
		if err != nil {
			t.Fatal(err)
		}
		path, _ := StatePath(runtime, cfg)
		target := filepath.Join(dir, "other")
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path, cfg, time.Now()); err == nil {
			t.Fatal("checkpoint symlink accepted")
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatalf("symlink target created: %v", err)
		}
	})
	t.Run("lock symlink", func(t *testing.T) {
		runtime := secureRuntimeDir(t)
		dir, err := EnsureStateDir(runtime, cfg)
		if err != nil {
			t.Fatal(err)
		}
		path, _ := StatePath(runtime, cfg)
		target := filepath.Join(dir, "other")
		if err := os.Symlink(target, filepath.Join(dir, lockName)); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path, cfg, time.Now()); err == nil {
			t.Fatal("lock symlink accepted")
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatalf("symlink target created: %v", err)
		}
	})
}
