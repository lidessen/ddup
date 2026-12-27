package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/store"
)

func TestBridgeScanPlanExecuteCleanup(t *testing.T) {
	home := t.TempDir()
	targetDir := filepath.Join(home, "work", "cache")
	writeTestFile(t, filepath.Join(targetDir, "a.bin"), 1024)
	writeTestFile(t, filepath.Join(targetDir, "b.bin"), 512)
	const wantBytes = 1536

	rec := &eventRecorder{}
	b := newTestBridge(t, BridgeOptions{
		HomeDir: home,
		Entries: []registry.Entry{fsCleanupEntry("test-safe", registry.RiskSafe, targetDir)},
		Emit:    rec.emit,
	})

	scan, err := b.Scan(ScanRequestDTO{EntryIDs: []string{"test-safe"}, Kind: "cleanup"})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !strings.HasPrefix(scan.ScanID, "scan-") {
		t.Fatalf("scanId = %q, want scan- prefix", scan.ScanID)
	}
	if scan.OS != "darwin" || scan.TotalItems != 1 || scan.TotalBytes != wantBytes {
		t.Fatalf("scan totals = os %q items %d bytes %d", scan.OS, scan.TotalItems, scan.TotalBytes)
	}
	if len(scan.Entries) != 1 {
		t.Fatalf("scan entries = %d, want 1", len(scan.Entries))
	}
	se := scan.Entries[0]
	if se.EntryID != "test-safe" || se.Status != "scanned" || se.Risk != "safe" || se.Kind != "cleanup" {
		t.Fatalf("scan entry = %+v", se)
	}
	if len(se.Items) != 1 || se.Items[0].Target != targetDir || se.Items[0].Bytes != wantBytes {
		t.Fatalf("scan items = %+v", se.Items)
	}

	// Scan progress streamed over ddup:progress.
	progress := progressOf(rec, scanProgressPhase)
	if len(progress) == 0 {
		t.Fatal("expected scan progress events")
	}
	if progress[0].Kind != "started" || progress[len(progress)-1].Kind != "completed" {
		t.Fatalf("scan progress kinds = %s..%s", progress[0].Kind, progress[len(progress)-1].Kind)
	}
	if progress[len(progress)-1].Message != "" {
		t.Fatalf("scan completed message = %q", progress[len(progress)-1].Message)
	}

	plan, err := b.Plan(PlanRequestDTO{ScanID: scan.ScanID})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if !strings.HasPrefix(plan.PlanID, "plan-") || plan.ScanID != scan.ScanID {
		t.Fatalf("plan ids = plan %q scan %q", plan.PlanID, plan.ScanID)
	}
	if plan.DryRun || len(plan.Entries) != 1 {
		t.Fatalf("plan = dryRun %v entries %d", plan.DryRun, len(plan.Entries))
	}
	pe := plan.Entries[0]
	if pe.EntryID != "test-safe" || pe.Risk != "safe" || pe.Decision != "allowed" || !pe.Allowed ||
		pe.RequiresConfirmation || pe.DeletionMode != "trash" {
		t.Fatalf("plan entry = %+v", pe)
	}
	if len(pe.Items) != 1 || !pe.Items[0].Executable || !pe.Items[0].Selected {
		t.Fatalf("plan items = %+v", pe.Items)
	}
	if plan.Summary.ExecutableEntries != 1 || plan.Summary.ExecutableItems != 1 ||
		plan.Summary.TotalItems != 1 || plan.Summary.EstimatedBytes != wantBytes {
		t.Fatalf("plan summary = %+v", plan.Summary)
	}

	exec, err := b.ExecuteCleanup(ExecuteRequestDTO{PlanID: plan.PlanID})
	if err != nil {
		t.Fatalf("ExecuteCleanup: %v", err)
	}
	if exec.PlanID != plan.PlanID || exec.ScanID != scan.ScanID || exec.Kind != "cleanup" || exec.DryRun {
		t.Fatalf("execute header = %+v", exec)
	}
	if exec.BytesReclaimed != wantBytes {
		t.Fatalf("BytesReclaimed = %d, want %d", exec.BytesReclaimed, wantBytes)
	}
	if exec.AuditRecords < 1 {
		t.Fatalf("AuditRecords = %d, want >= 1", exec.AuditRecords)
	}
	if len(exec.Entries) != 1 {
		t.Fatalf("execute entries = %d", len(exec.Entries))
	}
	xe := exec.Entries[0]
	if xe.EntryID != "test-safe" || xe.Kind != "cleanup" || xe.Risk != "safe" || xe.Status != "executed" {
		t.Fatalf("execute entry = %+v", xe)
	}
	if len(xe.Results) != 1 || xe.Results[0].Status != "ok" || xe.Results[0].BytesReclaimed != wantBytes ||
		xe.Results[0].TrashPath == "" || xe.Results[0].Action != primitives.ActionTrash {
		t.Fatalf("execute results = %+v", xe.Results)
	}
	if len(xe.Diagnostics) != 0 || len(exec.Problems) != 0 {
		t.Fatalf("unexpected diagnostics/problems: %+v %+v", xe.Diagnostics, exec.Problems)
	}
	if pathExists(targetDir) {
		t.Fatal("target directory still exists after cleanup")
	}
	trashPath := xe.Results[0].TrashPath
	if !pathExists(trashPath) {
		t.Fatalf("trash path %q does not exist", trashPath)
	}
	if !strings.HasPrefix(trashPath, filepath.Join(home, ".Trash")) {
		t.Fatalf("trash path %q is outside %s", trashPath, filepath.Join(home, ".Trash"))
	}

	execProgress := progressOf(rec, executeProgressPhase)
	if len(execProgress) == 0 {
		t.Fatal("expected execute progress events")
	}
	if execProgress[0].Kind != "started" || execProgress[len(execProgress)-1].Kind != "completed" {
		t.Fatalf("execute progress kinds = %s..%s", execProgress[0].Kind, execProgress[len(execProgress)-1].Kind)
	}

	hist, err := b.GetHistory(HistoryQueryDTO{Limit: 10})
	if err != nil {
		t.Fatalf("GetHistory: %v", err)
	}
	if len(hist.Records) == 0 {
		t.Fatal("expected audit records")
	}
	rec0 := hist.Records[0]
	if rec0.EntryID != "test-safe" || rec0.Kind != "cleanup" || rec0.Status != "ok" ||
		rec0.BytesReclaimed != wantBytes || rec0.DryRun || rec0.Action != primitives.ActionTrash {
		t.Fatalf("audit record = %+v", rec0)
	}
	if hist.Summary.CleanedBytes != wantBytes || hist.Total != len(hist.Records) || hist.Limit != 10 {
		t.Fatalf("history summary = %+v total=%d limit=%d", hist.Summary, hist.Total, hist.Limit)
	}

	// Plan with no explicit scan id reuses the latest stored scan.
	latestPlan, err := b.Plan(PlanRequestDTO{})
	if err != nil {
		t.Fatalf("Plan(latest): %v", err)
	}
	if latestPlan.ScanID != scan.ScanID || len(latestPlan.Entries) != 1 {
		t.Fatalf("latest plan = scan %q entries %d", latestPlan.ScanID, len(latestPlan.Entries))
	}
}

func progressOf(rec *eventRecorder, phase string) []ProgressEventDTO {
	var out []ProgressEventDTO
	for _, payload := range rec.payloads(EventProgress) {
		ev, ok := payload.(ProgressEventDTO)
		if ok && ev.Phase == phase {
			out = append(out, ev)
		}
	}
	return out
}

const (
	scanProgressPhase    = "scan"
	executeProgressPhase = "execute"
)

func TestBridgePlanAutoScanAndItemSelection(t *testing.T) {
	home := t.TempDir()
	fileA := writeTestFile(t, filepath.Join(home, "work", "a.tmp"), 100)
	fileB := writeTestFile(t, filepath.Join(home, "work", "b.tmp"), 200)

	rec := &eventRecorder{}
	b := newTestBridge(t, BridgeOptions{
		HomeDir: home,
		Entries: []registry.Entry{fsCleanupEntry("test-multi", registry.RiskSafe, fileA, fileB)},
		Emit:    rec.emit,
	})

	// No prior scan: Plan performs the scan automatically for EntryIDs/Kind.
	plan, err := b.Plan(PlanRequestDTO{EntryIDs: []string{"test-multi"}, Kind: "cleanup"})
	if err != nil {
		t.Fatalf("Plan auto-scan: %v", err)
	}
	if plan.ScanID == "" || plan.PlanID == "" {
		t.Fatalf("plan ids = scan %q plan %q", plan.ScanID, plan.PlanID)
	}
	if len(plan.Entries) != 1 || len(plan.Entries[0].Items) != 2 {
		t.Fatalf("auto plan entries = %+v", plan.Entries)
	}
	if len(progressOf(rec, scanProgressPhase)) == 0 {
		t.Fatal("auto-scan did not emit scan progress")
	}

	// Select only one item.
	var itemAID string
	for _, item := range plan.Entries[0].Items {
		if item.Item.Target == fileA {
			itemAID = item.Item.ID
		}
	}
	if itemAID == "" {
		t.Fatalf("no item for %s in %+v", fileA, plan.Entries[0].Items)
	}
	if _, err := b.Plan(PlanRequestDTO{
		ScanID:  plan.ScanID,
		ItemIDs: map[string][]string{"test-multi": {"does-not-exist"}},
	}); err == nil {
		t.Fatal("Plan accepted an unknown item id")
	}
	selected, err := b.Plan(PlanRequestDTO{
		ScanID:  plan.ScanID,
		ItemIDs: map[string][]string{"test-multi": {itemAID}},
	})
	if err != nil {
		t.Fatalf("Plan selection: %v", err)
	}
	if selected.Summary.TotalItems != 1 || selected.Summary.ExecutableItems != 1 || selected.Summary.EstimatedBytes != 100 {
		t.Fatalf("selected summary = %+v", selected.Summary)
	}
	exec, err := b.ExecuteCleanup(ExecuteRequestDTO{PlanID: selected.PlanID})
	if err != nil {
		t.Fatalf("ExecuteCleanup selected: %v", err)
	}
	if exec.BytesReclaimed != 100 {
		t.Fatalf("BytesReclaimed = %d, want 100", exec.BytesReclaimed)
	}
	if pathExists(fileA) {
		t.Fatal("selected file still exists")
	}
	if !pathExists(fileB) {
		t.Fatal("unselected file was removed")
	}
}

func TestBridgeDryRunAndConfirmationPolicy(t *testing.T) {
	home := t.TempDir()
	safeFile := writeTestFile(t, filepath.Join(home, "work", "safe.tmp"), 64)
	cautionFile := writeTestFile(t, filepath.Join(home, "work", "caution.tmp"), 64)
	destructiveFile := writeTestFile(t, filepath.Join(home, "work", "destructive.tmp"), 64)

	rec := &eventRecorder{}
	b := newTestBridge(t, BridgeOptions{
		HomeDir: home,
		Entries: []registry.Entry{
			fsCleanupEntry("test-safe", registry.RiskSafe, safeFile),
			fsCleanupEntry("test-caution", registry.RiskCaution, cautionFile),
			fsCleanupEntry("test-destructive", registry.RiskDestructive, destructiveFile),
		},
		Emit: rec.emit,
	})

	scan, err := b.Scan(ScanRequestDTO{Kind: "cleanup"})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(scan.Entries) != 3 {
		t.Fatalf("scan entries = %d, want 3", len(scan.Entries))
	}

	// Dry-run plan never mutates.
	plan, err := b.Plan(PlanRequestDTO{ScanID: scan.ScanID, DryRun: true})
	if err != nil {
		t.Fatalf("Plan dry-run: %v", err)
	}
	if !plan.DryRun {
		t.Fatal("plan.DryRun = false")
	}
	byID := map[string]PlanEntryDTO{}
	for _, pe := range plan.Entries {
		byID[pe.EntryID] = pe
	}
	if p := byID["test-safe"]; !p.Allowed || p.Decision != "allowed" || p.RequiresConfirmation {
		t.Fatalf("safe plan entry = %+v", p)
	}
	if p := byID["test-caution"]; !p.Allowed || !p.RequiresConfirmation || p.Confirmed || p.Decision != "confirm" {
		t.Fatalf("caution plan entry = %+v", p)
	}
	if p := byID["test-destructive"]; p.Allowed || p.Decision != "blocked" || !p.RequiresConfirmation ||
		!strings.Contains(p.BlockedReason, "allow_destructive") {
		t.Fatalf("destructive plan entry = %+v", p)
	}

	execDry, err := b.ExecuteCleanup(ExecuteRequestDTO{PlanID: plan.PlanID, DryRun: true})
	if err != nil {
		t.Fatalf("ExecuteCleanup dry-run: %v", err)
	}
	if !execDry.DryRun || execDry.BytesReclaimed != 0 {
		t.Fatalf("dry-run report = %+v", execDry)
	}
	for _, xe := range execDry.Entries {
		if xe.EntryID == "test-safe" && xe.Status != "dry_run" {
			t.Fatalf("safe dry-run status = %q", xe.Status)
		}
	}
	for _, path := range []string{safeFile, cautionFile, destructiveFile} {
		if !pathExists(path) {
			t.Fatalf("dry-run removed %s", path)
		}
	}

	// Caution requires explicit confirmation when enabled.
	cautionPlan, err := b.Plan(PlanRequestDTO{
		ScanID:                     scan.ScanID,
		EntryIDs:                   []string{"test-caution"},
		RequireCautionConfirmation: true,
	})
	if err != nil {
		t.Fatalf("Plan caution: %v", err)
	}
	if p := cautionPlan.Entries[0]; p.Allowed || p.Decision != "blocked" ||
		!strings.Contains(p.BlockedReason, "caution entry requires explicit confirmation") {
		t.Fatalf("caution require-confirm plan = %+v", p)
	}
	blocked, err := b.ExecuteCleanup(ExecuteRequestDTO{
		PlanID:                     cautionPlan.PlanID,
		RequireCautionConfirmation: true,
	})
	if err != nil {
		t.Fatalf("ExecuteCleanup blocked caution: %v", err)
	}
	if blocked.Entries[0].Status != "blocked" || !strings.Contains(blocked.Entries[0].Reason, "caution") {
		t.Fatalf("caution blocked execution = %+v", blocked.Entries[0])
	}
	if !pathExists(cautionFile) {
		t.Fatal("unconfirmed caution entry mutated the file")
	}
	confirmed, err := b.ExecuteCleanup(ExecuteRequestDTO{
		PlanID:                     cautionPlan.PlanID,
		RequireCautionConfirmation: true,
		ConfirmCaution:             true,
	})
	if err != nil {
		t.Fatalf("ExecuteCleanup confirmed caution: %v", err)
	}
	if confirmed.Entries[0].Status != "executed" || confirmed.BytesReclaimed != 64 {
		t.Fatalf("caution confirmed execution = %+v", confirmed.Entries[0])
	}
	if pathExists(cautionFile) {
		t.Fatal("confirmed caution file still exists")
	}

	// Destructive stays blocked by policy even with confirmation.
	destrPlan, err := b.Plan(PlanRequestDTO{
		ScanID:             scan.ScanID,
		EntryIDs:           []string{"test-destructive"},
		ConfirmDestructive: true,
	})
	if err != nil {
		t.Fatalf("Plan destructive: %v", err)
	}
	if destrPlan.Entries[0].Allowed {
		t.Fatalf("destructive allowed without allow_destructive: %+v", destrPlan.Entries[0])
	}
	stillBlocked, err := b.ExecuteCleanup(ExecuteRequestDTO{
		PlanID:             destrPlan.PlanID,
		ConfirmDestructive: true,
	})
	if err != nil {
		t.Fatalf("ExecuteCleanup destructive blocked: %v", err)
	}
	if stillBlocked.Entries[0].Status != "blocked" || !strings.Contains(stillBlocked.Entries[0].Reason, "allow_destructive") {
		t.Fatalf("destructive execution = %+v", stillBlocked.Entries[0])
	}
	if !pathExists(destructiveFile) {
		t.Fatal("policy-blocked destructive entry mutated the file")
	}

	// Enabling allow_destructive through validated config reloads the
	// engine policy and PathGuard; confirmation is still required.
	save, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{
		Safety: &SafetyConfigDTO{
			TrashFirst:          true,
			AllowDestructive:    true,
			MaxConcurrency:      4,
			ExtraProtectedPaths: []string{},
		},
	})
	if err != nil || !save.Valid || !save.Saved {
		t.Fatalf("ValidateAndSaveConfig: res=%+v err=%v", save, err)
	}
	rescan, err := b.Scan(ScanRequestDTO{EntryIDs: []string{"test-destructive"}, Kind: "cleanup"})
	if err != nil {
		t.Fatalf("Scan destructive after config reload: %v", err)
	}
	destrPlan2, err := b.Plan(PlanRequestDTO{
		ScanID:             rescan.ScanID,
		EntryIDs:           []string{"test-destructive"},
		ConfirmDestructive: true,
	})
	if err != nil {
		t.Fatalf("Plan destructive after allow: %v", err)
	}
	if p := destrPlan2.Entries[0]; !p.Allowed || p.Decision != "allowed" || !p.RequiresConfirmation || !p.Confirmed {
		t.Fatalf("destructive plan after allow = %+v", p)
	}
	executed, err := b.ExecuteCleanup(ExecuteRequestDTO{
		PlanID:             destrPlan2.PlanID,
		ConfirmDestructive: true,
	})
	if err != nil {
		t.Fatalf("ExecuteCleanup destructive confirmed: %v", err)
	}
	if executed.Entries[0].Status != "executed" || executed.BytesReclaimed != 64 {
		t.Fatalf("destructive confirmed execution = %+v", executed.Entries[0])
	}
	if pathExists(destructiveFile) {
		t.Fatal("confirmed destructive file still exists")
	}
}

func TestBridgeExtraProtectedPathsAddProtection(t *testing.T) {
	home := t.TempDir()
	protectedDir := filepath.Join(home, "work", "keep-me")
	protectedFile := writeTestFile(t, filepath.Join(protectedDir, "data.bin"), 32)

	b := newTestBridge(t, BridgeOptions{
		HomeDir: home,
		Entries: []registry.Entry{fsCleanupEntry("test-protected", registry.RiskSafe, protectedDir)},
	})
	if _, err := b.GetRegistry(); err != nil {
		t.Fatalf("GetRegistry: %v", err)
	}
	if _, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{
		Safety: &SafetyConfigDTO{
			TrashFirst:          true,
			AllowDestructive:    false,
			MaxConcurrency:      4,
			ExtraProtectedPaths: []string{protectedDir},
		},
	}); err != nil {
		t.Fatalf("ValidateAndSaveConfig: %v", err)
	}
	scan, err := b.Scan(ScanRequestDTO{EntryIDs: []string{"test-protected"}})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(scan.Entries) != 1 {
		t.Fatalf("scan entries = %d", len(scan.Entries))
	}
	se := scan.Entries[0]
	if len(se.Items) != 0 {
		t.Fatalf("protected path produced items: %+v", se.Items)
	}
	foundProtected := false
	for _, d := range se.Diagnostics {
		if d.Code == primitives.CodePathProtected && d.Target == protectedDir {
			foundProtected = true
		}
	}
	if !foundProtected {
		t.Fatalf("expected path_protected diagnostic, got %+v", se.Diagnostics)
	}
	if !pathExists(protectedFile) {
		t.Fatal("protected file was removed")
	}
}

func TestBridgeExecuteUpgrade(t *testing.T) {
	home := t.TempDir()
	cleanupFile := writeTestFile(t, filepath.Join(home, "work", "cleanup.tmp"), 128)

	runner := &fakeExecRunner{}
	runner.run = func(_ context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
		if cmd.Name != "testtool" {
			return primitives.ExecOutput{}, fmt.Errorf("unexpected command %q", cmd.Name)
		}
		args := strings.Join(cmd.Args, " ")
		switch {
		case args == "outdated":
			return primitives.ExecOutput{Stdout: []byte(`{"packages":[
				{"name":"alpha","current":"1.0.0","latest":"2.0.0"},
				{"name":"beta","current":"0.9.0","latest":"1.0.0"}
			]}`)}, nil
		case strings.HasPrefix(args, "upgrade "):
			name := cmd.Args[1]
			return primitives.ExecOutput{Stdout: []byte("upgraded " + name + "\n")}, nil
		default:
			return primitives.ExecOutput{}, fmt.Errorf("unexpected args %q", args)
		}
	}

	rec := &eventRecorder{}
	b := newTestBridge(t, BridgeOptions{
		HomeDir: home,
		Entries: []registry.Entry{
			cmdUpgradeEntry("test-upgrade"),
			fsCleanupEntry("test-cleanup", registry.RiskSafe, cleanupFile),
		},
		ExecRunner: runner,
		Emit:       rec.emit,
	})

	scan, err := b.Scan(ScanRequestDTO{Kind: "upgrade"})
	if err != nil {
		t.Fatalf("Scan upgrade: %v", err)
	}
	if len(scan.Entries) != 1 {
		t.Fatalf("upgrade scan entries = %d, want 1", len(scan.Entries))
	}
	se := scan.Entries[0]
	if se.EntryID != "test-upgrade" || se.Kind != "upgrade" || se.Status != "scanned" || len(se.Items) != 2 {
		t.Fatalf("upgrade scan entry = %+v", se)
	}
	versions := map[string]ItemDTO{}
	for _, it := range se.Items {
		versions[it.ID] = it
	}
	if a := versions["alpha"]; a.CurrentVersion != "1.0.0" || a.LatestVersion != "2.0.0" {
		t.Fatalf("alpha item = %+v", a)
	}
	if beta := versions["beta"]; beta.CurrentVersion != "0.9.0" || beta.LatestVersion != "1.0.0" {
		t.Fatalf("beta item = %+v", beta)
	}

	plan, err := b.Plan(PlanRequestDTO{ScanID: scan.ScanID, EntryIDs: []string{"test-upgrade"}})
	if err != nil {
		t.Fatalf("Plan upgrade: %v", err)
	}
	if len(plan.Entries) != 1 || plan.Entries[0].Kind != "upgrade" || len(plan.Entries[0].Items) != 2 {
		t.Fatalf("upgrade plan = %+v", plan.Entries)
	}

	report, err := b.ExecuteUpgrade(ExecuteRequestDTO{PlanID: plan.PlanID})
	if err != nil {
		t.Fatalf("ExecuteUpgrade: %v", err)
	}
	if report.Kind != "upgrade" || report.DryRun || report.PlanID != plan.PlanID || report.ScanID != scan.ScanID {
		t.Fatalf("upgrade report header = %+v", report)
	}
	if report.AuditRecords < 2 {
		t.Fatalf("AuditRecords = %d, want >= 2", report.AuditRecords)
	}
	if len(report.Entries) != 1 {
		t.Fatalf("upgrade report entries = %d", len(report.Entries))
	}
	xe := report.Entries[0]
	if xe.EntryID != "test-upgrade" || xe.Kind != "upgrade" || xe.Status != "executed" {
		t.Fatalf("upgrade execute entry = %+v", xe)
	}
	if len(xe.Results) != 2 {
		t.Fatalf("upgrade results = %+v", xe.Results)
	}
	for _, r := range xe.Results {
		if r.Status != "ok" || r.Action != primitives.ActionRun || r.Error != "" {
			t.Fatalf("upgrade item result = %+v", r)
		}
		if !strings.Contains(r.Output, "upgraded "+r.Item.Title) && !strings.Contains(r.Output, "upgraded ") {
			t.Fatalf("upgrade output = %q", r.Output)
		}
	}
	if len(progressOf(rec, executeProgressPhase)) == 0 {
		t.Fatal("upgrade execution did not emit progress")
	}
	calls := runner.snapshotCalls()
	if len(calls) < 3 {
		t.Fatalf("runner calls = %+v, want probe + 2 upgrades", calls)
	}

	// Cleanup and upgrade execution are restricted to their entry kind.
	cleanupScan, err := b.Scan(ScanRequestDTO{EntryIDs: []string{"test-cleanup"}, Kind: "cleanup"})
	if err != nil {
		t.Fatalf("Scan cleanup: %v", err)
	}
	cleanupPlan, err := b.Plan(PlanRequestDTO{ScanID: cleanupScan.ScanID, EntryIDs: []string{"test-cleanup"}})
	if err != nil {
		t.Fatalf("Plan cleanup: %v", err)
	}
	if _, err := b.ExecuteUpgrade(ExecuteRequestDTO{PlanID: cleanupPlan.PlanID}); err == nil ||
		!strings.Contains(err.Error(), "only executes upgrade entries") {
		t.Fatalf("ExecuteUpgrade on cleanup plan error = %v", err)
	}
	if !pathExists(cleanupFile) {
		t.Fatal("cleanup file changed after rejected ExecuteUpgrade")
	}
	if _, err := b.ExecuteCleanup(ExecuteRequestDTO{PlanID: plan.PlanID}); err == nil ||
		!strings.Contains(err.Error(), "only executes cleanup entries") {
		t.Fatalf("ExecuteCleanup on upgrade plan error = %v", err)
	}

	// Unknown ids are explicit errors.
	if _, err := b.Plan(PlanRequestDTO{ScanID: "scan-missing"}); err == nil {
		t.Fatal("Plan accepted unknown scan id")
	}
	if _, err := b.ExecuteCleanup(ExecuteRequestDTO{PlanID: "plan-missing"}); err == nil {
		t.Fatal("ExecuteCleanup accepted unknown plan id")
	}
	if _, err := b.ExecuteUpgrade(ExecuteRequestDTO{ScanID: "scan-missing"}); err == nil {
		t.Fatal("ExecuteUpgrade accepted unknown scan id")
	}
	if _, err := b.Plan(PlanRequestDTO{EntryIDs: []string{"nope"}, Kind: "cleanup"}); err == nil {
		t.Fatal("Plan accepted unknown entry id")
	}

	// A mixed scan auto-planned by ExecuteUpgrade only plans upgrade entries.
	mixed, err := b.Scan(ScanRequestDTO{})
	if err != nil {
		t.Fatalf("Scan mixed: %v", err)
	}
	if len(mixed.Entries) != 2 {
		t.Fatalf("mixed scan entries = %d, want 2", len(mixed.Entries))
	}
	dryUpgrade, err := b.ExecuteUpgrade(ExecuteRequestDTO{DryRun: true})
	if err != nil {
		t.Fatalf("ExecuteUpgrade dry-run from mixed scan: %v", err)
	}
	if !dryUpgrade.DryRun || len(dryUpgrade.Entries) != 1 || dryUpgrade.Entries[0].EntryID != "test-upgrade" {
		t.Fatalf("mixed dry upgrade = %+v", dryUpgrade)
	}
	if dryUpgrade.Entries[0].Status != "dry_run" {
		t.Fatalf("mixed dry upgrade status = %q", dryUpgrade.Entries[0].Status)
	}
	if !pathExists(cleanupFile) {
		t.Fatal("mixed ExecuteUpgrade touched cleanup entry")
	}
}

func TestBridgeCloseWaitsForInFlightExecutionAudit(t *testing.T) {
	home := t.TempDir()
	storePath := filepath.Join(home, "state.db")
	upgradeStarted := make(chan struct{})
	releaseUpgrade := make(chan struct{})
	var startedOnce sync.Once
	runner := &fakeExecRunner{}
	runner.run = func(_ context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
		if strings.Join(cmd.Args, " ") == "outdated" {
			return primitives.ExecOutput{Stdout: []byte(`{"packages":[{"name":"alpha","current":"1","latest":"2"}]}`)}, nil
		}
		startedOnce.Do(func() { close(upgradeStarted) })
		<-releaseUpgrade
		return primitives.ExecOutput{Stdout: []byte("upgraded alpha\n")}, nil
	}
	b := newTestBridge(t, BridgeOptions{
		HomeDir:    home,
		StorePath:  storePath,
		Entries:    []registry.Entry{cmdUpgradeEntry("test-upgrade")},
		ExecRunner: runner,
	})
	scan, err := b.Scan(ScanRequestDTO{Kind: "upgrade"})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	plan, err := b.Plan(PlanRequestDTO{ScanID: scan.ScanID})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	type execResult struct {
		report ExecuteReportDTO
		err    error
	}
	resultCh := make(chan execResult, 1)
	go func() {
		report, err := b.ExecuteUpgrade(ExecuteRequestDTO{PlanID: plan.PlanID})
		resultCh <- execResult{report: report, err: err}
	}()
	select {
	case <-upgradeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("upgrade execution did not start")
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- b.close() }()
	select {
	case err := <-closeDone:
		t.Fatalf("Bridge.close returned while execution was in flight (err=%v)", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(releaseUpgrade)
	var res execResult
	select {
	case res = <-resultCh:
	case <-time.After(5 * time.Second):
		t.Fatal("execution did not finish after release")
	}
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Bridge.close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Bridge.close did not return after execution finished")
	}
	if res.report.AuditRecords < 1 {
		t.Fatalf("AuditRecords = %d, want >= 1 (err=%v)", res.report.AuditRecords, res.err)
	}

	// Reopen the store to prove the audit record was persisted before SQLite
	// was closed.
	st, err := store.Open(storePath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer func() { _ = st.Close() }()
	records, err := st.QueryAudit(context.Background(), store.AuditFilter{EntryID: "test-upgrade", Limit: 100})
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}
	if len(records) == 0 {
		t.Fatal("no audit record persisted before the store closed")
	}

	// New executions are rejected once shutdown has started.
	if _, err := b.ExecuteCleanup(ExecuteRequestDTO{}); err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("ExecuteCleanup after close error = %v", err)
	}
	if _, err := b.ExecuteUpgrade(ExecuteRequestDTO{}); err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("ExecuteUpgrade after close error = %v", err)
	}
}

func TestBridgeScanCacheOptIn(t *testing.T) {
	home := t.TempDir()
	file := writeTestFile(t, filepath.Join(home, "work", "cache.tmp"), 16)
	b := newTestBridge(t, BridgeOptions{
		HomeDir: home,
		Entries: []registry.Entry{fsCleanupEntry("test-cache", registry.RiskSafe, file)},
	})
	first, err := b.Scan(ScanRequestDTO{EntryIDs: []string{"test-cache"}, UseCache: true})
	if err != nil {
		t.Fatalf("first Scan: %v", err)
	}
	if first.Entries[0].Cached {
		t.Fatal("first cached scan reported cached=true")
	}
	second, err := b.Scan(ScanRequestDTO{EntryIDs: []string{"test-cache"}, UseCache: true})
	if err != nil {
		t.Fatalf("second Scan: %v", err)
	}
	if !second.Entries[0].Cached {
		t.Fatal("second cached scan reported cached=false")
	}
	third, err := b.Scan(ScanRequestDTO{EntryIDs: []string{"test-cache"}, UseCache: true, BypassCache: true})
	if err != nil {
		t.Fatalf("bypass Scan: %v", err)
	}
	if third.Entries[0].Cached {
		t.Fatal("bypass scan reported cached=true")
	}
	// Default scans do not use the store cache.
	fourth, err := b.Scan(ScanRequestDTO{EntryIDs: []string{"test-cache"}})
	if err != nil {
		t.Fatalf("default Scan: %v", err)
	}
	if fourth.Entries[0].Cached {
		t.Fatal("default scan reported cached=true")
	}
}

func TestBridgeExecuteUpgradeCommandFailure(t *testing.T) {
	home := t.TempDir()
	runner := &fakeExecRunner{}
	runner.run = func(_ context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
		if strings.Join(cmd.Args, " ") == "outdated" {
			return primitives.ExecOutput{Stdout: []byte(`{"packages":[{"name":"alpha","current":"1","latest":"2"}]}`)}, nil
		}
		return primitives.ExecOutput{Stderr: []byte("permission denied")}, &primitives.ExitError{Code: 1, Stderr: []byte("permission denied")}
	}
	b := newTestBridge(t, BridgeOptions{
		HomeDir:    home,
		Entries:    []registry.Entry{cmdUpgradeEntry("test-upgrade")},
		ExecRunner: runner,
	})
	report, err := b.ExecuteUpgrade(ExecuteRequestDTO{
		EntryIDs:       []string{"test-upgrade"},
		ConfirmCaution: false,
	})
	if err != nil {
		t.Fatalf("ExecuteUpgrade: %v", err)
	}
	if len(report.Entries) != 1 || report.Entries[0].Status != "executed" {
		t.Fatalf("report = %+v", report.Entries)
	}
	results := report.Entries[0].Results
	if len(results) != 1 || results[0].Status != primitives.StatusFailed || results[0].Error == "" {
		t.Fatalf("failed command result = %+v", results)
	}
	// The failed upgrade is still audited.
	hist, err := b.GetHistory(HistoryQueryDTO{})
	if err != nil {
		t.Fatalf("GetHistory: %v", err)
	}
	if len(hist.Records) == 0 || hist.Records[0].Status != primitives.StatusFailed {
		t.Fatalf("failed audit record = %+v", hist.Records)
	}
	if _, statErr := os.Stat(filepath.Join(home, ".Trash")); !os.IsNotExist(statErr) {
		t.Fatalf("upgrade unexpectedly created a trash dir: %v", statErr)
	}
}
