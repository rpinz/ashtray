package fping

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/rpinz/ashtray/internal/probe"
)

const (
	maxProcessOutput = 1 << 20
	pipeDrainTimeout = time.Second
)

var errProcessTimeout = errors.New("process timeout")

func processContextError(ctx context.Context, name string) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%s %w: %w", name, errProcessTimeout, ctx.Err())
	}
	return ctx.Err()
}

type limitedOutput struct {
	buffer   bytes.Buffer
	exceeded atomic.Bool
	cancel   context.CancelFunc
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := maxProcessOutput - b.buffer.Len()
	if len(p) > remaining {
		p = p[:remaining]
		b.exceeded.Store(true)
		b.cancel()
	}
	_, _ = b.buffer.Write(p)
	return n, nil
}

// execute uses explicit pipes so a drain timeout is reported even when the
// process itself exited nonzero (exec.Cmd.Wait can otherwise hide it).
func (p Probe) execute(parent context.Context, args []string) ([]byte, []byte, error) {
	stdout, stderr, err := executeProcess(parent, "fping", p.Command, p.ProcessTimeout, p.SmokeMode, args)
	if !p.SmokeMode {
		return stdout, stdout, err
	}
	out := stderr
	if p.SmokeOptions.UseStdout {
		out = stdout
	}
	failure := append(append(append([]byte(nil), stdout...), '\n'), stderr...)
	return out, failure, err
}

func executeProcess(parent context.Context, name, command string, timeout time.Duration, separate bool, args []string) ([]byte, []byte, error) {
	ctx := parent
	cancelTimeout := func() {}
	if timeout > 0 {
		ctx, cancelTimeout = context.WithTimeout(parent, timeout)
	}
	defer cancelTimeout()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := probe.NewCommand(ctx, command, args...)
	count := 1
	if separate {
		count = 2
	}
	readers := make([]*os.File, 0, count)
	writers := make([]*os.File, 0, count)
	outputs := make([]*limitedOutput, 0, count)
	closeFiles := func(files []*os.File) {
		for _, file := range files {
			_ = file.Close()
		}
	}
	defer func() { closeFiles(readers); closeFiles(writers) }()
	for i := 0; i < count; i++ {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, nil, fmt.Errorf("%s pipe: %w", name, err)
		}
		readers, writers = append(readers, r), append(writers, w)
		outputs = append(outputs, &limitedOutput{cancel: cancel})
	}
	cmd.Stdout, cmd.Stderr = writers[0], writers[0]
	if separate {
		cmd.Stderr = writers[1]
	}
	if ctx.Err() != nil {
		if parent.Err() != nil {
			return nil, nil, parent.Err()
		}
		return nil, nil, processContextError(ctx, name)
	}
	if err := cmd.Start(); err != nil {
		if parent.Err() != nil {
			return nil, nil, parent.Err()
		}
		if ctx.Err() != nil {
			return nil, nil, processContextError(ctx, name)
		}
		return nil, nil, err
	}
	closeFiles(writers)
	done := make(chan error, count)
	for i := range readers {
		go func(r *os.File, out *limitedOutput) {
			_, err := io.Copy(out, r)
			done <- err
		}(readers[i], outputs[i])
	}
	runErr := probe.WaitCommand(ctx, cmd)
	timer := time.NewTimer(pipeDrainTimeout)
	defer timer.Stop()
	var drainErr error
	for remaining := count; remaining > 0; {
		select {
		case err := <-done:
			remaining--
			if err != nil && drainErr == nil {
				drainErr = fmt.Errorf("%s output read: %w", name, err)
			}
		case <-timer.C:
			drainErr = fmt.Errorf("%s output pipes did not close after process exit", name)
			closeFiles(readers)
			for ; remaining > 0; remaining-- {
				<-done
			}
		case <-ctx.Done():
			closeFiles(readers)
			for ; remaining > 0; remaining-- {
				<-done
			}
		}
	}
	if probe.HasCleanupError(runErr) {
		return nil, nil, runErr
	}
	if parent.Err() != nil {
		return nil, nil, parent.Err()
	}
	for _, out := range outputs {
		if out.exceeded.Load() {
			return nil, nil, fmt.Errorf("%s output exceeds %d bytes", name, maxProcessOutput)
		}
	}
	if ctx.Err() != nil {
		return nil, nil, processContextError(ctx, name)
	}
	if drainErr != nil {
		return nil, nil, drainErr
	}
	var stderr []byte
	if separate {
		stderr = outputs[1].buffer.Bytes()
	}
	return outputs[0].buffer.Bytes(), stderr, runErr
}
