package awake

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// --- fakes -----------------------------------------------------------------

type fakeBackend struct {
	mu         sync.Mutex
	supported  bool
	platform   string
	name       string
	diagnostic string
	startErr   error

	starts int
	last   *fakeAssertion
	all    []*fakeAssertion
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{supported: true, platform: "testos", name: "fake"}
}

func (b *fakeBackend) Platform() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.platform
}

func (b *fakeBackend) Name() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.name
}

func (b *fakeBackend) Supported() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.supported
}

func (b *fakeBackend) Diagnostic() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.diagnostic
}

func (b *fakeBackend) Start(_ context.Context, _ Options) (Assertion, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.startErr != nil {
		return nil, b.startErr
	}
	b.starts++
	a := &fakeAssertion{done: make(chan struct{})}
	b.last = a
	b.all = append(b.all, a)
	return a, nil
}

func (b *fakeBackend) snapshot() (starts int, last *fakeAssertion) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.starts, b.last
}

func (b *fakeBackend) startCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.starts
}

func (b *fakeBackend) assertions() []*fakeAssertion {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]*fakeAssertion, len(b.all))
	copy(out, b.all)
	return out
}

type fakeAssertion struct {
	mu           sync.Mutex
	done         chan struct{}
	err          error
	exited       bool
	stopCalls    int
	stopErr      error
	stopErrExits bool
}

func (a *fakeAssertion) Done() <-chan struct{} { return a.done }

func (a *fakeAssertion) Err() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}

func (a *fakeAssertion) Stop() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopCalls++
	if a.stopErr != nil {
		if a.stopErrExits && !a.exited {
			a.exited = true
			a.err = a.stopErr
			close(a.done)
		}
		// Unless stopErrExits is set, a failing stop leaves the assertion
		// alive (Done stays open).
		return a.stopErr
	}
	if !a.exited {
		a.exited = true
		a.err = errors.New("fake: terminated")
		close(a.done)
	}
	return nil
}

// exit simulates the backend process exiting on its own.
func (a *fakeAssertion) exit(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.exited {
		return
	}
	a.exited = true
	a.err = err
	close(a.done)
}

func (a *fakeAssertion) calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopCalls
}

func (a *fakeAssertion) setStopErr(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopErr = err
}

// setStopErrAndExit makes Stop return err while also closing Done, modeling
// a process that disappears around a failing stop.
func (a *fakeAssertion) setStopErrAndExit(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopErr = err
	a.stopErrExits = true
}

// fakeClock implements clock with manually advanced time and timers.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

func newFakeClock(now time.Time) *fakeClock { return &fakeClock{now: now} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	ft := &fakeTimer{c: c, at: c.now.Add(d), fn: f}
	c.timers = append(c.timers, ft)
	return ft
}

// Advance moves fake time forward by d and fires, outside the clock lock,
// every live timer that became due.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []func()
	for _, t := range c.timers {
		if !t.stopped && !t.fired && !t.at.After(c.now) {
			t.fired = true
			due = append(due, t.fn)
		}
	}
	c.mu.Unlock()
	for _, fn := range due {
		fn()
	}
}

type fakeTimer struct {
	c       *fakeClock
	at      time.Time
	fn      func()
	stopped bool
	fired   bool
}

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	active := !t.stopped && !t.fired
	t.stopped = true
	return active
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// --- tests -----------------------------------------------------------------

func TestStartIndefiniteAndStopIdempotent(t *testing.T) {
	fb := newFakeBackend()
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("local", 2*3600))
	clk := newFakeClock(base)
	m := New(WithBackend(fb), withClock(clk))

	st, err := m.Start(context.Background(), Options{PreventDisplay: true})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !st.Active || !st.PreventDisplay || !st.Supported {
		t.Fatalf("unexpected status: %+v", st)
	}
	if st.Platform != "testos" || st.Backend != "fake" || st.Diagnostic != "" {
		t.Fatalf("unexpected metadata: %+v", st)
	}
	if !st.StartedAt.Equal(base) || st.StartedAt.Location() != time.UTC {
		t.Fatalf("StartedAt = %v (loc %v), want UTC %v", st.StartedAt, st.StartedAt.Location(), base)
	}
	if !st.ExpiresAt.IsZero() || st.Remaining != 0 {
		t.Fatalf("indefinite assertion should have zero expires/remaining: %+v", st)
	}

	starts, a := fb.snapshot()
	if starts != 1 || a == nil {
		t.Fatalf("backend starts = %d, want 1", starts)
	}
	if a.calls() != 0 {
		t.Fatalf("assertion stopped prematurely")
	}

	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if a.calls() != 1 {
		t.Fatalf("assertion stop calls = %d, want 1", a.calls())
	}
	st = m.Status()
	if st.Active || !st.StartedAt.IsZero() || !st.ExpiresAt.IsZero() || st.Remaining != 0 {
		t.Fatalf("inactive status not clean: %+v", st)
	}
	if !st.Supported || st.Platform != "testos" || st.Backend != "fake" {
		t.Fatalf("inactive status lost metadata: %+v", st)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	if a.calls() != 1 {
		t.Fatalf("second Stop re-stopped assertion: %d", a.calls())
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestTimedCountdownAndAutoExpiry(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	expiredCh := make(chan Status, 4)
	expiredAt := make(chan time.Time, 4)

	st, err := m.Start(context.Background(), Options{
		Duration: 30 * time.Second,
		OnExpire: func(s Status) {
			fired.Add(1)
			expiredCh <- s
			expiredAt <- clk.Now()
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if st.Remaining != 30*time.Second || !st.ExpiresAt.Equal(st.StartedAt.Add(30*time.Second)) {
		t.Fatalf("unexpected timed status: %+v", st)
	}

	clk.Advance(10 * time.Second)
	st = m.Status()
	if !st.Active || st.Remaining != 20*time.Second {
		t.Fatalf("after 10s: %+v", st)
	}

	clk.Advance(20 * time.Second)
	select {
	case s := <-expiredCh:
		if s.Active || !s.StartedAt.IsZero() || !s.ExpiresAt.IsZero() || s.Remaining != 0 {
			t.Fatalf("OnExpire status should be clean inactive snapshot: %+v", s)
		}
		if !s.Supported || s.Backend != "fake" {
			t.Fatalf("OnExpire status lost metadata: %+v", s)
		}
	default:
		t.Fatal("OnExpire did not fire synchronously on fake clock advance")
	}
	if at := <-expiredAt; !at.Equal(clk.Now()) {
		t.Fatalf("OnExpire fired at %v, want %v", at, clk.Now())
	}
	if got := fired.Load(); got != 1 {
		t.Fatalf("OnExpire fired %d times, want 1", got)
	}

	_, a := fb.snapshot()
	if a.calls() != 1 {
		t.Fatalf("expiry should stop backend once, got %d", a.calls())
	}
	st = m.Status()
	if st.Active || st.Diagnostic != "" {
		t.Fatalf("expired status: %+v", st)
	}

	// Advancing far past expiry must never double-fire.
	clk.Advance(24 * time.Hour)
	if got := fired.Load(); got != 1 {
		t.Fatalf("OnExpire double-fired: %d", got)
	}
	if a.calls() != 1 {
		t.Fatalf("expiry re-stopped backend: %d", a.calls())
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop after expiry: %v", err)
	}
}

func TestOnExpireOutsideLocksCanCallStatusAndStart(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	done := make(chan struct{})
	var during Status
	var restartErr error
	var afterRestart Status
	_, err := m.Start(context.Background(), Options{
		Duration: 5 * time.Second,
		OnExpire: func(Status) {
			during = m.Status() // deadlocks if internal locks are held
			_, restartErr = m.Start(context.Background(), Options{Duration: time.Hour})
			afterRestart = m.Status()
			close(done)
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	clk.Advance(5 * time.Second)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("OnExpire callback deadlocked")
	}
	if during.Active {
		t.Fatalf("status during expiry callback should be inactive: %+v", during)
	}
	if restartErr != nil {
		t.Fatalf("Start from OnExpire: %v", restartErr)
	}
	if !afterRestart.Active || afterRestart.Remaining != time.Hour {
		t.Fatalf("restart from OnExpire failed: %+v", afterRestart)
	}
	starts, _ := fb.snapshot()
	if starts != 2 {
		t.Fatalf("backend starts = %d, want 2", starts)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestContextCancellationStopsWithoutOnExpire(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := m.Start(ctx, Options{
		Duration: time.Hour,
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()

	cancel()
	waitFor(t, "assertion to stop after context cancel", func() bool {
		return !m.Status().Active
	})
	if a.calls() != 1 {
		t.Fatalf("assertion stop calls = %d, want 1", a.calls())
	}
	if st := m.Status(); st.Diagnostic != "" || !st.StartedAt.IsZero() {
		t.Fatalf("unexpected status after cancel: %+v", st)
	}
	clk.Advance(2 * time.Hour)
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire must not fire on context cancellation, fired %d", got)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestAlreadyCanceledContextRejected(t *testing.T) {
	fb := newFakeBackend()
	m := New(WithBackend(fb))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := m.Start(ctx, Options{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Start err = %v, want context.Canceled", err)
	}
	if fb.startCount() != 0 {
		t.Fatalf("backend should not start for cancelled context")
	}
	if m.Status().Active {
		t.Fatalf("manager should be inactive")
	}
}

func TestUnexpectedBackendExitUpdatesStatus(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	if _, err := m.Start(context.Background(), Options{
		Duration: time.Hour,
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()
	a.exit(errors.New("boom"))

	waitFor(t, "unexpected exit to be reflected", func() bool {
		st := m.Status()
		return !st.Active && st.Diagnostic != ""
	})
	st := m.Status()
	if !strings.Contains(st.Diagnostic, "exited unexpectedly") || !strings.Contains(st.Diagnostic, "boom") {
		t.Fatalf("Diagnostic = %q, want explicit unexpected-exit detail", st.Diagnostic)
	}
	if !st.Supported || !st.StartedAt.IsZero() || !st.ExpiresAt.IsZero() || st.Remaining != 0 {
		t.Fatalf("unexpected status after exit: %+v", st)
	}
	// The timed callback must not fire after an unexpected exit.
	clk.Advance(2 * time.Hour)
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times after unexpected exit", got)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop after exit: %v", err)
	}
}

func TestInvalidDuration(t *testing.T) {
	fb := newFakeBackend()
	m := New(WithBackend(fb))

	if _, err := m.Start(context.Background(), Options{Duration: -time.Second}); !errors.Is(err, ErrInvalidDuration) {
		t.Fatalf("Start err = %v, want ErrInvalidDuration", err)
	}
	if _, err := m.Toggle(context.Background(), Options{Duration: -time.Nanosecond}); !errors.Is(err, ErrInvalidDuration) {
		t.Fatalf("Toggle err = %v, want ErrInvalidDuration", err)
	}
	if fb.startCount() != 0 {
		t.Fatalf("backend should not start for invalid duration")
	}
	if m.Status().Active {
		t.Fatalf("manager should remain inactive")
	}
}

func TestUnsupportedPlatformDegradesExplicitly(t *testing.T) {
	fb := newFakeBackend()
	fb.supported = false
	fb.platform = "plan9"
	fb.name = "unsupported"
	fb.diagnostic = "awake: keep-awake requires macOS (caffeinate); running on plan9"
	m := New(WithBackend(fb))

	st := m.Status()
	if st.Supported || st.Active || st.Platform != "plan9" || st.Backend != "unsupported" {
		t.Fatalf("unsupported status: %+v", st)
	}
	if st.Diagnostic != fb.diagnostic {
		t.Fatalf("Diagnostic = %q, want %q", st.Diagnostic, fb.diagnostic)
	}

	got, err := m.Start(context.Background(), Options{})
	if !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("Start err = %v, want ErrUnsupportedPlatform", err)
	}
	if !strings.Contains(err.Error(), "plan9") {
		t.Fatalf("Start err should carry explicit diagnostic: %v", err)
	}
	if got.Active || got.Supported || got.Diagnostic != fb.diagnostic {
		t.Fatalf("Start status should degrade explicitly: %+v", got)
	}
	if fb.startCount() != 0 {
		t.Fatalf("unsupported backend must not start")
	}
	if _, err := m.Toggle(context.Background(), Options{}); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("Toggle err = %v, want ErrUnsupportedPlatform", err)
	}
}

func TestStartWhileActiveReplacesPrevious(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	if _, err := m.Start(context.Background(), Options{
		Duration: 10 * time.Second,
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	_, first := fb.snapshot()
	clk.Advance(1 * time.Second)

	st, err := m.Start(context.Background(), Options{
		PreventDisplay: true,
		Duration:       5 * time.Second,
		OnExpire:       func(Status) { fired.Add(1) },
	})
	if err != nil {
		t.Fatalf("second Start: %v", err)
	}
	if first.calls() != 1 {
		t.Fatalf("previous assertion stop calls = %d, want 1", first.calls())
	}
	starts, second := fb.snapshot()
	if starts != 2 || second == first {
		t.Fatalf("replacement did not create a fresh assertion")
	}
	if second.calls() != 0 {
		t.Fatalf("new assertion was stopped prematurely")
	}
	if !st.Active || !st.PreventDisplay || st.Remaining != 5*time.Second {
		t.Fatalf("replacement status: %+v", st)
	}
	if !st.StartedAt.Equal(clk.Now()) {
		t.Fatalf("replacement StartedAt = %v, want %v", st.StartedAt, clk.Now())
	}

	// The replacement expires 5s after it started (t0+6s); the replaced
	// session's timer (t0+10s) must be gone.
	clk.Advance(4 * time.Second) // now t0+5s
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired early: %d", got)
	}
	clk.Advance(2 * time.Second) // now t0+7s, past the replacement's expiry
	if got := fired.Load(); got != 1 {
		t.Fatalf("replacement OnExpire fired %d times, want 1", got)
	}
	if second.calls() != 1 {
		t.Fatalf("replacement stop calls = %d, want 1", second.calls())
	}
	// Crossing the old session's original expiry (t0+10s) must not re-fire.
	clk.Advance(5 * time.Second)
	if got := fired.Load(); got != 1 {
		t.Fatalf("stale timer fired: %d", got)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestToggle(t *testing.T) {
	fb := newFakeBackend()
	m := New(WithBackend(fb))

	st, err := m.Toggle(context.Background(), Options{PreventDisplay: true})
	if err != nil || !st.Active || !st.PreventDisplay {
		t.Fatalf("Toggle on: st=%+v err=%v", st, err)
	}
	_, first := fb.snapshot()

	st, err = m.Toggle(context.Background(), Options{})
	if err != nil || st.Active {
		t.Fatalf("Toggle off: st=%+v err=%v", st, err)
	}
	if first.calls() != 1 {
		t.Fatalf("Toggle off stop calls = %d, want 1", first.calls())
	}

	st, err = m.Toggle(context.Background(), Options{Duration: time.Minute})
	if err != nil || !st.Active || st.PreventDisplay {
		t.Fatalf("Toggle on again: st=%+v err=%v", st, err)
	}
	if fb.startCount() != 2 {
		t.Fatalf("backend starts = %d, want 2", fb.startCount())
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestStatusRemainingCountdownAndClamp(t *testing.T) {
	fb := newFakeBackend()
	now := time.Date(2026, 7, 8, 9, 10, 11, 0, time.UTC)
	m := New(WithBackend(fb), WithNow(func() time.Time { return now }))

	if _, err := m.Start(context.Background(), Options{Duration: 10 * time.Second}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer m.Stop()

	if st := m.Status(); st.Remaining != 10*time.Second {
		t.Fatalf("Remaining = %v, want 10s", st.Remaining)
	}
	now = now.Add(4 * time.Second)
	if st := m.Status(); st.Remaining != 6*time.Second {
		t.Fatalf("Remaining = %v, want 6s", st.Remaining)
	}
	now = now.Add(30 * time.Second)
	st := m.Status()
	if !st.Active || st.Remaining != 0 {
		t.Fatalf("Remaining should clamp to 0: %+v", st)
	}
}

func TestExplicitStopAndCloseCancelTimerWithoutOnExpire(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2026, 8, 9, 10, 11, 12, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	onExpire := func(Status) { fired.Add(1) }

	if _, err := m.Start(context.Background(), Options{Duration: 10 * time.Second, OnExpire: onExpire}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if a.calls() != 1 {
		t.Fatalf("Stop calls = %d, want 1", a.calls())
	}
	clk.Advance(time.Hour)
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times after explicit Stop", got)
	}

	if _, err := m.Start(context.Background(), Options{Duration: 10 * time.Second, OnExpire: onExpire}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, b := fb.snapshot()
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if b.calls() != 1 {
		t.Fatalf("Close stop calls = %d, want 1", b.calls())
	}
	if st := m.Status(); st.Active {
		t.Fatalf("manager still active after Close: %+v", st)
	}
	clk.Advance(time.Hour)
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times after Close", got)
	}
}

func TestStopFailureKeepsAssertionTrackedUntilExit(t *testing.T) {
	fb := newFakeBackend()
	m := New(WithBackend(fb))
	if _, err := m.Start(context.Background(), Options{}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()
	stopErr := errors.New("operation not permitted")
	a.setStopErr(stopErr)

	if err := m.Stop(); !errors.Is(err, stopErr) {
		t.Fatalf("Stop err = %v, want %v", err, stopErr)
	}
	st := m.Status()
	if !st.Active {
		t.Fatalf("assertion still alive, Status must remain active: %+v", st)
	}
	if !strings.Contains(st.Diagnostic, "operation not permitted") || !strings.Contains(st.Diagnostic, "still active") {
		t.Fatalf("Diagnostic = %q, want explicit teardown failure", st.Diagnostic)
	}
	if a.calls() != 1 {
		t.Fatalf("Stop calls = %d, want 1", a.calls())
	}

	// A new Start must not spawn an overlapping assertion while the old one
	// is still alive, and must surface the stop error.
	_, err := m.Start(context.Background(), Options{PreventDisplay: true})
	if !errors.Is(err, stopErr) {
		t.Fatalf("Start err = %v, want %v", err, stopErr)
	}
	if fb.startCount() != 1 {
		t.Fatalf("overlapping assertion spawned: backend starts = %d, want 1", fb.startCount())
	}
	st = m.Status()
	if !st.Active || !strings.Contains(st.Diagnostic, "operation not permitted") {
		t.Fatalf("status after failed replacement: %+v", st)
	}

	// Toggle while active must behave the same and not start anything.
	if _, err := m.Toggle(context.Background(), Options{}); !errors.Is(err, stopErr) {
		t.Fatalf("Toggle err = %v, want %v", err, stopErr)
	}
	if fb.startCount() != 1 {
		t.Fatalf("Toggle spawned overlapping assertion: starts = %d", fb.startCount())
	}

	// Once the backend assertion exits, the Done watcher retires the session
	// and preserves the diagnostic.
	a.exit(errors.New("exited later"))
	waitFor(t, "tracked assertion to retire after exit", func() bool {
		return !m.Status().Active
	})
	st = m.Status()
	if st.Active || !strings.Contains(st.Diagnostic, "operation not permitted") || !strings.Contains(st.Diagnostic, "still active") {
		t.Fatalf("status after late exit should be inactive with diagnostic preserved: %+v", st)
	}

	// With no live assertion left, a fresh Start succeeds.
	if _, err := m.Start(context.Background(), Options{}); err != nil {
		t.Fatalf("Start after retirement: %v", err)
	}
	if fb.startCount() != 2 {
		t.Fatalf("backend starts = %d, want 2", fb.startCount())
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("final Stop: %v", err)
	}
}

func TestContextCancelStopFailureKeepsActiveAndNoOnExpire(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2026, 9, 10, 11, 12, 13, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := m.Start(ctx, Options{
		Duration: time.Hour,
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()
	stopErr := errors.New("permission denied")
	a.setStopErr(stopErr)

	cancel()
	waitFor(t, "cancellation teardown failure diagnostic", func() bool {
		st := m.Status()
		return !st.Active || (strings.Contains(st.Diagnostic, "context cancellation") && strings.Contains(st.Diagnostic, "permission denied"))
	})
	st := m.Status()
	if !st.Active {
		t.Fatalf("assertion still alive, Status must remain active: %+v", st)
	}
	if !strings.Contains(st.Diagnostic, "context cancellation") || !strings.Contains(st.Diagnostic, "still active") {
		t.Fatalf("Diagnostic = %q, want explicit cancellation teardown failure", st.Diagnostic)
	}
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times on ctx cancellation", got)
	}
	if a.calls() < 1 {
		t.Fatalf("backend assertion was never asked to stop")
	}

	// The timer was stopped; advancing past expiry must not re-fire anything.
	clk.Advance(2 * time.Hour)
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times after timer stopped", got)
	}
	if st := m.Status(); !st.Active {
		t.Fatalf("assertion should stay active until it exits: %+v", st)
	}

	a.exit(errors.New("gone"))
	waitFor(t, "assertion to retire", func() bool { return !m.Status().Active })
	st = m.Status()
	if !strings.Contains(st.Diagnostic, "permission denied") || !strings.Contains(st.Diagnostic, "still active") {
		t.Fatalf("Diagnostic not preserved after exit: %+v", st)
	}
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times total", got)
	}
}

func TestExpiryStopFailureKeepsActiveAndNoOnExpire(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2026, 10, 11, 12, 13, 14, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	if _, err := m.Start(context.Background(), Options{
		Duration: 30 * time.Second,
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()
	stopErr := errors.New("permission denied")
	a.setStopErr(stopErr)

	clk.Advance(30 * time.Second)
	st := m.Status()
	if !st.Active {
		t.Fatalf("assertion still alive, Status must remain active: %+v", st)
	}
	if !strings.Contains(st.Diagnostic, "natural expiry") || !strings.Contains(st.Diagnostic, "permission denied") || !strings.Contains(st.Diagnostic, "still active") {
		t.Fatalf("Diagnostic = %q, want explicit expiry teardown failure", st.Diagnostic)
	}
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times when assertion could not be stopped", got)
	}
	if a.calls() < 1 {
		t.Fatalf("backend assertion was never asked to stop")
	}

	// Timer is stopped, so later clock advances must not re-fire expiry.
	callsBefore := a.calls()
	clk.Advance(24 * time.Hour)
	if a.calls() != callsBefore {
		t.Fatalf("expiry re-fired after failed teardown: stop calls %d -> %d", callsBefore, a.calls())
	}
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times after failed expiry", got)
	}

	a.exit(errors.New("gone"))
	waitFor(t, "assertion to retire", func() bool { return !m.Status().Active })
	st = m.Status()
	if !strings.Contains(st.Diagnostic, "natural expiry") || !strings.Contains(st.Diagnostic, "permission denied") {
		t.Fatalf("Diagnostic not preserved after exit: %+v", st)
	}
}

func TestExpiryDoesNotFireOnExpireWhenContextAlreadyCanceled(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2026, 11, 12, 13, 14, 15, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := m.Start(ctx, Options{
		Duration: 30 * time.Second,
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()

	// Hold lifeMu so the context watcher cannot retire the session first,
	// cancel the lifetime context, then deliver the expiry while the session
	// is still current.
	m.lifeMu.Lock()
	m.mu.Lock()
	sess := m.sess
	m.mu.Unlock()
	cancel()
	cb, _ := m.expireLocked(sess)
	m.lifeMu.Unlock()

	if cb != nil {
		t.Fatal("expireLocked returned OnExpire callback for a canceled context")
	}
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times for a canceled context", got)
	}
	if st := m.Status(); st.Active {
		t.Fatalf("assertion should be inactive after cancellation teardown: %+v", st)
	}
	if a.calls() != 1 {
		t.Fatalf("assertion stop calls = %d, want 1", a.calls())
	}
	// Let the context watcher observe the retired session and exit.
	waitFor(t, "context watcher to finish", func() bool { return a.calls() == 1 })
	clk.Advance(2 * time.Hour)
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times later", got)
	}
}

func TestExpiryDoesNotFireOnExpireWhenBackendAlreadyExited(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2026, 12, 13, 14, 15, 16, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	if _, err := m.Start(context.Background(), Options{
		Duration: 30 * time.Second,
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()

	// Hold lifeMu so the Done watcher cannot retire the session first, close
	// Done, then deliver expiry while the session is still current.
	m.lifeMu.Lock()
	m.mu.Lock()
	sess := m.sess
	m.mu.Unlock()
	a.exit(errors.New("boom"))
	cb, _ := m.expireLocked(sess)
	m.lifeMu.Unlock()

	if cb != nil {
		t.Fatal("expireLocked returned OnExpire callback for an exited assertion")
	}
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times for an exited assertion", got)
	}
	st := m.Status()
	if st.Active {
		t.Fatalf("assertion should be inactive after unexpected exit: %+v", st)
	}
	if !strings.Contains(st.Diagnostic, "exited unexpectedly") || !strings.Contains(st.Diagnostic, "boom") {
		t.Fatalf("Diagnostic = %q, want preserved unexpected-exit detail", st.Diagnostic)
	}
	clk.Advance(2 * time.Hour)
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times later", got)
	}
	// The Done watcher must observe an already-retired session and leave the
	// diagnostic untouched.
	time.Sleep(20 * time.Millisecond)
	if st := m.Status(); !strings.Contains(st.Diagnostic, "exited unexpectedly") {
		t.Fatalf("Diagnostic lost after Done watcher ran: %+v", st)
	}
}

func TestQueuedExpirySuppressedAfterFailedExplicitStop(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	if _, err := m.Start(context.Background(), Options{
		Duration: 30 * time.Second,
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()
	stopErr := errors.New("permission denied")
	a.setStopErr(stopErr)

	if err := m.Stop(); !errors.Is(err, stopErr) {
		t.Fatalf("Stop err = %v, want %v", err, stopErr)
	}
	callsAfterStop := a.calls()

	// A timer callback queued before the failed Stop must not re-enter
	// teardown or fire OnExpire once the session has suppressed expiry.
	m.lifeMu.Lock()
	m.mu.Lock()
	sess := m.sess
	m.mu.Unlock()
	cb, _ := m.expireLocked(sess)
	m.lifeMu.Unlock()

	if cb != nil {
		t.Fatal("expireLocked returned OnExpire callback after failed explicit Stop")
	}
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times after failed explicit Stop", got)
	}
	if a.calls() != callsAfterStop {
		t.Fatalf("queued expiry touched teardown: stop calls %d -> %d", callsAfterStop, a.calls())
	}
	st := m.Status()
	if !st.Active || !strings.Contains(st.Diagnostic, "permission denied") {
		t.Fatalf("status lost active/degraded state: %+v", st)
	}
}

func TestQueuedExpirySuppressedAfterFailedContextCancel(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := m.Start(ctx, Options{
		Duration: 30 * time.Second,
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()
	stopErr := errors.New("permission denied")
	a.setStopErr(stopErr)

	cancel()
	waitFor(t, "failed cancellation teardown diagnostic", func() bool {
		st := m.Status()
		return st.Active && strings.Contains(st.Diagnostic, "context cancellation")
	})
	callsAfterCancel := a.calls()

	// Simulate a timer callback queued around the cancellation teardown.
	m.lifeMu.Lock()
	m.mu.Lock()
	sess := m.sess
	m.mu.Unlock()
	cb, _ := m.expireLocked(sess)
	m.lifeMu.Unlock()

	if cb != nil {
		t.Fatal("expireLocked returned OnExpire callback after failed context cancellation")
	}
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times after failed context cancellation", got)
	}
	if a.calls() != callsAfterCancel {
		t.Fatalf("queued expiry touched teardown: stop calls %d -> %d", callsAfterCancel, a.calls())
	}
	st := m.Status()
	if !st.Active || !strings.Contains(st.Diagnostic, "context cancellation") {
		t.Fatalf("status lost active/degraded state: %+v", st)
	}
}

func TestStopErrorWithDoneClosedRetiresWithDiagnostic(t *testing.T) {
	fb := newFakeBackend()
	m := New(WithBackend(fb))

	var fired atomic.Int32
	if _, err := m.Start(context.Background(), Options{
		Duration: 30 * time.Second,
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()
	stopErr := errors.New("permission denied")
	a.setStopErrAndExit(stopErr)

	if err := m.Stop(); !errors.Is(err, stopErr) {
		t.Fatalf("Stop err = %v, want %v", err, stopErr)
	}
	st := m.Status()
	if st.Active {
		t.Fatalf("process exited, Status must not stay active: %+v", st)
	}
	if !strings.Contains(st.Diagnostic, "permission denied") || !strings.Contains(st.Diagnostic, "teardown failed") {
		t.Fatalf("Diagnostic = %q, want recorded stop error", st.Diagnostic)
	}
	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times on explicit Stop", got)
	}
	// A fresh Start clears the previous diagnostic.
	if _, err := m.Start(context.Background(), Options{}); err != nil {
		t.Fatalf("Start after retire: %v", err)
	}
	if st := m.Status(); st.Diagnostic != "" {
		t.Fatalf("Start did not clear diagnostic: %+v", st)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("final Stop: %v", err)
	}
}

func TestExpiryStopErrorWithDoneClosedDoesNotFireOnExpire(t *testing.T) {
	fb := newFakeBackend()
	clk := newFakeClock(time.Date(2027, 1, 3, 12, 0, 0, 0, time.UTC))
	m := New(WithBackend(fb), withClock(clk))

	var fired atomic.Int32
	if _, err := m.Start(context.Background(), Options{
		Duration: 30 * time.Second,
		OnExpire: func(Status) { fired.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, a := fb.snapshot()
	stopErr := errors.New("permission denied")
	a.setStopErrAndExit(stopErr)

	clk.Advance(30 * time.Second)

	if got := fired.Load(); got != 0 {
		t.Fatalf("OnExpire fired %d times despite stop error", got)
	}
	st := m.Status()
	if st.Active {
		t.Fatalf("process exited, Status must be inactive: %+v", st)
	}
	if !strings.Contains(st.Diagnostic, "natural expiry") || !strings.Contains(st.Diagnostic, "permission denied") {
		t.Fatalf("Diagnostic = %q, want expiry stop error diagnostic", st.Diagnostic)
	}
}

func TestRetryWithDoneClosedPreservesPriorStopFailureDiagnostic(t *testing.T) {
	t.Run("retry succeeds", func(t *testing.T) {
		fb := newFakeBackend()
		m := New(WithBackend(fb))
		if _, err := m.Start(context.Background(), Options{}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		_, a := fb.snapshot()
		firstErr := errors.New("permission denied")
		a.setStopErr(firstErr)
		if err := m.Stop(); !errors.Is(err, firstErr) {
			t.Fatalf("first Stop err = %v, want %v", err, firstErr)
		}
		if st := m.Status(); !st.Active || !strings.Contains(st.Diagnostic, "permission denied") {
			t.Fatalf("status after failed Stop: %+v", st)
		}

		// Retry after Done closed, with Stop itself now returning nil.
		m.lifeMu.Lock()
		a.setStopErr(nil)
		a.exit(nil)
		err := m.stopCurrentLocked()
		m.lifeMu.Unlock()
		if err != nil {
			t.Fatalf("retry Stop: %v", err)
		}
		st := m.Status()
		if st.Active {
			t.Fatalf("session not retired after Done closed: %+v", st)
		}
		if !strings.Contains(st.Diagnostic, "permission denied") || !strings.Contains(st.Diagnostic, "still active") {
			t.Fatalf("prior failure diagnostic erased: %q", st.Diagnostic)
		}
	})

	t.Run("retry errors", func(t *testing.T) {
		fb := newFakeBackend()
		m := New(WithBackend(fb))
		if _, err := m.Start(context.Background(), Options{}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		_, a := fb.snapshot()
		firstErr := errors.New("permission denied")
		secondErr := errors.New("kill failed again")
		a.setStopErr(firstErr)
		if err := m.Stop(); !errors.Is(err, firstErr) {
			t.Fatalf("first Stop err = %v, want %v", err, firstErr)
		}

		// Retry where Stop still errors but Done closes during the attempt.
		m.lifeMu.Lock()
		a.setStopErrAndExit(secondErr)
		err := m.stopCurrentLocked()
		m.lifeMu.Unlock()
		if !errors.Is(err, secondErr) {
			t.Fatalf("retry Stop err = %v, want %v", err, secondErr)
		}
		st := m.Status()
		if st.Active {
			t.Fatalf("session not retired after Done closed: %+v", st)
		}
		if !strings.Contains(st.Diagnostic, "permission denied") || !strings.Contains(st.Diagnostic, "still active") {
			t.Fatalf("prior failure diagnostic erased: %q", st.Diagnostic)
		}
	})
}

func TestStartFailureReturnsErrStartFailed(t *testing.T) {
	fb := newFakeBackend()
	fb.startErr = errors.New("exec denied")
	m := New(WithBackend(fb))

	_, err := m.Start(context.Background(), Options{})
	if !errors.Is(err, ErrStartFailed) {
		t.Fatalf("Start err = %v, want ErrStartFailed", err)
	}
	if !strings.Contains(err.Error(), "exec denied") {
		t.Fatalf("Start err should wrap cause: %v", err)
	}
	if st := m.Status(); st.Active {
		t.Fatalf("manager should be inactive after failed start")
	}
}

func TestNilManagerSafe(t *testing.T) {
	var m *Manager
	if err := m.Stop(); err != nil {
		t.Fatalf("nil Stop: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("nil Close: %v", err)
	}
	if st := m.Status(); st.Active || st.Supported || st.Platform != "" {
		t.Fatalf("nil Status = %+v", st)
	}
	if _, err := m.Start(context.Background(), Options{}); !errors.Is(err, ErrStartFailed) {
		t.Fatalf("nil Start err = %v", err)
	}
	if _, err := m.Toggle(context.Background(), Options{}); !errors.Is(err, ErrStartFailed) {
		t.Fatalf("nil Toggle err = %v", err)
	}
}

func TestConcurrentOperations(t *testing.T) {
	fb := newFakeBackend()
	m := New(WithBackend(fb))

	var expired atomic.Int32
	onExpire := func(Status) { expired.Add(1) }

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				switch i % 4 {
				case 0:
					_, _ = m.Start(context.Background(), Options{Duration: 5 * time.Millisecond, OnExpire: onExpire})
				case 1:
					_ = m.Stop()
				case 2:
					_, _ = m.Toggle(context.Background(), Options{Duration: 3 * time.Millisecond, OnExpire: onExpire})
				case 3:
					_ = m.Status()
				}
			}
		}(i)
	}
	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
	if err := m.Stop(); err != nil {
		t.Fatalf("final Stop: %v", err)
	}
	if st := m.Status(); st.Active {
		t.Fatalf("manager still active after final Stop: %+v", st)
	}
	for i, a := range fb.assertions() {
		if a.calls() != 1 {
			t.Fatalf("assertion %d stop calls = %d, want 1", i, a.calls())
		}
	}
}
