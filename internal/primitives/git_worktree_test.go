package primitives

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/registry"
)

func gitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v (dir %s): %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initTestRepo(t *testing.T, repo string) {
	t.Helper()
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", repo, err)
	}
	gitTest(t, repo, "init", "-b", "main")
	gitTest(t, repo, "config", "user.email", "test@example.invalid")
	gitTest(t, repo, "config", "user.name", "DDUP Test")
	gitTest(t, repo, "config", "commit.gpgsign", "false")
	writeTestFile(t, filepath.Join(repo, "a.txt"), "hello\n")
	gitTest(t, repo, "add", "a.txt")
	gitTest(t, repo, "commit", "-m", "initial")
}

func addWorktree(t *testing.T, repo, branch, path string) {
	t.Helper()
	gitTest(t, repo, "worktree", "add", "-b", branch, path, "main")
}

func commitInWorktree(t *testing.T, wt, file, content, message string) {
	t.Helper()
	writeTestFile(t, filepath.Join(wt, file), content)
	gitTest(t, wt, "add", file)
	gitTest(t, wt, "commit", "-m", message)
}

func resolvedPath(t *testing.T, path string) string {
	t.Helper()
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	if rp, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(rp, filepath.Base(path))
	}
	return path
}

func gitEntry(id string, spec *registry.GitWorktreeSpec) registry.Entry {
	return registry.Entry{
		ID:   id,
		Name: "Git Worktrees",
		Kind: registry.KindCleanup,
		Primitive: registry.PrimitiveSpec{
			Type:        registry.PrimitiveGitWorktree,
			GitWorktree: spec,
		},
	}
}

func TestGitWorktreeScanModes(t *testing.T) {
	set, home, _ := newTestSet(t)
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)

	wtMerged := filepath.Join(workspaces, "wt-merged")
	addWorktree(t, repo, "feature/merged", wtMerged)
	wtDirty := filepath.Join(workspaces, "wt-dirty")
	addWorktree(t, repo, "feature/dirty", wtDirty)
	writeTestFile(t, filepath.Join(wtDirty, "a.txt"), "modified\n")
	wtUnpushed := filepath.Join(workspaces, "wt-unpushed")
	addWorktree(t, repo, "feature/unpushed", wtUnpushed)
	commitInWorktree(t, wtUnpushed, "b.txt", "new\n", "unique work")
	wtPrunable := filepath.Join(workspaces, "wt-prunable")
	addWorktree(t, repo, "feature/prunable", wtPrunable)
	if err := os.RemoveAll(wtPrunable); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}

	specBase := func(command string) *registry.GitWorktreeSpec {
		return &registry.GitWorktreeSpec{
			Paths:         []string{"~/workspaces"},
			Command:       command,
			OlderThanDays: 14,
			Force:         false,
		}
	}

	t.Run("remove-and-prune", func(t *testing.T) {
		entry := gitEntry("worktrees", specBase("remove-and-prune"))
		res, err := set.gitWorktree.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 3 {
			t.Fatalf("items = %+v, want 3", res.Items)
		}
		mergedID := resolvedPath(t, wtMerged)
		merged, ok := itemByID(res.Items, mergedID)
		if !ok {
			t.Fatalf("missing merged worktree %q in %+v", mergedID, res.Items)
		}
		if merged.Blocked || merged.Metadata["merged"] != "true" || merged.Metadata["dirty"] != "false" || merged.Metadata["unpushed"] != "false" {
			t.Errorf("merged item = %+v metadata=%+v", merged, merged.Metadata)
		}
		if merged.Metadata["branch"] != "feature/merged" || merged.Reason != "merged" {
			t.Errorf("merged metadata/reason = %+v / %q", merged.Metadata, merged.Reason)
		}
		if merged.Metadata["repo"] == "" {
			t.Errorf("merged item missing repo metadata: %+v", merged.Metadata)
		}

		dirtyID := resolvedPath(t, wtDirty)
		dirty, ok := itemByID(res.Items, dirtyID)
		if !ok {
			t.Fatalf("missing dirty worktree in %+v", res.Items)
		}
		if !dirty.Blocked || !strings.Contains(dirty.BlockReason, "uncommitted") || dirty.Metadata["dirty"] != "true" {
			t.Errorf("dirty item = %+v", dirty)
		}

		prunableID := resolvedPath(t, wtPrunable)
		prunable, ok := itemByID(res.Items, prunableID)
		if !ok {
			t.Fatalf("missing prunable worktree in %+v", res.Items)
		}
		if prunable.Blocked || prunable.Metadata["prunable"] != "true" {
			t.Errorf("prunable item = %+v", prunable)
		}

		if _, ok := itemByID(res.Items, resolvedPath(t, wtUnpushed)); ok {
			t.Errorf("fresh unmerged worktree must not be selected by default: %+v", res.Items)
		}
		if _, ok := itemByID(res.Items, resolvedPath(t, repo)); ok {
			t.Errorf("main worktree must never be listed: %+v", res.Items)
		}
		if !hasDiagnostic(res.Diagnostics, CodeWorktreeBlocked) {
			t.Errorf("diagnostics = %+v, want %s", res.Diagnostics, CodeWorktreeBlocked)
		}
	})

	t.Run("remove excludes prunable", func(t *testing.T) {
		entry := gitEntry("worktrees", specBase("remove"))
		res, err := set.gitWorktree.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if _, ok := itemByID(res.Items, resolvedPath(t, wtPrunable)); ok {
			t.Errorf("remove command must not select prunable worktrees: %+v", res.Items)
		}
		if _, ok := itemByID(res.Items, resolvedPath(t, wtMerged)); !ok {
			t.Errorf("remove command missing merged worktree: %+v", res.Items)
		}
	})

	t.Run("prune selects only prunable", func(t *testing.T) {
		entry := gitEntry("worktrees", specBase("prune"))
		res, err := set.gitWorktree.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 1 {
			t.Fatalf("items = %+v, want only prunable", res.Items)
		}
		if res.Items[0].ID != resolvedPath(t, wtPrunable) || res.Items[0].Metadata["prunable"] != "true" {
			t.Errorf("item = %+v", res.Items[0])
		}
	})

	t.Run("stale and unpushed in the future", func(t *testing.T) {
		future := time.Now().Add(72 * time.Hour)
		setFuture := newTestSetAt(t, home, withNow(future))
		entry := gitEntry("worktrees", &registry.GitWorktreeSpec{
			Paths:         []string{"~/workspaces"},
			Command:       "remove-and-prune",
			OlderThanDays: 1,
		})
		res, err := setFuture.gitWorktree.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		unpushedID := resolvedPath(t, wtUnpushed)
		unpushed, ok := itemByID(res.Items, unpushedID)
		if !ok {
			t.Fatalf("missing unpushed worktree in %+v", res.Items)
		}
		if !unpushed.Blocked || !strings.Contains(unpushed.BlockReason, "unpushed") {
			t.Errorf("unpushed item = %+v", unpushed)
		}
		if unpushed.Metadata["unpushed"] != "true" || unpushed.Metadata["stale"] != "true" || unpushed.Metadata["merged"] != "false" {
			t.Errorf("unpushed metadata = %+v", unpushed.Metadata)
		}
		if !strings.Contains(unpushed.Reason, "stale") {
			t.Errorf("unpushed Reason = %q, want stale", unpushed.Reason)
		}
		mergedID := resolvedPath(t, wtMerged)
		merged, ok := itemByID(res.Items, mergedID)
		if !ok || merged.Metadata["stale"] != "true" || merged.Metadata["merged"] != "true" {
			t.Errorf("merged stale item = %+v ok=%v", merged, ok)
		}
	})
}

func TestGitWorktreeScanUnpushedWithRemote(t *testing.T) {
	_, home, _ := newTestSet(t)
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)

	remote := filepath.Join(t.TempDir(), "remote.git")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatalf("MkdirAll(remote): %v", err)
	}
	gitTest(t, remote, "init", "--bare", "-b", "main")
	gitTest(t, repo, "remote", "add", "origin", remote)
	gitTest(t, repo, "push", "-u", "origin", "main")

	wtPushed := filepath.Join(workspaces, "wt-pushed")
	addWorktree(t, repo, "feature/pushed", wtPushed)
	commitInWorktree(t, wtPushed, "pushed.txt", "pushed\n", "pushed commit")
	gitTest(t, wtPushed, "push", "origin", "feature/pushed")

	wtUnpushed := filepath.Join(workspaces, "wt-unpushed")
	addWorktree(t, repo, "feature/unpushed", wtUnpushed)
	commitInWorktree(t, wtUnpushed, "unpushed.txt", "unpushed\n", "unpushed commit")

	future := time.Now().Add(72 * time.Hour)
	setFuture := newTestSetAt(t, home, withNow(future))
	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{
		Paths:         []string{"~/workspaces"},
		Command:       "remove-and-prune",
		OlderThanDays: 1,
	})
	res, err := setFuture.gitWorktree.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	pushed, ok := itemByID(res.Items, resolvedPath(t, wtPushed))
	if !ok {
		t.Fatalf("missing pushed worktree in %+v", res.Items)
	}
	if pushed.Blocked || pushed.Metadata["unpushed"] != "false" {
		t.Errorf("pushed worktree should be clean and not unpushed: %+v", pushed)
	}
	unpushed, ok := itemByID(res.Items, resolvedPath(t, wtUnpushed))
	if !ok {
		t.Fatalf("missing unpushed worktree in %+v", res.Items)
	}
	if !unpushed.Blocked || unpushed.Metadata["unpushed"] != "true" {
		t.Errorf("unpushed worktree = %+v", unpushed)
	}
}

func TestGitWorktreeExecuteDryRunRemoveForceAndPrune(t *testing.T) {
	set, home, _ := newTestSet(t)
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)

	wtClean := filepath.Join(workspaces, "wt-clean")
	addWorktree(t, repo, "feature/clean", wtClean)
	wtDirty := filepath.Join(workspaces, "wt-dirty", "sub")
	// Place the dirty worktree one level down to exercise nested discovery.
	if err := os.MkdirAll(filepath.Dir(wtDirty), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	addWorktree(t, repo, "feature/dirty", wtDirty)
	writeTestFile(t, filepath.Join(wtDirty, "a.txt"), "changed\n")
	wtPrunable := filepath.Join(workspaces, "wt-prunable")
	addWorktree(t, repo, "feature/prunable", wtPrunable)
	if err := os.RemoveAll(wtPrunable); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{
		Paths:         []string{"~/workspaces"},
		Command:       "remove-and-prune",
		OlderThanDays: 0,
	})
	scan, err := set.gitWorktree.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(scan.Items) != 3 {
		t.Fatalf("items = %+v, want 3", scan.Items)
	}
	cleanItem, ok := itemByID(scan.Items, resolvedPath(t, wtClean))
	if !ok {
		t.Fatalf("missing clean worktree in %+v", scan.Items)
	}
	dirtyItem, ok := itemByID(scan.Items, resolvedPath(t, wtDirty))
	if !ok {
		t.Fatalf("missing dirty worktree in %+v", scan.Items)
	}
	if !dirtyItem.Blocked {
		t.Fatalf("dirty worktree should be blocked: %+v", dirtyItem)
	}

	// Dry run reports the exact resolved commands without mutating anything.
	dry, err := set.gitWorktree.Execute(context.Background(), entry, scan.Items, ExecuteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Execute dry run: %v", err)
	}
	cleanDry, _ := resultByID(dry.Results, cleanItem.ID)
	if cleanDry.Status != StatusDryRun || !strings.Contains(cleanDry.Output, "worktree remove") || !strings.Contains(cleanDry.Output, "worktree prune") {
		t.Errorf("clean dry result = %+v", cleanDry)
	}
	dirtyDry, _ := resultByID(dry.Results, dirtyItem.ID)
	if dirtyDry.Status != StatusBlocked {
		t.Errorf("dirty dry result = %+v, want blocked", dirtyDry)
	}
	if !pathExists(wtClean) || !pathExists(wtDirty) {
		t.Fatal("dry run mutated worktrees")
	}
	if list := gitTest(t, repo, "worktree", "list", "--porcelain"); !strings.Contains(list, "prunable") {
		t.Errorf("dry run pruned metadata unexpectedly:\n%s", list)
	}

	// Remove only the clean worktree (selection) — prunes stale metadata too.
	cleanOnly, err := set.gitWorktree.Execute(context.Background(), entry, scan.Items, ExecuteOptions{
		SelectedItemIDs: map[string]bool{cleanItem.ID: true},
	})
	if err != nil {
		t.Fatalf("Execute clean: %v", err)
	}
	rc, _ := resultByID(cleanOnly.Results, cleanItem.ID)
	if rc.Status != StatusOK {
		t.Fatalf("clean result = %+v", rc)
	}
	if pathExists(wtClean) {
		t.Error("clean worktree still exists after removal")
	}
	if !pathExists(wtDirty) {
		t.Error("unselected dirty worktree was removed")
	}
	rd, _ := resultByID(cleanOnly.Results, dirtyItem.ID)
	if rd.Status != StatusSkipped {
		t.Errorf("dirty result = %+v, want skipped", rd)
	}

	// Dirty worktree is refused unless BOTH opts.Force and spec.Force are set.
	refused, err := set.gitWorktree.Execute(context.Background(), entry, []Item{dirtyItem}, ExecuteOptions{Force: true})
	if err != nil {
		t.Fatalf("Execute dirty forced opts only: %v", err)
	}
	if refused.Results[0].Status != StatusBlocked || !pathExists(wtDirty) {
		t.Fatalf("dirty worktree should be blocked when spec.force is false: %+v", refused.Results[0])
	}
	if !hasDiagnostic(refused.Diagnostics, CodeWorktreeBlocked) {
		t.Errorf("diagnostics = %+v", refused.Diagnostics)
	}

	forcedSpec := &registry.GitWorktreeSpec{
		Paths:         []string{"~/workspaces"},
		Command:       "remove-and-prune",
		OlderThanDays: 0,
		Force:         true,
	}
	forcedEntry := gitEntry("worktrees", forcedSpec)
	forced, err := set.gitWorktree.Execute(context.Background(), forcedEntry, []Item{dirtyItem}, ExecuteOptions{Force: true})
	if err != nil {
		t.Fatalf("Execute dirty forced: %v", err)
	}
	if forced.Results[0].Status != StatusOK {
		t.Fatalf("forced dirty result = %+v", forced.Results[0])
	}
	if pathExists(wtDirty) {
		t.Error("forced dirty worktree still exists")
	}

	// Prune command removes metadata for a missing worktree.
	wtPrunable2 := filepath.Join(workspaces, "wt-prunable2")
	addWorktree(t, repo, "feature/prunable2", wtPrunable2)
	if err := os.RemoveAll(wtPrunable2); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	pruneEntry := gitEntry("worktrees", &registry.GitWorktreeSpec{
		Paths:   []string{"~/workspaces"},
		Command: "prune",
	})
	pruneScan, err := set.gitWorktree.Scan(context.Background(), pruneEntry)
	if err != nil {
		t.Fatalf("Scan prune: %v", err)
	}
	if len(pruneScan.Items) != 1 {
		t.Fatalf("prune items = %+v, want 1", pruneScan.Items)
	}
	pruneRes, err := set.gitWorktree.Execute(context.Background(), pruneEntry, pruneScan.Items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute prune: %v", err)
	}
	if pruneRes.Results[0].Status != StatusOK || pruneRes.Results[0].Action != ActionWorktreePrune {
		t.Fatalf("prune result = %+v", pruneRes.Results[0])
	}
	list := gitTest(t, repo, "worktree", "list", "--porcelain")
	if strings.Contains(list, filepath.Base(wtPrunable2)) && strings.Contains(list, "prunable") {
		t.Errorf("prune metadata still present:\n%s", list)
	}
}

func TestGitWorktreeDiscoveryDepthProtectedAndExecuteRecheck(t *testing.T) {
	set, home, _ := newTestSet(t)
	deepRepo := filepath.Join(home, "workspaces", "team", "proj")
	initTestRepo(t, deepRepo)
	wt := filepath.Join(home, "workspaces", "wt-deep")
	addWorktree(t, deepRepo, "feature/deep", wt)

	t.Run("max depth", func(t *testing.T) {
		shallow := gitEntry("shallow", &registry.GitWorktreeSpec{
			Paths:    []string{"~/workspaces"},
			Command:  "remove-and-prune",
			MaxDepth: 1,
		})
		res, err := set.gitWorktree.Scan(context.Background(), shallow)
		if err != nil {
			t.Fatalf("Scan shallow: %v", err)
		}
		if len(res.Items) != 0 {
			t.Errorf("shallow items = %+v, want none (repo is 2 levels deep)", res.Items)
		}
		deep := gitEntry("deep", &registry.GitWorktreeSpec{
			Paths:    []string{"~/workspaces"},
			Command:  "remove-and-prune",
			MaxDepth: 2,
		})
		res, err = set.gitWorktree.Scan(context.Background(), deep)
		if err != nil {
			t.Fatalf("Scan deep: %v", err)
		}
		if len(res.Items) != 1 || res.Items[0].ID != resolvedPath(t, wt) {
			t.Errorf("deep items = %+v, want worktree %s", res.Items, wt)
		}
	})

	t.Run("linked worktree as root is skipped", func(t *testing.T) {
		onlyWT := gitEntry("wt-root", &registry.GitWorktreeSpec{
			Paths:   []string{wt},
			Command: "remove-and-prune",
		})
		res, err := set.gitWorktree.Scan(context.Background(), onlyWT)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 0 {
			t.Errorf("items = %+v, want none for linked worktree root", res.Items)
		}
	})

	t.Run("protected paths rejected", func(t *testing.T) {
		protected := gitEntry("protected", &registry.GitWorktreeSpec{
			Paths:   []string{"~/Documents/repos"},
			Command: "prune",
		})
		res, err := set.gitWorktree.Scan(context.Background(), protected)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 0 || !hasDiagnostic(res.Diagnostics, CodePathProtected) {
			t.Errorf("result = %+v, want no items and path_protected", res)
		}
	})

	t.Run("execute rechecks guard", func(t *testing.T) {
		entry := gitEntry("guard", &registry.GitWorktreeSpec{Paths: []string{"~/workspaces"}, Command: "remove-and-prune"})
		target := filepath.Join(home, "Documents", "wt")
		item := Item{ID: target, Target: target, Metadata: map[string]string{"repo": deepRepo}}
		res, err := set.gitWorktree.Execute(context.Background(), entry, []Item{item}, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked || !hasDiagnostic(res.Diagnostics, CodePathProtected) {
			t.Errorf("result = %+v diagnostics=%+v", res.Results, res.Diagnostics)
		}
	})
}
