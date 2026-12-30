package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/store"
)

func TestTruncateUsesANSIWidth(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		width int
	}{
		{name: "plain long", in: "hello world", width: 8},
		{name: "ansi styled", in: "\x1b[31mhello world\x1b[0m", width: 8},
		{name: "wide runes", in: "你好世界", width: 5},
		{name: "mixed wide", in: "a你b好c世", width: 6},
		{name: "exact fit", in: "你好", width: 4},
		{name: "single column", in: "hello", width: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := truncate(tt.in, tt.width)
			if w := ansi.StringWidth(out); w > tt.width {
				t.Fatalf("truncate(%q, %d) width = %d (%q), want <= %d", tt.in, tt.width, w, ansi.Strip(out), tt.width)
			}
			plain := ansi.Strip(out)
			if ansi.StringWidth(plain) > tt.width {
				t.Fatalf("stripped width = %d, want <= %d", ansi.StringWidth(plain), tt.width)
			}
			if tt.in != "" && tt.width > 0 && out == tt.in && ansi.StringWidth(tt.in) > tt.width {
				t.Fatalf("long input was not truncated: %q", out)
			}
		})
	}

	if got := truncate("hello", 0); got != "" {
		t.Fatalf("truncate width 0 = %q, want empty", got)
	}
	if got := truncate("hello", -3); got != "" {
		t.Fatalf("truncate negative width = %q, want empty", got)
	}
	if got := truncate("hello", 10); got != "hello" {
		t.Fatalf("truncate fitting string = %q, want unchanged", got)
	}
}

func TestPadRightAndPadLeft(t *testing.T) {
	if got := padRight("abc", 5); got != "abc  " {
		t.Fatalf("padRight = %q", got)
	}
	if got := padRight("abcdef", 4); ansi.StringWidth(got) != 4 {
		t.Fatalf("padRight truncation width = %d (%q)", ansi.StringWidth(got), got)
	}
	if got := padRight("你好", 6); ansi.StringWidth(got) != 6 {
		t.Fatalf("padRight wide width = %d (%q)", ansi.StringWidth(got), got)
	}
	if got := padLeft("abc", 5); got != "  abc" {
		t.Fatalf("padLeft = %q", got)
	}
	if got := padLeft("abcdef", 4); ansi.StringWidth(got) != 4 {
		t.Fatalf("padLeft truncation width = %d", ansi.StringWidth(got))
	}
	if got := padRight("abc", 0); got != "" {
		t.Fatalf("padRight width 0 = %q", got)
	}
}

func TestFormatBytesAndDuration(t *testing.T) {
	bytesCases := map[int64]string{
		-1:            "0 B",
		0:             "0 B",
		512:           "512 B",
		1024:          "1.0 KB",
		1536:          "1.5 KB",
		1048576:       "1.0 MB",
		1073741824:    "1.0 GB",
		1099511627776: "1.0 TB",
	}
	for in, want := range bytesCases {
		if got := formatBytes(in); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", in, got, want)
		}
	}

	durCases := map[time.Duration]string{
		0:                      "0s",
		-5 * time.Second:       "0s",
		500 * time.Millisecond: "<1s",
		45 * time.Second:       "45s",
		90 * time.Second:       "1m30s",
		2 * time.Hour:          "2h",
		3725 * time.Second:     "1h2m",
	}
	for in, want := range durCases {
		if got := formatDuration(in); got != want {
			t.Errorf("formatDuration(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestFormatEntryDetailIncludesScanAndMetadata(t *testing.T) {
	entries := sampleEntries()
	entry := entries[0]
	scan := sampleScanReport()
	es, ok := scan.Entry("cache")
	if !ok {
		t.Fatal("missing cache scan entry")
	}
	lines := formatEntryDetail(entry, &es)
	text := strings.Join(lines, "\n")
	for _, want := range []string{
		"ID: cache",
		"Name: User Caches",
		"Risk: safe",
		"Source: builtin",
		"Primitive: fs",
		"Status: scanned",
		"~/Library/Caches/go-build",
		"2 items",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("entry detail missing %q:\n%s", want, text)
		}
	}

	noScan := strings.Join(formatEntryDetail(entries[1], nil), "\n")
	if !strings.Contains(noScan, "Notes:") || !strings.Contains(noScan, "keeps the most recent logs") {
		t.Errorf("entry detail missing notes:\n%s", noScan)
	}
}

func TestFormatPlanLines(t *testing.T) {
	plan := samplePlan(true)
	plan.Entries[0].Risk = "caution"
	plan.Entries[0].RequiresConfirmation = true
	plan.Entries[0].Confirmed = false
	plan.Entries[0].Items = append(plan.Entries[0].Items, engine.PlannedItem{
		Item:     plan.Entries[0].Items[0].Item,
		Selected: false,
	})
	lines := formatPlanLines(plan)
	text := strings.Join(lines, "\n")
	for _, want := range []string{
		"Dry run: yes",
		"1 entry executable",
		"2 items executable",
		"6.0 KB",
		"[caution] cache",
		"would run",
		"not selected",
		"requires confirmation",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("plan lines missing %q:\n%s", want, text)
		}
	}
	if got := formatPlanLines(nil); len(got) != 1 || got[0] != "(no plan)" {
		t.Fatalf("formatPlanLines(nil) = %v", got)
	}
}

func TestFormatAuditRecordDetail(t *testing.T) {
	rec := store.AuditRecord{
		ID:             7,
		EntryID:        "cache",
		Kind:           "cleanup",
		Action:         "trash",
		Risk:           "safe",
		Target:         "~/Library/Caches/x",
		BytesReclaimed: 2048,
		Status:         "ok",
		DryRun:         false,
		Error:          "none",
		MetadataJSON:   `{"run_id":"r1"}`,
		CreatedAt:      time.Unix(1000, 0).UTC(),
	}
	text := strings.Join(formatAuditRecordDetail(rec), "\n")
	for _, want := range []string{"Record: #7", "Entry: cache", "Status: ok", "2.0 KB", "~/Library/Caches/x", "run_id", "Error: none"} {
		if !strings.Contains(text, want) {
			t.Errorf("record detail missing %q:\n%s", want, text)
		}
	}
}

func TestRowFormattersRespectWidth(t *testing.T) {
	entries := sampleEntries()
	scan := sampleScanReport()
	es, _ := scan.Entry("cache")
	scanPtr := &es

	for _, width := range []int{120, 100, 80, 60, 30} {
		rows := []string{
			formatMutationRow(entries[0], true, scanPtr, width),
			formatRegistryRow(entries[0], width),
			formatHistoryRow(store.AuditRecord{
				EntryID:        "cache",
				Kind:           "cleanup",
				Action:         "trash",
				Status:         "ok",
				Target:         "~/Library/Caches/some/really/long/path/that/needs/truncating",
				CreatedAt:      time.Unix(1000, 0).UTC(),
				BytesReclaimed: 2048,
			}, width),
		}
		for i, row := range rows {
			if w := ansi.StringWidth(row); w > width {
				t.Errorf("width %d row %d width = %d (%q)", width, i, w, row)
			}
			if w := ansi.StringWidth(stripANSI(row)); w > width {
				t.Errorf("width %d row %d stripped width = %d", width, i, w)
			}
		}
	}
}

func stripANSI(s string) string { return ansi.Strip(s) }

func TestMutationRowColumns(t *testing.T) {
	entries := sampleEntries()
	scan := sampleScanReport()
	es, _ := scan.Entry("cache")
	row := formatMutationRow(entries[0], true, &es, 120)
	for _, want := range []string{"[x]", "safe", "cache", "User Caches", "2", "6.0 KB", "scanned"} {
		if !strings.Contains(row, want) {
			t.Errorf("mutation row missing %q: %q", want, row)
		}
	}
	notScanned := formatMutationRow(entries[0], false, nil, 120)
	if !strings.Contains(notScanned, "not scanned") || !strings.Contains(notScanned, "[ ]") {
		t.Errorf("unexpected not-scanned row: %q", notScanned)
	}
}

func TestRegistryRowAndKindTitle(t *testing.T) {
	entries := sampleEntries()
	row := formatRegistryRow(entries[3], 120)
	for _, want := range []string{"brew", "Homebrew Outdated", "upgrade", "dev", "builtin", "yes"} {
		if !strings.Contains(row, want) {
			t.Errorf("registry row missing %q: %q", want, row)
		}
	}
	if kindTitle(registry.KindCleanup) != "Cleanup" || kindTitle(registry.KindUpgrade) != "Upgrades" {
		t.Fatalf("kindTitle mismatch")
	}
	if plural(1, "item", "items") != "1 item" || plural(2, "item", "items") != "2 items" {
		t.Fatalf("plural mismatch")
	}
	if yesNo(true) != "yes" || yesNo(false) != "no" {
		t.Fatalf("yesNo mismatch")
	}
}

func TestUpgradeFormattingOmitsTrashAndDanglingArrows(t *testing.T) {
	if got := formatVersionSpan("2.1.353", ""); got != "2.1.353" {
		t.Fatalf("formatVersionSpan current-only = %q, want 2.1.353", got)
	}
	if got := formatVersionSpan("2.1.353", "2.1.358"); got != "2.1.353 → 2.1.358" {
		t.Fatalf("formatVersionSpan both = %q", got)
	}
	plan := &engine.Plan{
		DryRun: false,
		OS:     "darwin",
		Summary: engine.PlanSummary{
			TotalEntries:      1,
			ExecutableEntries: 1,
			TotalItems:        1,
			ExecutableItems:   1,
		},
		Entries: []engine.PlannedEntry{{
			Entry: registry.Entry{ID: "claude-cli", Name: "Claude Code CLI", Kind: registry.KindUpgrade, Risk: registry.RiskCaution},
			Risk:  "caution",
			Allowed: true,
			Items: []engine.PlannedItem{{
				Selected: true,
				Item: primitives.Item{
					ID: "claude", Target: "Claude Code CLI", CurrentVersion: "2.1.353",
				},
			}},
		}},
	}
	lines := strings.Join(formatConfirmLines(plan, true), "\n")
	for _, forbidden := range []string{"Deletion mode", "0 B", "→ ?"} {
		if strings.Contains(lines, forbidden) {
			t.Errorf("upgrade confirm lines should not contain %q:\n%s", forbidden, lines)
		}
	}
	if !strings.Contains(lines, "Claude Code CLI 2.1.353") {
		t.Errorf("upgrade confirm lines missing clean version:\n%s", lines)
	}
}
