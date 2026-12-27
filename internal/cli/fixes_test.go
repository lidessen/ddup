package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
		{[]string{"scan", "--bogus", "--json=1"}, true},
		{[]string{"tui", "--bogus", "--json=TRUE"}, true},
		{[]string{"scan", "--json=0"}, false},
		{[]string{"scan", "--json=F"}, false},
		{[]string{"scan", "--json=t"}, true},
		{[]string{"scan", "--json=T"}, true},
		{[]string{"scan", "--json=True"}, true},
		{[]string{"scan", "--json=False"}, false},
		{[]string{"--json=0", "--json=1"}, true},
		{[]string{"--json=1", "--json=false"}, false},
		{[]string{"scan", "--json=notabool"}, false},
		{[]string{"scan", "--json=1", "--json=notabool"}, true},
		{[]string{"scan", "--json=1", "--", "--json=0"}, true},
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

func TestJSONBooleanFlagFormsMatchPflag(t *testing.T) {
	env := newTestEnv(t)

	// pflag parses boolean values with strconv.ParseBool, so 1/t/T/TRUE must
	// enable the JSON error envelope just like --json=true.
	for _, args := range [][]string{
		{"scan", "--bogus", "--json=1"},
		{"tui", "--bogus", "--json=TRUE"},
		{"scan", "--bogus", "--json=t"},
	} {
		res := runCLI(t, env.opts(args...))
		if res.err == nil {
			t.Fatalf("expected an error for %v", args)
		}
		envelope := parseJSON[map[string]string](t, res.stdout)
		if strings.TrimSpace(envelope["error"]) == "" {
			t.Fatalf("args %v: expected non-empty JSON error envelope, got %v", args, envelope)
		}
	}

	// --json=false disables JSON exactly like pflag, keeping flag errors human.
	res := runCLI(t, env.opts("scan", "--bogus", "--json=false"))
	if res.err == nil {
		t.Fatal("expected an error for --json=false")
	}
	if strings.TrimSpace(res.stdout) != "" {
		t.Fatalf("--json=false emitted stdout: %q", res.stdout)
	}
	if !strings.Contains(res.stderr, "Error:") || !strings.Contains(res.stderr, "unknown flag") {
		t.Fatalf("--json=false stderr = %q", res.stderr)
	}

	// The last --json occurrence before "--" wins, matching pflag.
	res = runCLI(t, env.opts("--json=0", "--json=1"))
	if res.err != nil {
		t.Fatalf("--json=0 --json=1: %v", res.err)
	}
	if out := parseJSON[rootSummaryOutput](t, res.stdout); out.Name != "ddup" {
		t.Fatalf("--json=0 --json=1 summary = %+v", out)
	}
	res = runCLI(t, env.opts("--json=1", "--json=false"))
	if res.err != nil {
		t.Fatalf("--json=1 --json=false: %v", res.err)
	}
	if strings.Contains(res.stdout, `"name"`) || !strings.Contains(res.stdout, "commands:") {
		t.Fatalf("--json=1 --json=false output = %q", res.stdout)
	}
}

func TestJSONPreScanSurvivesPartialFlagParse(t *testing.T) {
	env := newTestEnv(t)

	// Cobra applies --json=false to the bound variable before stopping at
	// --bogus, never reaching the trailing --json=TRUE. Because flag parsing
	// did not complete, the error handler must use the raw-argument pre-scan,
	// where the final --json=TRUE wins.
	res := runCLI(t, env.opts("scan", "--json=false", "--bogus", "--json=TRUE"))
	if res.err == nil {
		t.Fatal("expected an error for trailing --json=TRUE after --bogus")
	}
	envelope := parseJSON[map[string]string](t, res.stdout)
	if !strings.Contains(envelope["error"], "unknown flag") {
		t.Fatalf("unexpected JSON error envelope: %v", envelope)
	}

	// The reverse: an earlier --json=TRUE must not force JSON output when the
	// raw arguments end with --json=false before the parse failure.
	res = runCLI(t, env.opts("scan", "--json=TRUE", "--bogus", "--json=false"))
	if res.err == nil {
		t.Fatal("expected an error for trailing --json=false after --bogus")
	}
	if strings.TrimSpace(res.stdout) != "" {
		t.Fatalf("--json=TRUE --bogus --json=false emitted stdout: %q", res.stdout)
	}
	if !strings.Contains(res.stderr, "Error:") || !strings.Contains(res.stderr, "unknown flag") {
		t.Fatalf("human error stderr = %q", res.stderr)
	}
	if strings.Contains(res.stderr, `"error"`) {
		t.Fatalf("human error stderr unexpectedly contains JSON: %q", res.stderr)
	}
}

func TestWriteConfigTargetRejectsDanglingSymlinkWithoutForce(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.yaml")
	missing := filepath.Join(dir, "missing.yaml")
	if err := os.Symlink(missing, target); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	data := []byte("version: 1\n# new config\n")
	if _, err := writeConfigTarget(target, data, false); !errors.Is(err, os.ErrExist) {
		t.Fatalf("dangling symlink write error = %v, want os.ErrExist", err)
	}
	link, err := os.Readlink(target)
	if err != nil {
		t.Fatalf("dangling symlink was replaced or removed: %v", err)
	}
	if link != missing {
		t.Fatalf("symlink target = %q, want %q", link, missing)
	}
	if _, err := os.Lstat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dangling symlink target was created: %v", err)
	}
	assertNoConfigTempFiles(t, dir)
}

func TestWriteConfigTargetConcurrentNoForceAllowsSingleWinner(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.yaml")
	const writers = 16
	type result struct {
		data []byte
		err  error
	}
	start := make(chan struct{})
	results := make(chan result, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		data := []byte(fmt.Sprintf("version: 1\n# writer %02d\n", i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := writeConfigTarget(target, data, false)
			results <- result{data: data, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	var winner []byte
	exists := 0
	for r := range results {
		switch {
		case r.err == nil:
			if winner != nil {
				t.Fatalf("more than one writer succeeded: %q and %q", winner, r.data)
			}
			winner = r.data
		case errors.Is(r.err, os.ErrExist):
			exists++
		default:
			t.Fatalf("unexpected writer error: %v", r.err)
		}
	}
	if winner == nil {
		t.Fatal("no writer succeeded")
	}
	if exists != writers-1 {
		t.Fatalf("EEXIST writers = %d, want %d", exists, writers-1)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read winner: %v", err)
	}
	if string(got) != string(winner) {
		t.Fatalf("final content = %q, want winner %q", got, winner)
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
