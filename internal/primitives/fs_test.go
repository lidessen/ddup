package primitives

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	writeTestFile(t, filepath.Join(projA, "nested", "a.o"), "12345")
	writeTestFile(t, filepath.Join(projB, "b.o"), "123456")
	old := now.Add(-30 * 24 * time.Hour)
	chtimes(t, projA, old)
	chtimes(t, projB, old)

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
	for _, it := range res.Items {
		if strings.Contains(it.Target, "nested") {
			t.Errorf("unexpected nested item %q", it.Target)
		}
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
		Paths:  []string{"~/.Trash/nonexistent", "~/data"},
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
