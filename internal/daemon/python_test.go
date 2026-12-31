package daemon

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPythonPIDLockInteroperability(t *testing.T) {
	python := os.Getenv("PYPID_PYTHON")
	if python == "" {
		t.Skip("set PYPID_PYTHON to a Python with the pid package")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "ashtray.pid")
	holder := `import pid, sys
with pid.PidFile(pidname="ashtray.pid", piddir=sys.argv[1]):
    print("ready", flush=True)
    sys.stdin.read(1)
`
	cmd := exec.Command(python, "-u", "-c", holder, dir)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	scanner := bufio.NewScanner(stdout)
	if !scanner.Scan() || scanner.Text() != "ready" {
		t.Fatalf("Python holder did not start: %v", scanner.Err())
	}
	if _, err := Acquire(path); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("Go failed to detect Python lock: %v", err)
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	lock, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	check := `import pid, sys
try:
    with pid.PidFile(pidname="ashtray.pid", piddir=sys.argv[1]):
        raise SystemExit("unexpectedly acquired Go lock")
except pid.PidFileError:
    print("locked")
`
	output, err := exec.Command(python, "-c", check, dir).CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) != "locked" {
		t.Fatalf("Python failed to detect Go lock: %v: %s", err, output)
	}
}
