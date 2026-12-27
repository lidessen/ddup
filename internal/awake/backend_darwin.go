//go:build darwin

package awake

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"
)

const caffeinatePath = "/usr/bin/caffeinate"

// stopGrace is how long Stop waits after SIGTERM before escalating to
// SIGKILL. caffeinate exits promptly on SIGTERM; the fallback exists so Stop
// can never hang on a wedged child.
const stopGrace = 500 * time.Millisecond

type caffeinateBackend struct{}

func defaultBackend() Backend { return caffeinateBackend{} }

func (caffeinateBackend) Platform() string   { return runtime.GOOS }
func (caffeinateBackend) Name() string       { return "caffeinate" }
func (caffeinateBackend) Supported() bool    { return true }
func (caffeinateBackend) Diagnostic() string { return "" }

// caffeinateArgs builds the caffeinate invocation. "-w <pid>" ties the
// assertion to the host process lifetime so macOS cleans it up even if the
// host is SIGKILLed, guaranteeing zero orphan processes.
func caffeinateArgs(opts Options) []string {
	flag := "-i"
	if opts.PreventDisplay {
		flag = "-di"
	}
	return []string{flag, "-w", strconv.Itoa(os.Getpid())}
}

func (caffeinateBackend) Start(_ context.Context, opts Options) (Assertion, error) {
	cmd := exec.Command(caffeinatePath, caffeinateArgs(opts)...)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("awake: start %s: %w", caffeinatePath, err)
	}
	a := &caffeinateAssertion{cmd: cmd, done: make(chan struct{})}
	go func() {
		a.waitErr = cmd.Wait()
		close(a.done)
	}()
	return a, nil
}

type caffeinateAssertion struct {
	cmd     *exec.Cmd
	done    chan struct{}
	waitErr error

	stopOnce sync.Once
	stopErr  error
}

func (a *caffeinateAssertion) Done() <-chan struct{} { return a.done }

func (a *caffeinateAssertion) Err() error {
	<-a.done
	return a.waitErr
}

func (a *caffeinateAssertion) Stop() error {
	a.stopOnce.Do(func() { a.stopErr = a.stop() })
	return a.stopErr
}

func (a *caffeinateAssertion) stop() error {
	select {
	case <-a.done:
		return nil
	default:
	}
	proc := a.cmd.Process
	if proc == nil {
		return nil
	}

	if err := proc.Signal(syscall.SIGTERM); err != nil && !isProcessGone(err) {
		// Fall through to SIGKILL after the grace period.
	}
	grace := time.NewTimer(stopGrace)
	defer grace.Stop()
	select {
	case <-a.done:
		return nil
	case <-grace.C:
	}

	if err := proc.Kill(); err != nil && !isProcessGone(err) {
		return fmt.Errorf("awake: kill caffeinate: %w", err)
	}
	// SIGKILL cannot be ignored; wait for Wait to reap the child.
	<-a.done
	return nil
}

func isProcessGone(err error) bool {
	return errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH)
}
