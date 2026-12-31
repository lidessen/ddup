package primitives

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

func TestFSScanGlobExpansionAndExclude(t *testing.T) {
	set, home, _ := newTestSet(t)
	dir := filepath.Join(home, "cache-demo")
	writeTestFile(t, filepath.Join(dir, "a.log"), "aaaa")
	writeTestFile(t, filepath.Join(dir, "b.log"), "bbbb")
	writeTestFile(t, filepath.Join(dir, "c.txt"), "cccc")

	entry := fsEntry("glob", "Glob", &registry.FSSpec{
		Paths:   []string{"~/cache-demo/*.log"},
		Exclude: []string{"b.log"},
		Action:  "trash",
	})
	res, err := set.fs.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %+v, want 1", res.Items)
	}
	it := res.Items[0]
	if it.Target != filepath.Join(dir, "a.log") || it.Bytes != 4 {
		t.Errorf("item = %+v", it)
	}
}

func TestFSScanWalkPatternsExcludeAgeSizeDepth(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	set, home, _ := newTestSet(t, withNow(now))
	logs := filepath.Join(home, "logs")
	old := now.Add(-10 * 24 * time.Hour)
	recent := now.Add(-1 * 24 * time.Hour)

	writeTestFile(t, filepath.Join(logs, "old.log"), strings.Repeat("x", 20))
	writeTestFile(t, filepath.Join(logs, "new.log"), strings.Repeat("x", 20))
	writeTestFile(t, filepath.Join(logs, "small.log"), "xx")
	writeTestFile(t, filepath.Join(logs, "skip.log"), strings.Repeat("x", 20))
	writeTestFile(t, filepath.Join(logs, "sub", "deep.log"), strings.Repeat("x", 20))
	writeTestFile(t, filepath.Join(logs, "sub", "too", "deeper.log"), strings.Repeat("x", 20))

	chtimes(t, filepath.Join(logs, "old.log"), old)
	chtimes(t, filepath.Join(logs, "new.log"), recent)
	chtimes(t, filepath.Join(logs, "small.log"), old)
	chtimes(t, filepath.Join(logs, "skip.log"), old)
	chtimes(t, filepath.Join(logs, "sub", "deep.log"), old)
	chtimes(t, filepath.Join(logs, "sub", "too", "deeper.log"), old)

	entry := fsEntry("logs", "Logs", &registry.FSSpec{
		Paths:        []string{"~/logs"},
		Patterns:     []string{"*.log"},
		Exclude:      []string{"skip.log"},
		MaxDepth:     2,
		MinAgeDays:   7,
		MinSizeBytes: 10,
		Action:       "trash",
	})
	res, err := set.fs.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	var ids []string
	for _, it := range res.Items {
		ids = append(ids, filepath.Base(it.Target))
	}
	want := []string{"old.log", "deep.log"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Errorf("matched = %v, want %v", ids, want)
	}
	if res.TotalBytes != 40 {
		t.Errorf("TotalBytes = %d, want 40", res.TotalBytes)
	}
}

func TestFSScanIncludeDirs(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	set, home, _ := newTestSet(t, withNow(now))
	derived := filepath.Join(home, "DerivedData")
	projA := filepath.Join(derived, "ProjectA")
	projB := filepath.Join(derived, "ProjectB")
	projC := filepath.Join(derived, "ProjectC")
	writeTestFile(t, filepath.Join(projA, "nested", "a.o"), "12345")
	writeTestFile(t, filepath.Join(projB, "b.o"), "123456")
	writeTestFile(t, filepath.Join(projC, "fresh.o"), "1234567")
	old := now.Add(-30 * 24 * time.Hour)
	recent := now.Add(-1 * 24 * time.Hour)
	chtimes(t, filepath.Join(projA, "nested", "a.o"), old)
	chtimes(t, filepath.Join(projA, "nested"), old)
	chtimes(t, projA, old)
	chtimes(t, filepath.Join(projB, "b.o"), old)
	chtimes(t, projB, old)
	// ProjectC itself and its subdirectory are old, but a freshly written file
	// inside keeps the tree active and must exclude the directory.
	chtimes(t, filepath.Join(projC, "fresh.o"), recent)
	chtimes(t, projC, old)

	entry := fsEntry("derived", "Derived", &registry.FSSpec{
		Paths:       []string{"~/DerivedData"},
		IncludeDirs: true,
		MinAgeDays:  7,
		Action:      "trash",
	})
	res, err := set.fs.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %+v, want 2 project dirs", res.Items)
	}
	byTarget := map[string]Item{}
	for _, it := range res.Items {
		byTarget[it.Target] = it
	}
	a, ok := byTarget[projA]
	if !ok {
		t.Fatalf("missing ProjectA item: %+v", res.Items)
	}
	if a.Bytes != 5 {
		t.Errorf("ProjectA Bytes = %d, want 5 (recursive dir size)", a.Bytes)
	}
	b, ok := byTarget[projB]
	if !ok || b.Bytes != 6 {
		t.Errorf("ProjectB = %+v ok=%v, want 6 bytes", b, ok)
	}
	if _, ok := byTarget[projC]; ok {
		t.Errorf("ProjectC with a fresh nested file should not be matched: %+v", res.Items)
	}
	for _, it := range res.Items {
		if strings.Contains(it.Target, "nested") {
			t.Errorf("unexpected nested item %q", it.Target)
		}
	}
}

func TestFSScanGlobDirMinAgeUsesNewestTreeModTime(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	set, home, _ := newTestSet(t, withNow(now))
	old := now.Add(-30 * 24 * time.Hour)
	recent := now.Add(-1 * 24 * time.Hour)

	staleTarget := filepath.Join(home, "workspaces", "stale", "target")
	freshTarget := filepath.Join(home, "workspaces", "fresh", "target")
	writeTestFile(t, filepath.Join(staleTarget, "debug", "app"), "stale")
	writeTestFile(t, filepath.Join(freshTarget, "debug", "app"), "fresh")
	chtimes(t, filepath.Join(staleTarget, "debug", "app"), old)
	chtimes(t, filepath.Join(staleTarget, "debug"), old)
	chtimes(t, staleTarget, old)
	// Only the leaf file is recent; the target/ directory itself looks old.
	chtimes(t, filepath.Join(freshTarget, "debug", "app"), recent)
	chtimes(t, filepath.Join(freshTarget, "debug"), old)
	chtimes(t, freshTarget, old)

	entry := fsEntry("targets", "Targets", &registry.FSSpec{
		Paths:       []string{"~/workspaces/*/target"},
		IncludeDirs: true,
		MinAgeDays:  7,
		Action:      "trash",
	})
	res, err := set.fs.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Target != staleTarget {
		t.Fatalf("items = %+v, want only %s", res.Items, staleTarget)
	}
	if res.Items[0].Bytes != 5 {
		t.Errorf("stale target bytes = %d, want 5", res.Items[0].Bytes)
	}
}

func TestFSScanRootDirectoryWithoutSelectorsIsSingleItem(t *testing.T) {
	set, home, _ := newTestSet(t)
	cache := filepath.Join(home, "Library", "Caches", "com.example.cache")
	writeTestFile(t, filepath.Join(cache, "a.bin"), "12345")
	writeTestFile(t, filepath.Join(cache, "sub", "b.bin"), "1234567890")

	entry := fsEntry("cache", "Cache", &registry.FSSpec{
		Paths:  []string{cache},
		Action: "trash",
	})
	res, err := set.fs.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %+v, want 1 root item", res.Items)
	}
	if res.Items[0].Target != cache || res.Items[0].Bytes != 15 {
		t.Errorf("item = %+v, want target=%s bytes=15", res.Items[0], cache)
	}
	if res.TotalBytes != 15 {
		t.Errorf("TotalBytes = %d, want 15", res.TotalBytes)
	}
}

func TestFSScanProtectedPathEmitsDiagnostic(t *testing.T) {
	set, home, _ := newTestSet(t)
	protected := filepath.Join(home, "Documents", "secret")
	writeTestFile(t, filepath.Join(home, "Documents", "secret", "note.txt"), "do not touch")

	entry := fsEntry("docs", "Docs", &registry.FSSpec{
		Paths:  []string{"~/Documents/secret"},
		Action: "trash",
	})
	res, err := set.fs.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Items) != 0 {
		t.Fatalf("items = %+v, want none", res.Items)
	}
	diag, ok := diagnosticByCode(res.Diagnostics, CodePathProtected)
	if !ok {
		t.Fatalf("diagnostics = %+v, want %s", res.Diagnostics, CodePathProtected)
	}
	if diag.Target != protected || diag.Level != LevelWarn {
		t.Errorf("diagnostic = %+v", diag)
	}
	// The scan must not have deleted anything.
	if !pathExists(filepath.Join(protected, "note.txt")) {
		t.Error("protected file was removed by scan")
	}
}

func TestFSScanPermissionDegradedDiagnostics(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission tests are unreliable as root")
	}
	for _, requiresFDA := range []bool{false, true} {
		name := "permission_denied"
		wantCode := CodePermissionDenied
		if requiresFDA {
			name = "fda_required"
			wantCode = CodeFDARequired
		}
		t.Run(name, func(t *testing.T) {
			set, home, _ := newTestSet(t)
			locked := filepath.Join(home, "locked")
			writeTestFile(t, filepath.Join(locked, "file.txt"), "data")
			if err := os.Chmod(locked, 0o000); err != nil {
				t.Fatalf("Chmod: %v", err)
			}
			t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

			entry := fsEntry("locked", "Locked", &registry.FSSpec{
				Paths:    []string{"~/locked"},
				Patterns: []string{"*"},
				Action:   "trash",
			})
			entry.RequiresFDA = requiresFDA
			res, err := set.fs.Scan(context.Background(), entry)
			if err != nil {
				t.Fatalf("Scan: %v", err)
			}
			diag, ok := diagnosticByCode(res.Diagnostics, wantCode)
			if !ok {
				t.Fatalf("diagnostics = %+v, want %s", res.Diagnostics, wantCode)
			}
			if diag.Level != LevelDegraded {
				t.Errorf("diagnostic level = %q, want %q", diag.Level, LevelDegraded)
			}
		})
	}
}

func TestFSExecuteTrashDryRunCollisionAndPermanent(t *testing.T) {
	set, home, trashDir := newTestSet(t)
	dir := filepath.Join(home, "data")
	fileA := filepath.Join(dir, "file1.txt")
	writeTestFile(t, fileA, "hello")
	// Pre-existing trashed name forces collision-safe naming.
	existing := filepath.Join(trashDir, "file1.txt")
	writeTestFile(t, existing, "old")

	entry := fsEntry("data", "Data", &registry.FSSpec{
		Paths:  []string{"~/.Trash/nonexistent", fileA},
		Action: "trash",
	})
	// Scan explains the target directly.
	scan, err := set.fs.Scan(context.Background(), fsEntry("data", "Data", &registry.FSSpec{Paths: []string{fileA}, Action: "trash"}))
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(scan.Items) != 1 {
		t.Fatalf("scan items = %+v", scan.Items)
	}
	items := scan.Items

	// Dry run leaves everything in place.
	dry, err := set.fs.Execute(context.Background(), entry, items, ExecuteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Execute dry run: %v", err)
	}
	if dry.Results[0].Status != StatusDryRun {
		t.Errorf("status = %q, want %q", dry.Results[0].Status, StatusDryRun)
	}
	if !pathExists(fileA) {
		t.Fatal("dry run removed the file")
	}
	if dry.BytesReclaimed != 0 {
		t.Errorf("dry run BytesReclaimed = %d", dry.BytesReclaimed)
	}

	// Trash-first move with collision handling.
	res, err := set.fs.Execute(context.Background(), entry, items, ExecuteOptions{DeletionMode: safety.DeletionTrash})
	if err != nil {
		t.Fatalf("Execute trash: %v", err)
	}
	r := res.Results[0]
	if r.Status != StatusOK {
		t.Fatalf("result = %+v", r)
	}
	wantTrash := filepath.Join(trashDir, "file1 2.txt")
	if r.TrashPath != wantTrash {
		t.Errorf("TrashPath = %q, want %q", r.TrashPath, wantTrash)
	}
	if r.BytesReclaimed != 5 || res.BytesReclaimed != 5 {
		t.Errorf("BytesReclaimed = %d/%d, want 5", r.BytesReclaimed, res.BytesReclaimed)
	}
	if pathExists(fileA) {
		t.Error("source still exists after trash")
	}
	if got := mustRead(t, wantTrash); got != "hello" {
		t.Errorf("trashed content = %q, want hello", got)
	}
	if got := mustRead(t, existing); got != "old" {
		t.Errorf("existing trashed file was overwritten: %q", got)
	}

	// Permanent removal + selection filtering.
	fileB := filepath.Join(dir, "file2.txt")
	fileC := filepath.Join(dir, "file3.txt")
	writeTestFile(t, fileB, "bbbbb")
	writeTestFile(t, fileC, "ccccc")
	permEntry := fsEntry("data-remove", "Data Remove", &registry.FSSpec{
		Paths:  []string{fileB, fileC},
		Action: "remove",
	})
	permItems, err := set.fs.Scan(context.Background(), permEntry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(permItems.Items) != 2 {
		t.Fatalf("items = %+v", permItems.Items)
	}
	perm, err := set.fs.Execute(context.Background(), permEntry, permItems.Items, ExecuteOptions{
		DeletionMode:    safety.DeletionPermanent,
		SelectedItemIDs: map[string]bool{fileB: true},
	})
	if err != nil {
		t.Fatalf("Execute permanent: %v", err)
	}
	rb, _ := resultByID(perm.Results, fileB)
	rc, _ := resultByID(perm.Results, fileC)
	if rb.Status != StatusOK || rb.Action != ActionRemove || rb.BytesReclaimed != 5 {
		t.Errorf("fileB result = %+v", rb)
	}
	if rc.Status != StatusSkipped {
		t.Errorf("fileC result = %+v, want skipped", rc)
	}
	if pathExists(fileB) {
		t.Error("fileB still exists after permanent removal")
	}
	if !pathExists(fileC) {
		t.Error("unselected fileC was removed")
	}
}

func TestFSExecuteProtectedRecheck(t *testing.T) {
	set, home, _ := newTestSet(t)
	protected := filepath.Join(home, "Documents", "keep.txt")
	writeTestFile(t, protected, "important")
	entry := fsEntry("docs", "Docs", &registry.FSSpec{Paths: []string{protected}, Action: "trash"})
	items := []Item{{ID: protected, Target: protected, Title: "keep.txt"}}
	res, err := set.fs.Execute(context.Background(), entry, items, ExecuteOptions{DeletionMode: safety.DeletionTrash})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Results) != 1 || res.Results[0].Status != StatusBlocked {
		t.Fatalf("results = %+v, want blocked", res.Results)
	}
	if !hasDiagnostic(res.Diagnostics, CodePathProtected) {
		t.Errorf("diagnostics = %+v, want %s", res.Diagnostics, CodePathProtected)
	}
	if !pathExists(protected) {
		t.Fatal("protected file was removed")
	}
}

func TestFSExecuteRejectsUnknownDeletionMode(t *testing.T) {
	set, home, _ := newTestSet(t)
	file := filepath.Join(home, "x.txt")
	writeTestFile(t, file, "x")
	entry := fsEntry("x", "X", &registry.FSSpec{Paths: []string{file}, Action: "trash"})
	_, err := set.fs.Execute(context.Background(), entry, []Item{{ID: file, Target: file}}, ExecuteOptions{DeletionMode: "bogus"})
	if !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("err = %v, want ErrInvalidSpec", err)
	}
}

func TestFSExecuteMissingTargetSkipped(t *testing.T) {
	set, home, _ := newTestSet(t)
	file := filepath.Join(home, "gone.txt")
	entry := fsEntry("gone", "Gone", &registry.FSSpec{Paths: []string{file}, Action: "trash"})
	res, err := set.fs.Execute(context.Background(), entry, []Item{{ID: file, Target: file}}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Results[0].Status != StatusSkipped {
		t.Errorf("result = %+v, want skipped", res.Results[0])
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", path, err)
	}
	return string(data)
}

func TestFSExecuteRejectsTargetsOutsideDescriptorScope(t *testing.T) {
	set, home, _ := newTestSet(t)
	data := filepath.Join(home, "data")
	logs := filepath.Join(home, "logs")
	outsider := filepath.Join(home, "elsewhere", "secret.txt")
	writeTestFile(t, filepath.Join(data, "a.txt"), "a")
	writeTestFile(t, filepath.Join(data, "keep.txt"), "keep")
	writeTestFile(t, filepath.Join(logs, "a.log"), "log")
	writeTestFile(t, filepath.Join(logs, "sub", "deep.log"), "deep")
	writeTestFile(t, filepath.Join(logs, "note.txt"), "note")
	writeTestFile(t, outsider, "secret")
	ctx := context.Background()

	t.Run("plain root", func(t *testing.T) {
		entry := fsEntry("data", "Data", &registry.FSSpec{Paths: []string{"~/data"}, Action: "trash"})
		res, err := set.fs.Execute(ctx, entry, []Item{{ID: outsider, Target: outsider}}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked || !hasDiagnostic(res.Diagnostics, CodeOutOfScope) {
			t.Fatalf("result = %+v diagnostics = %+v, want blocked out_of_scope", res.Results[0], res.Diagnostics)
		}
		if !pathExists(outsider) {
			t.Fatal("out-of-scope target was removed")
		}
	})

	t.Run("dry run also blocks", func(t *testing.T) {
		entry := fsEntry("data", "Data", &registry.FSSpec{Paths: []string{"~/data"}, Action: "trash"})
		res, err := set.fs.Execute(ctx, entry, []Item{{ID: outsider, Target: outsider}}, ExecuteOptions{DryRun: true})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked {
			t.Fatalf("dry-run result = %+v, want blocked", res.Results[0])
		}
	})

	t.Run("glob root", func(t *testing.T) {
		entry := fsEntry("logs", "Logs", &registry.FSSpec{Paths: []string{"~/logs/*.log"}, Action: "trash"})
		items := []Item{
			{ID: filepath.Join(logs, "sub", "deep.log"), Target: filepath.Join(logs, "sub", "deep.log")},
			{ID: filepath.Join(logs, "note.txt"), Target: filepath.Join(logs, "note.txt")},
			{ID: filepath.Join(logs, "a.log"), Target: filepath.Join(logs, "a.log")},
		}
		res, err := set.fs.Execute(ctx, entry, items, ExecuteOptions{DeletionMode: safety.DeletionTrash})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		for _, id := range []string{items[0].ID, items[1].ID} {
			r, _ := resultByID(res.Results, id)
			if r.Status != StatusBlocked {
				t.Errorf("item %s status = %q, want blocked", id, r.Status)
			}
			if !pathExists(id) {
				t.Errorf("out-of-scope item %s was removed", id)
			}
		}
		if r, _ := resultByID(res.Results, items[2].ID); r.Status != StatusOK {
			t.Errorf("in-scope item result = %+v", r)
		}
	})

	t.Run("selectors and exclude", func(t *testing.T) {
		entry := fsEntry("data", "Data", &registry.FSSpec{
			Paths:    []string{"~/data"},
			Patterns: []string{"*.txt"},
			Exclude:  []string{"keep.txt"},
			Action:   "trash",
		})
		items := []Item{
			{ID: filepath.Join(data, "keep.txt"), Target: filepath.Join(data, "keep.txt")},
			{ID: data, Target: data},
			{ID: filepath.Join(data, "a.txt"), Target: filepath.Join(data, "a.txt")},
		}
		res, err := set.fs.Execute(ctx, entry, items, ExecuteOptions{DeletionMode: safety.DeletionTrash})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		for _, id := range []string{items[0].ID, items[1].ID} {
			r, _ := resultByID(res.Results, id)
			if r.Status != StatusBlocked || !pathExists(id) {
				t.Errorf("item %s = %+v, want blocked and intact", id, r)
			}
		}
		if r, _ := resultByID(res.Results, items[2].ID); r.Status != StatusOK {
			t.Errorf("in-scope item result = %+v", r)
		}
	})

	t.Run("symlinked root and target", func(t *testing.T) {
		link := filepath.Join(home, "link-data")
		if err := os.Symlink(data, link); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		target := filepath.Join(data, "keep.txt")
		viaLink := filepath.Join(link, "keep.txt")
		entry := fsEntry("data", "Data", &registry.FSSpec{
			Paths:    []string{"~/link-data"},
			Patterns: []string{"*.txt"},
			Action:   "trash",
		})
		// A configured symlink root is an exact-only match: Scan records the
		// symlink itself, so its referent is not a valid target.
		res, err := set.fs.Execute(ctx, entry, []Item{{ID: target, Target: target}}, ExecuteOptions{DryRun: true})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked || !hasDiagnostic(res.Diagnostics, CodeOutOfScope) {
			t.Errorf("referent of symlinked root = %+v diagnostics=%+v, want blocked out_of_scope", res.Results[0], res.Diagnostics)
		}
		res, err = set.fs.Execute(ctx, entry, []Item{{ID: link, Target: link}}, ExecuteOptions{DryRun: true})
		if err != nil {
			t.Fatalf("Execute link: %v", err)
		}
		if res.Results[0].Status != StatusDryRun {
			t.Errorf("symlink root itself = %+v, want dry_run", res.Results[0])
		}
		realEntry := fsEntry("data", "Data", &registry.FSSpec{
			Paths:    []string{data},
			Patterns: []string{"*.txt"},
			Action:   "trash",
		})
		res, err = set.fs.Execute(ctx, realEntry, []Item{{ID: viaLink, Target: viaLink}}, ExecuteOptions{DryRun: true})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusDryRun {
			t.Errorf("target resolving inside the configured real root = %+v, want dry_run", res.Results[0])
		}
	})

	t.Run("symlinked parent escaping the root", func(t *testing.T) {
		cache := filepath.Join(home, "cache")
		outside := filepath.Join(home, "outside")
		writeTestFile(t, filepath.Join(outside, "secret.txt"), "secret")
		if err := os.MkdirAll(cache, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.Symlink(outside, filepath.Join(cache, "link")); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		writeTestFile(t, filepath.Join(cache, "plain.txt"), "plain")

		entry := fsEntry("cache", "Cache", &registry.FSSpec{
			Paths:    []string{cache},
			Patterns: []string{"*.txt"},
			Action:   "trash",
		})
		escape := filepath.Join(cache, "link", "secret.txt")
		res, err := set.fs.Execute(ctx, entry, []Item{{ID: escape, Target: escape}}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked || !hasDiagnostic(res.Diagnostics, CodeOutOfScope) {
			t.Fatalf("escape through symlinked parent = %+v diagnostics=%+v, want blocked out_of_scope", res.Results[0], res.Diagnostics)
		}
		if !pathExists(filepath.Join(outside, "secret.txt")) {
			t.Fatal("file outside the root was removed through a symlinked parent")
		}

		// The symlink itself lives inside the root and stays in scope.
		linkTarget := filepath.Join(cache, "link")
		linkEntry := fsEntry("cache-link", "Cache Link", &registry.FSSpec{
			Paths:    []string{cache},
			Patterns: []string{"*"},
			Action:   "trash",
		})
		res, err = set.fs.Execute(ctx, linkEntry, []Item{{ID: linkTarget, Target: linkTarget}}, ExecuteOptions{DryRun: true})
		if err != nil {
			t.Fatalf("Execute symlink: %v", err)
		}
		if res.Results[0].Status != StatusDryRun {
			t.Errorf("symlink inside the root = %+v, want dry_run", res.Results[0])
		}
		if !pathExists(filepath.Join(outside, "secret.txt")) {
			t.Error("symlink target outside the root was touched")
		}
	})

	t.Run("excluded ancestor", func(t *testing.T) {
		nested := filepath.Join(data, "skip", "deep.txt")
		writeTestFile(t, nested, "deep")
		entry := fsEntry("data", "Data", &registry.FSSpec{
			Paths:    []string{"~/data"},
			Patterns: []string{"*.txt"},
			Exclude:  []string{"skip"},
			Action:   "trash",
		})
		res, err := set.fs.Execute(ctx, entry, []Item{{ID: nested, Target: nested}}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked || !pathExists(nested) {
			t.Fatalf("item below an excluded ancestor = %+v, want blocked and intact", res.Results[0])
		}
	})

	t.Run("directory target without include dirs", func(t *testing.T) {
		sub := filepath.Join(data, "sub")
		writeTestFile(t, filepath.Join(sub, "x.txt"), "x")
		entry := fsEntry("data", "Data", &registry.FSSpec{
			Paths:    []string{"~/data"},
			Patterns: []string{"*"},
			Action:   "trash",
		})
		res, err := set.fs.Execute(ctx, entry, []Item{{ID: sub, Target: sub}}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusBlocked || !pathExists(sub) {
			t.Fatalf("directory without include_dirs = %+v, want blocked and intact", res.Results[0])
		}

		withDirs := fsEntry("data", "Data", &registry.FSSpec{
			Paths:       []string{"~/data"},
			Patterns:    []string{"*"},
			IncludeDirs: true,
			Action:      "trash",
		})
		res, err = set.fs.Execute(ctx, withDirs, []Item{{ID: sub, Target: sub}}, ExecuteOptions{DryRun: true})
		if err != nil {
			t.Fatalf("Execute with include_dirs: %v", err)
		}
		if res.Results[0].Status != StatusDryRun {
			t.Errorf("directory with include_dirs = %+v, want dry_run", res.Results[0])
		}
	})
}

func TestFSWholeDirectoryRespectsProtectedDescendant(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission tests are unreliable as root")
	}
	ctx := context.Background()

	t.Run("scan refuses the parent and execute re-checks", func(t *testing.T) {
		home := t.TempDir()
		parent := filepath.Join(home, "cache")
		keep := filepath.Join(parent, "keep")
		nested := filepath.Join(parent, "sub", "keep")
		writeTestFile(t, filepath.Join(parent, "other.bin"), "other")
		writeTestFile(t, filepath.Join(keep, "secret.txt"), "secret")
		writeTestFile(t, filepath.Join(nested, "secret.txt"), "secret")
		set := newTestSetAt(t, home, withGuard(t, keep, nested))

		whole := fsEntry("cache", "Cache", &registry.FSSpec{Paths: []string{parent}, Action: "trash"})
		scan, err := set.fs.Scan(ctx, whole)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(scan.Items) != 0 {
			t.Fatalf("items = %+v, want none: the parent contains protected paths", scan.Items)
		}
		diag, ok := diagnosticByCode(scan.Diagnostics, CodePathProtected)
		if !ok || diag.Target != parent || !strings.Contains(diag.Message, keep) {
			t.Fatalf("diagnostics = %+v, want path_protected for %s naming %s", scan.Diagnostics, parent, keep)
		}

		// Selectors that would record directories must refuse the directory
		// that contains a protected root.
		selective := fsEntry("cache", "Cache", &registry.FSSpec{
			Paths:       []string{parent},
			Patterns:    []string{"*"},
			IncludeDirs: true,
			Action:      "trash",
		})
		scan, err = set.fs.Scan(ctx, selective)
		if err != nil {
			t.Fatalf("Scan selective: %v", err)
		}
		for _, it := range scan.Items {
			if it.Target == filepath.Join(parent, "sub") || it.Target == keep {
				t.Errorf("directory %s containing a protected root was recorded", it.Target)
			}
		}

		for _, opts := range []ExecuteOptions{{DeletionMode: safety.DeletionTrash}, {DeletionMode: safety.DeletionPermanent}, {DryRun: true}} {
			res, err := set.fs.Execute(ctx, whole, []Item{{ID: parent, Target: parent}}, opts)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if res.Results[0].Status != StatusBlocked || !hasDiagnostic(res.Diagnostics, CodePathProtected) {
				t.Fatalf("execute (%+v) = %+v diagnostics=%+v, want blocked path_protected", opts, res.Results[0], res.Diagnostics)
			}
		}
		for _, p := range []string{filepath.Join(keep, "secret.txt"), filepath.Join(nested, "secret.txt"), filepath.Join(parent, "other.bin")} {
			if !pathExists(p) {
				t.Errorf("%s was removed", p)
			}
		}
	})

	t.Run("case-insensitive like PathGuard", func(t *testing.T) {
		home := t.TempDir()
		parent := filepath.Join(home, "cache")
		writeTestFile(t, filepath.Join(parent, "keep", "secret.txt"), "secret")
		set := newTestSetAt(t, home, withGuard(t, filepath.Join(parent, "KEEP")))
		whole := fsEntry("cache", "Cache", &registry.FSSpec{Paths: []string{parent}, Action: "trash"})
		scan, err := set.fs.Scan(ctx, whole)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(scan.Items) != 0 || !hasDiagnostic(scan.Diagnostics, CodePathProtected) {
			t.Fatalf("scan = %+v, want no items and path_protected", scan)
		}
	})
}

func TestFSGlobPermissionDegradedDiagnostics(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission tests are unreliable as root")
	}
	for _, requiresFDA := range []bool{false, true} {
		name := "permission_denied"
		wantCode := CodePermissionDenied
		if requiresFDA {
			name = "fda_required"
			wantCode = CodeFDARequired
		}
		t.Run(name, func(t *testing.T) {
			set, home, _ := newTestSet(t)
			locked := filepath.Join(home, "locked")
			writeTestFile(t, filepath.Join(locked, "file.log"), "data")
			if err := os.Chmod(locked, 0o000); err != nil {
				t.Fatalf("Chmod: %v", err)
			}
			t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

			entry := fsEntry("glob", "Glob", &registry.FSSpec{Paths: []string{"~/locked/*.log"}, Action: "trash"})
			entry.RequiresFDA = requiresFDA
			res, err := set.fs.Scan(context.Background(), entry)
			if err != nil {
				t.Fatalf("Scan: %v", err)
			}
			if len(res.Items) != 0 {
				t.Fatalf("items = %+v, want none", res.Items)
			}
			diag, ok := diagnosticByCode(res.Diagnostics, wantCode)
			if !ok || diag.Level != LevelDegraded || diag.Target != locked {
				t.Fatalf("diagnostics = %+v, want degraded %s for %s", res.Diagnostics, wantCode, locked)
			}

			// The same problem inside a globbed intermediate directory.
			nested := fsEntry("nested", "Nested", &registry.FSSpec{Paths: []string{"~/locked/*/deep.log"}, Action: "trash"})
			nested.RequiresFDA = requiresFDA
			res, err = set.fs.Scan(context.Background(), nested)
			if err != nil {
				t.Fatalf("Scan nested: %v", err)
			}
			if _, ok := diagnosticByCode(res.Diagnostics, wantCode); !ok {
				t.Fatalf("nested diagnostics = %+v, want %s", res.Diagnostics, wantCode)
			}
		})
	}
}

func TestTrashConcurrentSameBasenameKeepsEveryFile(t *testing.T) {
	set, home, trashDir := newTestSet(t)
	entry := fsEntry("reports", "Reports", &registry.FSSpec{
		Paths:       []string{"~/reports"},
		Patterns:    []string{"report.txt", "bundle"},
		IncludeDirs: true,
		Action:      "trash",
	})

	const n = 24
	want := map[string]bool{"pre-existing": false}
	var items []Item
	for i := 0; i < n; i++ {
		file := filepath.Join(home, "reports", fmt.Sprintf("dir-%02d", i), "report.txt")
		content := fmt.Sprintf("file-content-%02d", i)
		writeTestFile(t, file, content)
		want[content] = false
		items = append(items, Item{ID: file, Target: file})

		bundle := filepath.Join(home, "reports", fmt.Sprintf("dir-%02d", i), "bundle")
		inner := fmt.Sprintf("bundle-content-%02d", i)
		writeTestFile(t, filepath.Join(bundle, "inner.txt"), inner)
		want[inner] = false
		items = append(items, Item{ID: bundle, Target: bundle})
	}
	// An earlier trashed file with the same basename must survive too.
	writeTestFile(t, filepath.Join(trashDir, "report.txt"), "pre-existing")

	var wg sync.WaitGroup
	errs := make(chan error, len(items))
	for _, it := range items {
		wg.Add(1)
		go func(it Item) {
			defer wg.Done()
			res, err := set.fs.Execute(context.Background(), entry, []Item{it}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
			if err != nil {
				errs <- err
				return
			}
			if len(res.Results) != 1 || res.Results[0].Status != StatusOK {
				errs <- fmt.Errorf("result for %s = %+v", it.Target, res.Results)
				return
			}
			if pathExists(it.Target) {
				errs <- fmt.Errorf("source %s still exists", it.Target)
			}
		}(it)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	walkErr := filepath.WalkDir(trashDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if _, tracked := want[string(data)]; tracked {
			want[string(data)] = true
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir: %v", walkErr)
	}
	for content, found := range want {
		if !found {
			t.Errorf("trashed content %q was lost", content)
		}
	}
}

func TestTrashConcurrentDirectoriesWithIdenticalBasenames(t *testing.T) {
	set, home, trashDir := newTestSet(t)
	entry := fsEntry("bundles", "Bundles", &registry.FSSpec{
		Paths:       []string{"~/bundles"},
		Patterns:    []string{"bundle"},
		IncludeDirs: true,
		Action:      "trash",
	})

	const n = 16
	want := map[string]bool{}
	var items []Item
	for i := 0; i < n; i++ {
		dir := filepath.Join(home, "bundles", fmt.Sprintf("parent-%02d", i), "bundle")
		content := fmt.Sprintf("bundle-content-%02d", i)
		writeTestFile(t, filepath.Join(dir, "inner", "data.txt"), content)
		want[content] = false
		items = append(items, Item{ID: dir, Target: dir})
	}

	var wg sync.WaitGroup
	errs := make(chan error, len(items))
	dests := make(chan string, len(items))
	for _, it := range items {
		wg.Add(1)
		go func(it Item) {
			defer wg.Done()
			res, err := set.fs.Execute(context.Background(), entry, []Item{it}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
			if err != nil {
				errs <- err
				return
			}
			if len(res.Results) != 1 || res.Results[0].Status != StatusOK {
				errs <- fmt.Errorf("result for %s = %+v", it.Target, res.Results)
				return
			}
			if pathExists(it.Target) {
				errs <- fmt.Errorf("source %s still exists", it.Target)
			}
			dests <- res.Results[0].TrashPath
		}(it)
	}
	wg.Wait()
	close(errs)
	close(dests)
	for err := range errs {
		t.Error(err)
	}

	seen := map[string]bool{}
	for dest := range dests {
		if seen[dest] {
			t.Errorf("two directories were trashed to the same destination %q", dest)
		}
		seen[dest] = true
	}
	walkErr := filepath.WalkDir(trashDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if _, tracked := want[string(data)]; tracked {
			want[string(data)] = true
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir: %v", walkErr)
	}
	for content, found := range want {
		if !found {
			t.Errorf("trashed directory content %q was lost", content)
		}
	}
}

func TestCopyTreeNeverDeletesAnUnclaimedDestination(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src")
	writeTestFile(t, filepath.Join(src, "file.txt"), "new")
	dest := filepath.Join(base, "dest")
	writeTestFile(t, dest, "existing")

	claimed, err := copyTree(context.Background(), src, dest)
	if claimed || !errors.Is(err, os.ErrExist) {
		t.Fatalf("copyTree onto an occupied name = (claimed=%v, err=%v), want (false, ErrExist)", claimed, err)
	}
	if got := mustRead(t, dest); got != "existing" {
		t.Fatalf("occupied destination was modified: %q", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	claimed, err = copyTree(ctx, src, dest)
	if claimed || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled copyTree = (claimed=%v, err=%v), want (false, context.Canceled)", claimed, err)
	}
	if got := mustRead(t, dest); got != "existing" {
		t.Fatalf("cancelled copy modified the destination: %q", got)
	}

	// A successful copy claims its destination.
	fresh := filepath.Join(base, "fresh")
	claimed, err = copyTree(context.Background(), src, fresh)
	if !claimed || err != nil {
		t.Fatalf("copyTree = (claimed=%v, err=%v), want (true, nil)", claimed, err)
	}
	if got := mustRead(t, filepath.Join(fresh, "file.txt")); got != "new" {
		t.Errorf("copied content = %q", got)
	}
}

func TestCopyAcrossDevicesOnlyCleansUpClaimedDestinations(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission tests are unreliable as root")
	}
	set, _, _ := newTestSet(t)
	base := t.TempDir()

	// An occupied destination is never touched.
	src := filepath.Join(base, "src")
	writeTestFile(t, filepath.Join(src, "file.txt"), "new")
	occupied := filepath.Join(base, "occupied")
	writeTestFile(t, occupied, "existing")
	err := set.fs.copyAcrossDevices(context.Background(), src, occupied)
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("err = %v, want os.ErrExist", err)
	}
	if got := mustRead(t, occupied); got != "existing" {
		t.Fatalf("occupied destination was modified: %q", got)
	}
	if !pathExists(filepath.Join(src, "file.txt")) {
		t.Error("source was removed even though the destination was not claimed")
	}

	// A failure after claiming cleans up only the claimed destination.
	srcDir := filepath.Join(base, "src-dir")
	writeTestFile(t, filepath.Join(srcDir, "ok.txt"), "ok")
	unreadable := filepath.Join(srcDir, "locked.txt")
	writeTestFile(t, unreadable, "locked")
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o644) })
	destDir := filepath.Join(base, "dest-dir")
	err = set.fs.copyAcrossDevices(context.Background(), srcDir, destDir)
	if err == nil {
		t.Fatal("expected the unreadable source file to fail the copy")
	}
	if pathExists(destDir) {
		t.Error("partially copied destination was not cleaned up")
	}
	if !pathExists(filepath.Join(srcDir, "ok.txt")) || !pathExists(unreadable) {
		t.Error("source was mutated by a failed copy")
	}
}

// vanishContext reports cancellation as soon as path no longer exists, which
// makes "cancel after the first item mutated disk" deterministic.
type vanishContext struct {
	context.Context
	path string
}

func (c *vanishContext) Err() error {
	if _, err := os.Lstat(c.path); errors.Is(err, os.ErrNotExist) {
		return context.Canceled
	}
	return nil
}

func TestFSExecuteCancellationReturnsCompletedResults(t *testing.T) {
	set, home, _ := newTestSet(t)
	dir := filepath.Join(home, "data")
	first := filepath.Join(dir, "first.txt")
	second := filepath.Join(dir, "second.txt")
	writeTestFile(t, first, "1")
	writeTestFile(t, second, "2")
	entry := fsEntry("data", "Data", &registry.FSSpec{
		Paths:    []string{"~/data"},
		Patterns: []string{"*.txt"},
		Action:   "trash",
	})
	items := []Item{{ID: first, Target: first}, {ID: second, Target: second}}

	res, err := set.fs.Execute(&vanishContext{Context: context.Background(), path: first}, entry, items, ExecuteOptions{DeletionMode: safety.DeletionTrash})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res == nil {
		t.Fatal("completed results were discarded on cancellation")
	}
	if len(res.Results) != 1 || res.Results[0].Item.ID != first || res.Results[0].Status != StatusOK {
		t.Fatalf("partial results = %+v, want the completed first item", res.Results)
	}
	if res.BytesReclaimed != 1 {
		t.Errorf("BytesReclaimed = %d, want 1", res.BytesReclaimed)
	}
	if pathExists(first) || !pathExists(second) {
		t.Error("unexpected filesystem state after cancellation")
	}
}

func TestFSExplicitSymlinkRootScanThenExecute(t *testing.T) {
	ctx := context.Background()
	set, home, _ := newTestSet(t)
	target := filepath.Join(home, "cache", "data")
	writeTestFile(t, filepath.Join(target, "one.bin"), "data")
	link := filepath.Join(home, "cache-link")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	entry := fsEntry("link-root", "Link Root", &registry.FSSpec{
		Paths:  []string{"~/cache-link"},
		Action: "trash",
	})
	scan, err := set.fs.Scan(ctx, entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(scan.Items) != 1 || scan.Items[0].Target != link {
		t.Fatalf("scan items = %+v, want the symlink itself as a direct item", scan.Items)
	}

	// A modified plan targeting the referent directory or a file inside it
	// must be blocked: the symlink root never authorizes its referent.
	for _, referent := range []string{target, filepath.Join(target, "one.bin")} {
		blocked, err := set.fs.Execute(ctx, entry, []Item{{ID: referent, Target: referent}}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
		if err != nil {
			t.Fatalf("Execute referent %s: %v", referent, err)
		}
		if blocked.Results[0].Status != StatusBlocked || !hasDiagnostic(blocked.Diagnostics, CodeOutOfScope) {
			t.Fatalf("referent %s = %+v diagnostics=%+v, want blocked out_of_scope", referent, blocked.Results[0], blocked.Diagnostics)
		}
	}
	if !pathExists(filepath.Join(target, "one.bin")) {
		t.Fatal("referent was mutated through a hand-crafted plan")
	}

	res, err := set.fs.Execute(ctx, entry, scan.Items, ExecuteOptions{DeletionMode: safety.DeletionTrash})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Results) != 1 || res.Results[0].Status != StatusOK {
		t.Fatalf("execute results = %+v, want the scanned symlink trashed", res.Results)
	}
	if pathExists(link) {
		t.Error("symlink root still exists after trashing")
	}
	if !pathExists(filepath.Join(target, "one.bin")) {
		t.Error("the symlink's referent was mutated instead of the link itself")
	}
	if res.Results[0].TrashPath == "" || !pathExists(res.Results[0].TrashPath) {
		t.Errorf("TrashPath = %q not present", res.Results[0].TrashPath)
	}
}

func TestFSExcludedSymlinkAncestorBlocksExecute(t *testing.T) {
	ctx := context.Background()
	set, home, _ := newTestSet(t)
	cache := filepath.Join(home, "cache")
	real := filepath.Join(cache, "real")
	writeTestFile(t, filepath.Join(real, "file.txt"), "keep")
	link := filepath.Join(cache, "skip-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	target := filepath.Join(link, "file.txt")

	entry := fsEntry("cache", "Cache", &registry.FSSpec{
		Paths:    []string{cache},
		Patterns: []string{"*.txt"},
		Exclude:  []string{"skip-link"},
		Action:   "trash",
	})
	res, err := set.fs.Execute(ctx, entry, []Item{{ID: target, Target: target}}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Results[0].Status != StatusBlocked {
		t.Fatalf("target through an excluded symlink ancestor = %+v, want blocked", res.Results[0])
	}
	if !pathExists(filepath.Join(real, "file.txt")) {
		t.Fatal("file below the excluded ancestor was removed")
	}

	// Control: without the exclude the same target is in scope.
	open := fsEntry("cache", "Cache", &registry.FSSpec{
		Paths:    []string{cache},
		Patterns: []string{"*.txt"},
		Action:   "trash",
	})
	res, err = set.fs.Execute(ctx, open, []Item{{ID: target, Target: target}}, ExecuteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Execute control: %v", err)
	}
	if res.Results[0].Status != StatusDryRun {
		t.Fatalf("control result = %+v, want dry_run", res.Results[0])
	}

	// An alternate-case spelling of the root (possible on a case-insensitive
	// filesystem) must still run the lexical Exclude check instead of being
	// mistaken for an escaped path relative to the root.
	altTarget := filepath.Join(home, "Cache", "skip-link", "file.txt")
	res, err = set.fs.Execute(ctx, entry, []Item{{ID: altTarget, Target: altTarget}}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
	if err != nil {
		t.Fatalf("Execute alternate case: %v", err)
	}
	if res.Results[0].Status != StatusBlocked {
		t.Fatalf("alternate-case target through an excluded symlink ancestor = %+v, want blocked", res.Results[0])
	}
	if !pathExists(filepath.Join(real, "file.txt")) {
		t.Fatal("file below the excluded ancestor was removed via an alternate-case spelling")
	}
}

func TestTrashKeepsExactBasenameWhenFree(t *testing.T) {
	set, home, trashDir := newTestSet(t)
	file := filepath.Join(home, "data", "report.txt")
	writeTestFile(t, file, "report")
	fileEntry := fsEntry("file", "File", &registry.FSSpec{Paths: []string{file}, Action: "trash"})
	res, err := set.fs.Execute(context.Background(), fileEntry, []Item{{ID: file, Target: file}}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
	if err != nil {
		t.Fatalf("Execute file: %v", err)
	}
	if want := filepath.Join(trashDir, "report.txt"); res.Results[0].TrashPath != want {
		t.Errorf("file TrashPath = %q, want %q", res.Results[0].TrashPath, want)
	}

	dir := filepath.Join(home, "data", "bundle")
	writeTestFile(t, filepath.Join(dir, "inner.txt"), "inner")
	dirEntry := fsEntry("dir", "Dir", &registry.FSSpec{Paths: []string{dir}, Action: "trash"})
	res, err = set.fs.Execute(context.Background(), dirEntry, []Item{{ID: dir, Target: dir}}, ExecuteOptions{DeletionMode: safety.DeletionTrash})
	if err != nil {
		t.Fatalf("Execute dir: %v", err)
	}
	if want := filepath.Join(trashDir, "bundle"); res.Results[0].TrashPath != want {
		t.Errorf("dir TrashPath = %q, want %q", res.Results[0].TrashPath, want)
	}
}
