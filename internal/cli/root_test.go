package cli

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/registry"
)

func TestRootNonTTYJSONSummary(t *testing.T) {
	env := newTestEnv(t)
	called := false
	opts := env.opts("--json")
	opts.TUIRunner = func(context.Context, TUIDeps) error {
		called = true
		return nil
	}
	res := runCLI(t, opts)
	if res.err != nil {
		t.Fatalf("root --json: %v (stderr %s)", res.err, res.stderr)
	}
	if called {
		t.Fatal("TUI runner must not be called for root --json")
	}
	if strings.Contains(res.stdout, "\x1b[") {
		t.Fatalf("JSON output contains ANSI escapes: %q", res.stdout)
	}
	out := parseJSON[rootSummaryOutput](t, res.stdout)
	if out.Name != "ddup" || out.Version != "test" {
		t.Fatalf("unexpected summary identity: %+v", out)
	}
	if out.ConfigExists || out.ConfigPath != "" {
		t.Fatalf("expected no config: %+v", out)
	}
	if out.StoreExists {
		t.Fatalf("store should not exist: %+v", out)
	}
	if out.EntryCount == 0 || out.BuiltinEntries == 0 {
		t.Fatalf("expected builtin entries: %+v", out)
	}
	if out.CleanupEntries == 0 || out.UpgradeEntries == 0 {
		t.Fatalf("expected cleanup and upgrade counts: %+v", out)
	}
	if out.TUI {
		t.Fatal("json summary must report tui=false")
	}
	for _, cmd := range []string{"scan", "clean", "upgrade", "registry", "history", "migrate", "monitor", "awake", "tui"} {
		if !containsString(out.Commands, cmd) {
			t.Errorf("summary commands missing %q: %v", cmd, out.Commands)
		}
	}
	if _, err := os.Stat(env.storePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("root summary should not create state db, stat err=%v", err)
	}
}

func TestRootNonTTYHumanSummary(t *testing.T) {
	env := newTestEnv(t)
	res := runCLI(t, env.opts())
	if res.err != nil {
		t.Fatalf("root: %v", res.err)
	}
	if !strings.Contains(res.stdout, "ddup test") || !strings.Contains(res.stdout, "commands:") {
		t.Fatalf("unexpected human summary: %q", res.stdout)
	}
	if strings.Contains(res.stdout, "\x1b[") {
		t.Fatalf("human summary unexpectedly styled: %q", res.stdout)
	}
}

func TestRootTTYLaunchesTUIWithDeps(t *testing.T) {
	env := newTestEnv(t)
	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{
		fsEntry("custom-root", "Custom Root", registry.KindCleanup, "test", registry.RiskSafe, env.home+"/missing"),
	}
	writeConfig(t, cfgPath, cfg)

	var got TUIDeps
	called := false
	opts := env.opts()
	opts.IsTTY = func() bool { return true }
	opts.ConfigPath = cfgPath
	opts.TUIRunner = func(_ context.Context, deps TUIDeps) error {
		called = true
		got = deps
		return nil
	}
	res := runCLI(t, opts)
	if res.err != nil {
		t.Fatalf("root TTY: %v (stderr %s)", res.err, res.stderr)
	}
	if !called {
		t.Fatal("TUI runner was not called on interactive root")
	}
	if got.Config == nil || got.ConfigPath != cfgPath || !got.ConfigExists {
		t.Fatalf("unexpected TUI config deps: %+v", got)
	}
	if got.Engine == nil || got.Store == nil || got.Monitor == nil || got.Awake == nil {
		t.Fatalf("TUI deps missing core objects: %+v", got)
	}
	if got.StorePath != env.storePath {
		t.Fatalf("StorePath = %q, want %q", got.StorePath, env.storePath)
	}
	if got.HomeDir != env.home || got.TrashDir != env.trashDir {
		t.Fatalf("home/trash mismatch: %+v", got)
	}
	if got.Version != "test" || got.Now == nil || got.In == nil || got.Out == nil || got.Err == nil {
		t.Fatalf("TUI deps missing IO/version: %+v", got)
	}
	foundCustom := false
	for _, e := range got.Entries {
		if e.ID == "custom-root" {
			foundCustom = true
		}
	}
	if !foundCustom {
		t.Fatal("TUI deps entries missing custom entry")
	}
}

func TestRootTTYJSONDoesNotLaunchTUI(t *testing.T) {
	env := newTestEnv(t)
	called := false
	opts := env.opts("--json")
	opts.IsTTY = func() bool { return true }
	opts.TUIRunner = func(context.Context, TUIDeps) error {
		called = true
		return nil
	}
	res := runCLI(t, opts)
	if res.err != nil {
		t.Fatalf("root TTY --json: %v", res.err)
	}
	if called {
		t.Fatal("TUI runner must not be called when --json is set")
	}
	_ = parseJSON[rootSummaryOutput](t, res.stdout)
}

func TestRootTTYNilTUIRunnerFailsCleanly(t *testing.T) {
	env := newTestEnv(t)
	opts := env.opts()
	opts.IsTTY = func() bool { return true }
	res := runCLI(t, opts)
	if !errors.Is(res.err, ErrTUINotImplemented) {
		t.Fatalf("err = %v, want ErrTUINotImplemented", res.err)
	}
	if _, err := os.Stat(env.storePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("nil TUI runner should fail before creating state db, stat err=%v", err)
	}
}

func TestTUICommandNonTTYFails(t *testing.T) {
	env := newTestEnv(t)
	called := false
	opts := env.opts("tui")
	opts.IsTTY = func() bool { return false }
	opts.TUIRunner = func(context.Context, TUIDeps) error {
		called = true
		return nil
	}
	res := runCLI(t, opts)
	if !errors.Is(res.err, ErrTUINonInteractive) {
		t.Fatalf("err = %v, want ErrTUINonInteractive", res.err)
	}
	if called {
		t.Fatal("runner called in non-TTY tui")
	}
}

func TestTUICommandTTYLaunches(t *testing.T) {
	env := newTestEnv(t)
	called := false
	opts := env.opts("tui")
	opts.IsTTY = func() bool { return true }
	opts.TUIRunner = func(_ context.Context, deps TUIDeps) error {
		called = true
		if deps.Engine == nil || deps.Store == nil || deps.Config == nil {
			t.Error("tui command deps incomplete")
		}
		return nil
	}
	res := runCLI(t, opts)
	if res.err != nil {
		t.Fatalf("tui: %v", res.err)
	}
	if !called {
		t.Fatal("runner not called for tui")
	}
}

func TestTUICommandJSONReturnsJSONError(t *testing.T) {
	env := newTestEnv(t)
	called := false
	opts := env.opts("tui", "--json")
	opts.IsTTY = func() bool { return true }
	opts.TUIRunner = func(context.Context, TUIDeps) error {
		called = true
		return nil
	}
	res := runCLI(t, opts)
	if res.err == nil {
		t.Fatal("expected error for tui --json")
	}
	if called {
		t.Fatal("runner must not be called for tui --json")
	}
	envelope := parseJSON[map[string]string](t, res.stdout)
	if !strings.Contains(envelope["error"], "interactive") {
		t.Fatalf("unexpected JSON error envelope: %v", envelope)
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
