package primitives

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

// newTestSet builds a Set isolated to a fresh temporary home directory.
// Optional mutators adjust Dependencies before NewSet normalizes them.
func newTestSet(t *testing.T, opts ...func(*Dependencies)) (*Set, string, string) {
	t.Helper()
	home := t.TempDir()
	set := newTestSetAt(t, home, opts...)
	return set, home, set.deps.TrashDir
}

// newTestSetAt builds a Set rooted at an existing temporary home directory.
func newTestSetAt(t *testing.T, home string, opts ...func(*Dependencies)) *Set {
	t.Helper()
	deps := Dependencies{HomeDir: home}
	for _, opt := range opts {
		opt(&deps)
	}
	if deps.HomeDir == "" {
		deps.HomeDir = home
	}
	if deps.TrashDir == "" {
		deps.TrashDir = filepath.Join(deps.HomeDir, ".Trash")
	}
	if deps.Guard == nil {
		guard, err := safety.NewPathGuard(safety.Options{HomeDir: deps.HomeDir})
		if err != nil {
			t.Fatalf("NewPathGuard: %v", err)
		}
		deps.Guard = guard
	}
	set, err := NewSet(deps)
	if err != nil {
		t.Fatalf("NewSet: %v", err)
	}
	return set
}

func withGuard(t *testing.T, extra ...string) func(*Dependencies) {
	t.Helper()
	return func(deps *Dependencies) {
		home := deps.HomeDir
		if home == "" {
			home = t.TempDir()
			deps.HomeDir = home
		}
		guard, err := safety.NewPathGuard(safety.Options{HomeDir: home, ExtraProtectedPaths: extra})
		if err != nil {
			t.Fatalf("NewPathGuard: %v", err)
		}
		deps.Guard = guard
	}
}

func withRunner(r ExecRunner) func(*Dependencies) {
	return func(deps *Dependencies) { deps.ExecRunner = r }
}

func withNow(now time.Time) func(*Dependencies) {
	return func(deps *Dependencies) { deps.Now = func() time.Time { return now } }
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
}

func chtimes(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatalf("Chtimes(%q): %v", path, err)
	}
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("Lstat(%q): %v", path, err)
	}
	return info
}

func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func itemByID(items []Item, id string) (Item, bool) {
	for _, it := range items {
		if it.ID == id {
			return it, true
		}
	}
	return Item{}, false
}

func resultByID(results []ItemResult, id string) (ItemResult, bool) {
	for _, r := range results {
		if r.Item.ID == id {
			return r, true
		}
	}
	return ItemResult{}, false
}

func hasDiagnostic(diags []Diagnostic, code string) bool {
	for _, d := range diags {
		if d.Code == code {
			return true
		}
	}
	return false
}

func diagnosticByCode(diags []Diagnostic, code string) (Diagnostic, bool) {
	for _, d := range diags {
		if d.Code == code {
			return d, true
		}
	}
	return Diagnostic{}, false
}

// fakeRunner records every direct invocation and delegates to run.
type fakeRunner struct {
	mu    sync.Mutex
	calls []Command
	run   func(ctx context.Context, cmd Command) (ExecOutput, error)
}

func (f *fakeRunner) Run(ctx context.Context, cmd Command) (ExecOutput, error) {
	f.mu.Lock()
	f.calls = append(f.calls, Command{
		Name: cmd.Name,
		Args: append([]string(nil), cmd.Args...),
		Dir:  cmd.Dir,
	})
	f.mu.Unlock()
	if f.run == nil {
		return ExecOutput{}, nil
	}
	return f.run(ctx, cmd)
}

func (f *fakeRunner) Calls() []Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Command, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *fakeRunner) CallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func exitErr(code int, stdout, stderr string) error {
	return &ExitError{Code: code, Stdout: []byte(stdout), Stderr: []byte(stderr)}
}

func cmdEntry(id, name string, spec *registry.CmdSpec) registry.Entry {
	return registry.Entry{
		ID:   id,
		Name: name,
		Kind: registry.KindUpgrade,
		Primitive: registry.PrimitiveSpec{
			Type: registry.PrimitiveCmd,
			Cmd:  spec,
		},
	}
}

func fsEntry(id, name string, spec *registry.FSSpec) registry.Entry {
	return registry.Entry{
		ID:   id,
		Name: name,
		Kind: registry.KindCleanup,
		Primitive: registry.PrimitiveSpec{
			Type: registry.PrimitiveFS,
			FS:   spec,
		},
	}
}

// funcTransport adapts a function into an http.RoundTripper for hermetic HTTP
// tests.
type funcTransport func(*http.Request) (*http.Response, error)

func (f funcTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var errBoom = errors.New("boom")
