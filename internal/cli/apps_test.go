package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/apps"
)

func TestAppsListAndUninstallLocalBinTrashFirst(t *testing.T) {
	env := newTestEnv(t)
	binPath := filepath.Join(env.home, ".local", "bin", "sample-cli")
	writeFile(t, binPath, strings.Repeat("a", 8192))

	// List --kind cli --manager local-bin --json
	listRes := runCLI(t, env.opts("apps", "list", "--kind", "cli", "--manager", "local-bin", "--json"))
	if listRes.err != nil {
		t.Fatalf("apps list --json: %v (stderr %s)", listRes.err, listRes.stderr)
	}
	inv := parseJSON[apps.Inventory](t, listRes.stdout)
	if inv.TotalItems != 1 || inv.Items[0].ID != "cli:local/sample-cli" {
		t.Fatalf("unexpected inventory: %+v", inv)
	}

	// Human output check.
	humanList := runCLI(t, env.opts("apps", "--kind", "cli", "--manager", "local-bin"))
	if humanList.err != nil {
		t.Fatalf("apps human: %v", humanList.err)
	}
	for _, want := range []string{"Installed software", "cli:local/sample-cli", "local-bin"} {
		if !strings.Contains(humanList.stdout, want) {
			t.Errorf("apps human output missing %q:\n%s", want, humanList.stdout)
		}
	}

	// Uninstall --dry-run preview does not mutate file or create state.db.
	prevRes := runCLI(t, env.opts("uninstall", "--dry-run", "cli:local/sample-cli", "--json"))
	if prevRes.err != nil {
		t.Fatalf("uninstall preview: %v (stderr %s)", prevRes.err, prevRes.stderr)
	}
	plan := parseJSON[apps.UninstallPlan](t, prevRes.stdout)
	if !plan.DryRun || plan.AllowedItems != 1 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if _, err := os.Stat(binPath); err != nil {
		t.Fatalf("dry-run mutated binPath: %v", err)
	}

	// Execute Trash-first uninstall directly in non-TTY (no --apply needed).
	execRes := runCLI(t, env.opts("apps", "uninstall", "cli:local/sample-cli", "--json"))
	if execRes.err != nil {
		t.Fatalf("apps uninstall: %v (stderr %s)", execRes.err, execRes.stderr)
	}
	rep := parseJSON[apps.UninstallReport](t, execRes.stdout)
	if rep.DryRun || rep.AuditRecords != 1 || rep.Items[0].Status != "ok" {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if _, err := os.Stat(binPath); !os.IsNotExist(err) {
		t.Fatalf("binPath still exists after uninstall: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.trashDir, "sample-cli")); err != nil {
		t.Fatalf("sample-cli not moved to trash: %v", err)
	}
}

func TestAppsInvalidFlagsReturnJSONError(t *testing.T) {
	env := newTestEnv(t)
	res := runCLI(t, env.opts("apps", "list", "--kind", "bogus", "--json"))
	if res.err == nil {
		t.Fatal("expected error for invalid --kind")
	}
	envErr := parseJSON[map[string]string](t, res.stdout)
	if !strings.Contains(envErr["error"], "invalid --kind") {
		t.Fatalf("unexpected error envelope: %v", envErr)
	}
}
