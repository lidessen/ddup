package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/analyze"
)

func TestAnalyzePathJSONAndHuman(t *testing.T) {
	env := newTestEnv(t)
	root := filepath.Join(env.home, "proj")
	if err := os.MkdirAll(filepath.Join(root, "target"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "target", "artifact.bin"), bytes.Repeat([]byte("x"), 32*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "app.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := runCLI(t, env.opts("analyze", "--json", root))
	if res.err != nil {
		t.Fatalf("analyze --json: %v (stderr %s)", res.err, res.stderr)
	}
	rep := parseJSON[analyze.Report](t, res.stdout)
	if rep.Overview {
		t.Fatal("expected path report, got overview")
	}
	if rep.TotalFiles != 2 || len(rep.Entries) != 2 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if rep.Entries[0].Name != "target" || !rep.Entries[0].Cleanable {
		t.Fatalf("expected target to be largest & cleanable: %+v", rep.Entries[0])
	}

	human := runCLI(t, env.opts("analyze", root))
	if human.err != nil {
		t.Fatalf("analyze human: %v", human.err)
	}
	for _, want := range []string{"Analyze ", "Largest Entries:", "target", "build-output", "Largest Files:"} {
		if !strings.Contains(human.stdout, want) {
			t.Errorf("human analyze output missing %q:\n%s", want, human.stdout)
		}
	}

	// --large 0 must genuinely suppress the Largest Files section.
	noLarge := runCLI(t, env.opts("analyze", "--large", "0", root))
	if noLarge.err != nil {
		t.Fatalf("analyze --large 0: %v", noLarge.err)
	}
	if strings.Contains(noLarge.stdout, "Largest Files:") {
		t.Errorf("analyze --large 0 still printed Largest Files:\n%s", noLarge.stdout)
	}
}

func TestAnalyzeOverviewJSON(t *testing.T) {
	env := newTestEnv(t)
	cacheDir := filepath.Join(env.home, "Library", "Caches", "go-build")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "01.a"), bytes.Repeat([]byte("z"), 16*1024), 0o644); err != nil {
		t.Fatal(err)
	}

	res := runCLI(t, env.opts("analyze", "--json"))
	if res.err != nil {
		t.Fatalf("analyze overview --json: %v (stderr %s)", res.err, res.stderr)
	}
	rep := parseJSON[analyze.Report](t, res.stdout)
	if !rep.Overview {
		t.Fatal("expected Overview=true")
	}
	foundInsight := false
	for _, ins := range rep.Insights {
		if ins.Name == "Go Build Cache" {
			foundInsight = true
			if !ins.Cleanable || len(ins.MatchedEntries) == 0 {
				t.Errorf("Go Build Cache should match go-build-cache entry: %+v", ins)
			}
		}
	}
	if !foundInsight {
		t.Fatalf("Go Build Cache missing from overview insights: %+v", rep.Insights)
	}
}

func TestWriteAnalyzeHumanRendersEntryHint(t *testing.T) {
	var buf bytes.Buffer
	rep := &analyze.Report{
		Path:       "/tmp/home",
		Overview:   true,
		ScanStatus: analyze.StatusComplete,
		Insights: []analyze.Entry{{
			Name:    "OrbStack Data",
			Path:    "/tmp/home/Library/Group Containers/ABCDE.dev.orbstack/data",
			Size:    1024,
			IsDir:   true,
			Status:  analyze.StatusComplete,
			Insight: true,
			Hint:    "docker system df: Images 5.781GB, reclaimable 5.756GB (99%)",
		}},
	}
	writeAnalyzeHuman(&buf, rep, cliPalette{}, "/tmp/home")
	want := "docker system df: Images 5.781GB, reclaimable 5.756GB (99%)"
	if !strings.Contains(buf.String(), want) {
		t.Errorf("analyze human output missing hint %q:\n%s", want, buf.String())
	}
}

func TestParseSizeFlagAndFormatBytes(t *testing.T) {
	if got := formatBytes(1500000000); got != "1.50 GB" {
		t.Errorf("formatBytes(1.5e9) = %q, want 1.50 GB", got)
	}
	if got := formatBytes(42500000); got != "42.5 MB" {
		t.Errorf("formatBytes(42.5e6) = %q, want 42.5 MB", got)
	}
	if got := formatBytes(512); got != "512 B" {
		t.Errorf("formatBytes(512) = %q, want 512 B", got)
	}
	sz, err := parseSizeFlag("100MB")
	if err != nil || sz != 100_000_000 {
		t.Errorf("parseSizeFlag(100MB) = %d, %v", sz, err)
	}
	if _, err := parseSizeFlag("bogus"); err == nil {
		t.Error("expected error for bogus size")
	}
}
