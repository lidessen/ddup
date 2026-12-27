//go:build darwin

package awake

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// requireChildSignaling skips real-process tests when the surrounding
// environment (for example a restrictive sandbox) forbids signaling child
// processes. On a normal macOS host the probe succeeds and the tests run in
// full.
func requireChildSignaling(t *testing.T) {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "0.2")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start signaling probe: %v", err)
	}
	err := cmd.Process.Signal(syscall.SIGTERM)
	if errors.Is(err, syscall.EPERM) {
		_ = cmd.Wait()
		t.Skip("environment forbids signaling child processes (EPERM); skipping real caffeinate smoke test")
	}
	if err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
		_ = cmd.Wait()
		t.Fatalf("signaling probe: %v", err)
	}
	_ = cmd.Wait()
}

// recordingBackend wraps the real caffeinate backend and records launched
// child PIDs so tests can verify real process lifecycle and reaping.
type recordingBackend struct {
	caffeinateBackend

	mu   sync.Mutex
	pids []int
}

func (b *recordingBackend) Start(ctx context.Context, opts Options) (Assertion, error) {
	a, err := b.caffeinateBackend.Start(ctx, opts)
	if err != nil {
		return nil, err
	}
	ca, ok := a.(*caffeinateAssertion)
	if !ok {
		return nil, errors.New("awake: unexpected assertion type")
	}
	b.mu.Lock()
	b.pids = append(b.pids, ca.cmd.Process.Pid)
	b.mu.Unlock()
	return a, nil
}

func (b *recordingBackend) lastPID(t *testing.T) int {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.pids) == 0 {
		t.Fatal("no caffeinate PID recorded")
	}
	return b.pids[len(b.pids)-1]
}

func TestCaffeinateArgs(t *testing.T) {
	hostPID := strconv.Itoa(os.Getpid())
	cases := []struct {
		name string
		opts Options
		want []string
	}{
		{"idle", Options{}, []string{"-i", "-w", hostPID}},
		{"display", Options{PreventDisplay: true}, []string{"-di", "-w", hostPID}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := caffeinateArgs(tc.opts); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("caffeinateArgs(%+v) = %v, want %v", tc.opts, got, tc.want)
			}
		})
	}
}

func TestDarwinCaffeinateStartStop(t *testing.T) {
	cases := []struct {
		name           string
		preventDisplay bool
	}{
		{"idle", false},
		{"display", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireChildSignaling(t)
			rec := &recordingBackend{}
			m := New(WithBackend(rec))

			st, err := m.Start(context.Background(), Options{PreventDisplay: tc.preventDisplay})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			if !st.Active || !st.Supported || st.Platform != "darwin" || st.Backend != "caffeinate" {
				t.Fatalf("unexpected status: %+v", st)
			}
			if st.PreventDisplay != tc.preventDisplay {
				t.Fatalf("PreventDisplay = %v, want %v", st.PreventDisplay, tc.preventDisplay)
			}
			if st.StartedAt.IsZero() || st.StartedAt.Location() != time.UTC {
				t.Fatalf("StartedAt = %v, want non-zero UTC", st.StartedAt)
			}
			if _, offset := st.StartedAt.Zone(); offset != 0 {
				t.Fatalf("StartedAt zone offset = %d, want UTC", offset)
			}
			if !st.ExpiresAt.IsZero() || st.Remaining != 0 || st.Diagnostic != "" {
				t.Fatalf("indefinite status unexpected: %+v", st)
			}

			pid := rec.lastPID(t)
			assertProcessAlive(t, pid)

			if err := m.Stop(); err != nil {
				t.Fatalf("Stop: %v", err)
			}
			waitProcessReaped(t, pid)
			st = m.Status()
			if st.Active || !st.StartedAt.IsZero() || !st.ExpiresAt.IsZero() || st.Remaining != 0 {
				t.Fatalf("status after Stop: %+v", st)
			}
			if err := m.Stop(); err != nil {
				t.Fatalf("second Stop: %v", err)
			}
			if err := m.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
		})
	}
}

func TestDarwinCaffeinateTimedExpiry(t *testing.T) {
	requireChildSignaling(t)
	rec := &recordingBackend{}
	m := New(WithBackend(rec))

	var fired atomic.Int32
	expired := make(chan Status, 4)

	st, err := m.Start(context.Background(), Options{
		Duration: 150 * time.Millisecond,
		OnExpire: func(s Status) {
			fired.Add(1)
			expired <- s
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !st.Active || st.Remaining <= 0 || st.Remaining > 150*time.Millisecond {
		t.Fatalf("timed status unexpected: %+v", st)
	}
	if st.ExpiresAt.IsZero() || !st.ExpiresAt.Equal(st.StartedAt.Add(150*time.Millisecond)) {
		t.Fatalf("ExpiresAt = %v, want %v", st.ExpiresAt, st.StartedAt.Add(150*time.Millisecond))
	}

	pid := rec.lastPID(t)
	assertProcessAlive(t, pid)

	select {
	case s := <-expired:
		if s.Active || !s.StartedAt.IsZero() || !s.ExpiresAt.IsZero() || s.Remaining != 0 {
			t.Fatalf("OnExpire status should be inactive snapshot: %+v", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed OnExpire did not fire")
	}
	waitProcessReaped(t, pid)

	if got := fired.Load(); got != 1 {
		t.Fatalf("OnExpire fired %d times, want 1", got)
	}
	select {
	case <-expired:
		t.Fatal("OnExpire double-fired")
	case <-time.After(150 * time.Millisecond):
	}
	if st := m.Status(); st.Active || st.Diagnostic != "" {
		t.Fatalf("status after expiry: %+v", st)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop after expiry: %v", err)
	}
}

func TestDarwinCaffeinateContextCancellation(t *testing.T) {
	requireChildSignaling(t)
	rec := &recordingBackend{}
	m := New(WithBackend(rec))

	var fired atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if _, err := m.Start(ctx, Options{
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	pid := rec.lastPID(t)
	assertProcessAlive(t, pid)

	cancel()
	waitFor(t, "real caffeinate assertion to stop after cancel", func() bool {
		return !m.Status().Active
	})
	waitProcessReaped(t, pid)

	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times on context cancellation", got)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestDarwinCaffeinateReplacementReapsPrevious(t *testing.T) {
	requireChildSignaling(t)
	rec := &recordingBackend{}
	m := New(WithBackend(rec))

	if _, err := m.Start(context.Background(), Options{}); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	firstPID := rec.lastPID(t)
	if _, err := m.Start(context.Background(), Options{PreventDisplay: true}); err != nil {
		t.Fatalf("second Start: %v", err)
	}
	secondPID := rec.lastPID(t)
	if firstPID == secondPID {
		t.Fatalf("replacement reused PID %d", firstPID)
	}
	waitProcessReaped(t, firstPID)
	assertProcessAlive(t, secondPID)

	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	waitProcessReaped(t, secondPID)
}

func assertProcessAlive(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d not alive: kill(0) err=%v", pid, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitProcessReaped verifies the child is completely gone. A zombie would
// still answer kill(pid, 0), so ESRCH proves cmd.Wait reaped it.
func waitProcessReaped(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d still present or zombie (kill(0) err=%v)", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
