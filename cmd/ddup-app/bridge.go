package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/running"
	"github.com/lidessen/ddup/internal/safety"
	"github.com/lidessen/ddup/internal/store"
)

// BridgeOptions configures NewBridge. Zero values use the process home
// directory, the standard ~/.ddup/state.db store, and the platform backends.
// Tests inject isolated homes, config paths, clocks, command runners, and
// Keep Awake backends through these options.
type BridgeOptions struct {
	// ConfigPath is an explicit single config file (highest priority).
	ConfigPath string
	// HomeDir overrides the user's home directory.
	HomeDir string
	// XDGConfigHome overrides $XDG_CONFIG_HOME for config discovery.
	XDGConfigHome string
	// Getenv overrides environment lookups (defaults to os.Getenv).
	Getenv func(string) string
	// StorePath overrides ~/.ddup/state.db.
	StorePath string
	// LockPath overrides the mutating-run lock file.
	LockPath string
	// TrashDir overrides the Trash destination (defaults to $HOME/.Trash).
	TrashDir string
	// OS overrides the platform filter (defaults to runtime.GOOS).
	OS string
	// Now overrides the clock for the store and engine.
	Now func() time.Time
	// LookPath and LookupEnv override engine detect probing.
	LookPath  func(string) (string, error)
	LookupEnv func(string) (string, bool)
	// ExecRunner overrides the direct command runner used by cmd primitives.
	ExecRunner primitives.ExecRunner
	// Entries overrides Registry resolution (mainly for tests).
	Entries []registry.Entry
	// MonitorOptions are appended after WithStore(store).
	MonitorOptions []monitor.Option
	// AwakeOptions configure the Keep Awake manager.
	AwakeOptions []awake.ManagerOption
	// AwakeBackend is a convenience for awake.WithBackend.
	AwakeBackend awake.Backend
	// RunningService overrides the running-app service (defaults to a macOS
	// running.Service wired to the bridge store). Tests inject a deterministic
	// fake so discovery and process signalling never touch real processes.
	RunningService RunningService
	// Emit overrides event delivery (mainly for tests). Nil broadcasts via
	// the package's MyGo events.
	Emit func(name string, payload any)
}

type storedScan struct {
	report *engine.ScanReport
}

type storedPlan struct {
	scanID string
	plan   *engine.Plan
}

// Bridge is the service bound to the web UI with mygo.Bind. Its exported
// methods are the IPC surface; every mutating flow goes through the shared
// core's Scan -> Plan -> Execute pipeline (CORE-DESIGN C2).
//
// Thread-safe: engine/config/store/monitor/awake are concurrency-safe, and
// the bridge mutex guards its own pointer swaps and scan/plan registries.
type Bridge struct {
	ctx    context.Context
	cancel context.CancelFunc

	opts    BridgeOptions
	homeDir string

	mu             sync.RWMutex
	engine         *engine.Engine
	cfg            *config.Config
	guard          *safety.PathGuard
	configErr      error
	configConflict bool
	store          *store.Store
	monitor        *monitor.Monitor
	awake          *awake.Manager
	running        RunningService

	scans        map[string]*storedScan
	latestScanID string
	plans        map[string]*storedPlan
	latestPlanID string

	emit           func(name string, payload any)
	awakeListener  func(awake.Status)
	openMainWindow func(view string) error

	seq       atomic.Uint64
	closeOnce sync.Once
	closeErr  error

	execMu  sync.Mutex
	execWG  sync.WaitGroup
	closing bool
}

var errBridgeClosing = errors.New("ddup-app: bridge is shutting down")

// beginExecution registers an in-flight execution so close can wait for its
// audit trail before closing SQLite. New executions are rejected once
// shutdown starts.
func (b *Bridge) beginExecution() error {
	b.execMu.Lock()
	defer b.execMu.Unlock()
	if b.closing {
		return errBridgeClosing
	}
	b.execWG.Add(1)
	return nil
}

func (b *Bridge) endExecution() {
	b.execWG.Done()
}

// configGuardError fails closed when the active engine was built without a
// valid user config (malformed file or format conflict), since running on
// defaults could drop user protections and overrides.
func (b *Bridge) configGuardError(action string) error {
	b.mu.RLock()
	cfgErr := b.configErr
	conflict := b.configConflict
	b.mu.RUnlock()
	if cfgErr == nil && !conflict {
		return nil
	}
	detail := "configuration could not be loaded"
	if cfgErr != nil {
		detail = cfgErr.Error()
	}
	if conflict {
		return fmt.Errorf("ddup-app: %s blocked: config conflict: %s; resolve the conflicting config files and save a valid config first", action, detail)
	}
	return fmt.Errorf("ddup-app: %s blocked: invalid config: %s; fix the configuration and save a valid config first", action, detail)
}

// NewBridge wires the shared Go core: config discovery/load, safety guard,
// SQLite store, engine, monitor, and Keep Awake manager.
func NewBridge(opts BridgeOptions) (*Bridge, error) {
	home := opts.HomeDir
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("ddup-app: resolve home directory: %w", err)
		}
		home = h
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return nil, fmt.Errorf("ddup-app: resolve home directory %q: %w", home, err)
	}
	home = filepath.Clean(abs)

	ctx, cancel := context.WithCancel(context.Background())
	b := &Bridge{
		ctx:     ctx,
		cancel:  cancel,
		opts:    opts,
		homeDir: home,
		scans:   make(map[string]*storedScan),
		plans:   make(map[string]*storedPlan),
		emit:    opts.Emit,
	}
	if b.emit == nil {
		b.emit = broadcastEvent
	}

	storePath := opts.StorePath
	if storePath == "" {
		p, err := store.DefaultDBPath(home)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("ddup-app: derive state path: %w", err)
		}
		storePath = p
	}
	var storeOpts []store.Option
	if opts.Now != nil {
		storeOpts = append(storeOpts, store.WithNow(opts.Now))
	}
	st, err := store.Open(storePath, storeOpts...)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("ddup-app: open state store: %w", err)
	}
	b.store = st

	snap := b.loadConfigSnapshot()
	guard, err := safety.NewPathGuard(safety.Options{
		HomeDir:             home,
		ExtraProtectedPaths: snap.cfg.Safety.ExtraProtectedPaths,
	})
	if err != nil {
		_ = st.Close()
		cancel()
		return nil, fmt.Errorf("ddup-app: build path guard: %w", err)
	}
	eng, err := b.buildEngine(snap.cfg, guard)
	if err != nil {
		_ = st.Close()
		cancel()
		return nil, fmt.Errorf("ddup-app: build engine: %w", err)
	}
	b.cfg = snap.cfg
	b.guard = guard
	b.engine = eng
	b.configErr = snap.err
	b.configConflict = snap.conflict

	monitorOpts := make([]monitor.Option, 0, len(opts.MonitorOptions)+1)
	monitorOpts = append(monitorOpts, monitor.WithStore(st))
	monitorOpts = append(monitorOpts, opts.MonitorOptions...)
	b.monitor = monitor.New(monitorOpts...)

	awakeOpts := make([]awake.ManagerOption, 0, len(opts.AwakeOptions)+1)
	awakeOpts = append(awakeOpts, opts.AwakeOptions...)
	if opts.AwakeBackend != nil {
		awakeOpts = append(awakeOpts, awake.WithBackend(opts.AwakeBackend))
	}
	b.awake = awake.New(awakeOpts...)

	if opts.RunningService != nil {
		b.running = opts.RunningService
	} else {
		runningOpts := []running.Option{
			running.WithStore(st),
			running.WithGetenv(b.getenv),
		}
		if opts.Now != nil {
			runningOpts = append(runningOpts, running.WithNow(opts.Now))
		}
		b.running = running.NewService(runningOpts...)
	}

	return b, nil
}

// buildEngine constructs an engine bound to the bridge's store and options.
func (b *Bridge) buildEngine(cfg *config.Config, guard *safety.PathGuard) (*engine.Engine, error) {
	engineOpts := engine.Options{
		Config:    cfg,
		Entries:   b.opts.Entries,
		Guard:     guard,
		Store:     b.store,
		LockPath:  b.opts.LockPath,
		HomeDir:   b.homeDir,
		TrashDir:  b.opts.TrashDir,
		OS:        b.opts.OS,
		Now:       b.opts.Now,
		LookPath:  b.opts.LookPath,
		LookupEnv: b.opts.LookupEnv,
	}
	if b.opts.ExecRunner != nil {
		trashDir := b.opts.TrashDir
		if trashDir == "" {
			trashDir = filepath.Join(b.homeDir, ".Trash")
		}
		set, err := primitives.NewSet(primitives.Dependencies{
			Guard:      guard,
			Store:      b.store,
			HomeDir:    b.homeDir,
			TrashDir:   trashDir,
			Now:        b.opts.Now,
			ExecRunner: b.opts.ExecRunner,
		})
		if err != nil {
			return nil, err
		}
		engineOpts.Primitives = set
	}
	return engine.New(engineOpts)
}

// close releases core resources exactly once (C6): rejects new executions,
// cancels in-flight work, waits for active executions to finish persisting
// their audit records against the still-open store, then stops any Keep Awake
// assertion and closes the SQLite store.
func (b *Bridge) close() error {
	if b == nil {
		return nil
	}
	b.closeOnce.Do(func() {
		var errs []error
		b.execMu.Lock()
		b.closing = true
		b.execMu.Unlock()
		if b.cancel != nil {
			b.cancel()
		}
		b.execWG.Wait()
		b.mu.RLock()
		aw := b.awake
		rs := b.running
		st := b.store
		b.mu.RUnlock()
		if closer, ok := rs.(interface{ Close() error }); ok {
			if err := closer.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if aw != nil {
			if err := aw.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if st != nil {
			if err := st.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		b.closeErr = errors.Join(errs...)
	})
	return b.closeErr
}

// setOpenMainWindow registers the desktop host hook used by OpenMainWindow.
func (b *Bridge) setOpenMainWindow(fn func(view string) error) {
	b.mu.Lock()
	b.openMainWindow = fn
	b.mu.Unlock()
}

// setAwakeListener registers the tray refresh callback invoked after every
// Keep Awake state change.
func (b *Bridge) setAwakeListener(fn func(awake.Status)) {
	b.mu.Lock()
	b.awakeListener = fn
	b.mu.Unlock()
}

func (b *Bridge) engineSnapshot() *engine.Engine {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.engine
}

func (b *Bridge) engineAndConfig() (*engine.Engine, *config.Config, *safety.PathGuard) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.engine, b.cfg, b.guard
}

func (b *Bridge) emitEvent(name string, payload any) {
	if b.emit != nil {
		b.emit(name, payload)
	}
}

func (b *Bridge) nextID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, b.seq.Add(1))
}

func (b *Bridge) storeScan(id string, report *engine.ScanReport) {
	b.mu.Lock()
	b.scans[id] = &storedScan{report: report}
	b.latestScanID = id
	b.mu.Unlock()
}

func (b *Bridge) lookupScan(id string) (*engine.ScanReport, string, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if id == "" {
		id = b.latestScanID
	}
	if id == "" {
		return nil, "", false
	}
	s, ok := b.scans[id]
	if !ok {
		return nil, "", false
	}
	return s.report, id, true
}

func (b *Bridge) storePlan(id, scanID string, plan *engine.Plan) {
	b.mu.Lock()
	b.plans[id] = &storedPlan{scanID: scanID, plan: plan}
	b.latestPlanID = id
	b.mu.Unlock()
}

func (b *Bridge) lookupPlan(id string) (*engine.Plan, string, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if id == "" {
		id = b.latestPlanID
	}
	if id == "" {
		return nil, "", false
	}
	p, ok := b.plans[id]
	if !ok {
		return nil, "", false
	}
	return p.plan, p.scanID, true
}

func (b *Bridge) onProgress(ev engine.ProgressEvent) {
	b.emitEvent(EventProgress, progressDTO(ev))
}

// scanWithEngine runs engine.Scan, streams progress, and stores the report
// under a fresh scan ID. Every scan enters through here.
func (b *Bridge) scanWithEngine(eng *engine.Engine, req ScanRequestDTO) (ScanReportDTO, *engine.ScanReport, string, error) {
	report, err := eng.Scan(b.ctx, engine.ScanRequest{
		EntryIDs:        req.EntryIDs,
		Kind:            registry.Kind(req.Kind),
		Categories:      req.Categories,
		Tags:            req.Tags,
		IncludeDisabled: req.IncludeDisabled,
		UseCache:        req.UseCache,
		BypassCache:     req.BypassCache,
		MaxConcurrency:  req.MaxConcurrency,
		OnProgress:      b.onProgress,
	})
	if err != nil {
		return ScanReportDTO{}, nil, "", err
	}
	scanID := b.nextID("scan")
	b.storeScan(scanID, report)
	return scanReportDTO(scanID, report), report, scanID, nil
}

// Scan runs a strictly read-only engine.Scan and stores the report under a
// generated scanId (also becoming the latest scan).
func (b *Bridge) Scan(req ScanRequestDTO) (ScanReportDTO, error) {
	eng := b.engineSnapshot()
	if eng == nil {
		return ScanReportDTO{}, errors.New("ddup-app: engine is not initialized")
	}
	dto, _, _, err := b.scanWithEngine(eng, req)
	return dto, err
}

// Plan builds a pure, read-only plan from a stored scan (or performs a scan
// first when none exists) and stores it under a generated planId.
func (b *Bridge) Plan(req PlanRequestDTO) (PlanDTO, error) {
	if err := b.configGuardError("Plan"); err != nil {
		return PlanDTO{}, err
	}
	eng := b.engineSnapshot()
	if eng == nil {
		return PlanDTO{}, errors.New("ddup-app: engine is not initialized")
	}
	var scan *engine.ScanReport
	var scanID string
	if req.ScanID != "" {
		s, id, ok := b.lookupScan(req.ScanID)
		if !ok {
			return PlanDTO{}, fmt.Errorf("ddup-app: unknown scan id %q", req.ScanID)
		}
		scan, scanID = s, id
	} else if s, id, ok := b.lookupScan(""); ok {
		scan, scanID = s, id
	} else {
		_, report, id, err := b.scanWithEngine(eng, ScanRequestDTO{EntryIDs: req.EntryIDs, Kind: req.Kind})
		if err != nil {
			return PlanDTO{}, err
		}
		scan, scanID = report, id
	}
	plan, err := eng.Plan(scan, engine.PlanRequest{
		EntryIDs:                   req.EntryIDs,
		ItemIDs:                    req.ItemIDs,
		IncludeBlocked:             req.IncludeBlocked,
		Force:                      req.Force,
		ConfirmDestructive:         req.ConfirmDestructive,
		ConfirmCaution:             req.ConfirmCaution,
		ConfirmedEntryIDs:          req.ConfirmedEntryIDs,
		RequireCautionConfirmation: req.RequireCautionConfirmation,
		DryRun:                     req.DryRun,
	})
	if err != nil {
		return PlanDTO{}, err
	}
	planID := b.nextID("plan")
	b.storePlan(planID, scanID, plan)
	return planDTO(planID, scanID, plan), nil
}

func executeKindLabel(kind registry.Kind) string {
	switch kind {
	case registry.KindCleanup:
		return "ExecuteCleanup"
	case registry.KindUpgrade:
		return "ExecuteUpgrade"
	default:
		return "Execute"
	}
}

func emptyExecuteReport(kind registry.Kind) ExecuteReportDTO {
	return ExecuteReportDTO{
		Kind:        string(kind),
		Entries:     []ExecuteEntryDTO{},
		Problems:    []ProblemDTO{},
		Diagnostics: []DiagnosticDTO{},
	}
}

// planForKind builds a plan restricted to one entry kind from an existing
// scan (filtering out other kinds when the caller did not name entries), or
// from a fresh kind-scoped scan.
func (b *Bridge) planForKind(eng *engine.Engine, scan *engine.ScanReport, scanID string, req ExecuteRequestDTO, kind registry.Kind) (*engine.Plan, string, error) {
	planScan := scan
	if len(req.EntryIDs) > 0 {
		for _, id := range req.EntryIDs {
			es, ok := scan.Entry(id)
			if !ok {
				return nil, "", fmt.Errorf("%w: %q is not part of scan %q", engine.ErrUnknownEntry, id, scanID)
			}
			if es.Entry.Kind != kind {
				return nil, "", fmt.Errorf("ddup-app: entry %q is a %s entry; %s only executes %s entries", id, es.Entry.Kind, executeKindLabel(kind), kind)
			}
		}
	} else {
		mixed := false
		for _, es := range scan.Entries {
			if es.Entry.Kind != kind {
				mixed = true
				break
			}
		}
		if mixed {
			filtered := &engine.ScanReport{
				OS:         scan.OS,
				StartedAt:  scan.StartedAt,
				FinishedAt: scan.FinishedAt,
				Entries:    make([]engine.EntryScan, 0, len(scan.Entries)),
			}
			for _, es := range scan.Entries {
				if es.Entry.Kind == kind {
					filtered.Entries = append(filtered.Entries, es)
				}
			}
			planScan = filtered
		}
	}
	plan, err := eng.Plan(planScan, engine.PlanRequest{
		EntryIDs:                   req.EntryIDs,
		ItemIDs:                    req.ItemIDs,
		Force:                      req.Force,
		ConfirmDestructive:         req.ConfirmDestructive,
		ConfirmCaution:             req.ConfirmCaution,
		ConfirmedEntryIDs:          req.ConfirmedEntryIDs,
		RequireCautionConfirmation: req.RequireCautionConfirmation,
		DryRun:                     req.DryRun,
	})
	if err != nil {
		return nil, "", err
	}
	planID := b.nextID("plan")
	b.storePlan(planID, scanID, plan)
	return plan, planID, nil
}

// execute runs the shared Scan -> Plan -> Execute pipeline restricted to
// kind. The engine re-evaluates risk policy and confirmation; the bridge
// only selects entries and forwards explicit user confirms.
func (b *Bridge) execute(req ExecuteRequestDTO, kind registry.Kind) (ExecuteReportDTO, error) {
	if err := b.configGuardError(executeKindLabel(kind)); err != nil {
		return emptyExecuteReport(kind), err
	}
	if err := b.beginExecution(); err != nil {
		return emptyExecuteReport(kind), err
	}
	defer b.endExecution()
	eng := b.engineSnapshot()
	if eng == nil {
		return emptyExecuteReport(kind), errors.New("ddup-app: engine is not initialized")
	}
	var plan *engine.Plan
	var planID, scanID string
	if req.PlanID != "" {
		p, sID, ok := b.lookupPlan(req.PlanID)
		if !ok {
			return emptyExecuteReport(kind), fmt.Errorf("ddup-app: unknown plan id %q", req.PlanID)
		}
		for _, pe := range p.Entries {
			if pe.Entry.Kind != kind {
				return emptyExecuteReport(kind), fmt.Errorf(
					"ddup-app: plan %q contains %s entry %q; %s only executes %s entries",
					req.PlanID, pe.Entry.Kind, pe.Entry.ID, executeKindLabel(kind), kind)
			}
		}
		plan, planID, scanID = p, req.PlanID, sID
	} else {
		var scan *engine.ScanReport
		if req.ScanID != "" {
			s, id, ok := b.lookupScan(req.ScanID)
			if !ok {
				return emptyExecuteReport(kind), fmt.Errorf("ddup-app: unknown scan id %q", req.ScanID)
			}
			scan, scanID = s, id
		} else if s, id, ok := b.lookupScan(""); ok {
			scan, scanID = s, id
		} else {
			_, report, id, err := b.scanWithEngine(eng, ScanRequestDTO{EntryIDs: req.EntryIDs, Kind: string(kind)})
			if err != nil {
				return emptyExecuteReport(kind), err
			}
			scan, scanID = report, id
		}
		var err error
		plan, planID, err = b.planForKind(eng, scan, scanID, req, kind)
		if err != nil {
			return emptyExecuteReport(kind), err
		}
	}

	report, err := eng.Execute(b.ctx, plan, engine.ExecuteRequest{
		DryRun:                     req.DryRun,
		MaxConcurrency:             req.MaxConcurrency,
		Force:                      req.Force,
		ConfirmDestructive:         req.ConfirmDestructive,
		ConfirmCaution:             req.ConfirmCaution,
		ConfirmedEntryIDs:          req.ConfirmedEntryIDs,
		RequireCautionConfirmation: req.RequireCautionConfirmation,
		OnProgress:                 b.onProgress,
	})
	if report == nil {
		return emptyExecuteReport(kind), err
	}
	return executeReportDTO(planID, scanID, kind, plan, report), err
}

// ExecuteCleanup executes cleanup entries only, through engine.Scan ->
// engine.Plan -> engine.Execute. A planId runs a stored cleanup-only plan;
// otherwise the latest scan (or a fresh cleanup scan) is planned with the
// request's selection and confirmation flags.
func (b *Bridge) ExecuteCleanup(req ExecuteRequestDTO) (ExecuteReportDTO, error) {
	return b.execute(req, registry.KindCleanup)
}

// ExecuteUpgrade executes upgrade entries only through the same
// Scan -> Plan -> Execute pipeline. Command output is returned per item in
// Results[].output.
func (b *Bridge) ExecuteUpgrade(req ExecuteRequestDTO) (ExecuteReportDTO, error) {
	return b.execute(req, registry.KindUpgrade)
}

// GetRegistry returns all resolved entries (built-in and custom) with their
// effective configuration, categories, and counts.
func (b *Bridge) GetRegistry() (RegistryViewDTO, error) {
	eng, cfg, _ := b.engineAndConfig()
	if eng == nil || cfg == nil {
		return RegistryViewDTO{}, errors.New("ddup-app: registry is not initialized")
	}
	return registryViewDTO(eng.Entries(), cfg.Overrides), nil
}

// GetHistory queries the append-only audit log and aggregate maintenance
// summary from the SQLite store.
func (b *Bridge) GetHistory(req HistoryQueryDTO) (HistoryResponseDTO, error) {
	b.mu.RLock()
	st := b.store
	b.mu.RUnlock()
	if st == nil {
		return HistoryResponseDTO{}, errors.New("ddup-app: state store is not available")
	}
	filter := store.AuditFilter{
		EntryID: req.EntryID,
		Kind:    req.Kind,
		Status:  req.Status,
		Limit:   req.Limit,
	}
	if req.Since != nil {
		filter.Since = *req.Since
	}
	records, err := st.QueryAudit(b.ctx, filter)
	if err != nil {
		return HistoryResponseDTO{}, err
	}
	summary, err := st.AuditSummary(b.ctx)
	if err != nil {
		return HistoryResponseDTO{}, err
	}
	if records == nil {
		records = []store.AuditRecord{}
	}
	limit := req.Limit
	if limit <= 0 {
		limit = store.DefaultLimit
	}
	return HistoryResponseDTO{
		Records: records,
		Summary: summary,
		Total:   len(records),
		Limit:   limit,
	}, nil
}

// GetMonitorSnapshot samples the shared monitor core. Degraded or
// unavailable capabilities carry explicit diagnostics inside the snapshot.
func (b *Bridge) GetMonitorSnapshot() (monitor.Snapshot, error) {
	b.mu.RLock()
	mon := b.monitor
	b.mu.RUnlock()
	if mon == nil {
		return monitor.Snapshot{}, errors.New("ddup-app: monitor is not available")
	}
	return mon.Sample(b.ctx)
}

// sampleTelemetry collects one telemetry event payload for the desktop
// host's visible-window pump.
func (b *Bridge) sampleTelemetry(ctx context.Context) (TelemetryEventDTO, error) {
	b.mu.RLock()
	mon := b.monitor
	aw := b.awake
	b.mu.RUnlock()
	if mon == nil {
		return TelemetryEventDTO{}, errors.New("ddup-app: monitor is not available")
	}
	snap, err := mon.Sample(ctx)
	if err != nil {
		return TelemetryEventDTO{}, err
	}
	var status awake.Status
	if aw != nil {
		status = aw.Status()
	}
	return TelemetryEventDTO{Snapshot: snap, Awake: status}, nil
}

// GetAwakeStatus returns the current Keep Awake status, including platform
// support and degraded diagnostics.
func (b *Bridge) GetAwakeStatus() (awake.Status, error) {
	b.mu.RLock()
	m := b.awake
	b.mu.RUnlock()
	if m == nil {
		return awake.Status{}, errors.New("ddup-app: keep-awake manager is not available")
	}
	return m.Status(), nil
}

func awakeDuration(seconds int) time.Duration {
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func (b *Bridge) awakeExpireCallback() func(awake.Status) {
	return func(st awake.Status) {
		b.emitEvent(EventAwake, st)
		b.notifyAwakeListener(st)
	}
}

func (b *Bridge) notifyAwakeListener(st awake.Status) {
	b.mu.RLock()
	fn := b.awakeListener
	b.mu.RUnlock()
	if fn != nil {
		fn(st)
	}
}

func (b *Bridge) finishAwake(st awake.Status, err error) (awake.Status, error) {
	b.emitEvent(EventAwake, st)
	b.notifyAwakeListener(st)
	return st, err
}

// SetAwake explicitly starts or stops Keep Awake. DurationSeconds <= 0 means
// indefinite. Unsupported platforms return the manager's error and a Status
// carrying the degraded diagnostic.
func (b *Bridge) SetAwake(req SetAwakeRequestDTO) (awake.Status, error) {
	b.mu.RLock()
	m := b.awake
	b.mu.RUnlock()
	if m == nil {
		return awake.Status{}, errors.New("ddup-app: keep-awake manager is not available")
	}
	if req.Active {
		st, err := m.Start(b.ctx, awake.Options{
			PreventDisplay: req.PreventDisplay,
			Duration:       awakeDuration(req.DurationSeconds),
			OnExpire:       b.awakeExpireCallback(),
		})
		return b.finishAwake(st, err)
	}
	err := m.Stop()
	return b.finishAwake(m.Status(), err)
}

// ToggleAwake flips Keep Awake, emitting the new status and refreshing the
// tray menu.
func (b *Bridge) ToggleAwake(req ToggleAwakeRequestDTO) (awake.Status, error) {
	b.mu.RLock()
	m := b.awake
	b.mu.RUnlock()
	if m == nil {
		return awake.Status{}, errors.New("ddup-app: keep-awake manager is not available")
	}
	st, err := m.Toggle(b.ctx, awake.Options{
		PreventDisplay: req.PreventDisplay,
		Duration:       awakeDuration(req.DurationSeconds),
		OnExpire:       b.awakeExpireCallback(),
	})
	return b.finishAwake(st, err)
}

// OpenMainWindow shows/focuses the main window and emits "ddup:navigate"
// with view so the popover can open the main app cleanly.
func (b *Bridge) OpenMainWindow(view string) error {
	if view == "" {
		view = "overview"
	}
	b.mu.RLock()
	hook := b.openMainWindow
	b.mu.RUnlock()
	if hook != nil {
		if err := hook(view); err != nil {
			return err
		}
	}
	b.emitEvent(EventNavigate, view)
	return nil
}
