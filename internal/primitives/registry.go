package primitives

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

// Set wires all five primitives together with shared dependencies.
type Set struct {
	deps        Dependencies
	fs          *fsPrimitive
	gitWorktree *gitWorktreePrimitive
	cmd         *cmdPrimitive
	appBundle   *appBundlePrimitive
	httpRelease *httpReleasePrimitive
}

// NewSet constructs a Set, normalizing optional dependencies to safe
// defaults. A nil Guard is built from HomeDir (or the OS home directory).
func NewSet(deps Dependencies) (*Set, error) {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.HTTPClient == nil {
		deps.HTTPClient = &http.Client{}
	}
	if deps.ExecRunner == nil {
		deps.ExecRunner = osExecRunner{}
	}
	if deps.Guard == nil {
		guard, err := safety.NewPathGuard(safety.Options{HomeDir: deps.HomeDir})
		if err != nil {
			return nil, err
		}
		deps.Guard = guard
	}
	if deps.HomeDir == "" {
		deps.HomeDir = deps.Guard.HomeDir()
	}
	if deps.TrashDir == "" {
		deps.TrashDir = filepath.Join(deps.HomeDir, ".Trash")
	}

	s := &Set{deps: deps}
	s.fs = &fsPrimitive{deps: deps}
	s.gitWorktree = &gitWorktreePrimitive{deps: deps}
	s.cmd = &cmdPrimitive{deps: deps}
	s.httpRelease = &httpReleasePrimitive{deps: deps}
	s.appBundle = &appBundlePrimitive{deps: deps, fs: s.fs, release: s.httpRelease}
	return s, nil
}

// Get returns the primitive for t.
func (s *Set) Get(t registry.PrimitiveType) (Primitive, error) {
	switch t {
	case registry.PrimitiveFS:
		return s.fs, nil
	case registry.PrimitiveGitWorktree:
		return s.gitWorktree, nil
	case registry.PrimitiveCmd:
		return s.cmd, nil
	case registry.PrimitiveAppBundle:
		return s.appBundle, nil
	case registry.PrimitiveHTTPRelease:
		return s.httpRelease, nil
	default:
		return nil, fmt.Errorf("%w: unknown primitive type %q", ErrInvalidSpec, t)
	}
}

// CheckRelease exposes the http.release release-check engine so callers and
// other primitives can reuse the same HTTP, cache, and parsing logic.
func (s *Set) CheckRelease(ctx context.Context, spec *registry.HTTPReleaseSpec, currentVersion string) (*ReleaseCheck, error) {
	return s.httpRelease.CheckRelease(ctx, spec, currentVersion)
}

// Type returns the primitive type.
func (p *fsPrimitive) Type() registry.PrimitiveType { return registry.PrimitiveFS }

// Type returns the primitive type.
func (p *gitWorktreePrimitive) Type() registry.PrimitiveType {
	return registry.PrimitiveGitWorktree
}

// Type returns the primitive type.
func (p *cmdPrimitive) Type() registry.PrimitiveType { return registry.PrimitiveCmd }

// Type returns the primitive type.
func (p *appBundlePrimitive) Type() registry.PrimitiveType {
	return registry.PrimitiveAppBundle
}

// Type returns the primitive type.
func (p *httpReleasePrimitive) Type() registry.PrimitiveType {
	return registry.PrimitiveHTTPRelease
}

// osExecRunner executes programs directly via os/exec with zero shell.
type osExecRunner struct{}

func (osExecRunner) Run(ctx context.Context, c Command) (ExecOutput, error) {
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Dir = c.Dir
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	out := ExecOutput{Stdout: append([]byte(nil), stdout.Bytes()...), Stderr: append([]byte(nil), stderr.Bytes()...)}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return out, ctxErr
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			out.ExitCode = ee.ExitCode()
			return out, &ExitError{Code: out.ExitCode, Stdout: out.Stdout, Stderr: out.Stderr, Err: err}
		}
		return out, err
	}
	return out, nil
}

// isProtectedErr reports whether err is a PathGuard protection error.
func isProtectedErr(err error) bool { return errors.Is(err, safety.ErrProtectedPath) }

// isMissingErr reports whether err represents a nonexistent path.
func isMissingErr(err error) bool { return errors.Is(err, os.ErrNotExist) }

// isPermissionErr reports whether err represents a permission failure.
func isPermissionErr(err error) bool {
	return errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)
}

// permissionDiagnostic builds the degraded diagnostic required by C7.
func permissionDiagnostic(entry registry.Entry, target string, err error) Diagnostic {
	code := CodePermissionDenied
	if entry.RequiresFDA {
		code = CodeFDARequired
	}
	return Diagnostic{Level: LevelDegraded, Code: code, Message: err.Error(), Target: target}
}

// exitCodeOf extracts a process exit code from err or captured output.
func exitCodeOf(err error, out ExecOutput) (int, bool) {
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code, true
	}
	if out.ExitCode != 0 {
		return out.ExitCode, true
	}
	return 0, false
}

// withTimeout applies seconds when > 0, otherwise def when > 0, otherwise
// derives a cancellable context without adding a deadline.
func withTimeout(ctx context.Context, seconds int, def time.Duration) (context.Context, context.CancelFunc) {
	if seconds > 0 {
		return context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	}
	if def > 0 {
		return context.WithTimeout(ctx, def)
	}
	return context.WithCancel(ctx)
}

// selectedItems partitions items into selected and skipped based on
// opts.SelectedItemIDs. An empty/nil selection map selects every item.
func selectedItems(items []Item, opts ExecuteOptions) (selected []Item, skipped []Item) {
	if len(opts.SelectedItemIDs) == 0 {
		return append([]Item(nil), items...), nil
	}
	for _, it := range items {
		if opts.SelectedItemIDs[it.ID] {
			selected = append(selected, it)
		} else {
			skipped = append(skipped, it)
		}
	}
	return selected, skipped
}

func skippedResult(item Item, action string) ItemResult {
	return ItemResult{
		Item:   item,
		Action: action,
		Status: StatusSkipped,
		Output: "not selected",
	}
}

func cloneMetadata(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
