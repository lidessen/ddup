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

func TestScanDisabledHintAndIncludeDisabled(t *testing.T) {
	env := newTestEnv(t)
	hitTarget := filepath.Join(env.home, "disabled-hit", "cache.bin")
	missTarget := filepath.Join(env.home, "disabled-miss", "cache.bin")
	enabledTarget := filepath.Join(env.home, "enabled", "cache.bin")
	writeFile(t, hitTarget, "0123456789")
	writeFile(t, enabledTarget, "0123456789")

	enabled := fsEntry("enabled-in-cat", "Enabled In Cat", registry.KindCleanup, "disabled-cat", registry.RiskSafe, enabledTarget)
	hit := fsEntry("disabled-hit", "Disabled Hit", registry.KindCleanup, "disabled-cat", registry.RiskCaution, hitTarget)
	hit.EnabledByDefault = false
	miss := fsEntry("disabled-miss", "Disabled Miss", registry.KindCleanup, "disabled-cat", registry.RiskCaution, missTarget)
	miss.EnabledByDefault = false

	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{enabled, hit, miss}
	writeConfig(t, cfgPath, cfg)

	// Default human scan keeps disabled entries out of the results but hints at
	// the default-off entry that actually holds reclaimable space.
	human := runCLI(t, env.opts("scan", "--config", cfgPath, "--category", "disabled-cat"))
	if human.err != nil {
		t.Fatalf("scan human: %v (stderr %s)", human.err, human.stderr)
	}
	for _, want := range []string{"disabled by default", "disabled-hit", "10 B", "--include-disabled"} {
		if !strings.Contains(human.stdout, want) {
			t.Errorf("default scan hint missing %q:\n%s", want, human.stdout)
		}
	}
	if strings.Contains(human.stdout, "disabled-miss") {
		t.Errorf("default scan hint listed absent disabled entry:\n%s", human.stdout)
	}
	if strings.Contains(human.stdout, "Disabled Hit") {
		t.Errorf("default scan rendered disabled entry as a result:\n%s", human.stdout)
	}

	// --include-disabled surfaces disabled entries as regular results and
	// suppresses the hint.
	inc := runCLI(t, env.opts("scan", "--config", cfgPath, "--category", "disabled-cat", "--include-disabled"))
	if inc.err != nil {
		t.Fatalf("scan --include-disabled: %v (stderr %s)", inc.err, inc.stderr)
	}
	for _, want := range []string{"disabled-hit", "Disabled Hit", hitTarget} {
		if !strings.Contains(inc.stdout, want) {
			t.Errorf("--include-disabled output missing %q:\n%s", want, inc.stdout)
		}
	}
	if strings.Contains(inc.stdout, "pass --include-disabled") {
		t.Errorf("--include-disabled still printed the hint:\n%s", inc.stdout)
	}

	// JSON default excludes disabled entries; --include-disabled includes them.
	defJSON := runCLI(t, env.opts("scan", "--json", "--config", cfgPath, "--category", "disabled-cat"))
	if defJSON.err != nil {
		t.Fatalf("scan --json: %v", defJSON.err)
	}
	defOut := parseJSON[scanOutput](t, defJSON.stdout)
	if len(defOut.Entries) != 1 || defOut.Entries[0].ID != "enabled-in-cat" {
		t.Fatalf("default JSON entries = %+v, want only enabled-in-cat", defOut.Entries)
	}
	if strings.Contains(defJSON.stdout, "disabled-hit") {
		t.Fatalf("default JSON leaked disabled entry: %s", defJSON.stdout)
	}

	incJSON := runCLI(t, env.opts("scan", "--json", "--config", cfgPath, "--category", "disabled-cat", "--include-disabled"))
	if incJSON.err != nil {
		t.Fatalf("scan --json --include-disabled: %v", incJSON.err)
	}
	incOut := parseJSON[scanOutput](t, incJSON.stdout)
	if len(incOut.Entries) != 3 {
		t.Fatalf("--include-disabled JSON entries = %d, want 3", len(incOut.Entries))
	}
	byID := make(map[string]scanEntryOutput, len(incOut.Entries))
	for _, e := range incOut.Entries {
		byID[e.ID] = e
	}
	gotHit, ok := byID["disabled-hit"]
	if !ok || gotHit.EnabledByDefault || gotHit.Status != engine.ScanStatusScanned || gotHit.TotalBytes != 10 {
		t.Fatalf("disabled-hit JSON = %+v (present=%v)", gotHit, ok)
	}
}
