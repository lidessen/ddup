package analyze_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lidessen/ddup/internal/analyze"
	"github.com/lidessen/ddup/internal/registry"
)

func writeSizedFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("a"), size), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestAnalyzePathSortsAnnotatesAndTracksLargeFiles(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "workspace")
	writeSizedFile(t, filepath.Join(root, "target", "debug", "big.bin"), 64*1024)
	writeSizedFile(t, filepath.Join(root, "node_modules", "pkg", "index.js"), 16*1024)
	writeSizedFile(t, filepath.Join(root, "src", "main.go"), 4*1024)

	entries := []registry.Entry{
		{
			ID:       "custom-cache",
			Kind:     registry.KindCleanup,
			Category: "dev",
			Risk:     registry.RiskSafe,
			Primitive: registry.PrimitiveSpec{
				Type: registry.PrimitiveFS,
				FS: &registry.FSSpec{
					Paths: []string{filepath.Join(root, "custom-cache")},
				},
			},
		},
	}
	writeSizedFile(t, filepath.Join(root, "custom-cache", "blob.dat"), 32*1024)

	rep, err := analyze.AnalyzePath(context.Background(), root, analyze.Options{
		HomeDir:         home,
		TopN:            10,
		LargeFileLimit:  3,
		RegistryEntries: entries,
	})
	if err != nil {
		t.Fatalf("AnalyzePath: %v", err)
	}
	if rep.ScanStatus != analyze.StatusComplete {
		t.Fatalf("ScanStatus = %q, want complete", rep.ScanStatus)
	}
	if rep.TotalFiles != 4 {
		t.Fatalf("TotalFiles = %d, want 4", rep.TotalFiles)
	}
	if len(rep.Entries) != 4 {
		t.Fatalf("len(Entries) = %d, want 4", len(rep.Entries))
	}
	// Sorted descending by size: target > custom-cache > node_modules > src.
	if rep.Entries[0].Name != "target" {
		t.Errorf("largest entry = %q, want target", rep.Entries[0].Name)
	}
	if !rep.Entries[0].Cleanable || rep.Entries[0].ArtifactKind != "build-output" {
		t.Errorf("target annotation = cleanable:%v kind:%q", rep.Entries[0].Cleanable, rep.Entries[0].ArtifactKind)
	}
	if rep.Entries[1].Name != "custom-cache" || !rep.Entries[1].Cleanable || len(rep.Entries[1].MatchedEntries) != 1 || rep.Entries[1].MatchedEntries[0] != "custom-cache" {
		t.Errorf("custom-cache annotation = %+v", rep.Entries[1])
	}
	if rep.Entries[2].Name != "node_modules" || !rep.Entries[2].Cleanable || rep.Entries[2].ArtifactKind != "dependencies" {
		t.Errorf("node_modules annotation = %+v", rep.Entries[2])
	}
	if rep.Entries[3].Name != "src" || rep.Entries[3].Cleanable {
		t.Errorf("src should not be cleanable: %+v", rep.Entries[3])
	}
	if len(rep.LargeFiles) != 3 || rep.LargeFiles[0].Name != "big.bin" {
		t.Fatalf("unexpected large files: %+v", rep.LargeFiles)
	}
}

func TestAnalyzePathDeduplicatesHardlinks(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "links")
	orig := filepath.Join(root, "a", "data.bin")
	link := filepath.Join(root, "b", "data-link.bin")
	writeSizedFile(t, orig, 64*1024)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(orig, link); err != nil {
		t.Skipf("hardlinks unsupported: %v", err)
	}

	rep, err := analyze.AnalyzePath(context.Background(), root, analyze.Options{HomeDir: home})
	if err != nil {
		t.Fatalf("AnalyzePath: %v", err)
	}
	// TotalBytes should reflect a single 64KiB allocation, not 128KiB.
	if rep.TotalBytes >= 110*1024 {
		t.Fatalf("hardlink was double-counted: TotalBytes = %d", rep.TotalBytes)
	}
}

func TestAnalyzeOverviewAndCacheDirTag(t *testing.T) {
	home := t.TempDir()
	writeSizedFile(t, filepath.Join(home, "Library", "Caches", "go-build", "obj.a"), 32*1024)
	customOut := filepath.Join(home, "my-out")
	writeSizedFile(t, filepath.Join(customOut, "artifact.o"), 16*1024)
	if err := os.WriteFile(filepath.Join(customOut, "CACHEDIR.TAG"), []byte("Signature: 8a477f597d28d172789f06886806bc55\n# This file is a cache directory tag created by cargo.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := analyze.AnalyzeOverview(context.Background(), analyze.Options{
		HomeDir: home,
		TopN:    10,
	}, false)
	if err != nil {
		t.Fatalf("AnalyzeOverview: %v", err)
	}
	if !rep.Overview {
		t.Fatal("Overview = false, want true")
	}
	if rep.Volume == nil || rep.Volume.TotalBytes == 0 {
		t.Fatalf("expected Volume info, got %+v", rep.Volume)
	}
	foundMyOut := false
	for _, e := range rep.Entries {
		if e.Path == customOut {
			foundMyOut = true
			if !e.Cleanable || e.ArtifactKind != "build-output" {
				t.Errorf("CACHEDIR.TAG dir not marked cleanable: %+v", e)
			}
		}
	}
	if !foundMyOut {
		t.Errorf("my-out missing from overview entries: %+v", rep.Entries)
	}
	foundGoBuild := false
	for _, ins := range rep.Insights {
		if ins.Name == "Go Build Cache" {
			foundGoBuild = true
		}
	}
	if !foundGoBuild {
		t.Errorf("Go Build Cache missing from overview insights: %+v", rep.Insights)
	}
}
