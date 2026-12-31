// Package running discovers macOS GUI applications, manages durable user app
// locks, and performs locked/safe application termination through shared core
// APIs without TCC prompts or media heuristics.
package running

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/lidessen/ddup/internal/store"
)

// App type values reported by lsappinfo.
type AppType string

const (
	TypeForeground     AppType = "Foreground"
	TypeUIElement      AppType = "UIElement"
	TypeBackgroundOnly AppType = "BackgroundOnly"
)

// Default termination wait budgets.
const (
	DefaultGracefulTimeout = 3 * time.Second
	DefaultForceTimeout    = 1500 * time.Millisecond
)

// Sentinel errors.
var (
	ErrTargetNotFound  = errors.New("running: target not found")
	ErrAmbiguousTarget = errors.New("running: ambiguous target")
	ErrInvalidTarget   = errors.New("running: invalid target")
	ErrProtectedTarget = errors.New("running: target is protected")
	ErrLockedTarget    = errors.New("running: target is locked")
)

// App is one running application instance. Multiple instances of the same
// bundle (for example from `open -n`) are distinct entries by PID while their
// user lock is shared through LockKey.
type App struct {
	PID           int     `json:"pid"`
	PPID          int     `json:"ppid"`
	Name          string  `json:"name"`
	BundleID      string  `json:"bundle_id"`
	BundlePath    string  `json:"bundle_path"`
	ExecPath      string  `json:"exec_path"`
	Type          AppType `json:"type"`
	Hidden        bool    `json:"hidden"`
	InFront       bool    `json:"in_front"`
	CoalitionID   int     `json:"coalition_id,omitempty"`
	CoalitionPIDs []int   `json:"coalition_pids,omitempty"`
	CPUPercent    float64 `json:"cpu_percent"`
	RSSBytes      int64   `json:"rss_bytes"`
	LockKey       string  `json:"lock_key"`
	Locked        bool    `json:"locked"`
	Protected     bool    `json:"protected"`
	ProtectReason string  `json:"protect_reason,omitempty"`
}

// ScanResult is a snapshot of running apps with lock and protection state.
// Unsupported platforms report Supported=false with a non-empty Diagnostic
// (C7) instead of pretending there are no running apps.
type ScanResult struct {
	Platform   string    `json:"platform"`
	Supported  bool      `json:"supported"`
	Diagnostic string    `json:"diagnostic,omitempty"`
	ScannedAt  time.Time `json:"scanned_at"`
	Apps       []App     `json:"apps"`
}

// SkipReason explains why a running app is excluded from a sweep.
type SkipReason string

const (
	SkipNotForeground SkipReason = "not_foreground"
	SkipProtected     SkipReason = "protected"
	SkipLocked        SkipReason = "locked"
	SkipExcluded      SkipReason = "excluded"
	SkipNotSelected   SkipReason = "not_selected"
	SkipDuplicate     SkipReason = "duplicate"
	SkipInvalid       SkipReason = "invalid"
)

// SkippedApp records an app omitted from a sweep plan.
type SkippedApp struct {
	App    App        `json:"app"`
	Reason SkipReason `json:"reason"`
	Detail string     `json:"detail,omitempty"`
}

// SweepOptions configures PlanSweep. ExcludeKeys and OnlyKeys filter by
// normalized lock key (case-insensitive); OnlyKeys empty means all eligible
// apps. Protected and locked apps are always skipped regardless of these
// filters or Force.
type SweepOptions struct {
	Force       bool          `json:"force"`
	Timeout     time.Duration `json:"timeout,omitempty"`
	ExcludeKeys []string      `json:"exclude_keys,omitempty"`
	OnlyKeys    []string      `json:"only_keys,omitempty"`
}

// QuitOptions configures single-app PlanQuit/ExecuteQuit. Force bypasses the
// user lock for an explicit single-app force quit (and uses SIGKILL); hard
// protection is never overridable.
type QuitOptions struct {
	Force   bool          `json:"force"`
	Timeout time.Duration `json:"timeout,omitempty"`
}

// QuitPlan is the single-app counterpart to SweepPlan. Skipped is non-nil when
// the target is refused at plan time; ExecuteQuit revalidates against a fresh
// scan before signalling.
type QuitPlan struct {
	GeneratedAt time.Time     `json:"generated_at"`
	Supported   bool          `json:"supported"`
	Diagnostic  string        `json:"diagnostic,omitempty"`
	Force       bool          `json:"force"`
	Timeout     time.Duration `json:"timeout,omitempty"`
	Target      App           `json:"target"`
	Skipped     *SkippedApp   `json:"skipped,omitempty"`
}

// SweepPlan lists the Foreground app targets a sweep may terminate and the
// apps it deliberately skipped. Planned targets are revalidated again by
// ExecuteSweep before any process is signalled.
type SweepPlan struct {
	GeneratedAt time.Time     `json:"generated_at"`
	Supported   bool          `json:"supported"`
	Diagnostic  string        `json:"diagnostic,omitempty"`
	Force       bool          `json:"force"`
	Timeout     time.Duration `json:"timeout,omitempty"`
	Targets     []App         `json:"targets"`
	Skipped     []SkippedApp  `json:"skipped,omitempty"`
}

// TerminateStatus is the closed outcome set of a termination attempt.
type TerminateStatus string

const (
	TerminateTerminated     TerminateStatus = "terminated"
	TerminateForceQuit      TerminateStatus = "force_quit"
	TerminateAlreadyExited  TerminateStatus = "already_exited"
	TerminateNeedsAttention TerminateStatus = "needs_attention"
	TerminateFailed         TerminateStatus = "failed"
	TerminateSkipped        TerminateStatus = "skipped"
)

// TerminateTarget carries the verified identity of one process to terminate.
type TerminateTarget struct {
	PID        int    `json:"pid"`
	LockKey    string `json:"lock_key"`
	BundleID   string `json:"bundle_id,omitempty"`
	BundlePath string `json:"bundle_path,omitempty"`
	ExecPath   string `json:"exec_path,omitempty"`
}

// TerminateResult reports one target's termination outcome.
type TerminateResult struct {
	PID     int             `json:"pid"`
	LockKey string          `json:"lock_key,omitempty"`
	Status  TerminateStatus `json:"status"`
	Detail  string          `json:"detail,omitempty"`
}

// SweepResult reports outcomes aligned with the input plan's targets.
type SweepResult struct {
	Force   bool              `json:"force"`
	Timeout time.Duration     `json:"timeout"`
	Results []TerminateResult `json:"results"`
}

// CanonicalLockKey returns the stable lock key for an app. Bundle IDs are
// preferred (lowercased); an empty or "[ NULL ]" bundle ID falls back to the
// cleaned bundle path or executable path.
func CanonicalLockKey(bundleID, bundlePath, execPath string) string {
	id := strings.TrimSpace(bundleID)
	if id != "" && !strings.EqualFold(id, "[ NULL ]") {
		return "bundle:" + strings.ToLower(id)
	}
	path := strings.TrimSpace(bundlePath)
	if path == "" || strings.EqualFold(path, "[ NULL ]") {
		path = strings.TrimSpace(execPath)
	}
	if path == "" || strings.EqualFold(path, "[ NULL ]") {
		return ""
	}
	return "path:" + filepath.Clean(path)
}

// LockStore is the persistence surface used by Service. *store.Store
// satisfies it.
type LockStore interface {
	ListAppLocks(ctx context.Context) ([]store.AppLock, error)
	PutAppLock(ctx context.Context, lock store.AppLock) error
	DeleteAppLock(ctx context.Context, lockKey string) error
	ClearAppLocks(ctx context.Context) error
}

var _ LockStore = (*store.Store)(nil)

// CommandRunner executes read-only discovery commands and is injectable for
// deterministic tests.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// CommandRunnerFunc adapts a function to CommandRunner.
type CommandRunnerFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

// Run implements CommandRunner.
func (f CommandRunnerFunc) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if f == nil {
		return nil, errors.New("running: nil command runner")
	}
	return f(ctx, name, args...)
}
