// Package awake implements DDUP's Keep Awake capability: reversible macOS
// power assertions that prevent idle sleep (and optionally display sleep)
// until explicitly stopped, expired, or canceled.
//
// The public API is platform-neutral. On macOS the default backend drives
// /usr/bin/caffeinate with -w <host pid> so macOS tears the assertion down
// even if the host process exits abruptly; other platforms degrade honestly
// with ErrUnsupportedPlatform and an explicit Status.Diagnostic, per
// CORE-DESIGN C5 and C7.
package awake

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Sentinel errors returned by the Manager. All are prefixed with "awake:".
var (
	ErrUnsupportedPlatform = errors.New("awake: keep-awake is not supported on this platform")
	ErrInvalidDuration     = errors.New("awake: duration must not be negative")
	ErrStartFailed         = errors.New("awake: failed to start keep-awake assertion")
)

// Options configures a single keep-awake assertion.
type Options struct {
	// PreventDisplay also prevents display sleep (caffeinate -di) instead of
	// only preventing idle system sleep (caffeinate -i).
	PreventDisplay bool
	// Duration limits the assertion lifetime. Zero means indefinite until
	// Stop, Toggle, Close, or context cancellation. Negative values are
	// rejected with ErrInvalidDuration.
	Duration time.Duration
	// OnExpire is invoked once on natural timed auto-expiry only. It is never
	// called while internal locks are held, never double-fired, and not
	// called for explicit Stop, Close, Toggle, context cancellation, or an
	// unexpected backend exit.
	OnExpire func(Status)
}

// Status is a thread-safe snapshot of the keep-awake assertion state. The
// JSON tags make it directly consumable by the CLI, TUI, and macOS app.
type Status struct {
	Active         bool          `json:"active"`
	PreventDisplay bool          `json:"prevent_display"`
	StartedAt      time.Time     `json:"started_at,omitzero"`
	ExpiresAt      time.Time     `json:"expires_at,omitzero"`
	Remaining      time.Duration `json:"remaining"`
	Platform       string        `json:"platform"`
	Supported      bool          `json:"supported"`
	Backend        string        `json:"backend"`
	Diagnostic     string        `json:"diagnostic,omitempty"`
}

// Assertion is a running platform keep-awake handle.
type Assertion interface {
	// Done is closed once the underlying backend process or assertion has
	// exited and been reaped.
	Done() <-chan struct{}
	// Err reports how the assertion exited. It is safe to call once Done is
	// closed.
	Err() error
	// Stop terminates the assertion and waits for it to be reaped. It is
	// idempotent.
	Stop() error
}

// Backend abstracts the platform mechanism that holds a keep-awake assertion.
// The default backend is selected by build tags; tests and embedders may
// inject an alternative via WithBackend.
type Backend interface {
	// Platform reports the runtime platform name (for example "darwin").
	Platform() string
	// Name reports the backend identifier (for example "caffeinate").
	Name() string
	// Supported reports whether this backend can hold assertions on this
	// platform.
	Supported() bool
	// Diagnostic returns an explicit degraded-state explanation when the
	// backend is unsupported, or an empty string when supported.
	Diagnostic() string
	// Start launches an assertion that lives until Stop is called or the
	// returned handle's process exits.
	Start(ctx context.Context, opts Options) (Assertion, error)
}

// Manager owns at most one active keep-awake assertion. It is safe for
// concurrent use. Stop and Close are nil-safe.
type Manager struct {
	backend Backend
	clock   clock

	// lifeMu serializes Start, Stop, Toggle, Close, and every teardown path so
	// a handle is never stopped or replaced concurrently.
	lifeMu sync.Mutex

	// mu guards sess and diagnostic only. It is never held while invoking
	// Stop on a handle, waiting for processes, or firing OnExpire.
	mu         sync.Mutex
	sess       *session
	diagnostic string
}

// ManagerOption configures a Manager.
type ManagerOption func(*Manager)

// WithNow overrides the clock used for Status timestamps and remaining-time
// computation. It is intended for deterministic tests.
func WithNow(now func() time.Time) ManagerOption {
	return func(m *Manager) {
		if now != nil {
			m.clock = realClock{now: now}
		}
	}
}

// WithBackend overrides the platform backend. It is primarily intended for
// deterministic tests and platform integration experiments.
func WithBackend(b Backend) ManagerOption {
	return func(m *Manager) {
		if b != nil {
			m.backend = b
		}
	}
}

// withClock overrides the full clock (Now and AfterFunc) for deterministic
// timer tests.
func withClock(c clock) ManagerOption {
	return func(m *Manager) {
		if c != nil {
			m.clock = c
		}
	}
}

// New returns a Manager configured with the platform default backend.
func New(opts ...ManagerOption) *Manager {
	m := &Manager{
		backend: defaultBackend(),
		clock:   realClock{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.backend == nil {
		m.backend = defaultBackend()
	}
	if m.clock == nil {
		m.clock = realClock{}
	}
	return m
}

type session struct {
	opts      Options
	handle    Assertion
	startedAt time.Time
	expiresAt time.Time
	timer     timer
	ctx       context.Context
	cancel    context.CancelFunc
	ended     chan struct{}

	// expirySuppressed is set once a non-expiry teardown (explicit Stop,
	// Toggle-off, Start replacement, or context cancellation) initiates
	// teardown. It prevents a queued timer callback from later declaring a
	// natural expiry for the same session.
	expirySuppressed bool
	// stopFailed records that an earlier stop attempt failed while the
	// assertion was tracked, so a later retire preserves that diagnostic.
	stopFailed bool
}

// Start launches a keep-awake assertion. If an assertion is already active it
// is cleanly stopped and replaced before the new one starts; if the previous
// assertion cannot be stopped while alive, Start returns the error and leaves
// it tracked instead of spawning an overlapping assertion.
func (m *Manager) Start(ctx context.Context, opts Options) (Status, error) {
	if m == nil {
		return Status{}, ErrStartFailed
	}
	if opts.Duration < 0 {
		return m.Status(), ErrInvalidDuration
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return m.Status(), fmt.Errorf("awake: context canceled before start: %w", err)
	}
	if !m.backendOrDefault().Supported() {
		b := m.backendOrDefault()
		return m.Status(), fmt.Errorf("%w: %s", ErrUnsupportedPlatform, b.Diagnostic())
	}
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	return m.startLocked(ctx, opts)
}

// Toggle stops the active assertion if one is running, otherwise starts one
// with opts.
func (m *Manager) Toggle(ctx context.Context, opts Options) (Status, error) {
	if m == nil {
		return Status{}, ErrStartFailed
	}
	if opts.Duration < 0 {
		return m.Status(), ErrInvalidDuration
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	m.mu.Lock()
	active := m.sess != nil
	m.mu.Unlock()
	if active {
		if err := m.stopCurrentLocked(); err != nil {
			return m.Status(), err
		}
		return m.Status(), nil
	}
	if err := ctx.Err(); err != nil {
		return m.Status(), fmt.Errorf("awake: context canceled before start: %w", err)
	}
	if !m.backendOrDefault().Supported() {
		b := m.backendOrDefault()
		return m.Status(), fmt.Errorf("%w: %s", ErrUnsupportedPlatform, b.Diagnostic())
	}
	return m.startLocked(ctx, opts)
}

// startLocked requires lifeMu to be held.
func (m *Manager) startLocked(ctx context.Context, opts Options) (Status, error) {
	if err := ctx.Err(); err != nil {
		return m.Status(), fmt.Errorf("awake: context canceled before start: %w", err)
	}
	if err := m.stopCurrentLocked(); err != nil {
		return m.Status(), fmt.Errorf("awake: stop previous assertion: %w", err)
	}

	b := m.backendOrDefault()
	clk := m.clockOrDefault()
	startedAt := clk.Now().UTC()
	var expiresAt time.Time
	if opts.Duration > 0 {
		expiresAt = startedAt.Add(opts.Duration)
	}

	sessCtx, cancel := context.WithCancel(ctx)
	sess := &session{
		opts:      opts,
		startedAt: startedAt,
		expiresAt: expiresAt,
		ctx:       sessCtx,
		cancel:    cancel,
		ended:     make(chan struct{}),
	}

	handle, err := b.Start(sessCtx, opts)
	if err != nil {
		cancel()
		m.mu.Lock()
		m.diagnostic = fmt.Sprintf("awake: backend %q failed to start: %v", b.Name(), err)
		m.mu.Unlock()
		return m.Status(), fmt.Errorf("%w: %w", ErrStartFailed, err)
	}
	sess.handle = handle

	m.mu.Lock()
	m.sess = sess
	m.diagnostic = ""
	if opts.Duration > 0 {
		sess.timer = clk.AfterFunc(opts.Duration, func() { m.expire(sess) })
	}
	m.mu.Unlock()

	go m.watchContext(sess, sessCtx)
	go m.watchExit(sess)
	return m.Status(), nil
}

// Stop terminates the active assertion, if any, and waits for it to be
// reaped. It is idempotent and returns nil when already inactive. If the
// backend fails to stop an assertion that is still alive, Stop returns that
// error and the session stays active with an explicit Diagnostic until the
// assertion exits or a later Stop succeeds.
func (m *Manager) Stop() error {
	if m == nil {
		return nil
	}
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	return m.stopCurrentLocked()
}

// Close is an alias for Stop for resource cleanup.
func (m *Manager) Close() error {
	return m.Stop()
}

// stopCurrentLocked requires lifeMu to be held. It stops the active session
// if one is running. If the backend cannot stop the assertion while it is
// still alive, the session stays tracked (Active=true) with an explicit
// diagnostic and the error is returned so callers never silently spawn an
// overlapping assertion.
func (m *Manager) stopCurrentLocked() error {
	m.mu.Lock()
	sess := m.sess
	m.mu.Unlock()
	if sess == nil {
		return nil
	}
	return m.attemptStopLocked(sess, "assertion teardown failed", true)
}

// attemptStopLocked tries to stop sess and requires lifeMu to be held.
// suppressExpiry marks the session so a queued expiry callback cannot later
// fire OnExpire after this non-expiry teardown.
//
// If the backend reports an error and the assertion has not exited, the
// session remains current with an explicit degraded diagnostic, its expiry
// timer is stopped, and its Done watcher stays alive to clean up when the
// assertion exits. If the assertion has exited despite the error, the session
// is retired (Active=false) but the failure diagnostic is recorded or an
// earlier failure diagnostic is preserved. A clean teardown clears the
// diagnostic unless an earlier stop failure was recorded for this session.
func (m *Manager) attemptStopLocked(sess *session, failContext string, suppressExpiry bool) error {
	m.mu.Lock()
	if m.sess != sess {
		m.mu.Unlock()
		return nil
	}
	if suppressExpiry {
		sess.expirySuppressed = true
	}
	if sess.timer != nil {
		sess.timer.Stop()
		sess.timer = nil
	}
	m.mu.Unlock()

	err := sess.handle.Stop()
	exited := assertionDone(sess.handle)

	m.mu.Lock()
	if m.sess != sess {
		m.mu.Unlock()
		return nil
	}
	if err != nil {
		sess.stopFailed = true
		if !exited {
			m.diagnostic = fmt.Sprintf("awake: %s: %v; assertion is still active", failContext, err)
			m.mu.Unlock()
			return err
		}
		if m.diagnostic == "" {
			m.diagnostic = fmt.Sprintf("awake: %s: %v; assertion already exited", failContext, err)
		}
		m.removeSessionLocked(sess)
		m.mu.Unlock()
		return err
	}
	if !sess.stopFailed {
		m.diagnostic = ""
	}
	m.removeSessionLocked(sess)
	m.mu.Unlock()
	return nil
}

// removeSessionLocked retires sess and releases its watchers. It requires
// lifeMu and mu to be held and sess to be the current session.
func (m *Manager) removeSessionLocked(sess *session) {
	if m.sess != sess {
		return
	}
	m.sess = nil
	if sess.timer != nil {
		sess.timer.Stop()
		sess.timer = nil
	}
	sess.cancel()
	close(sess.ended)
}

func assertionDone(a Assertion) bool {
	select {
	case <-a.Done():
		return true
	default:
		return false
	}
}

// Status returns a thread-safe snapshot with a freshly computed Remaining.
func (m *Manager) Status() Status {
	if m == nil {
		return Status{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

// statusLocked requires mu to be held.
func (m *Manager) statusLocked() Status {
	b := m.backendOrDefault()
	st := Status{
		Platform:   b.Platform(),
		Supported:  b.Supported(),
		Backend:    b.Name(),
		Diagnostic: m.diagnostic,
	}
	if !st.Supported {
		st.Diagnostic = b.Diagnostic()
		return st
	}
	if m.sess == nil {
		return st
	}
	st.Active = true
	st.PreventDisplay = m.sess.opts.PreventDisplay
	st.StartedAt = m.sess.startedAt
	st.ExpiresAt = m.sess.expiresAt
	if m.sess.opts.Duration > 0 {
		rem := m.sess.expiresAt.Sub(m.clockOrDefault().Now().UTC())
		if rem < 0 {
			rem = 0
		}
		st.Remaining = rem
	}
	return st
}

// expire is the timer callback for sess. It acquires lifeMu and delegates to
// expireLocked, invoking any OnExpire callback after all locks are released.
func (m *Manager) expire(sess *session) {
	m.lifeMu.Lock()
	cb, status := m.expireLocked(sess)
	m.lifeMu.Unlock()
	if cb != nil {
		cb(status)
	}
}

// expireLocked handles a timer firing for sess and requires lifeMu to be
// held. It returns a non-nil callback only when natural timed expiry actually
// stopped the assertion; the callback must be invoked after releasing all
// locks. If the backend assertion already exited, or the lifetime context is
// already canceled, expiry is handled by those paths and OnExpire is not
// returned. If the assertion cannot be stopped and is still alive, the
// session stays active with an explicit diagnostic and no callback is
// returned.
func (m *Manager) expireLocked(sess *session) (func(Status), Status) {
	m.mu.Lock()
	if m.sess != sess {
		m.mu.Unlock()
		return nil, Status{}
	}
	if sess.expirySuppressed || sess.timer == nil {
		m.mu.Unlock()
		return nil, Status{}
	}
	m.mu.Unlock()

	// Non-blocking check: the backend assertion already exited.
	select {
	case <-sess.handle.Done():
		m.finishExitLocked(sess, sess.handle.Err())
		return nil, Status{}
	default:
	}

	// Non-blocking check: the lifetime context was already canceled.
	if sess.ctx.Err() != nil {
		_ = m.attemptStopLocked(sess, "assertion cleanup after context cancellation failed", true)
		return nil, Status{}
	}

	cb := sess.opts.OnExpire
	if err := m.attemptStopLocked(sess, "assertion cleanup after natural expiry failed", false); err != nil {
		return nil, Status{}
	}
	return cb, m.Status()
}

// interrupt stops sess after its lifetime context was canceled, without
// firing OnExpire.
func (m *Manager) interrupt(sess *session) {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	m.interruptLocked(sess)
}

// interruptLocked requires lifeMu to be held.
func (m *Manager) interruptLocked(sess *session) {
	m.mu.Lock()
	current := m.sess == sess
	m.mu.Unlock()
	if !current {
		return
	}
	_ = m.attemptStopLocked(sess, "assertion cleanup after context cancellation failed", true)
}

// watchContext binds a session's lifetime to its context.
func (m *Manager) watchContext(sess *session, ctx context.Context) {
	select {
	case <-ctx.Done():
		m.interrupt(sess)
	case <-sess.ended:
	}
}

// watchExit reacts to the backend assertion exiting on its own.
func (m *Manager) watchExit(sess *session) {
	select {
	case <-sess.handle.Done():
		m.handleExit(sess)
	case <-sess.ended:
	}
}

// handleExit marks a session inactive after its backend assertion exited and
// records an explicit diagnostic unless an earlier teardown-failure
// diagnostic is already being preserved.
func (m *Manager) handleExit(sess *session) {
	exitErr := sess.handle.Err()

	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	m.finishExitLocked(sess, exitErr)
}

// finishExitLocked requires lifeMu to be held.
func (m *Manager) finishExitLocked(sess *session, exitErr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sess != sess {
		return
	}
	if m.diagnostic == "" {
		diag := fmt.Sprintf("awake: backend %q exited unexpectedly", m.backendOrDefault().Name())
		if exitErr != nil {
			diag = fmt.Sprintf("%s: %v", diag, exitErr)
		}
		m.diagnostic = diag
	}
	m.removeSessionLocked(sess)
}

func (m *Manager) backendOrDefault() Backend {
	if m.backend != nil {
		return m.backend
	}
	return defaultBackend()
}

func (m *Manager) clockOrDefault() clock {
	if m.clock != nil {
		return m.clock
	}
	return realClock{}
}

type timer interface {
	Stop() bool
}

type clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) timer
}

type realClock struct {
	now func() time.Time
}

func (c realClock) Now() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c realClock) AfterFunc(d time.Duration, f func()) timer {
	return time.AfterFunc(d, f)
}
