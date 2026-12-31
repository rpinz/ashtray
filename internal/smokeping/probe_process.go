package smokeping

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/rpinz/ashtray/internal/probe"
)

var errProbePipeDrain = errors.New("output pipes did not close after process exit")

type cancelOnOverflow struct {
	output *boundedOutput
	cancel context.CancelFunc
}

func (w cancelOnOverflow) Write(p []byte) (int, error) {
	n, err := w.output.Write(p)
	if w.output.overflow {
		w.cancel()
	}
	return n, err
}

func runBoundedProbe(parent context.Context, command string, args []string) (boundedOutput, boundedOutput, error) {
	var stdout, stderr boundedOutput
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	readers := make([]*os.File, 0, 2)
	writers := make([]*os.File, 0, 2)
	closeFiles := func(files []*os.File) {
		for _, file := range files {
			_ = file.Close()
		}
	}
	defer func() { closeFiles(readers); closeFiles(writers) }()
	for i := 0; i < 2; i++ {
		r, w, err := os.Pipe()
		if err != nil {
			return stdout, stderr, fmt.Errorf("create probe pipe: %w", err)
		}
		readers, writers = append(readers, r), append(writers, w)
	}
	if err := ctx.Err(); err != nil {
		return stdout, stderr, err
	}
	cmd := probe.NewCommand(ctx, command, args...)
	cmd.Stdout, cmd.Stderr = writers[0], writers[1]
	if err := cmd.Start(); err != nil {
		if parent.Err() != nil {
			return stdout, stderr, parent.Err()
		}
		return stdout, stderr, err
	}
	closeFiles(writers)
	done := make(chan error, 2)
	for i, output := range []*boundedOutput{&stdout, &stderr} {
		go func(reader *os.File, out *boundedOutput) {
			_, err := io.Copy(cancelOnOverflow{output: out, cancel: cancel}, reader)
			done <- err
		}(readers[i], output)
	}
	runErr := probe.WaitCommand(ctx, cmd)
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	var drainErr error
	for remaining := 2; remaining > 0; {
		select {
		case err := <-done:
			remaining--
			if err != nil && drainErr == nil {
				drainErr = fmt.Errorf("read probe output: %w", err)
			}
		case <-timer.C:
			drainErr = errProbePipeDrain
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
		return stdout, stderr, runErr
	}
	if parent.Err() != nil {
		if runErr != nil && runErr != parent.Err() {
			return stdout, stderr, errors.Join(parent.Err(), runErr)
		}
		return stdout, stderr, parent.Err()
	}
	if stdout.overflow || stderr.overflow {
		return stdout, stderr, runErr
	}
	if drainErr != nil {
		return stdout, stderr, drainErr
	}
	return stdout, stderr, runErr
}
