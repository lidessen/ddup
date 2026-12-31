package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/registry"
)

func TestScanJSONFiltersAndReadOnly(t *testing.T) {
	env := newTestEnv(t)
	target := filepath.Join(env.home, "scan-cache", "old.bin")
	writeFile(t, target, "0123456789")

	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{
		fsEntry("scan-clean", "Scan Clean", registry.KindCleanup, "scan-cat", registry.RiskSafe, target),
		probeUpgradeEntry("scan-up", "Scan Upgrade", "scan-cat", registry.RiskCaution, "/bin/echo", "upgraded"),
	}
	writeConfig(t, cfgPath, cfg)

	res := runCLI(t, env.opts("scan", "--json", "--config", cfgPath, "--category", "scan-cat"))
	if res.err != nil {
		t.Fatalf("scan --json: %v (stderr %s)", res.err, res.stderr)
	}
	if strings.Contains(res.stdout, "\x1b[") {
		t.Fatalf("scan JSON contains ANSI escapes")
	}
	out := parseJSON[scanOutput](t, res.stdout)
	if out.TotalEntries != 2 || len(out.Entries) != 2 {
		t.Fatalf("total entries = %d, entries=%d, want 2", out.TotalEntries, len(out.Entries))
	}
	if out.OS == "" || out.StartedAt.IsZero() || out.FinishedAt.IsZero() {
		t.Fatalf("missing scan metadata: %+v", out)
	}
	if out.Degraded {
		t.Fatalf("healthy scan marked degraded: %+v", out.Diagnostics)
	}

	byID := make(map[string]scanEntryOutput, len(out.Entries))
	for _, e := range out.Entries {
		byID[e.ID] = e
	}
	clean := byID["scan-clean"]
	if clean.Kind != "cleanup" || clean.Category != "scan-cat" || clean.Risk != "safe" || clean.Status != "scanned" {
		t.Fatalf("unexpected cleanup entry: %+v", clean)
	}
	if len(clean.Items) != 1 || clean.Items[0].Target != target || clean.Items[0].Bytes != 10 {
		t.Fatalf("unexpected cleanup items: %+v", clean.Items)
	}
	up := byID["scan-up"]
	if up.Kind != "upgrade" || up.Status != "scanned" || len(up.Items) != 1 {
		t.Fatalf("unexpected upgrade entry: %+v", up)
	}
	if up.Items[0].CurrentVersion != "1.0.0" || up.Items[0].LatestVersion != "2.0.0" {
		t.Fatalf("upgrade versions missing: %+v", up.Items[0])
	}
	if up.Items[0].Reason != "update available" {
		t.Fatalf("upgrade reason = %q", up.Items[0].Reason)
	}

	// Strictly read-only: target untouched and no state database created.
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("scan mutated target: %v", err)
	}
	if _, err := os.Stat(env.storePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("scan must not create state db, stat err=%v", err)
	}

	// --cleanup / --upgrade filters.
	cleanRes := runCLI(t, env.opts("scan", "--json", "--config", cfgPath, "--category", "scan-cat", "--cleanup"))
	if cleanRes.err != nil {
		t.Fatalf("scan --cleanup: %v", cleanRes.err)
	}
	cleanOut := parseJSON[scanOutput](t, cleanRes.stdout)
	if len(cleanOut.Entries) != 1 || cleanOut.Entries[0].ID != "scan-clean" {
		t.Fatalf("--cleanup filter: %+v", cleanOut.Entries)
	}
	upRes := runCLI(t, env.opts("scan", "--json", "--config", cfgPath, "--category", "scan-cat", "--upgrade"))
	if upRes.err != nil {
		t.Fatalf("scan --upgrade: %v", upRes.err)
	}
	upOut := parseJSON[scanOutput](t, upRes.stdout)
	if len(upOut.Entries) != 1 || upOut.Entries[0].ID != "scan-up" {
		t.Fatalf("--upgrade filter: %+v", upOut.Entries)
	}

	// --id filter works across kinds and includes disabled false? (all enabled here).
	idRes := runCLI(t, env.opts("scan", "--json", "--config", cfgPath, "--id", "scan-up"))
	if idRes.err != nil {
		t.Fatalf("scan --id: %v", idRes.err)
	}
	idOut := parseJSON[scanOutput](t, idRes.stdout)
	if len(idOut.Entries) != 1 || idOut.Entries[0].ID != "scan-up" {
		t.Fatalf("--id filter: %+v", idOut.Entries)
	}

	// Mutual exclusion and unknown ids.
	both := runCLI(t, env.opts("scan", "--cleanup", "--upgrade", "--json", "--config", cfgPath))
	if both.err == nil {
		t.Fatal("expected error for --cleanup --upgrade")
	}
	unknown := runCLI(t, env.opts("scan", "--id", "does-not-exist", "--json", "--config", cfgPath))
	if unknown.err == nil {
		t.Fatal("expected error for unknown id")
	}
	if !errors.Is(unknown.err, engine.ErrUnknownEntry) {
		t.Fatalf("unknown id error = %v, want engine.ErrUnknownEntry", unknown.err)
	}
	envErr := parseJSON[map[string]string](t, unknown.stdout)
	if !strings.Contains(envErr["error"], "unknown entry") {
		t.Fatalf("unknown id JSON error: %v", envErr)
	}
}

func TestScanHumanOutput(t *testing.T) {
	env := newTestEnv(t)
	target := filepath.Join(env.home, "human", "temp.log")
	writeFile(t, target, "hello")
	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{
		fsEntry("human-entry", "Human Entry", registry.KindCleanup, "human-cat", registry.RiskSafe, target),
	}
	writeConfig(t, cfgPath, cfg)

	res := runCLI(t, env.opts("scan", "--config", cfgPath, "--category", "human-cat"))
	if res.err != nil {
		t.Fatalf("scan human: %v", res.err)
	}
	for _, want := range []string{"scan (", "human-entry", "Human Entry", target} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("scan human output missing %q: %q", want, res.stdout)
		}
	}
}

func TestScanHumanDiagnosticsIncludeTarget(t *testing.T) {
	out := scanOutput{
		OS:           "darwin",
		TotalEntries: 1,
		Entries: []scanEntryOutput{{
			ID:       "worktrees",
			Name:     "Worktrees",
			Kind:     string(registry.KindCleanup),
			Category: "dev-tools",
			Risk:     string(registry.RiskCaution),
			Status:   engine.ScanStatusScanned,
			Diagnostics: []diagnosticOutput{
				{Level: "warn", Code: "worktree_blocked", Target: "/code/repo-a", Message: "uncommitted changes"},
				{Level: "warn", Code: "worktree_blocked", Target: "/code/repo-b", Message: "uncommitted changes"},
			},
		}},
	}
	var buf bytes.Buffer
	writeScanHuman(&buf, out, false, false, newCLIPalette(false), "")
	text := buf.String()
	for _, target := range []string{"/code/repo-a", "/code/repo-b"} {
		if !strings.Contains(text, target) {
			t.Errorf("diagnostic output missing target %q:\n%s", target, text)
		}
	}
	if strings.Count(text, "worktree_blocked /code/repo-") != 2 {
		t.Errorf("expected two distinguishable worktree_blocked diagnostics:\n%s", text)
	}
}

func TestScanFDADiagnosticsSurfacedDegraded(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission diagnostics require a non-root user")
	}
	env := newTestEnv(t)
	root := filepath.Join(env.home, "fda-cache")
	writeFile(t, filepath.Join(root, "old.bin"), "data")
	secret := filepath.Join(root, "secret")
	if err := os.Mkdir(secret, 0o000); err != nil {
		t.Fatalf("mkdir secret: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(secret, 0o755) })

	entry := fsEntry("scan-fda", "Scan FDA", registry.KindCleanup, "fda-cat", registry.RiskSafe, root)
	entry.RequiresFDA = true
	entry.Primitive.FS.MaxDepth = 3
	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{entry}
	writeConfig(t, cfgPath, cfg)

	res := runCLI(t, env.opts("scan", "--json", "--config", cfgPath, "--id", "scan-fda"))
	if res.err != nil {
		t.Fatalf("scan fda: %v (stderr %s)", res.err, res.stderr)
	}
	out := parseJSON[scanOutput](t, res.stdout)
	if len(out.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(out.Entries))
	}
	e := out.Entries[0]
	if !e.RequiresFDA {
		t.Fatal("requires_fda not surfaced in scan JSON")
	}
	foundFDA := false
	for _, d := range e.Diagnostics {
		if d.Code == "fda_required" && d.Level == "degraded" && d.Message != "" {
			foundFDA = true
		}
	}
	if !foundFDA {
		t.Fatalf("expected fda_required degraded diagnostic, got %+v", e.Diagnostics)
	}
	if !out.Degraded {
		t.Fatalf("scan output should be degraded when FDA diagnostic is present")
	}
}
