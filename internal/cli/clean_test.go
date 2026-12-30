package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/store"
)

func TestCleanPreviewIsZeroMutation(t *testing.T) {
	env := newTestEnv(t)
	safeTarget := filepath.Join(env.home, "cache", "safe.bin")
	cautionTarget := filepath.Join(env.home, "cache", "caution.bin")
	writeFile(t, safeTarget, "1234567890")
	writeFile(t, cautionTarget, "12345")

	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{
		fsEntry("clean-safe", "Clean Safe", registry.KindCleanup, "clean-cat", registry.RiskSafe, safeTarget),
		fsEntry("clean-caution", "Clean Caution", registry.KindCleanup, "clean-cat", registry.RiskCaution, cautionTarget),
	}
	writeConfig(t, cfgPath, cfg)
	cfgBefore, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	res := runCLI(t, env.opts("clean", "--dry-run", "--json", "--config", cfgPath, "--category", "clean-cat"))
	if res.err != nil {
		t.Fatalf("clean --dry-run: %v (stderr %s)", res.err, res.stderr)
	}
	if strings.Contains(res.stdout, "\x1b[") {
		t.Fatalf("clean JSON contains ANSI escapes")
	}
	out := parseJSON[planOutput](t, res.stdout)
	if out.Mode != "clean" || !out.DryRun || out.Applied {
		t.Fatalf("unexpected preview flags: %+v", out)
	}
	if !out.TrashFirst || out.DeletionMode != "trash" {
		t.Fatalf("expected trash-first preview: %+v", out)
	}
	if out.Summary.TotalEntries != 2 || out.Summary.ExecutableEntries != 2 || out.Summary.ExecutableItems != 2 {
		t.Fatalf("unexpected summary: %+v", out.Summary)
	}
	if out.Summary.EstimatedBytes != 15 {
		t.Fatalf("estimated bytes = %d, want 15", out.Summary.EstimatedBytes)
	}
	byID := make(map[string]planEntryOutput)
	for _, e := range out.Entries {
		byID[e.ID] = e
	}
	safe := byID["clean-safe"]
	if !safe.Allowed || safe.RequiresConfirmation || !safe.Confirmed || safe.DeletionMode != "trash" {
		t.Fatalf("unexpected safe plan entry: %+v", safe)
	}
	caution := byID["clean-caution"]
	if !caution.Allowed || !caution.RequiresConfirmation || caution.Confirmed || caution.DeletionMode != "trash" {
		t.Fatalf("unexpected caution plan entry: %+v", caution)
	}

	// Zero mutation: both targets intact, no state db, config unchanged.
	for _, p := range []string{safeTarget, cautionTarget} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("preview mutated %s: %v", p, err)
		}
	}
	if _, err := os.Stat(env.storePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview must not create state db, stat err=%v", err)
	}
	cfgAfter, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(cfgBefore) != string(cfgAfter) {
		t.Fatal("preview modified config file")
	}
}

func TestCleanPreviewPermanentRiskAndHuman(t *testing.T) {
	env := newTestEnv(t)
	safeTarget := filepath.Join(env.home, "cache", "safe.bin")
	cautionTarget := filepath.Join(env.home, "cache", "caution.bin")
	writeFile(t, safeTarget, "safe")
	writeFile(t, cautionTarget, "caution")
	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{
		fsEntry("clean-safe", "Clean Safe", registry.KindCleanup, "clean-cat", registry.RiskSafe, safeTarget),
		fsEntry("clean-caution", "Clean Caution", registry.KindCleanup, "clean-cat", registry.RiskCaution, cautionTarget),
	}
	writeConfig(t, cfgPath, cfg)

	permanent := runCLI(t, env.opts("clean", "--dry-run", "--json", "--config", cfgPath, "--category", "clean-cat", "--permanent"))
	if permanent.err != nil {
		t.Fatalf("clean preview --permanent: %v", permanent.err)
	}
	permOut := parseJSON[planOutput](t, permanent.stdout)
	if permOut.TrashFirst || permOut.DeletionMode != "permanent" {
		t.Fatalf("--permanent did not disable Trash-first: %+v", permOut)
	}
	for _, e := range permOut.Entries {
		if e.DeletionMode != "permanent" {
			t.Fatalf("entry deletion mode = %q, want permanent", e.DeletionMode)
		}
	}
	if _, err := os.Stat(safeTarget); err != nil {
		t.Fatalf("--permanent preview mutated target: %v", err)
	}

	safeOnly := runCLI(t, env.opts("clean", "--dry-run", "--json", "--config", cfgPath, "--category", "clean-cat", "--risk", "safe"))
	if safeOnly.err != nil {
		t.Fatalf("clean --risk safe: %v", safeOnly.err)
	}
	safeOut := parseJSON[planOutput](t, safeOnly.stdout)
	if len(safeOut.Entries) != 1 || safeOut.Entries[0].ID != "clean-safe" {
		t.Fatalf("--risk safe entries: %+v", safeOut.Entries)
	}

	cautionMax := runCLI(t, env.opts("clean", "--dry-run", "--json", "--config", cfgPath, "--category", "clean-cat", "--risk", "caution"))
	if cautionMax.err != nil {
		t.Fatalf("clean --risk caution: %v", cautionMax.err)
	}
	cautionOut := parseJSON[planOutput](t, cautionMax.stdout)
	if len(cautionOut.Entries) != 2 {
		t.Fatalf("--risk caution should include safe+caution, got %d", len(cautionOut.Entries))
	}

	tooHigh := runCLI(t, env.opts("clean", "--dry-run", "--json", "--config", cfgPath, "--id", "clean-caution", "--risk", "safe"))
	if tooHigh.err == nil {
		t.Fatal("expected --id above --risk to fail")
	}
	tooHighEnv := parseJSON[map[string]string](t, tooHigh.stdout)
	if !strings.Contains(tooHighEnv["error"], "exceeds --risk") {
		t.Fatalf("unexpected error envelope: %v", tooHighEnv)
	}

	invalidRisk := runCLI(t, env.opts("clean", "--dry-run", "--json", "--config", cfgPath, "--risk", "bogus"))
	if invalidRisk.err == nil {
		t.Fatal("expected invalid --risk error")
	}
	_ = parseJSON[map[string]string](t, invalidRisk.stdout)

	human := runCLI(t, env.opts("clean", "--dry-run", "--config", cfgPath, "--category", "clean-cat"))
	if human.err != nil {
		t.Fatalf("clean human preview: %v", human.err)
	}
	for _, want := range []string{"Dry run preview", "clean-safe", "Run `ddup clean`"} {
		if !strings.Contains(human.stdout, want) {
			t.Errorf("human preview missing %q: %q", want, human.stdout)
		}
	}
}

func TestCleanApplyTrashFirstAuditAndHistory(t *testing.T) {
	env := newTestEnv(t)
	target := filepath.Join(env.home, "cache", "old.bin")
	writeFile(t, target, "0123456789abcdef")
	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{
		fsEntry("clean-safe", "Clean Safe", registry.KindCleanup, "clean-cat", registry.RiskSafe, target),
	}
	writeConfig(t, cfgPath, cfg)

	res := runCLI(t, env.opts("clean", "--json", "--config", cfgPath, "--id", "clean-safe"))
	if res.err != nil {
		t.Fatalf("clean direct: %v (stderr %s)", res.err, res.stderr)
	}
	out := parseJSON[mutationOutput](t, res.stdout)
	if out.Mode != "clean" || out.DryRun || !out.Applied {
		t.Fatalf("unexpected apply flags: %+v", out)
	}
	if !out.TrashFirst || out.DeletionMode != "trash" {
		t.Fatalf("expected trash-first apply: %+v", out)
	}
	if out.AuditRecords < 1 {
		t.Fatalf("audit records = %d, want >=1", out.AuditRecords)
	}
	if out.BytesReclaimed != 16 {
		t.Fatalf("bytes reclaimed = %d, want 16", out.BytesReclaimed)
	}
	if len(out.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(out.Entries))
	}
	e := out.Entries[0]
	if e.ID != "clean-safe" || e.Status != "executed" || e.DeletionMode != "trash" {
		t.Fatalf("unexpected execution entry: %+v", e)
	}
	if len(e.Results) != 1 {
		t.Fatalf("results = %d, want 1", len(e.Results))
	}
	r := e.Results[0]
	if r.Status != "ok" || r.Action != "trash" || r.BytesReclaimed != 16 {
		t.Fatalf("unexpected item result: %+v", r)
	}
	wantTrash := filepath.Join(env.trashDir, "old.bin")
	if r.TrashPath != wantTrash {
		t.Fatalf("trash path = %q, want %q", r.TrashPath, wantTrash)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source still exists after trash: %v", err)
	}
	data, err := os.ReadFile(wantTrash)
	if err != nil || string(data) != "0123456789abcdef" {
		t.Fatalf("trashed file missing or changed: err=%v data=%q", err, data)
	}
	if _, err := os.Stat(env.storePath); err != nil {
		t.Fatalf("state db missing after apply: %v", err)
	}

	hist := runCLI(t, env.opts("history", "--json", "--limit", "10"))
	if hist.err != nil {
		t.Fatalf("history after clean: %v (stderr %s)", hist.err, hist.stderr)
	}
	hout := parseJSON[historyOutput](t, hist.stdout)
	if hout.Count == 0 || len(hout.Records) == 0 {
		t.Fatalf("history returned no records: %+v", hout)
	}
	found := false
	for _, rec := range hout.Records {
		if rec.EntryID == "clean-safe" && rec.Kind == "cleanup" && rec.Status == "ok" && !rec.DryRun && rec.BytesReclaimed == 16 && rec.Action == "trash" {
			found = true
		}
	}
	if !found {
		t.Fatalf("history missing clean-safe audit record: %+v", hout.Records)
	}
}

func TestCleanApplyPermanentRemovesWithoutTrash(t *testing.T) {
	env := newTestEnv(t)
	target := filepath.Join(env.home, "cache", "perm.bin")
	writeFile(t, target, "permanent")
	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{
		fsEntry("clean-safe", "Clean Safe", registry.KindCleanup, "clean-cat", registry.RiskSafe, target),
	}
	writeConfig(t, cfgPath, cfg)

	res := runCLI(t, env.opts("clean", "--permanent", "--json", "--config", cfgPath, "--id", "clean-safe"))
	if res.err != nil {
		t.Fatalf("clean --permanent: %v (stderr %s)", res.err, res.stderr)
	}
	out := parseJSON[mutationOutput](t, res.stdout)
	if out.TrashFirst || out.DeletionMode != "permanent" || !out.Applied {
		t.Fatalf("unexpected permanent flags: %+v", out)
	}
	e := out.Entries[0]
	if e.Status != "executed" || e.DeletionMode != "permanent" {
		t.Fatalf("unexpected entry: %+v", e)
	}
	if len(e.Results) != 1 || e.Results[0].Action != "remove" || e.Results[0].Status != "ok" || e.Results[0].TrashPath != "" {
		t.Fatalf("unexpected permanent result: %+v", e.Results)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target still exists after permanent remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.trashDir, "perm.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("permanent remove should not create trash entry: %v", err)
	}
	hist := runCLI(t, env.opts("history", "--json"))
	if hist.err != nil {
		t.Fatalf("history: %v", hist.err)
	}
	hout := parseJSON[historyOutput](t, hist.stdout)
	if len(hout.Records) == 0 || hout.Records[0].Action != "remove" || hout.Records[0].DryRun {
		t.Fatalf("unexpected audit record for permanent remove: %+v", hout.Records)
	}
}

func TestCleanRiskPolicyEnforcement(t *testing.T) {
	env := newTestEnv(t)
	target := filepath.Join(env.home, "cache", "danger.bin")
	writeFile(t, target, "danger")
	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{
		fsEntry("clean-danger", "Clean Danger", registry.KindCleanup, "danger-cat", registry.RiskDestructive, target),
		fsEntry("clean-caution", "Clean Caution", registry.KindCleanup, "danger-cat", registry.RiskCaution, target+".caution"),
	}
	writeConfig(t, cfgPath, cfg)

	// Preview with default policy: destructive is blocked by policy.
	preview := runCLI(t, env.opts("clean", "--dry-run", "--json", "--config", cfgPath, "--id", "clean-danger"))
	if preview.err != nil {
		t.Fatalf("preview destructive: %v", preview.err)
	}
	pout := parseJSON[planOutput](t, preview.stdout)
	if len(pout.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(pout.Entries))
	}
	pe := pout.Entries[0]
	if pe.Allowed || !strings.Contains(pe.BlockedReason, "policy disallows destructive") {
		t.Fatalf("destructive entry should be policy-blocked: %+v", pe)
	}
	if len(pe.Items) != 1 || !pe.Items[0].Blocked || pe.Items[0].Executable {
		t.Fatalf("destructive items should be blocked: %+v", pe.Items)
	}

	// Execution with default policy: engine refuses to mutate.
	blocked := runCLI(t, env.opts("clean", "--json", "--config", cfgPath, "--id", "clean-danger"))
	if blocked.err != nil {
		t.Fatalf("blocked apply should report data, not error: %v", blocked.err)
	}
	bout := parseJSON[mutationOutput](t, blocked.stdout)
	if len(bout.Entries) != 1 || bout.Entries[0].Status != "blocked" || bout.BytesReclaimed != 0 {
		t.Fatalf("unexpected blocked execution: %+v", bout)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("policy-blocked entry mutated target: %v", err)
	}

	// Allow destructive in config: dry-run preview still needs explicit confirmation.
	cfg.Safety.AllowDestructive = true
	writeConfig(t, cfgPath, cfg)
	allowedPreview := runCLI(t, env.opts("clean", "--dry-run", "--json", "--config", cfgPath, "--id", "clean-danger"))
	if allowedPreview.err != nil {
		t.Fatalf("allowed preview: %v", allowedPreview.err)
	}
	apout := parseJSON[planOutput](t, allowedPreview.stdout)
	ape := apout.Entries[0]
	if ape.Allowed || !ape.RequiresConfirmation || !strings.Contains(ape.BlockedReason, "requires explicit confirmation") {
		t.Fatalf("destructive preview with --dry-run should require confirmation: %+v", ape)
	}

	// Direct execution confirms destructive when policy allows it.
	applied := runCLI(t, env.opts("clean", "--json", "--config", cfgPath, "--id", "clean-danger"))
	if applied.err != nil {
		t.Fatalf("allowed apply: %v (stderr %s)", applied.err, applied.stderr)
	}
	aout := parseJSON[mutationOutput](t, applied.stdout)
	if len(aout.Entries) != 1 || aout.Entries[0].Status != "executed" || aout.Entries[0].Results[0].Status != "ok" {
		t.Fatalf("destructive entry did not execute: %+v", aout)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target still exists after allowed destructive apply: %v", err)
	}

	// Caution entry executes when policy allows.
	cautionTarget := target + ".caution"
	writeFile(t, cautionTarget, "caution")
	caution := runCLI(t, env.opts("clean", "--json", "--config", cfgPath, "--id", "clean-caution"))
	if caution.err != nil {
		t.Fatalf("caution apply: %v", caution.err)
	}
	cout := parseJSON[mutationOutput](t, caution.stdout)
	if len(cout.Entries) != 1 || cout.Entries[0].Status != "executed" {
		t.Fatalf("caution entry did not execute: %+v", cout)
	}
	if _, err := os.Stat(cautionTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("caution target still exists: %v", err)
	}
}

func TestCleanApplyRespectsProcessLock(t *testing.T) {
	env := newTestEnv(t)
	target := filepath.Join(env.home, "cache", "locked.bin")
	writeFile(t, target, "locked")
	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{
		fsEntry("clean-safe", "Clean Safe", registry.KindCleanup, "clean-cat", registry.RiskSafe, target),
	}
	writeConfig(t, cfgPath, cfg)

	lockPath := store.LockPathForDB(env.storePath)
	lock, err := store.TryAcquireProcessLock(lockPath)
	if err != nil {
		t.Fatalf("acquire test lock: %v", err)
	}
	defer lock.Release()

	res := runCLI(t, env.opts("clean", "--json", "--config", cfgPath, "--id", "clean-safe"))
	if res.err == nil {
		t.Fatal("expected lock contention error")
	}
	if !errors.Is(res.err, store.ErrLockHeld) {
		t.Fatalf("err = %v, want store.ErrLockHeld", res.err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("lock contention mutated target: %v", err)
	}
}

func TestUpgradeDryRunInteractiveAndDirectExecution(t *testing.T) {
	env := newTestEnv(t)
	touchPath, err := exec.LookPath("touch")
	if err != nil {
		t.Skip("touch command not available")
	}
	marker := filepath.Join(env.home, "upgraded.marker")
	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{
		probeUpgradeEntry("up-test", "Up Test", "up-cat", registry.RiskCaution, touchPath, marker),
	}
	writeConfig(t, cfgPath, cfg)

	// --dry-run previews with zero mutation and never creates state.db.
	preview := runCLI(t, env.opts("upgrade", "--dry-run", "--json", "--config", cfgPath, "--category", "up-cat"))
	if preview.err != nil {
		t.Fatalf("upgrade --dry-run: %v (stderr %s)", preview.err, preview.stderr)
	}
	pout := parseJSON[planOutput](t, preview.stdout)
	if pout.Mode != "upgrade" || !pout.DryRun || pout.Applied {
		t.Fatalf("unexpected upgrade preview flags: %+v", pout)
	}
	if len(pout.Entries) != 1 || pout.Entries[0].ID != "up-test" {
		t.Fatalf("unexpected upgrade entries: %+v", pout.Entries)
	}
	pe := pout.Entries[0]
	if len(pe.Items) != 1 {
		t.Fatalf("upgrade items = %d, want 1", len(pe.Items))
	}
	if pe.Items[0].CurrentVersion != "1.0.0" || pe.Items[0].LatestVersion != "2.0.0" {
		t.Fatalf("preview missing current -> latest versions: %+v", pe.Items[0])
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("upgrade --dry-run ran the upgrade command: %v", err)
	}
	if _, err := os.Stat(env.storePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("upgrade --dry-run must not create state db, stat err=%v", err)
	}

	// Interactive TTY cancel leaves system and state.db untouched.
	cancelOpts := env.opts("upgrade", "--config", cfgPath, "--category", "up-cat")
	cancelOpts.IsTTY = func() bool { return true }
	selectorCalled := false
	cancelOpts.UpgradeSelector = func(_ context.Context, plan planOutput, _ bool, _ cliPalette) (upgradeSelection, error) {
		selectorCalled = true
		if len(plan.Entries) != 1 || plan.Entries[0].ID != "up-test" {
			t.Errorf("selector received unexpected plan: %+v", plan.Entries)
		}
		return upgradeSelection{Confirmed: false}, nil
	}
	cancelled := runCLI(t, cancelOpts)
	if cancelled.err != nil {
		t.Fatalf("upgrade interactive cancel: %v", cancelled.err)
	}
	if !selectorCalled {
		t.Fatal("interactive TTY upgrade did not invoke selector")
	}
	if !strings.Contains(cancelled.stdout, "Upgrade cancelled") {
		t.Fatalf("cancel output = %q", cancelled.stdout)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled interactive upgrade ran command: %v", err)
	}
	if _, err := os.Stat(env.storePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled interactive upgrade created state db: %v", err)
	}

	// Non-interactive `ddup upgrade` executes directly without needing --apply.
	applied := runCLI(t, env.opts("upgrade", "--json", "--config", cfgPath, "--category", "up-cat"))
	if applied.err != nil {
		t.Fatalf("upgrade direct: %v (stderr %s)", applied.err, applied.stderr)
	}
	aout := parseJSON[mutationOutput](t, applied.stdout)
	if aout.Mode != "upgrade" || aout.DryRun || !aout.Applied {
		t.Fatalf("unexpected upgrade apply flags: %+v", aout)
	}
	if len(aout.Entries) != 1 || aout.Entries[0].Status != "executed" {
		t.Fatalf("upgrade entry did not execute: %+v", aout.Entries)
	}
	if aout.AuditRecords < 1 {
		t.Fatalf("upgrade audit records = %d, want >=1", aout.AuditRecords)
	}
	if len(aout.Entries[0].Results) != 1 || aout.Entries[0].Results[0].Status != "ok" || aout.Entries[0].Results[0].Action != "run" {
		t.Fatalf("unexpected upgrade result: %+v", aout.Entries[0].Results)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("upgrade run command did not execute: %v", err)
	}
	hist := runCLI(t, env.opts("history", "--json"))
	if hist.err != nil {
		t.Fatalf("history: %v", hist.err)
	}
	hout := parseJSON[historyOutput](t, hist.stdout)
	if len(hout.Records) == 0 || hout.Records[0].Kind != "upgrade" {
		t.Fatalf("expected upgrade audit record, got %+v", hout.Records)
	}

	// TTY with --yes bypasses the interactive selector and executes directly.
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	yesOpts := env.opts("upgrade", "--yes", "--config", cfgPath, "--category", "up-cat")
	yesOpts.IsTTY = func() bool { return true }
	yesOpts.UpgradeSelector = func(context.Context, planOutput, bool, cliPalette) (upgradeSelection, error) {
		t.Fatal("selector must not be called when --yes is passed")
		return upgradeSelection{}, nil
	}
	yesRes := runCLI(t, yesOpts)
	if yesRes.err != nil {
		t.Fatalf("upgrade --yes: %v (stderr %s)", yesRes.err, yesRes.stderr)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("upgrade --yes did not execute: %v", err)
	}
}
