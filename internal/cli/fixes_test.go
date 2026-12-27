package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIJSONErrorContractOnReachableErrorPaths(t *testing.T) {
	env := newTestEnv(t)
	cases := []struct {
		name string
		args []string
	}{
		{"unknown flag with trailing json", []string{"scan", "--bogus", "--json"}},
		{"unknown flag before json", []string{"--json", "scan", "--bogus"}},
		{"tui unknown flag with json", []string{"tui", "--bogus", "--json"}},
		{"tui json", []string{"tui", "--json"}},
		{"tui json before command", []string{"--json", "tui"}},
		{"unknown command with json", []string{"nope", "--json"}},
		{"history invalid limit with json", []string{"history", "--limit", "0", "--json"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := runCLI(t, env.opts(tc.args...))
			if res.err == nil {
				t.Fatalf("expected error for args %v", tc.args)
			}
			envelope := parseJSON[map[string]string](t, res.stdout)
			if strings.TrimSpace(envelope["error"]) == "" {
				t.Fatalf("expected non-empty JSON error envelope, got %v", envelope)
			}
		})
	}
}

func TestJSONArgHelpersFallbackToOSArgs(t *testing.T) {
	orig := os.Args
	t.Cleanup(func() { os.Args = orig })
	os.Args = []string{"ddup", "scan", "--bogus", "--json"}

	got := resolveArgs(nil)
	if len(got) != 3 || got[0] != "scan" || got[1] != "--bogus" || got[2] != "--json" {
		t.Fatalf("resolveArgs(nil) = %v", got)
	}
	if !argsRequestJSON(got) {
		t.Fatalf("argsRequestJSON(%v) = false, want true", got)
	}
	explicit := resolveArgs([]string{"history"})
	if len(explicit) != 1 || explicit[0] != "history" {
		t.Fatalf("resolveArgs(explicit) = %v", explicit)
	}
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"--json"}, true},
		{[]string{"--json=true"}, true},
		{[]string{"--json=false"}, false},
		{[]string{"scan", "--json", "--json=false"}, false},
		{[]string{"scan", "--", "--json"}, false},
	} {
		if got := argsRequestJSON(tc.args); got != tc.want {
			t.Errorf("argsRequestJSON(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}

	// Full Execute with Options.Args == nil uses os.Args[1:] for both parsing
	// and JSON error pre-seeding, so an unknown flag still writes JSON stdout.
	home := t.TempDir()
	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	err := Execute(context.Background(), Options{
		Args:          nil,
		In:            strings.NewReader(""),
		Out:           out,
		Err:           errOut,
		HomeDir:       home,
		XDGConfigHome: filepath.Join(home, ".config"),
		StorePath:     filepath.Join(home, ".ddup", "state.db"),
		TrashDir:      filepath.Join(home, ".Trash"),
		Getenv:        func(string) string { return "" },
		IsTTY:         func() bool { return false },
		Version:       "test",
	})
	if err == nil {
		t.Fatal("expected unknown-flag error with nil Options.Args")
	}
	envelope := parseJSON[map[string]string](t, out.String())
	if !strings.Contains(envelope["error"], "unknown flag") {
		t.Fatalf("unexpected nil-args JSON error: %v", envelope)
	}
}

func TestMigrateRejectsSameFileSourceAndTarget(t *testing.T) {
	env := newTestEnv(t)
	legacy := filepath.Join(env.home, ".ddup.yml")
	writeFile(t, legacy, legacyFixture)
	before, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatal(err)
	}

	assertUntouched := func() {
		t.Helper()
		after, readErr := os.ReadFile(legacy)
		if readErr != nil {
			t.Fatalf("read legacy: %v", readErr)
		}
		if string(after) != string(before) {
			t.Fatal("legacy config source was modified")
		}
	}

	// Same path with --write --force must be rejected and leave the source
	// untouched.
	res := runCLI(t, env.opts("migrate", "--json", "--from", legacy, "--to", legacy, "--write", "--force"))
	if res.err == nil {
		t.Fatal("expected same-file migrate rejection")
	}
	if !strings.Contains(res.err.Error(), "same file") {
		t.Fatalf("same-file error = %v", res.err)
	}
	envelope := parseJSON[map[string]string](t, res.stdout)
	if !strings.Contains(envelope["error"], "same file") {
		t.Fatalf("same-file JSON error = %v", envelope)
	}
	assertUntouched()

	// A symlink alias pointing at the legacy source is the same file too.
	alias := filepath.Join(env.home, "alias.yaml")
	if err := os.Symlink(legacy, alias); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	res = runCLI(t, env.opts("migrate", "--json", "--from", legacy, "--to", alias, "--write", "--force"))
	if res.err == nil {
		t.Fatal("expected symlink-alias migrate rejection")
	}
	if !strings.Contains(res.err.Error(), "same file") {
		t.Fatalf("symlink-alias error = %v", res.err)
	}
	_ = parseJSON[map[string]string](t, res.stdout)
	assertUntouched()

	// Reversing source/target through the alias is also rejected.
	res = runCLI(t, env.opts("migrate", "--json", "--from", alias, "--to", legacy, "--write", "--force"))
	if res.err == nil {
		t.Fatal("expected reversed symlink-alias rejection")
	}
	if !strings.Contains(res.err.Error(), "same file") {
		t.Fatalf("reversed symlink-alias error = %v", res.err)
	}
	assertUntouched()

	// A symlinked parent directory resolves to the same target file too.
	linkedDir := filepath.Join(env.home, "linked-dir")
	if err := os.Symlink(env.home, linkedDir); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	viaLinkedDir := filepath.Join(linkedDir, ".ddup.yml")
	res = runCLI(t, env.opts("migrate", "--json", "--from", legacy, "--to", viaLinkedDir, "--write", "--force"))
	if res.err == nil {
		t.Fatal("expected symlinked-directory alias rejection")
	}
	if !strings.Contains(res.err.Error(), "same file") {
		t.Fatalf("symlinked-dir error = %v", res.err)
	}
	assertUntouched()
}

func TestWriteConfigTargetAtomicFailurePreservesExisting(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.yaml")
	original := []byte("version: 1\n# original config\n")
	if err := os.WriteFile(target, original, 0o600); err != nil {
		t.Fatal(err)
	}

	origRename := renameConfigFile
	origCreate := createConfigTempFile
	t.Cleanup(func() {
		renameConfigFile = origRename
		createConfigTempFile = origCreate
	})

	// Simulated rename failure must leave the existing config untouched and
	// clean up the temp file.
	renameConfigFile = func(string, string) error { return errors.New("simulated rename failure") }
	overwritten, err := writeConfigTarget(target, []byte("version: 1\n# replacement\n"), true)
	if err == nil {
		t.Fatal("expected simulated rename failure")
	}
	if overwritten {
		t.Fatal("failed write reported overwritten=true")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(original) {
		t.Fatalf("existing config changed on failure: %q", got)
	}
	assertNoConfigTempFiles(t, dir)

	// Simulated temp creation failure also preserves the existing config.
	createConfigTempFile = func(string) (*os.File, error) {
		return nil, errors.New("simulated temp create failure")
	}
	if _, err := writeConfigTarget(target, []byte("version: 1\n# replacement\n"), true); err == nil {
		t.Fatal("expected simulated temp-create failure")
	}
	got, _ = os.ReadFile(target)
	if string(got) != string(original) {
		t.Fatalf("existing config changed on temp failure: %q", got)
	}

	// Clean success replaces the file atomically with 0600 permissions.
	renameConfigFile = origRename
	createConfigTempFile = origCreate
	replacement := []byte("version: 1\n# replacement\n")
	overwritten, err = writeConfigTarget(target, replacement, true)
	if err != nil {
		t.Fatalf("atomic overwrite: %v", err)
	}
	if !overwritten {
		t.Fatal("overwrite did not report overwritten=true")
	}
	got, err = os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(replacement) {
		t.Fatalf("overwritten content = %q", got)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("config mode = %o, want 600", perm)
	}
	assertNoConfigTempFiles(t, dir)

	// Atomic creation of a new file and overwrite refusal without --force.
	fresh := filepath.Join(dir, "fresh.yaml")
	overwritten, err = writeConfigTarget(fresh, original, false)
	if err != nil {
		t.Fatalf("atomic create: %v", err)
	}
	if overwritten {
		t.Fatal("fresh create reported overwritten=true")
	}
	if _, err := writeConfigTarget(fresh, replacement, false); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist, got %v", err)
	}
	assertNoConfigTempFiles(t, dir)
}

func assertNoConfigTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".ddup-config-") {
			t.Fatalf("leftover temp config file: %s", e.Name())
		}
	}
}
