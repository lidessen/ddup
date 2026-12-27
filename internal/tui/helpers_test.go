package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/store"
)

// keyPress builds a Bubble Tea v2 key message for the named key.
func keyPress(s string) tea.KeyPressMsg {
	switch s {
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	case "home":
		return tea.KeyPressMsg{Code: tea.KeyHome}
	case "end":
		return tea.KeyPressMsg{Code: tea.KeyEnd}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	}
	if strings.HasPrefix(s, "ctrl+") && len(s) == 6 {
		return tea.KeyPressMsg{Code: rune(s[5]), Mod: tea.ModCtrl}
	}
	runes := []rune(s)
	if len(runes) != 1 {
		panic("unsupported test key: " + s)
	}
	return tea.KeyPressMsg{Code: runes[0], Text: s}
}

// send delivers a message to the model and returns the resulting command.
func send(m *Model, msg tea.Msg) tea.Cmd {
	_, cmd := m.Update(msg)
	return cmd
}

// press sends a key to the model and returns the resulting command.
func press(m *Model, key string) tea.Cmd {
	return send(m, keyPress(key))
}

// pump executes cmd and every follow-up command the model returns, delivering
// each resulting message back into Update until the command graph settles.
// Streaming commands block until their next message arrives, which keeps the
// message order deterministic in tests.
func pump(t *testing.T, m *Model, cmd tea.Cmd) int {
	t.Helper()
	queue := []tea.Cmd{cmd}
	delivered := 0
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msg := c()
		if msg == nil {
			continue
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		delivered++
		if delivered > 2000 {
			t.Fatalf("command graph did not settle after %d messages", delivered)
		}
		_, next := m.Update(msg)
		if next != nil {
			queue = append(queue, next)
		}
	}
	return delivered
}

// newTestModel builds a Model sized 100x30.
func newTestModel(t *testing.T, opts Options) *Model {
	t.Helper()
	if opts.Version == "" {
		opts.Version = "test"
	}
	m := NewModel(context.Background(), opts)
	send(m, tea.WindowSizeMsg{Width: 100, Height: 30})
	return m
}

// plainView renders the model and strips ANSI escape sequences.
func plainView(m *Model) string {
	return ansi.Strip(m.View().Content)
}

// assertViewFits checks the rendered screen buffer never exceeds its bounds.
func assertViewFits(t *testing.T, m *Model) {
	t.Helper()
	content := m.View().Content
	lines := strings.Split(content, "\n")
	if len(lines) > m.height {
		t.Fatalf("rendered %d lines for height %d", len(lines), m.height)
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w > m.width {
			t.Fatalf("line %d width %d exceeds screen width %d: %q", i, w, m.width, ansi.Strip(line))
		}
	}
}

type fakeEngine struct {
	mu        sync.Mutex
	scanFn    func(context.Context, engine.ScanRequest) (*engine.ScanReport, error)
	planFn    func(*engine.ScanReport, engine.PlanRequest) (*engine.Plan, error)
	executeFn func(context.Context, *engine.Plan, engine.ExecuteRequest) (*engine.ExecuteReport, error)

	scanReqs []engine.ScanRequest
	planReqs []engine.PlanRequest
	execReqs []engine.ExecuteRequest
}

func (f *fakeEngine) Scan(ctx context.Context, req engine.ScanRequest) (*engine.ScanReport, error) {
	f.mu.Lock()
	f.scanReqs = append(f.scanReqs, req)
	f.mu.Unlock()
	if f.scanFn != nil {
		return f.scanFn(ctx, req)
	}
	return nil, errors.New("scan not configured")
}

func (f *fakeEngine) Plan(scan *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
	f.mu.Lock()
	f.planReqs = append(f.planReqs, req)
	f.mu.Unlock()
	if f.planFn != nil {
		return f.planFn(scan, req)
	}
	return nil, errors.New("plan not configured")
}

func (f *fakeEngine) Execute(ctx context.Context, plan *engine.Plan, req engine.ExecuteRequest) (*engine.ExecuteReport, error) {
	f.mu.Lock()
	f.execReqs = append(f.execReqs, req)
	f.mu.Unlock()
	if f.executeFn != nil {
		return f.executeFn(ctx, plan, req)
	}
	return nil, errors.New("execute not configured")
}

func (f *fakeEngine) scans() []engine.ScanRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]engine.ScanRequest(nil), f.scanReqs...)
}

func (f *fakeEngine) plans() []engine.PlanRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]engine.PlanRequest(nil), f.planReqs...)
}

func (f *fakeEngine) executes() []engine.ExecuteRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]engine.ExecuteRequest(nil), f.execReqs...)
}

type fakeMonitor struct {
	mu       sync.Mutex
	sampleFn func(context.Context) (monitor.Snapshot, error)
	calls    int
}

func (f *fakeMonitor) Sample(ctx context.Context) (monitor.Snapshot, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.sampleFn != nil {
		return f.sampleFn(ctx)
	}
	return monitor.Snapshot{}, nil
}

func (f *fakeMonitor) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeAwake struct {
	mu       sync.Mutex
	status   awake.Status
	toggleFn func(context.Context, awake.Options) (awake.Status, error)
	stopFn   func() error
	stopErr  error
	toggles  []awake.Options
	stops    int
}

func (f *fakeAwake) Status() awake.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeAwake) Toggle(ctx context.Context, opts awake.Options) (awake.Status, error) {
	f.mu.Lock()
	f.toggles = append(f.toggles, opts)
	fn := f.toggleFn
	f.mu.Unlock()
	if fn != nil {
		st, err := fn(ctx, opts)
		f.mu.Lock()
		f.status = st
		f.mu.Unlock()
		return st, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status, nil
}

func (f *fakeAwake) Stop() error {
	f.mu.Lock()
	f.stops++
	if f.status.Active {
		f.status.Active = false
	}
	fn := f.stopFn
	stopErr := f.stopErr
	f.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return stopErr
}

func (f *fakeAwake) toggleCalls() []awake.Options {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]awake.Options(nil), f.toggles...)
}

func (f *fakeAwake) stopCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stops
}

type fakeStore struct {
	mu       sync.Mutex
	queryFn  func(context.Context, store.AuditFilter) ([]store.AuditRecord, error)
	calls    int
	lastSpec store.AuditFilter
}

func (f *fakeStore) QueryAudit(ctx context.Context, filter store.AuditFilter) ([]store.AuditRecord, error) {
	f.mu.Lock()
	f.calls++
	f.lastSpec = filter
	fn := f.queryFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, filter)
	}
	return nil, nil
}

func (f *fakeStore) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeStore) lastFilter() store.AuditFilter {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastSpec
}

func sampleEntries() []registry.Entry {
	return []registry.Entry{
		{
			ID:               "cache",
			Name:             "User Caches",
			Description:      "Clear regenerable user caches",
			Kind:             registry.KindCleanup,
			Category:         "dev",
			Risk:             registry.RiskSafe,
			EnabledByDefault: true,
			Source:           registry.SourceBuiltin,
			Tags:             []string{"safe", "cache"},
			Primitive:        registry.PrimitiveSpec{Type: registry.PrimitiveFS},
		},
		{
			ID:               "logs",
			Name:             "Old Logs",
			Description:      "Remove old log files",
			Kind:             registry.KindCleanup,
			Category:         "system",
			Risk:             registry.RiskCaution,
			EnabledByDefault: true,
			Source:           registry.SourceCustom,
			Notes:            "keeps the most recent logs",
			Primitive:        registry.PrimitiveSpec{Type: registry.PrimitiveFS},
		},
		{
			ID:               "big",
			Name:             "Dangerous Cleanup",
			Description:      "Removes everything in the target directory",
			Kind:             registry.KindCleanup,
			Category:         "system",
			Risk:             registry.RiskDestructive,
			EnabledByDefault: false,
			Source:           registry.SourceCustom,
			Primitive:        registry.PrimitiveSpec{Type: registry.PrimitiveFS},
		},
		{
			ID:               "brew",
			Name:             "Homebrew Outdated",
			Description:      "Upgrade outdated Homebrew packages",
			Kind:             registry.KindUpgrade,
			Category:         "dev",
			Risk:             registry.RiskSafe,
			EnabledByDefault: true,
			Source:           registry.SourceBuiltin,
			Primitive:        registry.PrimitiveSpec{Type: registry.PrimitiveCmd},
		},
		{
			ID:               "npm",
			Name:             "Global npm",
			Description:      "Upgrade global npm packages",
			Kind:             registry.KindUpgrade,
			Category:         "dev",
			Risk:             registry.RiskCaution,
			EnabledByDefault: true,
			Source:           registry.SourceBuiltin,
			Primitive:        registry.PrimitiveSpec{Type: registry.PrimitiveCmd},
		},
	}
}

func sampleScanReport() *engine.ScanReport {
	entries := sampleEntries()
	report := &engine.ScanReport{OS: "darwin", StartedAt: time.Unix(1000, 0).UTC(), FinishedAt: time.Unix(1001, 0).UTC()}
	for _, e := range entries {
		if e.Kind != registry.KindCleanup {
			continue
		}
		es := engine.EntryScan{Entry: e}
		switch e.ID {
		case "cache":
			es.Status = engine.ScanStatusScanned
			es.Result = &primitives.ScanResult{
				EntryID: e.ID,
				Items: []primitives.Item{
					{ID: "c1", Title: "go-build", Target: "~/Library/Caches/go-build", Kind: registry.KindCleanup, Bytes: 2048},
					{ID: "c2", Title: "npm-cache", Target: "~/.npm/_cacache", Kind: registry.KindCleanup, Bytes: 4096},
				},
				TotalBytes: 6144,
			}
			report.TotalItems += 2
			report.TotalBytes += 6144
		case "logs":
			es.Status = engine.ScanStatusScanned
			es.Result = &primitives.ScanResult{
				EntryID:    e.ID,
				Items:      []primitives.Item{{ID: "l1", Target: "~/Library/Logs/old.log", Kind: registry.KindCleanup, Bytes: 1024}},
				TotalBytes: 1024,
			}
			report.TotalItems += 1
			report.TotalBytes += 1024
		case "big":
			es.Status = engine.ScanStatusSkipped
			es.SkipReason = "disabled by default"
		}
		report.Entries = append(report.Entries, es)
	}
	return report
}

func samplePlan(dryRun bool) *engine.Plan {
	plan := &engine.Plan{
		DryRun:      dryRun,
		OS:          "darwin",
		GeneratedAt: time.Unix(1002, 0).UTC(),
	}
	scan := sampleScanReport()
	cache, _ := scan.Entry("cache")
	plan.Entries = append(plan.Entries, engine.PlannedEntry{
		Entry:                cache.Entry,
		Risk:                 "safe",
		Allowed:              true,
		RequiresConfirmation: false,
		Confirmed:            true,
		DeletionMode:         "trash",
		EstimatedBytes:       6144,
		Items: []engine.PlannedItem{
			{Item: cache.Items()[0], Selected: true},
			{Item: cache.Items()[1], Selected: true},
		},
	})
	plan.Summary = engine.PlanSummary{
		TotalEntries:      1,
		ExecutableEntries: 1,
		TotalItems:        2,
		ExecutableItems:   2,
		EstimatedBytes:    6144,
	}
	return plan
}

func sampleReport() *engine.ExecuteReport {
	return &engine.ExecuteReport{
		DryRun:         false,
		BytesReclaimed: 6144,
		AuditRecords:   2,
		Entries: []engine.EntryExecution{
			{
				EntryID:        "cache",
				EntryName:      "User Caches",
				Status:         engine.ExecStatusExecuted,
				BytesReclaimed: 6144,
				Results: []primitives.ItemResult{
					{Item: primitives.Item{ID: "c1", Target: "~/Library/Caches/go-build"}, Action: "trash", Status: "ok", BytesReclaimed: 2048},
				},
			},
		},
		StartedAt:  time.Unix(1003, 0).UTC(),
		FinishedAt: time.Unix(1004, 0).UTC(),
	}
}

func manyEntries(n int) []registry.Entry {
	entries := make([]registry.Entry, 0, n)
	for i := 0; i < n; i++ {
		at := "a"
		if i >= 10 {
			at = "b"
		}
		entries = append(entries, registry.Entry{
			ID:               "entry-" + at + itoa(i),
			Name:             "Entry " + itoa(i),
			Kind:             registry.KindCleanup,
			Risk:             registry.RiskSafe,
			EnabledByDefault: true,
			Source:           registry.SourceBuiltin,
			Primitive:        registry.PrimitiveSpec{Type: registry.PrimitiveFS},
		})
	}
	return entries
}
