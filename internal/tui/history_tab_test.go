package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/store"
)

func testAuditRecords() []store.AuditRecord {
	base := time.Unix(1700000000, 0).UTC()
	return []store.AuditRecord{
		{
			ID:             1,
			EntryID:        "cache",
			Kind:           "cleanup",
			Action:         "trash",
			Risk:           "safe",
			Target:         "~/Library/Caches/go-build",
			BytesReclaimed: 2048,
			Status:         "ok",
			MetadataJSON:   `{"run_id":"run-1"}`,
			CreatedAt:      base,
		},
		{
			ID:             2,
			EntryID:        "logs",
			Kind:           "cleanup",
			Action:         "skip",
			Risk:           "caution",
			Target:         "~/Library/Logs/old.log",
			BytesReclaimed: 0,
			Status:         "failed",
			Error:          "permission denied",
			MetadataJSON:   `{}`,
			CreatedAt:      base.Add(time.Minute),
		},
		{
			ID:             3,
			EntryID:        "brew",
			Kind:           "upgrade",
			Action:         "upgrade",
			Risk:           "safe",
			Target:         "brew",
			BytesReclaimed: 0,
			Status:         "ok",
			DryRun:         true,
			MetadataJSON:   `{}`,
			CreatedAt:      base.Add(2 * time.Minute),
		},
	}
}

func TestHistoryLoadsRefreshesAndOpensDetail(t *testing.T) {
	st := &fakeStore{queryFn: func(context.Context, store.AuditFilter) ([]store.AuditRecord, error) {
		return testAuditRecords(), nil
	}}
	m := newTestModel(t, Options{Entries: sampleEntries(), Store: st, StorePath: "/tmp/state.db"})
	pump(t, m, m.Init())
	press(m, "5")
	tab := m.tabs[tabHistory].(*historyTab)

	view := plainView(m)
	for _, want := range []string{
		"History — 3 records",
		"store: /tmp/state.db",
		"TIME", "STATUS", "KIND", "ENTRY", "ACTION", "BYTES", "TARGET",
		"cache", "trash", "2.0 KB", "~/Library/Caches/go-build",
		"logs", "! failed",
		"brew", "upgrade", "D ok",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("history view missing %q:\n%s", want, view)
		}
	}
	if tab.loading || tab.err != nil {
		t.Fatalf("history state loading=%v err=%v", tab.loading, tab.err)
	}
	assertViewFits(t, m)

	// Enter opens a detail modal for the selected record.
	cmd := press(m, "enter")
	if cmd == nil {
		t.Fatal("enter returned nil")
	}
	msg, ok := cmd().(detailRequestMsg)
	if !ok {
		t.Fatalf("enter returned %T, want detailRequestMsg", msg)
	}
	send(m, msg)
	view = plainView(m)
	for _, want := range []string{
		"Audit record #1",
		"Entry: cache",
		"Action: trash",
		"Status: ok",
		"Target: ~/Library/Caches/go-build",
		"Metadata:",
		"run_id",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("audit detail missing %q:\n%s", want, view)
		}
	}
	press(m, "esc")

	// Navigate to the failed record and open its detail; the error is shown.
	press(m, "down")
	if tab.cursor != 1 {
		t.Fatalf("cursor = %d, want 1", tab.cursor)
	}
	cmd = press(m, "enter")
	send(m, cmd())
	if !strings.Contains(plainView(m), "Error: permission denied") {
		t.Fatalf("failed record detail missing error:\n%s", plainView(m))
	}
	press(m, "esc")

	// r refreshes from the store.
	st.queryFn = func(context.Context, store.AuditFilter) ([]store.AuditRecord, error) {
		recs := testAuditRecords()
		return recs[:1], nil
	}
	pump(t, m, press(m, "r"))
	if st.callCount() != 2 {
		t.Fatalf("store calls = %d, want 2", st.callCount())
	}
	view = plainView(m)
	if !strings.Contains(view, "History — 1 record") {
		t.Fatalf("refresh did not update records:\n%s", view)
	}
	if tab.cursor != 0 {
		t.Fatalf("cursor after refresh = %d, want 0", tab.cursor)
	}
	if f := st.lastFilter(); f.Limit != historyLimit {
		t.Fatalf("refresh filter limit = %d, want %d", f.Limit, historyLimit)
	}

	// Errors from the store are surfaced.
	st.queryFn = func(context.Context, store.AuditFilter) ([]store.AuditRecord, error) {
		return nil, errors.New("history boom")
	}
	pump(t, m, press(m, "r"))
	view = plainView(m)
	if !strings.Contains(view, "error: history boom") {
		t.Fatalf("history error not shown:\n%s", view)
	}
	if tab.err == nil {
		t.Fatal("history tab did not record the error")
	}
}

func TestHistoryWithoutStore(t *testing.T) {
	m := newTestModel(t, Options{Entries: sampleEntries()})
	press(m, "5")
	view := plainView(m)
	if !strings.Contains(view, "state store unavailable") || !strings.Contains(view, "State store is unavailable.") {
		t.Fatalf("missing store state not shown:\n%s", view)
	}
	tab := m.tabs[tabHistory].(*historyTab)
	if cmd := press(m, "r"); cmd != nil {
		t.Fatal("refresh without store returned a command")
	}
	if cmd := press(m, "enter"); cmd != nil {
		t.Fatal("enter without store returned a command")
	}
	if tab.cursor != 0 {
		t.Fatalf("cursor = %d", tab.cursor)
	}
}

func TestHistoryPagingAndNarrowWidths(t *testing.T) {
	records := make([]store.AuditRecord, 0, 40)
	base := time.Unix(1700000000, 0).UTC()
	for i := 0; i < 40; i++ {
		records = append(records, store.AuditRecord{
			ID:             int64(i + 1),
			EntryID:        "entry-" + itoa(i),
			Kind:           "cleanup",
			Action:         "trash",
			Risk:           "safe",
			Target:         "~/Library/Caches/very/long/path/for/item/" + itoa(i),
			BytesReclaimed: int64(i * 1024),
			Status:         "ok",
			CreatedAt:      base.Add(time.Duration(i) * time.Minute),
		})
	}
	st := &fakeStore{queryFn: func(context.Context, store.AuditFilter) ([]store.AuditRecord, error) {
		return records, nil
	}}
	m := newTestModel(t, Options{Entries: sampleEntries(), Store: st})
	pump(t, m, m.Init())
	press(m, "5")
	send(m, tea.WindowSizeMsg{Width: 70, Height: 14})
	plainView(m)
	tab := m.tabs[tabHistory].(*historyTab)

	press(m, "end")
	view := plainView(m)
	if tab.cursor != 39 || tab.scroll == 0 {
		t.Fatalf("end cursor=%d scroll=%d", tab.cursor, tab.scroll)
	}
	if !strings.Contains(view, "entry-39") {
		t.Fatalf("end view missing last record:\n%s", view)
	}
	if strings.Contains(view, "entry-0 ") || strings.Contains(view, "entry-0\n") {
		t.Fatalf("end view should not show first record:\n%s", view)
	}
	assertViewFits(t, m)

	press(m, "home")
	if tab.cursor != 0 || tab.scroll != 0 {
		t.Fatalf("home cursor=%d scroll=%d", tab.cursor, tab.scroll)
	}
	press(m, "pgdown")
	if tab.cursor == 0 {
		t.Fatal("pgdown did not move the cursor")
	}
	press(m, "pgup")
	if tab.cursor != 0 {
		t.Fatalf("pgup cursor = %d, want 0", tab.cursor)
	}
	for _, size := range []tea.WindowSizeMsg{
		{Width: 50, Height: 10},
		{Width: 30, Height: 7},
		{Width: 110, Height: 30},
	} {
		send(m, size)
		plainView(m)
		assertViewFits(t, m)
	}
}

func TestHistoryTabFilterAndSearch(t *testing.T) {
	st := &fakeStore{queryFn: func(context.Context, store.AuditFilter) ([]store.AuditRecord, error) {
		return testAuditRecords(), nil
	}}
	m := newTestModel(t, Options{Entries: sampleEntries(), Store: st})
	pump(t, m, m.Init())
	press(m, "5")
	tab := m.tabs[tabHistory].(*historyTab)

	// f cycles kind filter: all -> cleanup -> upgrade -> all.
	press(m, "f")
	if len(tab.visible()) != 2 {
		t.Fatalf("cleanup filter count = %d, want 2", len(tab.visible()))
	}
	press(m, "f")
	if len(tab.visible()) != 1 || tab.visible()[0].EntryID != "brew" {
		t.Fatalf("upgrade filter = %+v, want [brew]", tab.visible())
	}
	press(m, "f")
	if len(tab.visible()) != 3 {
		t.Fatalf("all filter count = %d, want 3", len(tab.visible()))
	}

	// / fuzzy search narrows by entry/target/action.
	press(m, "/")
	for _, ch := range []string{"l", "o", "g", "s"} {
		press(m, ch)
	}
	if len(tab.visible()) != 1 || tab.visible()[0].EntryID != "logs" {
		t.Fatalf("history search = %+v, want [logs]", tab.visible())
	}
	press(m, "esc")
	if len(tab.visible()) != 3 {
		t.Fatalf("esc did not clear history search: %d", len(tab.visible()))
	}
}
