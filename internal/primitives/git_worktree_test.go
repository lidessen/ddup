package primitives

import (
	"context"
	"errors"
	"fmt"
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

func TestGitWorktreeExecuteRejectsOutOfScopeTargetsAndRepos(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)
	wt := filepath.Join(workspaces, "wt")
	addWorktree(t, repo, "feature/x", wt)

	outsider := filepath.Join(home, "elsewhere", "precious")
	writeTestFile(t, filepath.Join(outsider, "keep.txt"), "keep")
	otherRepo := filepath.Join(home, "elsewhere", "other-repo")
	initTestRepo(t, otherRepo)

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{Paths: []string{"~/workspaces"}, Command: "remove-and-prune"})

	t.Run("target outside scope", func(t *testing.T) {
		item := Item{ID: outsider, Target: outsider, Metadata: map[string]string{"repo": repo}}
		res, err := set.gitWorktree.Execute(ctx, entry, []Item{item}, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked || !hasDiagnostic(res.Diagnostics, CodeOutOfScope) {
			t.Fatalf("result = %+v diagnostics = %+v, want blocked out_of_scope", res.Results[0], res.Diagnostics)
		}
		if !pathExists(filepath.Join(outsider, "keep.txt")) {
			t.Fatal("out-of-scope target was mutated")
		}
	})

	t.Run("repository outside scope", func(t *testing.T) {
		owner := filepath.Join(home, "elsewhere", "owner")
		initTestRepo(t, owner)
		wtOutside := filepath.Join(workspaces, "wt-outside")
		addWorktree(t, owner, "feature/outside", wtOutside)
		item := Item{ID: resolvedPath(t, wtOutside), Target: resolvedPath(t, wtOutside), Metadata: map[string]string{"repo": owner}}
		res, err := set.gitWorktree.Execute(ctx, entry, []Item{item}, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked || !hasDiagnostic(res.Diagnostics, CodeOutOfScope) {
			t.Fatalf("result = %+v diagnostics = %+v, want blocked out_of_scope", res.Results[0], res.Diagnostics)
		}
		if !pathExists(wtOutside) {
			t.Fatal("worktree owned by an out-of-scope repository was removed")
		}
	})

	t.Run("metadata repository that is not a repository", func(t *testing.T) {
		missing := filepath.Join(workspaces, "wt-gone")
		item := Item{ID: missing, Target: missing, Metadata: map[string]string{"repo": outsider}}
		res, err := set.gitWorktree.Execute(ctx, entry, []Item{item}, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked || !hasDiagnostic(res.Diagnostics, CodeWorktreeBlocked) {
			t.Fatalf("result = %+v diagnostics = %+v, want blocked", res.Results[0], res.Diagnostics)
		}
	})

	t.Run("metadata repository is not trusted", func(t *testing.T) {
		target := resolvedPath(t, wt)
		item := Item{ID: target, Target: target, Metadata: map[string]string{"repo": otherRepo}}
		res, err := set.gitWorktree.Execute(ctx, entry, []Item{item}, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusOK {
			t.Fatalf("result = %+v diagnostics = %+v", res.Results[0], res.Diagnostics)
		}
		if pathExists(wt) {
			t.Error("worktree still exists after removal")
		}
		// The tampered repository must be untouched: the live repository
		// derived from the worktree is the one that was operated on.
		list := gitTest(t, otherRepo, "worktree", "list", "--porcelain")
		if strings.Contains(list, filepath.Base(wt)) {
			t.Errorf("tampered repository was modified:\n%s", list)
		}
		repoList := gitTest(t, repo, "worktree", "list", "--porcelain")
		if strings.Contains(repoList, filepath.Base(wt)) {
			t.Errorf("owning repository still lists the worktree:\n%s", repoList)
		}
	})
}

func TestGitWorktreeExecuteDetectsCommitsAddedAfterScan(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)
	wt := filepath.Join(workspaces, "wt")
	addWorktree(t, repo, "feature/late", wt)

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{Paths: []string{"~/workspaces"}, Command: "remove-and-prune"})
	scan, err := set.gitWorktree.Scan(ctx, entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	item, ok := itemByID(scan.Items, resolvedPath(t, wt))
	if !ok || item.Blocked {
		t.Fatalf("scan item = %+v ok=%v, want a clean unblocked worktree", item, ok)
	}

	// A commit lands after the scan: Execute must re-read the live HEAD.
	commitInWorktree(t, wt, "late.txt", "late\n", "late commit")

	res, err := set.gitWorktree.Execute(ctx, entry, scan.Items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	r, _ := resultByID(res.Results, item.ID)
	if r.Status != StatusBlocked || !strings.Contains(r.Error, "unpushed commits") {
		t.Fatalf("result = %+v, want blocked for unpushed commits", r)
	}
	if !pathExists(wt) {
		t.Fatal("worktree with a post-scan commit was removed")
	}
}

func TestGitWorktreeUnpushedWithRemoteDespiteLocalMerge(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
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

	wt := filepath.Join(workspaces, "wt")
	addWorktree(t, repo, "feature/local", wt)
	commitInWorktree(t, wt, "local.txt", "local\n", "local commit")
	// Merged into local main, but never pushed to the remote.
	gitTest(t, repo, "merge", "--no-ff", "-m", "merge feature/local", "feature/local")

	wtPath := resolvedPath(t, wt)
	dirty, unpushed, err := set.gitWorktree.verifyWorktreeState(ctx, repo, wtPath, "main")
	if err != nil {
		t.Fatalf("verifyWorktreeState: %v", err)
	}
	if dirty || !unpushed {
		t.Fatalf("dirty=%v unpushed=%v, want a clean worktree with unpushed commits", dirty, unpushed)
	}

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{Paths: []string{"~/workspaces"}, Command: "remove-and-prune"})
	item := Item{ID: wtPath, Target: wtPath, Metadata: map[string]string{"repo": repo}}
	res, err := set.gitWorktree.Execute(ctx, entry, []Item{item}, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Results[0].Status != StatusBlocked || !strings.Contains(res.Results[0].Error, "unpushed commits") {
		t.Fatalf("result = %+v, want blocked for unpushed commits", res.Results[0])
	}
	if !pathExists(wt) {
		t.Fatal("worktree with commits missing from the remote was removed")
	}

	// Once the commits are actually on the remote the worktree is clean.
	gitTest(t, repo, "push", "origin", "feature/local")
	dirty, unpushed, err = set.gitWorktree.verifyWorktreeState(ctx, repo, wtPath, "main")
	if err != nil {
		t.Fatalf("verifyWorktreeState after push: %v", err)
	}
	if dirty || unpushed {
		t.Fatalf("after push dirty=%v unpushed=%v, want clean", dirty, unpushed)
	}
}

func TestGitReadOnlyInvocationsUseNoOptionalLocks(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "workspaces", "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	wt := filepath.Join(home, "workspaces", "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	head := strings.Repeat("a", 40)

	runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
		args := strings.Join(cmd.Args, " ")
		switch {
		case strings.Contains(args, "worktree list --porcelain"):
			return ExecOutput{Stdout: []byte("worktree " + repo + "\nHEAD " + head + "\nbranch refs/heads/main\n\n" +
				"worktree " + wt + "\nHEAD " + head + "\nbranch refs/heads/feature\n\n")}, nil
		case strings.Contains(args, "status --porcelain"):
			return ExecOutput{}, nil
		case strings.Contains(args, "symbolic-ref --quiet --short refs/remotes/origin/HEAD"):
			return ExecOutput{}, exitErr(1, "", "")
		case strings.Contains(args, "symbolic-ref --quiet --short HEAD"):
			return ExecOutput{Stdout: []byte("main\n")}, nil
		case strings.Contains(args, "rev-parse --symbolic-full-name @{u}"):
			// A local-branch upstream must not be mistaken for a remote one.
			return ExecOutput{Stdout: []byte("refs/heads/main\n")}, nil
		case strings.Contains(args, "rev-parse --git-common-dir"):
			return ExecOutput{Stdout: []byte(filepath.Join(repo, ".git") + "\n")}, nil
		case strings.Contains(args, "rev-parse HEAD"):
			return ExecOutput{Stdout: []byte(head + "\n")}, nil
		case strings.Contains(args, " remote"):
			return ExecOutput{Stdout: []byte("origin\n")}, nil
		case strings.Contains(args, "rev-list --count"):
			return ExecOutput{Stdout: []byte("0\n")}, nil
		case strings.Contains(args, "merge-base --is-ancestor"):
			return ExecOutput{}, nil
		case strings.Contains(args, "show -s --format=%ct"):
			return ExecOutput{Stdout: []byte("1700000000\n")}, nil
		case strings.Contains(args, "worktree remove"), strings.Contains(args, "worktree prune"):
			return ExecOutput{Stdout: []byte("done\n")}, nil
		}
		return ExecOutput{}, fmt.Errorf("unexpected git invocation: %v", cmd.Args)
	}}
	set := newTestSetAt(t, home, withRunner(runner))
	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{Paths: []string{"~/workspaces"}, Command: "remove-and-prune"})

	scan, err := set.gitWorktree.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(scan.Items) != 1 {
		t.Fatalf("items = %+v, want 1", scan.Items)
	}
	dry, err := set.gitWorktree.Execute(context.Background(), entry, scan.Items, ExecuteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Execute dry run: %v", err)
	}
	if dry.Results[0].Status != StatusDryRun {
		t.Fatalf("dry-run result = %+v", dry.Results[0])
	}

	readOnly := runner.Calls()
	if len(readOnly) == 0 {
		t.Fatal("no git invocations recorded")
	}
	for _, call := range readOnly {
		if call.Name != "git" {
			t.Fatalf("unexpected command %q", call.Name)
		}
		joined := strings.Join(call.Args, " ")
		if strings.Contains(joined, "worktree remove") || strings.Contains(joined, "worktree prune") {
			t.Errorf("read-only path invoked a mutating command: %v", call.Args)
		}
		if len(call.Args) == 0 || call.Args[0] != "--no-optional-locks" {
			t.Errorf("read-only git invocation lacks --no-optional-locks: %v", call.Args)
		}
	}
}

func TestGitWorktreeExecuteCancellationReturnsCompletedResults(t *testing.T) {
	set, home, _ := newTestSet(t)
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)
	wtOne := filepath.Join(workspaces, "wt-one")
	addWorktree(t, repo, "feature/one", wtOne)
	wtTwo := filepath.Join(workspaces, "wt-two")
	addWorktree(t, repo, "feature/two", wtTwo)

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{Paths: []string{"~/workspaces"}, Command: "remove-and-prune"})
	first := resolvedPath(t, wtOne)
	second := resolvedPath(t, wtTwo)
	items := []Item{
		{ID: first, Target: first, Metadata: map[string]string{"repo": repo}},
		{ID: second, Target: second, Metadata: map[string]string{"repo": repo}},
	}

	res, err := set.gitWorktree.Execute(&vanishContext{Context: context.Background(), path: first}, entry, items, ExecuteOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res == nil {
		t.Fatal("completed results were discarded on cancellation")
	}
	if len(res.Results) != 1 || res.Results[0].Item.ID != first || res.Results[0].Status != StatusOK {
		t.Fatalf("partial results = %+v, want the completed first worktree", res.Results)
	}
	if pathExists(wtOne) || !pathExists(wtTwo) {
		t.Error("unexpected worktree state after cancellation")
	}
}

func TestGitWorktreeProtectedDescendantBlocksScanAndExecute(t *testing.T) {
	home := t.TempDir()
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)
	wt := filepath.Join(workspaces, "wt")
	addWorktree(t, repo, "feature/keep", wt)
	keep := filepath.Join(wt, "keep")
	commitInWorktree(t, wt, filepath.Join("keep", "secret.txt"), "secret\n", "add keep")
	// Fast-forward main so the worktree is clean, merged, and has nothing
	// unpushed: the protected descendant is then the only block reason.
	gitTest(t, repo, "merge", "--ff-only", "feature/keep")

	set := newTestSetAt(t, home, withGuard(t, keep))
	ctx := context.Background()
	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{Paths: []string{"~/workspaces"}, Command: "remove-and-prune"})

	scan, err := set.gitWorktree.Scan(ctx, entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	item, ok := itemByID(scan.Items, resolvedPath(t, wt))
	if !ok || !item.Blocked || !strings.Contains(item.BlockReason, "protected path") {
		t.Fatalf("scan item = %+v ok=%v, want blocked for a protected descendant", item, ok)
	}
	if !hasDiagnostic(scan.Diagnostics, CodePathProtected) {
		t.Errorf("scan diagnostics = %+v, want %s", scan.Diagnostics, CodePathProtected)
	}

	for _, opts := range []ExecuteOptions{{}, {Force: true}} {
		res, err := set.gitWorktree.Execute(ctx, entry, scan.Items, opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		r, _ := resultByID(res.Results, item.ID)
		if r.Status != StatusBlocked || !strings.Contains(r.Error, "protected path") {
			t.Fatalf("execute result (%+v) = %+v, want blocked for a protected descendant", opts, r)
		}
		if !hasDiagnostic(res.Diagnostics, CodePathProtected) {
			t.Errorf("execute diagnostics = %+v, want %s", res.Diagnostics, CodePathProtected)
		}
	}
	if !pathExists(filepath.Join(keep, "secret.txt")) || !pathExists(wt) {
		t.Error("worktree containing a protected path was removed")
	}
}

func TestGitWorktreeLocalUpstreamIsNotTreatedAsPushed(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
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

	wt := filepath.Join(workspaces, "wt")
	addWorktree(t, repo, "feature/local-up", wt)
	commitInWorktree(t, wt, "local.txt", "local\n", "local commit")
	gitTest(t, repo, "merge", "--no-ff", "-m", "merge feature/local-up", "feature/local-up")
	// The upstream is the LOCAL branch main, not a remote-tracking ref.
	gitTest(t, wt, "branch", "--set-upstream-to=main")
	if up := gitTest(t, wt, "rev-parse", "--symbolic-full-name", "@{u}"); up != "refs/heads/main" {
		t.Fatalf("upstream = %q, want refs/heads/main", up)
	}

	wtPath := resolvedPath(t, wt)
	dirty, unpushed, err := set.gitWorktree.verifyWorktreeState(ctx, repo, wtPath, "main")
	if err != nil {
		t.Fatalf("verifyWorktreeState: %v", err)
	}
	if dirty || !unpushed {
		t.Fatalf("dirty=%v unpushed=%v, want a clean worktree whose commits are missing from the remote", dirty, unpushed)
	}

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{Paths: []string{"~/workspaces"}, Command: "remove-and-prune"})
	item := Item{ID: wtPath, Target: wtPath, Metadata: map[string]string{"repo": repo}}
	res, err := set.gitWorktree.Execute(ctx, entry, []Item{item}, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Results[0].Status != StatusBlocked || !strings.Contains(res.Results[0].Error, "unpushed commits") {
		t.Fatalf("result = %+v, want blocked for unpushed commits", res.Results[0])
	}
	if !pathExists(wt) {
		t.Fatal("worktree with commits missing from the remote was removed")
	}

	gitTest(t, repo, "push", "origin", "feature/local-up")
	dirty, unpushed, err = set.gitWorktree.verifyWorktreeState(ctx, repo, wtPath, "main")
	if err != nil {
		t.Fatalf("verifyWorktreeState after push: %v", err)
	}
	if dirty || unpushed {
		t.Fatalf("after push dirty=%v unpushed=%v, want clean", dirty, unpushed)
	}
}

func TestGitWorktreePruneRequiresOwningRepository(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
	workspaces := filepath.Join(home, "workspaces")
	repoA := filepath.Join(workspaces, "repo-a")
	initTestRepo(t, repoA)
	repoB := filepath.Join(workspaces, "repo-b")
	initTestRepo(t, repoB)

	wtA := filepath.Join(workspaces, "wt-a")
	addWorktree(t, repoA, "feature/a", wtA)
	if err := os.RemoveAll(wtA); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{Paths: []string{"~/workspaces"}, Command: "prune"})
	target := resolvedPath(t, wtA)

	t.Run("repository that does not own the worktree", func(t *testing.T) {
		item := Item{ID: target, Target: target, Metadata: map[string]string{"repo": repoB}}
		res, err := set.gitWorktree.Execute(ctx, entry, []Item{item}, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked || !strings.Contains(res.Results[0].Error, "does not list") {
			t.Fatalf("result = %+v, want blocked because repo-b does not own the worktree", res.Results[0])
		}
		if list := gitTest(t, repoA, "worktree", "list", "--porcelain"); !strings.Contains(list, "prunable") {
			t.Errorf("repo-a metadata was pruned through repo-b:\n%s", list)
		}
	})

	t.Run("existing checkout must resolve its repository live", func(t *testing.T) {
		plain := filepath.Join(workspaces, "plain-dir")
		writeTestFile(t, filepath.Join(plain, "file.txt"), "data")
		item := Item{ID: plain, Target: plain, Metadata: map[string]string{"repo": repoA}}
		res, err := set.gitWorktree.Execute(ctx, entry, []Item{item}, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusFailed {
			t.Fatalf("result = %+v, want a failure instead of falling back to metadata", res.Results[0])
		}
		if !pathExists(filepath.Join(plain, "file.txt")) {
			t.Error("plain directory was mutated")
		}
	})

	t.Run("owning repository prunes", func(t *testing.T) {
		item := Item{ID: target, Target: target, Metadata: map[string]string{"repo": repoA}}
		res, err := set.gitWorktree.Execute(ctx, entry, []Item{item}, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusOK {
			t.Fatalf("result = %+v, want pruned", res.Results[0])
		}
		list := gitTest(t, repoA, "worktree", "list", "--porcelain")
		if strings.Contains(list, filepath.Base(wtA)) && strings.Contains(list, "prunable") {
			t.Errorf("repo-a metadata still lists the prunable worktree:\n%s", list)
		}
	})
}

func TestGitWorktreePruneRejectsOrdinarySubdirectory(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)

	// Leave prunable metadata behind so we can prove prune never ran.
	wtPrunable := filepath.Join(workspaces, "wt-prunable")
	addWorktree(t, repo, "feature/prunable", wtPrunable)
	if err := os.RemoveAll(wtPrunable); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	ordinary := filepath.Join(repo, "ordinary")
	writeTestFile(t, filepath.Join(ordinary, "keep.txt"), "keep")

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{Paths: []string{"~/workspaces"}, Command: "prune"})
	item := Item{ID: ordinary, Target: ordinary, Metadata: map[string]string{"repo": repo}}
	res, err := set.gitWorktree.Execute(ctx, entry, []Item{item}, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Results[0].Status != StatusBlocked || !strings.Contains(res.Results[0].Error, "does not list") {
		t.Fatalf("result = %+v, want blocked because the directory is not a linked worktree", res.Results[0])
	}
	if !pathExists(filepath.Join(ordinary, "keep.txt")) {
		t.Error("ordinary directory was mutated")
	}
	if list := gitTest(t, repo, "worktree", "list", "--porcelain"); !strings.Contains(list, "prunable") {
		t.Errorf("git worktree prune ran for an ordinary directory:\n%s", list)
	}
}

func TestGitWorktreeSymlinkedWorkspaceRootScanAndExecute(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
	realRoot := filepath.Join(home, "Volumes", "Data", "workspaces")
	repo := filepath.Join(realRoot, "repo")
	initTestRepo(t, repo)
	wt := filepath.Join(realRoot, "wt")
	addWorktree(t, repo, "feature/symlinked-root", wt)
	link := filepath.Join(home, "workspaces")
	if err := os.Symlink(realRoot, link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{
		Paths:   []string{"~/workspaces"},
		Command: "remove-and-prune",
	})
	scan, err := set.gitWorktree.Scan(ctx, entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(scan.Items) != 1 {
		t.Fatalf("items = %+v, want the worktree discovered through the symlinked root", scan.Items)
	}
	item := scan.Items[0]
	if !samePathVariants(item.Target, wt) {
		t.Fatalf("item target = %q, want %q", item.Target, wt)
	}
	if item.Blocked {
		t.Fatalf("item = %+v, want a clean unblocked worktree", item)
	}

	res, err := set.gitWorktree.Execute(ctx, entry, scan.Items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Results) != 1 || res.Results[0].Status != StatusOK {
		t.Fatalf("results = %+v diagnostics=%+v, want the worktree removed", res.Results, res.Diagnostics)
	}
	if pathExists(wt) {
		t.Error("worktree still exists after removal through the symlinked root")
	}
}

func TestGitWorktreeLinearRebaseMergeRecognition(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)

	wtRebased := filepath.Join(workspaces, "wt-rebased")
	addWorktree(t, repo, "feature/rebased", wtRebased)
	commitInWorktree(t, wtRebased, "rebased.txt", "rebased\n", "rebased feature")
	rebasedHead := gitTest(t, wtRebased, "rev-parse", "HEAD")

	// Advance main independently so cherry-pick produces a new commit id and
	// linear (non-ancestor) history.
	writeTestFile(t, filepath.Join(repo, "main.txt"), "main\n")
	gitTest(t, repo, "add", "main.txt")
	gitTest(t, repo, "commit", "-m", "main advances")
	gitTest(t, repo, "cherry-pick", rebasedHead)

	wtPartial := filepath.Join(workspaces, "wt-partial")
	addWorktree(t, repo, "feature/partial", wtPartial)
	commitInWorktree(t, wtPartial, "partial1.txt", "p1\n", "partial one")
	partialOne := gitTest(t, wtPartial, "rev-parse", "HEAD")
	commitInWorktree(t, wtPartial, "partial2.txt", "p2\n", "partial two")
	gitTest(t, repo, "cherry-pick", partialOne)

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{
		Paths:   []string{"~/workspaces"},
		Command: "remove-and-prune",
	})
	scan, err := set.gitWorktree.Scan(ctx, entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	rebased, ok := itemByID(scan.Items, resolvedPath(t, wtRebased))
	if !ok {
		t.Fatalf("missing rebase-merged worktree in %+v", scan.Items)
	}
	if rebased.Blocked || rebased.Metadata["merged"] != "true" || rebased.Metadata["unpushed"] != "false" || rebased.Reason != "merged" {
		t.Errorf("rebased item = %+v metadata=%+v, want unblocked merged", rebased, rebased.Metadata)
	}
	if _, ok := itemByID(scan.Items, resolvedPath(t, wtPartial)); ok {
		t.Errorf("partially cherry-picked worktree must not be selected as merged: %+v", scan.Items)
	}
	dirty, unpushed, err := set.gitWorktree.verifyWorktreeState(ctx, repo, resolvedPath(t, wtPartial), "main")
	if err != nil {
		t.Fatalf("verifyWorktreeState partial: %v", err)
	}
	if dirty || !unpushed {
		t.Errorf("partial worktree dirty=%v unpushed=%v, want clean with unpushed commits", dirty, unpushed)
	}

	res, err := set.gitWorktree.Execute(ctx, entry, scan.Items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	r, ok := resultByID(res.Results, rebased.ID)
	if !ok || r.Status != StatusOK {
		t.Fatalf("rebased result = %+v ok=%v, want ok", r, ok)
	}
	if pathExists(wtRebased) {
		t.Error("rebase-merged worktree still exists after removal")
	}
}

func TestGitWorktreeLinearRebaseMergeWithRemote(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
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

	wt := filepath.Join(workspaces, "wt-rebased-remote")
	addWorktree(t, repo, "feature/rebased-remote", wt)
	commitInWorktree(t, wt, "rebased-remote.txt", "remote patch\n", "rebased remote feature")
	head := gitTest(t, wt, "rev-parse", "HEAD")

	writeTestFile(t, filepath.Join(repo, "main.txt"), "main\n")
	gitTest(t, repo, "add", "main.txt")
	gitTest(t, repo, "commit", "-m", "main advances")
	gitTest(t, repo, "cherry-pick", head)

	wtPath := resolvedPath(t, wt)
	// A local-only cherry-pick is still unpushed: the remote lacks the patch.
	dirty, unpushed, err := set.gitWorktree.verifyWorktreeState(ctx, repo, wtPath, "main")
	if err != nil {
		t.Fatalf("verifyWorktreeState local cherry-pick: %v", err)
	}
	if dirty || !unpushed {
		t.Fatalf("dirty=%v unpushed=%v, want clean worktree with unpushed commits before remote push", dirty, unpushed)
	}

	gitTest(t, repo, "push", "origin", "main")
	dirty, unpushed, err = set.gitWorktree.verifyWorktreeState(ctx, repo, wtPath, "main")
	if err != nil {
		t.Fatalf("verifyWorktreeState after push: %v", err)
	}
	if dirty || unpushed {
		t.Fatalf("after push dirty=%v unpushed=%v, want clean", dirty, unpushed)
	}
	dirty, unpushed, err = set.gitWorktree.verifyWorktreeState(ctx, repo, wtPath, "origin/main")
	if err != nil {
		t.Fatalf("verifyWorktreeState remote base: %v", err)
	}
	if dirty || unpushed {
		t.Fatalf("with remote base dirty=%v unpushed=%v, want clean", dirty, unpushed)
	}

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{
		Paths:   []string{"~/workspaces"},
		Command: "remove-and-prune",
	})
	scan, err := set.gitWorktree.Scan(ctx, entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	item, ok := itemByID(scan.Items, wtPath)
	if !ok || item.Blocked || item.Metadata["merged"] != "true" || item.Metadata["unpushed"] != "false" {
		t.Fatalf("item = %+v ok=%v metadata=%+v, want unblocked rebase-merged worktree", item, ok, item.Metadata)
	}
}

func TestGitWorktreeExternalManagedProtection(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)

	externalRoot := filepath.Join(home, ".workcells")
	wtExt := filepath.Join(externalRoot, "state", "copies", "wt-external")
	if err := os.MkdirAll(filepath.Dir(wtExt), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	addWorktree(t, repo, "feature/external", wtExt)
	commitInWorktree(t, wtExt, "ext.txt", "ext\n", "external change")
	gitTest(t, repo, "merge", "--ff-only", "feature/external")

	wtLocal := filepath.Join(workspaces, "wt-local")
	addWorktree(t, repo, "feature/local", wtLocal)

	spec := &registry.GitWorktreeSpec{
		Paths:   []string{"~/workspaces", "~/.workcells"},
		Command: "remove-and-prune",
	}
	entry := gitEntry("worktrees", spec)
	scan, err := set.gitWorktree.Scan(ctx, entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	extID := resolvedPath(t, wtExt)
	extItem, ok := itemByID(scan.Items, extID)
	if !ok {
		t.Fatalf("externally managed worktree must stay visible in scan: %+v", scan.Items)
	}
	if !extItem.Blocked || !strings.Contains(extItem.BlockReason, "external") || extItem.Metadata["external_managed"] != "true" {
		t.Errorf("external item = %+v metadata=%+v, want blocked and marked externally managed", extItem, extItem.Metadata)
	}
	localItem, ok := itemByID(scan.Items, resolvedPath(t, wtLocal))
	if !ok || localItem.Blocked || localItem.Metadata["external_managed"] != "false" {
		t.Errorf("local item = %+v ok=%v, want unblocked non-external", localItem, ok)
	}
	if !hasDiagnostic(scan.Diagnostics, CodeWorktreeBlocked) {
		t.Errorf("diagnostics = %+v, want %s", scan.Diagnostics, CodeWorktreeBlocked)
	}

	// Execution must refuse external worktrees even for a stale/tampered plan
	// and even when force is enabled on both spec and options.
	forcedEntry := gitEntry("worktrees", &registry.GitWorktreeSpec{
		Paths:   []string{"~/workspaces", "~/.workcells"},
		Command: "remove-and-prune",
		Force:   true,
	})
	tampered := Item{ID: extID, Target: extID, Metadata: map[string]string{"repo": repo}}
	res, err := set.gitWorktree.Execute(ctx, forcedEntry, []Item{tampered}, ExecuteOptions{Force: true})
	if err != nil {
		t.Fatalf("Execute forced external: %v", err)
	}
	if res.Results[0].Status != StatusBlocked || !strings.Contains(res.Results[0].Error, "external") {
		t.Fatalf("forced external result = %+v, want blocked", res.Results[0])
	}
	if !pathExists(wtExt) {
		t.Fatal("externally managed worktree was removed")
	}
	list := gitTest(t, repo, "worktree", "list", "--porcelain")
	if !strings.Contains(list, filepath.Base(wtExt)) {
		t.Errorf("repository metadata lost externally managed worktree:\n%s", list)
	}

	// Pruning metadata for a missing external checkout is also refused.
	wtGone := filepath.Join(externalRoot, "state", "copies", "wt-external-gone")
	addWorktree(t, repo, "feature/external-gone", wtGone)
	if err := os.RemoveAll(wtGone); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	pruneEntry := gitEntry("worktrees", &registry.GitWorktreeSpec{
		Paths:   []string{"~/workspaces", "~/.workcells"},
		Command: "prune",
	})
	pruneScan, err := set.gitWorktree.Scan(ctx, pruneEntry)
	if err != nil {
		t.Fatalf("Scan prune: %v", err)
	}
	goneItem, ok := itemByID(pruneScan.Items, resolvedPath(t, wtGone))
	if !ok {
		t.Fatalf("missing prunable external worktree in %+v", pruneScan.Items)
	}
	if !goneItem.Blocked || goneItem.Metadata["prunable"] != "true" || goneItem.Metadata["external_managed"] != "true" {
		t.Errorf("prunable external item = %+v metadata=%+v", goneItem, goneItem.Metadata)
	}
	pruneRes, err := set.gitWorktree.Execute(ctx, pruneEntry, pruneScan.Items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute prune: %v", err)
	}
	r, _ := resultByID(pruneRes.Results, goneItem.ID)
	if r.Status != StatusBlocked || !strings.Contains(r.Error, "external") {
		t.Errorf("prune external result = %+v, want blocked", r)
	}
	list = gitTest(t, repo, "worktree", "list", "--porcelain")
	if !strings.Contains(list, filepath.Base(wtGone)) || !strings.Contains(list, "prunable") {
		t.Errorf("external prunable metadata was pruned:\n%s", list)
	}
}

func TestWorktreeDirSizeAllocatedBlocksAndInodeDedup(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	orig := filepath.Join(root, "data.bin")
	if err := os.WriteFile(orig, []byte(strings.Repeat("x", 64*1024)), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	link := filepath.Join(root, "data-link.bin")
	if err := os.Link(orig, link); err != nil {
		t.Skipf("hardlinks unsupported: %v", err)
	}
	info, err := os.Lstat(orig)
	if err != nil {
		t.Fatalf("Lstat: %v", err)
	}
	single := allocatedBytes(info)
	if single <= 0 {
		t.Fatalf("allocatedBytes = %d, want > 0", single)
	}
	got := worktreeDirSize(ctx, root)
	if got < single || got >= single*2 {
		t.Fatalf("worktreeDirSize = %d, want one allocation of %d (hardlink deduplicated)", got, single)
	}

	// When the filesystem reports a sparse allocation distinct from logical
	// size, worktreeDirSize must use the allocated blocks, not info.Size().
	sparseRoot := t.TempDir()
	sparse := filepath.Join(sparseRoot, "sparse.bin")
	f, err := os.Create(sparse)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := f.WriteAt([]byte("x"), 8<<20); err != nil {
		f.Close()
		t.Fatalf("WriteAt: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	sparseInfo, err := os.Lstat(sparse)
	if err != nil {
		t.Fatalf("Lstat sparse: %v", err)
	}
	alloc := allocatedBytes(sparseInfo)
	if alloc > 0 && alloc < sparseInfo.Size() {
		if got := worktreeDirSize(ctx, sparseRoot); got != alloc {
			t.Fatalf("sparse worktreeDirSize = %d, want allocated %d (logical %d)", got, alloc, sparseInfo.Size())
		}
	}
}

func TestGitWorktreeLocalRemoveSkipsPruneWhenExternalPrunableExists(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)

	// An externally managed worktree whose checkout is gone becomes prunable
	// in the repository metadata.
	externalRoot := filepath.Join(home, ".workcells")
	wtExtGone := filepath.Join(externalRoot, "state", "copies", "wt-external-gone")
	if err := os.MkdirAll(filepath.Dir(wtExtGone), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	addWorktree(t, repo, "feature/external-gone", wtExtGone)
	if err := os.RemoveAll(wtExtGone); err != nil {
		t.Fatalf("RemoveAll external: %v", err)
	}

	// A normal local worktree that is merged into main.
	wtLocal := filepath.Join(workspaces, "wt-local")
	addWorktree(t, repo, "feature/local", wtLocal)
	commitInWorktree(t, wtLocal, "local.txt", "local\n", "local feature")
	gitTest(t, repo, "merge", "--ff-only", "feature/local")

	// Another local worktree whose checkout is missing, to exercise prune-only.
	wtLocalGone := filepath.Join(workspaces, "wt-local-gone")
	addWorktree(t, repo, "feature/local-gone", wtLocalGone)
	if err := os.RemoveAll(wtLocalGone); err != nil {
		t.Fatalf("RemoveAll local: %v", err)
	}

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{
		Paths:   []string{"~/workspaces", "~/.workcells"},
		Command: "remove-and-prune",
	})
	scan, err := set.gitWorktree.Scan(ctx, entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	localItem, ok := itemByID(scan.Items, resolvedPath(t, wtLocal))
	if !ok || localItem.Blocked {
		t.Fatalf("local item = %+v ok=%v, want selectable merged worktree", localItem, ok)
	}

	// Processing the ordinary local worktree must still remove it, but must
	// skip the repository-wide prune that would delete external metadata.
	res, err := set.gitWorktree.Execute(ctx, entry, scan.Items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	r, ok := resultByID(res.Results, localItem.ID)
	if !ok || r.Status != StatusOK {
		t.Fatalf("local result = %+v ok=%v, want ok", r, ok)
	}
	if !strings.Contains(r.Output, "prune skipped") {
		t.Errorf("local result output = %q, want skipped prune note", r.Output)
	}
	if r.Action != ActionWorktreeRemove {
		t.Errorf("local action = %q, want %q", r.Action, ActionWorktreeRemove)
	}
	if pathExists(wtLocal) {
		t.Error("local worktree still exists after removal")
	}
	list := gitTest(t, repo, "worktree", "list", "--porcelain")
	if !strings.Contains(list, filepath.Base(wtExtGone)) || !strings.Contains(list, "prunable") {
		t.Fatalf("external prunable metadata was pruned by local removal:\n%s", list)
	}
	if !strings.Contains(list, filepath.Base(wtLocalGone)) {
		t.Fatalf("local prunable metadata unexpectedly pruned:\n%s", list)
	}

	// A prune-only action must be blocked while an external prunable entry
	// exists, even when its target is an ordinary local worktree.
	pruneEntry := gitEntry("worktrees-prune", &registry.GitWorktreeSpec{
		Paths:   []string{"~/workspaces", "~/.workcells"},
		Command: "prune",
	})
	pruneScan, err := set.gitWorktree.Scan(ctx, pruneEntry)
	if err != nil {
		t.Fatalf("Scan prune: %v", err)
	}
	localGoneItem, ok := itemByID(pruneScan.Items, resolvedPath(t, wtLocalGone))
	if !ok {
		t.Fatalf("missing local prunable worktree in %+v", pruneScan.Items)
	}
	if localGoneItem.Blocked {
		t.Fatalf("local prunable item unexpectedly blocked at scan: %+v", localGoneItem)
	}
	pruneRes, err := set.gitWorktree.Execute(ctx, pruneEntry, []Item{localGoneItem}, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute prune: %v", err)
	}
	pr, _ := resultByID(pruneRes.Results, localGoneItem.ID)
	if pr.Status != StatusBlocked || !strings.Contains(pr.Error, "external") {
		t.Fatalf("prune-only result = %+v, want blocked due to external prunable worktree", pr)
	}
	list = gitTest(t, repo, "worktree", "list", "--porcelain")
	if !strings.Contains(list, filepath.Base(wtExtGone)) || !strings.Contains(list, filepath.Base(wtLocalGone)) {
		t.Fatalf("prune-only changed worktree metadata despite external prunable entry:\n%s", list)
	}
}

func TestGitWorktreePatchEquivalenceRejectsMergeCommits(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
	workspaces := filepath.Join(home, "workspaces")
	repo := filepath.Join(workspaces, "repo")
	initTestRepo(t, repo)

	remote := filepath.Join(t.TempDir(), "remote.git")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatalf("MkdirAll remote: %v", err)
	}
	gitTest(t, remote, "init", "--bare", "-b", "main")
	gitTest(t, repo, "remote", "add", "origin", remote)

	wt := filepath.Join(workspaces, "wt-merge")
	addWorktree(t, repo, "feature/merge", wt)
	commitInWorktree(t, wt, "linear.txt", "linear\n", "linear feature")
	linearHead := gitTest(t, wt, "rev-parse", "HEAD")

	// Upstream main carries a cherry-pick of the feature's linear commit.
	writeTestFile(t, filepath.Join(repo, "main.txt"), "main\n")
	gitTest(t, repo, "add", "main.txt")
	gitTest(t, repo, "commit", "-m", "main advances")
	gitTest(t, repo, "cherry-pick", linearHead)
	gitTest(t, repo, "push", "-u", "origin", "main")

	// Merge main back into the feature branch, adding an independent change
	// in the merge commit itself. `git cherry` skips merge commits, so only
	// the --merges guard prevents classifying the branch as integrated.
	gitTest(t, wt, "merge", "--no-ff", "--no-commit", "main")
	writeTestFile(t, filepath.Join(wt, "merge-only.txt"), "independent\n")
	gitTest(t, wt, "add", "merge-only.txt")
	gitTest(t, wt, "commit", "-m", "merge main with independent change")
	head := gitTest(t, wt, "rev-parse", "HEAD")

	if merges := gitTest(t, repo, "rev-list", "--merges", "--count", "origin/main.."+head); merges != "1" {
		t.Fatalf("rev-list --merges --count = %s, want 1", merges)
	}
	equivalent, err := patchEquivalentMerged(ctx, set.deps.ExecRunner, repo, "origin/main", head)
	if err != nil {
		t.Fatalf("patchEquivalentMerged: %v", err)
	}
	if equivalent {
		t.Fatal("branch with merge commit must not be treated as patch-equivalent")
	}

	wtPath := resolvedPath(t, wt)
	for _, base := range []string{"main", "origin/main"} {
		dirty, unpushed, err := set.gitWorktree.verifyWorktreeState(ctx, repo, wtPath, base)
		if err != nil {
			t.Fatalf("verifyWorktreeState(%s): %v", base, err)
		}
		if dirty || !unpushed {
			t.Errorf("verifyWorktreeState(%s) dirty=%v unpushed=%v, want clean with unpushed commits", base, dirty, unpushed)
		}
	}

	entry := gitEntry("worktrees", &registry.GitWorktreeSpec{
		Paths:   []string{"~/workspaces"},
		Command: "remove-and-prune",
	})
	scan, err := set.gitWorktree.Scan(ctx, entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if item, ok := itemByID(scan.Items, wtPath); ok {
		t.Fatalf("merge-containing worktree must not be selected as merged: %+v", item)
	}
}
