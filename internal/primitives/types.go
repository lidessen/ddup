// Package primitives implements DDUP's five generic safe primitives: fs,
// git.worktree, cmd, app.bundle, and http.release.
//
// The package is deliberately descriptor-agnostic: it contains no knowledge of
// specific applications, CLIs, or user paths. Every mutating operation is
// gated by internal/safety's PathGuard and scans are strictly read-only.
package primitives

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
	"github.com/lidessen/ddup/internal/store"
)

// Sentinel errors returned by primitives.
var (
	ErrInvalidSpec           = errors.New("primitives: invalid primitive spec")
	ErrShellExecution        = errors.New("primitives: shell execution is not allowed")
	ErrUnresolvedPlaceholder = errors.New("primitives: unresolved placeholder")
	ErrUnsafeArgument        = errors.New("primitives: unsafe argument")
	ErrResponseTooLarge      = errors.New("primitives: response exceeds maximum size")
	ErrFetchFailed           = errors.New("primitives: fetch failed")
	ErrParseFailed           = errors.New("primitives: parse failed")
	ErrNoMatchingRelease     = errors.New("primitives: no matching release")
)

// Diagnostic levels.
const (
	LevelInfo     = "info"
	LevelWarn     = "warn"
	LevelDegraded = "degraded"
	LevelError    = "error"
)

// Diagnostic codes. Codes are stable, machine-readable identifiers.
const (
	CodePathProtected    = "path_protected"
	CodeOutOfScope       = "out_of_scope"
	CodeFDARequired      = "fda_required"
	CodePermissionDenied = "permission_denied"
	CodeInvalidPath      = "invalid_path"
	CodeExecuteFailed    = "execute_failed"
	CodeGitError         = "git_error"
	CodeWorktreeBlocked  = "worktree_blocked"
	CodeProbeFailed      = "probe_failed"
	CodeParseFailed      = "parse_failed"
	CodeTimeout          = "timeout"
	CodeCommandFailed    = "command_failed"
	CodeUnsafeArgument   = "unsafe_argument"
	CodeHTTPFailed       = "http_failed"
	CodeHTTPTooLarge     = "http_too_large"
	CodeVersionProbe     = "version_probe_failed"
	CodePlistMissing     = "plist_missing"
	CodePlistParseFailed = "plist_parse_failed"
	CodeBundleInvalid    = "bundle_invalid"
	CodeSparkleFailed    = "sparkle_check_failed"
	CodeManualInstall    = "manual_install"
	CodeNotSelected      = "not_selected"
)

// Item result statuses.
const (
	StatusOK      = "ok"
	StatusDryRun  = "dry_run"
	StatusSkipped = "skipped"
	StatusBlocked = "blocked"
	StatusFailed  = "failed"
)

// Action labels recorded on ItemResult.
const (
	ActionTrash                  = "trash"
	ActionRemove                 = "remove"
	ActionWorktreeRemove         = "worktree_remove"
	ActionWorktreePrune          = "worktree_prune"
	ActionWorktreeRemoveAndPrune = "worktree_remove_and_prune"
	ActionRun                    = "run"
	ActionUpgrade                = "upgrade"
)

// Item is one discovered unit of work (a file, worktree, package, or app).
type Item struct {
	ID             string
	Title          string
	Target         string
	Kind           registry.Kind
	Bytes          int64
	CurrentVersion string
	LatestVersion  string
	ModTime        time.Time
	Reason         string
	Blocked        bool
	BlockReason    string
	Metadata       map[string]string
}

// Diagnostic reports a non-fatal scan/execute observation. Permission problems
// are always surfaced as degraded diagnostics rather than silent empty scans.
type Diagnostic struct {
	Level   string
	Code    string
	Message string
	Target  string
}

// ScanResult is the read-only result of scanning one Registry entry.
type ScanResult struct {
	EntryID     string
	Items       []Item
	TotalBytes  int64
	Diagnostics []Diagnostic
	Skipped     bool
	SkipReason  string
}

// ExecuteOptions controls execution.
type ExecuteOptions struct {
	DryRun          bool
	DeletionMode    safety.DeletionMode
	Force           bool
	SelectedItemIDs map[string]bool
}

// ItemResult is the outcome for a single Item.
type ItemResult struct {
	Item           Item
	Action         string
	Status         string
	BytesReclaimed int64
	TrashPath      string
	Output         string
	Error          string
}

// ExecuteResult is the outcome of executing one Registry entry.
type ExecuteResult struct {
	EntryID        string
	Results        []ItemResult
	BytesReclaimed int64
	Diagnostics    []Diagnostic
}

// Command describes one direct, shell-free program invocation.
type Command struct {
	Name string
	Args []string
	Dir  string
	Env  []string
}

// ExecOutput captures a finished command's output and exit code.
type ExecOutput struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// ExitError reports a non-zero exit status together with captured output.
type ExitError struct {
	Code   int
	Stdout []byte
	Stderr []byte
	Err    error
}

func (e *ExitError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return "primitives: command exited with non-zero status"
}

// Unwrap exposes the underlying exec error for errors.Is/As.
func (e *ExitError) Unwrap() error { return e.Err }

// ExecRunner executes programs directly without a shell. Implementations must
// never route Name/Args through a shell interpreter.
type ExecRunner interface {
	Run(ctx context.Context, cmd Command) (ExecOutput, error)
}

// Dependencies are the injected collaborators every primitive uses. Tests
// override paths, clocks, HTTP clients, and command execution for determinism.
type Dependencies struct {
	Guard      *safety.PathGuard
	Store      *store.Store
	HomeDir    string
	TrashDir   string
	HTTPClient *http.Client
	Now        func() time.Time
	ExecRunner ExecRunner
}

// Primitive is the generic contract implemented by all five primitives.
type Primitive interface {
	Type() registry.PrimitiveType
	Scan(ctx context.Context, entry registry.Entry) (*ScanResult, error)
	Execute(ctx context.Context, entry registry.Entry, items []Item, opts ExecuteOptions) (*ExecuteResult, error)
}
