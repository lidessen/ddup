package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/store"
)

func TestHistoryReadsTempSQLiteStore(t *testing.T) {
	env := newTestEnv(t)
	st, err := store.Open(env.storePath)
	if err != nil {
		t.Fatalf("open temp store: %v", err)
	}
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := st.RecordAudit(context.Background(), store.AuditRecord{
		EntryID: "entry-a", Kind: "cleanup", Action: "trash", Risk: "safe",
		Target: "/tmp/a", BytesReclaimed: 10, Status: "ok", CreatedAt: base,
	}); err != nil {
		t.Fatalf("record a: %v", err)
	}
	if _, err := st.RecordAudit(context.Background(), store.AuditRecord{
		EntryID: "entry-b", Kind: "upgrade", Action: "upgrade", Risk: "caution",
		Target: "pkg-b", Status: "ok", CreatedAt: base.Add(time.Minute),
	}); err != nil {
		t.Fatalf("record b: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	res := runCLI(t, env.opts("history", "--json", "--limit", "10"))
	if res.err != nil {
		t.Fatalf("history: %v (stderr %s)", res.err, res.stderr)
	}
	out := parseJSON[historyOutput](t, res.stdout)
	if out.StorePath != env.storePath || out.Limit != 10 || out.Count != 2 || len(out.Records) != 2 {
		t.Fatalf("unexpected history output: %+v", out)
	}
	if out.Records[0].EntryID != "entry-b" || out.Records[1].EntryID != "entry-a" {
		t.Fatalf("records not newest-first: %+v", out.Records)
	}
	if out.Records[1].BytesReclaimed != 10 || out.Records[1].Target != "/tmp/a" || out.Records[1].Kind != "cleanup" {
		t.Fatalf("unexpected record fields: %+v", out.Records[1])
	}

	limited := runCLI(t, env.opts("history", "--json", "--limit", "1"))
	if limited.err != nil {
		t.Fatalf("history limit 1: %v", limited.err)
	}
	lout := parseJSON[historyOutput](t, limited.stdout)
	if lout.Count != 1 || len(lout.Records) != 1 || lout.Records[0].EntryID != "entry-b" {
		t.Fatalf("unexpected limited history: %+v", lout)
	}

	human := runCLI(t, env.opts("history", "--limit", "10"))
	if human.err != nil {
		t.Fatalf("history human: %v", human.err)
	}
	for _, want := range []string{"entry-b", "entry-a", "upgrade"} {
		if !strings.Contains(human.stdout, want) {
			t.Errorf("human history missing %q: %q", want, human.stdout)
		}
	}

	invalid := runCLI(t, env.opts("history", "--json", "--limit", "0"))
	if invalid.err == nil {
		t.Fatal("expected --limit 0 error")
	}
	_ = parseJSON[map[string]string](t, invalid.stdout)
}

func TestHistoryMissingStoreIsEmptyAndReadOnly(t *testing.T) {
	env := newTestEnv(t)
	res := runCLI(t, env.opts("history", "--json"))
	if res.err != nil {
		t.Fatalf("history missing store: %v", res.err)
	}
	out := parseJSON[historyOutput](t, res.stdout)
	if out.Count != 0 || out.Records == nil || len(out.Records) != 0 {
		t.Fatalf("expected empty records slice: %+v", out)
	}
	if !strings.Contains(res.stdout, `"records":[]`) {
		t.Fatalf("records must encode as [] not null: %q", res.stdout)
	}
	if _, err := os.Stat(env.storePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("history must not create state db, stat err=%v", err)
	}
	human := runCLI(t, env.opts("history"))
	if human.err != nil {
		t.Fatalf("history human empty: %v", human.err)
	}
	if !strings.Contains(human.stdout, "history: 0 record(s)") {
		t.Fatalf("unexpected human empty history: %q", human.stdout)
	}
}

const legacyFixture = `# DDUP v1 configuration
tasks:
  - name: Disabled By Flag
    command: echo one
    disabled: true
    description: Explicitly disabled
  - name: Disabled By Drift
    command: echo two
    check_command: echo
    enabled: false
  - name: Explicit False Beats
    command: echo three
    disabled: false
    enabled: false
  - name: Default Enabled
    command: echo four
    check_command: tool
    description: No flags
`

func TestMigratePreviewIsReadOnly(t *testing.T) {
	env := newTestEnv(t)
	legacyPath := filepath.Join(env.home, ".ddup.yml")
	writeFile(t, legacyPath, legacyFixture)
	before, err := os.ReadFile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}

	res := runCLI(t, env.opts("migrate", "--json"))
	if res.err != nil {
		t.Fatalf("migrate preview: %v (stderr %s)", res.err, res.stderr)
	}
	out := parseJSON[migrateOutput](t, res.stdout)
	if out.From != legacyPath {
		t.Fatalf("from = %q, want %q", out.From, legacyPath)
	}
	if out.To != env.configPath() || out.Format != "yaml" {
		t.Fatalf("unexpected target: %+v", out)
	}
	if !out.DryRun || out.Written || out.Overwritten {
		t.Fatalf("preview flags wrong: %+v", out)
	}
	if out.TasksTotal != 4 || out.TasksEnabled != 2 || out.TasksDisabled != 2 {
		t.Fatalf("task counts wrong: %+v", out)
	}
	byName := make(map[string]migrateTaskOutput)
	for _, task := range out.Tasks {
		byName[task.Name] = task
	}
	if !byName["Disabled By Flag"].Disabled || byName["Disabled By Flag"].Enabled {
		t.Fatalf("disabled flag task wrong: %+v", byName["Disabled By Flag"])
	}
	if !byName["Disabled By Drift"].Disabled {
		t.Fatalf("enabled:false drift task wrong: %+v", byName["Disabled By Drift"])
	}
	if byName["Disabled By Drift"].EnabledFlag == nil || *byName["Disabled By Drift"].EnabledFlag {
		t.Fatalf("enabled flag not reported: %+v", byName["Disabled By Drift"])
	}
	if byName["Explicit False Beats"].Disabled {
		t.Fatalf("disabled:false should beat enabled:false: %+v", byName["Explicit False Beats"])
	}
	if byName["Explicit False Beats"].DisabledFlag == nil || *byName["Explicit False Beats"].DisabledFlag {
		t.Fatalf("disabled flag not reported: %+v", byName["Explicit False Beats"])
	}
	if byName["Default Enabled"].Disabled {
		t.Fatalf("default task should be enabled: %+v", byName["Default Enabled"])
	}
	if len(out.Warnings) == 0 || !strings.Contains(out.Warnings[0], "not imported") {
		t.Fatalf("expected migration warning: %+v", out.Warnings)
	}
	for _, want := range []string{"version: 1", "Legacy v1 task semantics", "Disabled By Flag", "command: echo one"} {
		if !strings.Contains(out.ConfigPreview, want) {
			t.Errorf("config preview missing %q:\n%s", want, out.ConfigPreview)
		}
	}
	if _, err := config.Parse([]byte(out.ConfigPreview), config.FormatYAML); err != nil {
		t.Fatalf("preview config does not parse: %v", err)
	}

	// Zero mutation preview: target absent, legacy unchanged.
	if _, err := os.Stat(out.To); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview created target config: %v", err)
	}
	after, err := os.ReadFile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("legacy config was modified by preview")
	}

	// Explicit ~ expansion for --from resolves against Options.HomeDir.
	tilde := runCLI(t, env.opts("migrate", "--json", "--from", "~/.ddup.yml"))
	if tilde.err != nil {
		t.Fatalf("migrate --from ~: %v", tilde.err)
	}
	tout := parseJSON[migrateOutput](t, tilde.stdout)
	if tout.From != legacyPath {
		t.Fatalf("--from ~ expanded to %q, want %q", tout.From, legacyPath)
	}

	human := runCLI(t, env.opts("migrate"))
	if human.err != nil {
		t.Fatalf("migrate human: %v", human.err)
	}
	for _, want := range []string{"Migration preview (dry run)", "Disabled By Flag", "Generated config preview"} {
		if !strings.Contains(human.stdout, want) {
			t.Errorf("human migrate missing %q", want)
		}
	}
}

func TestMigrateWriteFormatsOverwriteAndConflict(t *testing.T) {
	env := newTestEnv(t)
	legacyPath := filepath.Join(env.home, ".ddup.yml")
	writeFile(t, legacyPath, legacyFixture)
	legacyBefore, _ := os.ReadFile(legacyPath)

	target := filepath.Join(env.home, "migrated", "config.yaml")
	res := runCLI(t, env.opts("migrate", "--json", "--write", "--to", target))
	if res.err != nil {
		t.Fatalf("migrate write: %v (stderr %s)", res.err, res.stderr)
	}
	out := parseJSON[migrateOutput](t, res.stdout)
	if out.DryRun || !out.Written || out.Overwritten || out.TargetExisted {
		t.Fatalf("unexpected write output: %+v", out)
	}
	if out.To != target || out.Format != "yaml" {
		t.Fatalf("unexpected target/format: %+v", out)
	}
	if _, err := config.LoadFile(target); err != nil {
		t.Fatalf("written config does not parse: %v", err)
	}
	written, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# DDUP v2 user configuration generated by `ddup migrate`.", "Disabled By Drift", "version: 1"} {
		if !strings.Contains(string(written), want) {
			t.Errorf("written config missing %q", want)
		}
	}
	legacyAfter, _ := os.ReadFile(legacyPath)
	if string(legacyBefore) != string(legacyAfter) {
		t.Fatal("legacy file changed during --write")
	}

	// Refuse overwrite without --force.
	refuse := runCLI(t, env.opts("migrate", "--json", "--write", "--to", target))
	if refuse.err == nil {
		t.Fatal("expected overwrite refusal")
	}
	if !errors.Is(refuse.err, os.ErrExist) {
		t.Fatalf("err = %v, want os.ErrExist", refuse.err)
	}
	_ = parseJSON[map[string]string](t, refuse.stdout)
	still, _ := os.ReadFile(target)
	if string(still) != string(written) {
		t.Fatal("refused migrate changed target")
	}

	// --force overwrites and reports it.
	forced := runCLI(t, env.opts("migrate", "--json", "--write", "--force", "--to", target))
	if forced.err != nil {
		t.Fatalf("migrate --write --force: %v", forced.err)
	}
	fout := parseJSON[migrateOutput](t, forced.stdout)
	if !fout.Written || !fout.Overwritten || !fout.TargetExisted {
		t.Fatalf("unexpected forced write output: %+v", fout)
	}

	// TOML output with --format toml.
	tomlDir := filepath.Join(env.home, "toml-migrated")
	tomlTarget := filepath.Join(tomlDir, "config.toml")
	tomlRes := runCLI(t, env.opts("migrate", "--json", "--write", "--to", tomlTarget, "--format", "toml"))
	if tomlRes.err != nil {
		t.Fatalf("migrate toml: %v (stderr %s)", tomlRes.err, tomlRes.stderr)
	}
	tout := parseJSON[migrateOutput](t, tomlRes.stdout)
	if tout.Format != "toml" || !tout.Written {
		t.Fatalf("unexpected toml migrate output: %+v", tout)
	}
	if _, err := config.LoadFile(tomlTarget); err != nil {
		t.Fatalf("written toml config does not parse: %v", err)
	}

	// Multi-format conflict: config.yaml already exists in conflictDir, so
	// writing config.toml there must fail per C3.
	conflictDir := filepath.Join(env.home, "conflict-migrated")
	writeFile(t, filepath.Join(conflictDir, "config.yaml"), "version: 1\n")
	conflictTarget := filepath.Join(conflictDir, "config.toml")
	conflict := runCLI(t, env.opts("migrate", "--json", "--write", "--to", conflictTarget))
	if conflict.err == nil {
		t.Fatal("expected config conflict during migrate --write")
	}
	if !errors.Is(conflict.err, config.ErrConfigConflict) {
		t.Fatalf("err = %v, want config.ErrConfigConflict", conflict.err)
	}
	if _, err := os.Stat(conflictTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("conflict target must not be created: %v", err)
	}

	// Missing legacy file fails cleanly with a JSON error envelope.
	missing := runCLI(t, env.opts("migrate", "--json", "--from", filepath.Join(env.home, "missing.yml")))
	if missing.err == nil {
		t.Fatal("expected missing legacy error")
	}
	envErr := parseJSON[map[string]string](t, missing.stdout)
	if !strings.Contains(envErr["error"], "legacy config") {
		t.Fatalf("unexpected missing legacy envelope: %v", envErr)
	}

	// Invalid legacy file (missing command) is rejected by ParseLegacyConfig.
	badLegacy := filepath.Join(env.home, "bad-legacy.yml")
	writeFile(t, badLegacy, "tasks:\n  - name: No Command\n")
	if bad := runCLI(t, env.opts("migrate", "--json", "--from", badLegacy)); bad.err == nil {
		t.Fatal("expected invalid legacy config error")
	}
}
