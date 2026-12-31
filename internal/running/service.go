package running

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lidessen/ddup/internal/store"
)

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.Output()
	if err != nil {
		label := filepath.Base(name) + " " + strings.Join(args, " ")
		if exitErr, ok := err.(*exec.ExitError); ok {
			if stderr := strings.TrimSpace(string(exitErr.Stderr)); stderr != "" {
				return nil, fmt.Errorf("%s: %w: %s", label, err, stderr)
			}
		}
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	return out, nil
}

// Service is the shared-core running-app facade: discovery, durable locks,
// target resolution, and safe sweep planning/execution.
type Service struct {
	runner     CommandRunner
	terminator Terminator
	now        func() time.Time
	selfPID    int
	getenv     func(string) string

	storePath string
	locks     LockStore

	mu     sync.Mutex
	writer *store.Store
}

// Option configures a Service.
type Option func(*Service)

// WithRunner injects the read-only command runner used for discovery.
func WithRunner(r CommandRunner) Option {
	return func(s *Service) {
		if r != nil {
			s.runner = r
		}
	}
}

// WithTerminator injects the process terminator.
func WithTerminator(t Terminator) Option {
	return func(s *Service) {
		if t != nil {
			s.terminator = t
		}
	}
}

// WithNow injects the clock used for timestamps.
func WithNow(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// WithSelfPID overrides the current-process PID used for DDUP self-protection
// and CLI host-ancestor checks. It exists for deterministic tests; production
// defaults to os.Getpid().
func WithSelfPID(pid int) Option {
	return func(s *Service) {
		if pid > 0 {
			s.selfPID = pid
		}
	}
}

// WithGetenv injects the environment lookup used for TERM_PROGRAM host
// terminal protection. Production defaults to os.Getenv.
func WithGetenv(getenv func(string) string) Option {
	return func(s *Service) {
		if getenv != nil {
			s.getenv = getenv
		}
	}
}

// WithStorePath sets the state.db path used for lazy lock reads and writes.
// Read-only operations never create the database when it is missing.
func WithStorePath(path string) Option {
	return func(s *Service) {
		if strings.TrimSpace(path) != "" {
			s.storePath = path
		}
	}
}

// WithLockStore injects a LockStore (for example a test double or an already
// open *store.Store).
func WithLockStore(ls LockStore) Option {
	return func(s *Service) {
		if ls != nil {
			s.locks = ls
		}
	}
}

// WithStore connects an open *store.Store for lock persistence.
func WithStore(st *store.Store) Option {
	return func(s *Service) {
		if st != nil {
			s.locks = st
			s.storePath = st.Path()
		}
	}
}

// NewService constructs a Service with platform defaults.
func NewService(opts ...Option) *Service {
	path, err := store.DefaultDBPath("")
	if err != nil {
		path = ""
	}
	s := &Service{
		runner:     execRunner{},
		terminator: defaultTerminator(),
		now:        time.Now,
		selfPID:    os.Getpid(),
		getenv:     os.Getenv,
		storePath:  path,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Close releases any lazily opened writable state store owned by the Service.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writer == nil {
		return nil
	}
	err := s.writer.Close()
	s.writer = nil
	return err
}

// Scan discovers running apps and annotates them with durable lock state and
// hard/host protection. On unsupported platforms it returns Supported=false
// with a diagnostic and no error (C7).
func (s *Service) Scan(ctx context.Context) (ScanResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	result := ScanResult{
		Platform:  runtime.GOOS,
		ScannedAt: s.now().UTC(),
		Apps:      []App{},
	}
	disc, err := discoverPlatform(ctx, s.runner)
	if err != nil {
		return result, err
	}
	result.Supported = disc.Supported
	result.Diagnostic = disc.Diagnostic
	if !disc.Supported {
		return result, nil
	}

	locks, err := s.ListLocks(ctx)
	if err != nil {
		return result, fmt.Errorf("running: read app locks: %w", err)
	}
	lockSet := make(map[string]bool, len(locks))
	for _, lock := range locks {
		lockSet[lock.LockKey] = true
	}

	selfPID := s.selfPID
	if selfPID <= 0 {
		selfPID = os.Getpid()
	}
	ancestorPIDs, ancestors := buildAncestors(selfPID, disc.Procs)
	termProgram := ""
	if s.getenv != nil {
		termProgram = s.getenv("TERM_PROGRAM")
	}

	apps := make([]App, 0, len(disc.Apps))
	for _, app := range disc.Apps {
		if app.LockKey == "" {
			app.LockKey = CanonicalLockKey(app.BundleID, app.BundlePath, app.ExecPath)
		}
		app.Locked = app.LockKey != "" && lockSet[app.LockKey]
		if protected, reason := isHardProtected(app, selfPID); protected {
			app.Protected = true
			app.ProtectReason = reason
		} else if protected, reason := isHostTerminalProtected(app, ancestorPIDs, ancestors); protected {
			app.Protected = true
			app.ProtectReason = reason
		} else if protected, reason := isHostTerminalEnvProtected(app, termProgram); protected {
			app.Protected = true
			app.ProtectReason = reason
		}
		apps = append(apps, app)
	}
	result.Apps = apps
	return result, nil
}

// ListLocks returns durable app locks. When backed by a state path that does
// not exist yet, it returns zero locks without creating the database.
func (s *Service) ListLocks(ctx context.Context) ([]store.AppLock, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.locks != nil {
		locks, err := s.locks.ListAppLocks(ctx)
		if err != nil {
			return nil, err
		}
		if locks == nil {
			return []store.AppLock{}, nil
		}
		return locks, nil
	}
	if strings.TrimSpace(s.storePath) == "" {
		return []store.AppLock{}, nil
	}
	locks, err := store.ReadAppLocks(ctx, s.storePath, store.WithNow(s.now))
	if err != nil {
		return nil, err
	}
	if locks == nil {
		return []store.AppLock{}, nil
	}
	return locks, nil
}

func (s *Service) writableLocks(ctx context.Context) (LockStore, error) {
	if s.locks != nil {
		return s.locks, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writer != nil {
		return s.writer, nil
	}
	if strings.TrimSpace(s.storePath) == "" {
		return nil, fmt.Errorf("running: state database path is not configured")
	}
	st, err := store.Open(s.storePath, store.WithNow(s.now))
	if err != nil {
		return nil, err
	}
	s.writer = st
	return st, nil
}

// Lock persists a user lock for app. Locking an already-locked key refreshes
// metadata while preserving the original created_at.
func (s *Service) Lock(ctx context.Context, app App) (store.AppLock, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	key := app.LockKey
	if key == "" {
		key = CanonicalLockKey(app.BundleID, app.BundlePath, app.ExecPath)
	}
	if key == "" {
		return store.AppLock{}, fmt.Errorf("%w: app has no bundle ID or path", ErrInvalidTarget)
	}
	lock := store.AppLock{
		LockKey:    key,
		BundleID:   app.BundleID,
		AppName:    app.Name,
		BundlePath: app.BundlePath,
	}
	ls, err := s.writableLocks(ctx)
	if err != nil {
		return store.AppLock{}, err
	}
	if err := ls.PutAppLock(ctx, lock); err != nil {
		return store.AppLock{}, err
	}
	locks, err := ls.ListAppLocks(ctx)
	if err != nil {
		return store.AppLock{}, fmt.Errorf("running: reload app locks after write: %w", err)
	}
	for _, saved := range locks {
		if saved.LockKey == key {
			return saved, nil
		}
	}
	return store.AppLock{}, fmt.Errorf("running: app lock %q missing after write", key)
}

// Unlock removes the lock for lockKey; removing an absent lock is a no-op.
func (s *Service) Unlock(ctx context.Context, lockKey string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	lockKey = strings.TrimSpace(lockKey)
	if lockKey == "" {
		return fmt.Errorf("%w: lock key is required", store.ErrInvalidAppLock)
	}
	ls, err := s.writableLocks(ctx)
	if err != nil {
		return err
	}
	return ls.DeleteAppLock(ctx, lockKey)
}

// LockCurrent resolves a currently running app by PID, bundle ID, lock key,
// path, or name and locks it.
func (s *Service) LockCurrent(ctx context.Context, target string) (store.AppLock, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	scan, err := s.Scan(ctx)
	if err != nil {
		return store.AppLock{}, err
	}
	app, err := resolveTargetFromApps(scan.Apps, target)
	if err != nil {
		return store.AppLock{}, err
	}
	return s.Lock(ctx, app)
}

// LockAllCurrent locks every currently running non-hard-protected Foreground
// app except excluded keys, deduplicating multiple instances by lock key.
func (s *Service) LockAllCurrent(ctx context.Context, excludeKeys []string) ([]store.AppLock, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	scan, err := s.Scan(ctx)
	if err != nil {
		return nil, err
	}
	if !scan.Supported {
		return []store.AppLock{}, nil
	}
	excludeSet := normalizeKeySet(excludeKeys)
	selfPID := s.selfPID
	if selfPID <= 0 {
		selfPID = os.Getpid()
	}
	seen := make(map[string]bool)
	locks := make([]store.AppLock, 0)
	for _, app := range scan.Apps {
		if app.PID <= 0 || app.Type != TypeForeground {
			continue
		}
		if protected, _ := isHardProtected(app, selfPID); protected {
			continue
		}
		key := normalizeKeyForMatch(app.LockKey)
		if key == "" || keySetMatches(excludeSet, app.LockKey) || seen[key] {
			continue
		}
		seen[key] = true
		lock, err := s.Lock(ctx, app)
		if err != nil {
			return locks, err
		}
		locks = append(locks, lock)
	}
	return locks, nil
}

// UnlockAll clears every durable user app lock.
func (s *Service) UnlockAll(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ls, err := s.writableLocks(ctx)
	if err != nil {
		return err
	}
	return ls.ClearAppLocks(ctx)
}

// ResolveTarget resolves one running app instance from the current scan.
func (s *Service) ResolveTarget(ctx context.Context, target string) (App, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	scan, err := s.Scan(ctx)
	if err != nil {
		return App{}, err
	}
	return resolveTargetFromApps(scan.Apps, target)
}

func resolveTargetFromApps(apps []App, target string) (App, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return App{}, fmt.Errorf("%w: empty target", ErrInvalidTarget)
	}
	if pid, err := strconv.Atoi(target); err == nil {
		if pid <= 0 {
			return App{}, fmt.Errorf("%w: invalid PID %d", ErrInvalidTarget, pid)
		}
		for _, app := range apps {
			if app.PID == pid {
				return app, nil
			}
		}
		return App{}, fmt.Errorf("%w: PID %d is not a discovered running app", ErrTargetNotFound, pid)
	}

	targetPath := ""
	if strings.ContainsRune(target, '/') {
		targetPath = filepath.Clean(target)
	}
	matches := make([]App, 0, 2)
	for _, app := range apps {
		if matchesAppTarget(app, target, targetPath) {
			matches = append(matches, app)
		}
	}
	switch len(matches) {
	case 0:
		return App{}, fmt.Errorf("%w: %q", ErrTargetNotFound, target)
	case 1:
		return matches[0], nil
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].PID < matches[j].PID })
	firstKey := matches[0].LockKey
	if firstKey != "" {
		sameKey := true
		for _, app := range matches[1:] {
			if app.LockKey != firstKey {
				sameKey = false
				break
			}
		}
		if sameKey {
			return matches[0], nil
		}
	}
	pids := make([]string, len(matches))
	for i, app := range matches {
		pids[i] = strconv.Itoa(app.PID)
	}
	return App{}, fmt.Errorf("%w: %q matches PIDs %s; select an instance by PID", ErrAmbiguousTarget, target, strings.Join(pids, ", "))
}

func matchesAppTarget(app App, target, targetPath string) bool {
	if app.LockKey != "" {
		if strings.HasPrefix(strings.ToLower(target), "bundle:") {
			if strings.EqualFold(app.LockKey, target) {
				return true
			}
		} else if app.LockKey == target {
			return true
		}
	}
	if app.BundleID != "" && strings.EqualFold(app.BundleID, target) {
		return true
	}
	if app.Name != "" && strings.EqualFold(app.Name, target) {
		return true
	}
	if targetPath != "" {
		if app.BundlePath != "" && filepath.Clean(app.BundlePath) == targetPath {
			return true
		}
		if app.ExecPath != "" && filepath.Clean(app.ExecPath) == targetPath {
			return true
		}
	}
	return false
}

func normalizeKeyForMatch(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "bundle:"):
		id := strings.TrimSpace(raw[len("bundle:"):])
		if id == "" {
			return ""
		}
		return "bundle:" + strings.ToLower(id)
	case strings.HasPrefix(lower, "path:"):
		p := strings.TrimSpace(raw[len("path:"):])
		if p == "" {
			return ""
		}
		return "path:" + strings.ToLower(filepath.Clean(p))
	case strings.ContainsRune(raw, '/'):
		return "path:" + strings.ToLower(filepath.Clean(raw))
	default:
		return "bundle:" + strings.ToLower(raw)
	}
}

func normalizeKeySet(keys []string) map[string]bool {
	set := make(map[string]bool, len(keys))
	for _, raw := range keys {
		if key := normalizeKeyForMatch(raw); key != "" {
			set[key] = true
		}
	}
	return set
}

func keySetMatches(set map[string]bool, lockKey string) bool {
	if len(set) == 0 {
		return false
	}
	key := normalizeKeyForMatch(lockKey)
	return key != "" && set[key]
}

// PlanSweep builds a conservative sweep plan: only unlocked, unprotected
// Foreground apps are targets. UIElement and BackgroundOnly processes are
// never eligible, and locked/protected apps are always skipped.
func (s *Service) PlanSweep(ctx context.Context, opts SweepOptions) (SweepPlan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	scan, err := s.Scan(ctx)
	if err != nil {
		return SweepPlan{}, err
	}
	plan := SweepPlan{
		GeneratedAt: s.now().UTC(),
		Supported:   scan.Supported,
		Diagnostic:  scan.Diagnostic,
		Force:       opts.Force,
		Timeout:     opts.Timeout,
		Targets:     []App{},
	}
	if !scan.Supported {
		return plan, nil
	}
	excludeSet := normalizeKeySet(opts.ExcludeKeys)
	onlySet := normalizeKeySet(opts.OnlyKeys)
	seenPID := make(map[int]bool)
	for _, app := range scan.Apps {
		switch {
		case app.PID <= 0:
			plan.Skipped = append(plan.Skipped, SkippedApp{App: app, Reason: SkipInvalid, Detail: "missing PID"})
		case app.Type != TypeForeground:
			plan.Skipped = append(plan.Skipped, SkippedApp{App: app, Reason: SkipNotForeground, Detail: string(app.Type)})
		case app.Protected:
			plan.Skipped = append(plan.Skipped, SkippedApp{App: app, Reason: SkipProtected, Detail: app.ProtectReason})
		case app.Locked:
			plan.Skipped = append(plan.Skipped, SkippedApp{App: app, Reason: SkipLocked, Detail: app.LockKey})
		case keySetMatches(excludeSet, app.LockKey):
			plan.Skipped = append(plan.Skipped, SkippedApp{App: app, Reason: SkipExcluded, Detail: app.LockKey})
		case len(onlySet) > 0 && !keySetMatches(onlySet, app.LockKey):
			plan.Skipped = append(plan.Skipped, SkippedApp{App: app, Reason: SkipNotSelected, Detail: app.LockKey})
		case seenPID[app.PID]:
			plan.Skipped = append(plan.Skipped, SkippedApp{App: app, Reason: SkipDuplicate, Detail: "duplicate PID"})
		default:
			seenPID[app.PID] = true
			plan.Targets = append(plan.Targets, app)
		}
	}
	return plan, nil
}

// ExecuteSweep revalidates every planned target against a fresh scan before
// signalling anything: identity must still match, the app must still be an
// unlocked, unprotected Foreground app, and hard protection is rechecked even
// for a forged plan and --force. Protected/locked targets are skipped.
func (s *Service) ExecuteSweep(ctx context.Context, plan SweepPlan) (SweepResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := plan.Timeout
	if timeout <= 0 {
		if plan.Force {
			timeout = DefaultForceTimeout
		} else {
			timeout = DefaultGracefulTimeout
		}
	}
	result := SweepResult{
		Force:   plan.Force,
		Timeout: timeout,
		Results: make([]TerminateResult, len(plan.Targets)),
	}
	if len(plan.Targets) == 0 {
		return result, nil
	}

	scan, err := s.Scan(ctx)
	if err != nil {
		return result, err
	}
	if !scan.Supported {
		for i, target := range plan.Targets {
			result.Results[i] = TerminateResult{
				PID:     target.PID,
				LockKey: target.LockKey,
				Status:  TerminateFailed,
				Detail:  scan.Diagnostic,
			}
		}
		return result, nil
	}

	currentByPID := make(map[int]App, len(scan.Apps))
	for _, app := range scan.Apps {
		currentByPID[app.PID] = app
	}
	selfPID := s.selfPID
	if selfPID <= 0 {
		selfPID = os.Getpid()
	}

	var callTargets []TerminateTarget
	callIndexes := make([]int, 0, len(plan.Targets))
	seenPID := make(map[int]bool)
	for i, planned := range plan.Targets {
		base := TerminateResult{PID: planned.PID, LockKey: planned.LockKey}
		if planned.PID <= 0 || seenPID[planned.PID] {
			base.Status = TerminateSkipped
			base.Detail = "duplicate or invalid PID"
			result.Results[i] = base
			continue
		}
		seenPID[planned.PID] = true

		current, ok := currentByPID[planned.PID]
		if !ok {
			base.Status = TerminateAlreadyExited
			base.Detail = "process no longer present in fresh scan"
			result.Results[i] = base
			continue
		}
		if !sameAppIdentity(planned, current) {
			base.Status = TerminateFailed
			base.Detail = "identity mismatch in fresh scan"
			result.Results[i] = base
			continue
		}
		if current.Type != TypeForeground {
			base.Status = TerminateSkipped
			base.Detail = string(SkipNotForeground) + ": " + string(current.Type)
			result.Results[i] = base
			continue
		}
		if protected, reason := isHardProtected(current, selfPID); protected {
			base.Status = TerminateSkipped
			base.Detail = string(SkipProtected) + ": " + reason
			result.Results[i] = base
			continue
		}
		if current.Protected {
			base.Status = TerminateSkipped
			base.Detail = string(SkipProtected) + ": " + current.ProtectReason
			result.Results[i] = base
			continue
		}
		if current.Locked {
			base.Status = TerminateSkipped
			base.Detail = string(SkipLocked) + ": " + current.LockKey
			result.Results[i] = base
			continue
		}
		callTargets = append(callTargets, TerminateTarget{
			PID:        current.PID,
			LockKey:    current.LockKey,
			BundleID:   current.BundleID,
			BundlePath: current.BundlePath,
			ExecPath:   current.ExecPath,
		})
		callIndexes = append(callIndexes, i)
	}

	if len(callTargets) == 0 {
		return result, nil
	}
	terminator := s.terminator
	if terminator == nil {
		terminator = defaultTerminator()
	}
	outcomes := terminator.Terminate(ctx, callTargets, plan.Force, timeout)
	byPID := make(map[int]TerminateResult, len(outcomes))
	for _, outcome := range outcomes {
		byPID[outcome.PID] = outcome
	}
	for j, idx := range callIndexes {
		target := callTargets[j]
		outcome, ok := byPID[target.PID]
		if !ok {
			outcome = TerminateResult{
				PID:     target.PID,
				LockKey: target.LockKey,
				Status:  TerminateFailed,
				Detail:  "terminator returned no result",
			}
		}
		if outcome.LockKey == "" {
			outcome.LockKey = target.LockKey
		}
		result.Results[idx] = outcome
	}
	return result, nil
}

// PlanQuit builds a single-app quit plan from a fresh scan. Hard/host
// protected targets are always refused; user-locked targets are refused unless
// opts.Force is explicitly true (single-app force quit). Non-Foreground apps
// are never eligible.
func (s *Service) PlanQuit(ctx context.Context, app App, opts QuitOptions) (QuitPlan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		if opts.Force {
			timeout = DefaultForceTimeout
		} else {
			timeout = DefaultGracefulTimeout
		}
	}
	plan := QuitPlan{
		GeneratedAt: s.now().UTC(),
		Force:       opts.Force,
		Timeout:     timeout,
		Target:      app,
	}
	if app.PID <= 0 {
		return plan, fmt.Errorf("%w: invalid PID %d", ErrInvalidTarget, app.PID)
	}
	scan, err := s.Scan(ctx)
	if err != nil {
		return plan, err
	}
	plan.Supported = scan.Supported
	plan.Diagnostic = scan.Diagnostic
	if !scan.Supported {
		return plan, nil
	}
	current, ok := findAppByPID(scan.Apps, app.PID)
	if !ok {
		return plan, fmt.Errorf("%w: PID %d is not a discovered running app", ErrTargetNotFound, app.PID)
	}
	if !sameAppIdentity(app, current) {
		return plan, fmt.Errorf("%w: identity mismatch for PID %d", ErrInvalidTarget, app.PID)
	}
	plan.Target = current

	skip := func(reason SkipReason, detail string) {
		plan.Skipped = &SkippedApp{App: current, Reason: reason, Detail: detail}
	}
	if current.Type != TypeForeground {
		skip(SkipNotForeground, string(current.Type))
		return plan, fmt.Errorf("%w: PID %d is %s", ErrInvalidTarget, current.PID, current.Type)
	}
	selfPID := s.selfPID
	if selfPID <= 0 {
		selfPID = os.Getpid()
	}
	if protected, reason := isHardProtected(current, selfPID); protected {
		skip(SkipProtected, reason)
		return plan, fmt.Errorf("%w: %s", ErrProtectedTarget, reason)
	}
	if current.Protected {
		reason := current.ProtectReason
		if reason == "" {
			reason = "protected"
		}
		skip(SkipProtected, reason)
		return plan, fmt.Errorf("%w: %s", ErrProtectedTarget, reason)
	}
	if current.Locked && !opts.Force {
		skip(SkipLocked, current.LockKey)
		return plan, fmt.Errorf("%w: %s", ErrLockedTarget, current.LockKey)
	}
	return plan, nil
}

// ExecuteQuit revalidates a single-app quit plan against a fresh scan before
// signalling. Hard/host protection always wins even for forged plans with
// Force=true; locked apps are refused unless the plan explicitly has Force set.
func (s *Service) ExecuteQuit(ctx context.Context, plan QuitPlan) (TerminateResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := plan.Timeout
	if timeout <= 0 {
		if plan.Force {
			timeout = DefaultForceTimeout
		} else {
			timeout = DefaultGracefulTimeout
		}
	}
	result := TerminateResult{
		PID:     plan.Target.PID,
		LockKey: plan.Target.LockKey,
		Status:  TerminateFailed,
	}
	if plan.Skipped != nil {
		result.Status = TerminateSkipped
		result.Detail = string(plan.Skipped.Reason)
		if plan.Skipped.Detail != "" {
			result.Detail += ": " + plan.Skipped.Detail
		}
		return result, nil
	}
	if plan.Target.PID <= 0 {
		result.Status = TerminateSkipped
		result.Detail = "invalid PID"
		return result, nil
	}
	scan, err := s.Scan(ctx)
	if err != nil {
		return result, err
	}
	if !scan.Supported {
		result.Detail = scan.Diagnostic
		return result, nil
	}
	current, ok := findAppByPID(scan.Apps, plan.Target.PID)
	if !ok {
		result.Status = TerminateAlreadyExited
		result.Detail = "process no longer present in fresh scan"
		return result, nil
	}
	if !sameAppIdentity(plan.Target, current) {
		result.Status = TerminateFailed
		result.Detail = "identity mismatch in fresh scan"
		return result, nil
	}
	if current.Type != TypeForeground {
		result.Status = TerminateSkipped
		result.Detail = string(SkipNotForeground) + ": " + string(current.Type)
		return result, nil
	}
	selfPID := s.selfPID
	if selfPID <= 0 {
		selfPID = os.Getpid()
	}
	if protected, reason := isHardProtected(current, selfPID); protected {
		result.Status = TerminateSkipped
		result.Detail = string(SkipProtected) + ": " + reason
		return result, nil
	}
	if current.Protected {
		result.Status = TerminateSkipped
		result.Detail = string(SkipProtected) + ": " + current.ProtectReason
		return result, nil
	}
	if current.Locked && !plan.Force {
		result.Status = TerminateSkipped
		result.Detail = string(SkipLocked) + ": " + current.LockKey
		return result, nil
	}

	target := TerminateTarget{
		PID:        current.PID,
		LockKey:    current.LockKey,
		BundleID:   current.BundleID,
		BundlePath: current.BundlePath,
		ExecPath:   current.ExecPath,
	}
	terminator := s.terminator
	if terminator == nil {
		terminator = defaultTerminator()
	}
	outcomes := terminator.Terminate(ctx, []TerminateTarget{target}, plan.Force, timeout)
	for _, outcome := range outcomes {
		if outcome.PID == target.PID {
			if outcome.LockKey == "" {
				outcome.LockKey = target.LockKey
			}
			return outcome, nil
		}
	}
	result.Detail = "terminator returned no result"
	return result, nil
}

func findAppByPID(apps []App, pid int) (App, bool) {
	for _, app := range apps {
		if app.PID == pid {
			return app, true
		}
	}
	return App{}, false
}

func sameAppIdentity(planned, current App) bool {
	if planned.PID != current.PID {
		return false
	}
	if planned.LockKey == "" || current.LockKey == "" || planned.LockKey != current.LockKey {
		return false
	}
	if planned.BundleID != "" && current.BundleID != "" && !strings.EqualFold(planned.BundleID, current.BundleID) {
		return false
	}
	if planned.ExecPath != "" && current.ExecPath != "" && planned.ExecPath != current.ExecPath {
		return false
	}
	return true
}

// IsNotFound reports whether err wraps ErrTargetNotFound.
func IsNotFound(err error) bool { return errors.Is(err, ErrTargetNotFound) }
