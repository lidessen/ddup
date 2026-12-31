package analyze_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

const dockerDFFixture = `{"Type":"Images","TotalCount":"12","Active":"2","Size":"5.781GB","Reclaimable":"5.756GB (99%)"}
{"Type":"Containers","TotalCount":"3","Active":"1","Size":"98.86MB","Reclaimable":"0B"}
{"Type":"Local Volumes","TotalCount":"2","Active":"1","Size":"98.17GB","Reclaimable":"37.14GB (37%)"}
{"Type":"Build Cache","TotalCount":"8","Active":"0","Size":"8.009GB","Reclaimable":"8.009GB"}`

func TestAnalyzeOverviewAddsDockerSystemDFHintToContainerInsights(t *testing.T) {
	home := t.TempDir()
	writeSizedFile(t, filepath.Join(home, "Library", "Containers", "com.docker.docker", "Data", "disk.img"), 8*1024)
	writeSizedFile(t, filepath.Join(home, "Library", "Group Containers", "ABCDE.dev.orbstack", "data", "disk.img"), 8*1024)

	var calls int
	var gotName string
	var gotArgs []string
	runner := analyze.CommandRunnerFunc(func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls++
		gotName = name
		gotArgs = append([]string(nil), args...)
		return []byte(dockerDFFixture), nil
	})

	rep, err := analyze.AnalyzeOverview(context.Background(), analyze.Options{
		HomeDir:       home,
		CommandRunner: runner,
	}, false)
	if err != nil {
		t.Fatalf("AnalyzeOverview: %v", err)
	}
	if calls != 1 {
		t.Fatalf("docker probe called %d times, want 1", calls)
	}
	if gotName != "docker" || !slices.Equal(gotArgs, []string{"system", "df", "--format", "{{json .}}"}) {
		t.Fatalf("docker probe invocation = %s %v", gotName, gotArgs)
	}

	foundDocker, foundOrbstack := false, false
	for _, ins := range rep.Insights {
		switch ins.Name {
		case "Docker Desktop Data":
			foundDocker = true
		case "OrbStack Data":
			foundOrbstack = true
		default:
			continue
		}
		for _, want := range []string{
			"docker system df:",
			"Images (12 total, 2 active) 5.781GB, reclaimable 5.756GB (99%)",
			"Containers (3 total, 1 active) 98.86MB, reclaimable 0B",
			"Local Volumes (2 total, 1 active) 98.17GB, reclaimable 37.14GB (37%)",
			"Build Cache (8 total, 0 active) 8.009GB, reclaimable 8.009GB",
		} {
			if !strings.Contains(ins.Hint, want) {
				t.Errorf("%s hint missing %q: %q", ins.Name, want, ins.Hint)
			}
		}
	}
	if !foundDocker || !foundOrbstack {
		t.Fatalf("expected both Docker Desktop Data and OrbStack Data insights, got %+v", rep.Insights)
	}
}

func TestAnalyzeOverviewSkipsDockerProbeWithoutContainerInsight(t *testing.T) {
	home := t.TempDir()
	writeSizedFile(t, filepath.Join(home, "Library", "Caches", "go-build", "obj.a"), 8*1024)

	var calls int
	runner := analyze.CommandRunnerFunc(func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		calls++
		return []byte(dockerDFFixture), nil
	})
	rep, err := analyze.AnalyzeOverview(context.Background(), analyze.Options{
		HomeDir:       home,
		CommandRunner: runner,
	}, false)
	if err != nil {
		t.Fatalf("AnalyzeOverview: %v", err)
	}
	if calls != 0 {
		t.Fatalf("docker probe called %d times without container insight, want 0", calls)
	}
	for _, ins := range rep.Insights {
		if ins.Hint != "" {
			t.Errorf("unexpected hint on %s: %q", ins.Name, ins.Hint)
		}
	}
}

func TestAnalyzeOverviewDockerSummarySilentlyDegrades(t *testing.T) {
	cases := []struct {
		name   string
		runner analyze.CommandRunner
	}{
		{
			name: "not installed",
			runner: analyze.CommandRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
				return nil, errors.New("exec: docker: executable file not found in $PATH")
			}),
		},
		{
			name: "daemon unavailable",
			runner: analyze.CommandRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
				return nil, errors.New("Cannot connect to the Docker daemon")
			}),
		},
		{
			name: "empty output",
			runner: analyze.CommandRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
				return nil, nil
			}),
		},
		{
			name: "invalid output",
			runner: analyze.CommandRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
				return []byte("not-json\n"), nil
			}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			writeSizedFile(t, filepath.Join(home, "Library", "Group Containers", "ABCDE.dev.orbstack", "data", "disk.img"), 8*1024)

			rep, err := analyze.AnalyzeOverview(context.Background(), analyze.Options{
				HomeDir:       home,
				CommandRunner: tc.runner,
			}, false)
			if err != nil {
				t.Fatalf("AnalyzeOverview: %v", err)
			}
			found := false
			for _, ins := range rep.Insights {
				if ins.Name == "OrbStack Data" {
					found = true
					if ins.Hint != "" {
						t.Errorf("expected silent degrade with empty hint, got %q", ins.Hint)
					}
				}
			}
			if !found {
				t.Fatalf("OrbStack Data insight missing: %+v", rep.Insights)
			}
		})
	}
}

func TestAnalyzeOverviewDockerSummaryTimeoutSilentlyDegrades(t *testing.T) {
	home := t.TempDir()
	writeSizedFile(t, filepath.Join(home, "Library", "Group Containers", "ABCDE.dev.orbstack", "data", "disk.img"), 8*1024)

	runner := analyze.CommandRunnerFunc(func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	started := time.Now()
	rep, err := analyze.AnalyzeOverview(context.Background(), analyze.Options{
		HomeDir:       home,
		Timeout:       150 * time.Millisecond,
		CommandRunner: runner,
	}, false)
	if err != nil {
		t.Fatalf("AnalyzeOverview: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("timeout did not bound docker summary: elapsed %s", elapsed)
	}
	for _, ins := range rep.Insights {
		if ins.Name == "OrbStack Data" && ins.Hint != "" {
			t.Errorf("expected empty hint after timeout, got %q", ins.Hint)
		}
	}
}
