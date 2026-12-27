// Package engine orchestrates DDUP's two-phase Scan → Plan → Execute workflow
// on top of the five generic primitives.
//
// Scanning is strictly read-only: it never takes the mutating process lock and
// never mutates filesystem, Git, or external state. Planning is pure and
// deterministic. Execution re-evaluates the safety policy (never trusting the
// plan), takes an exclusive flock for mutating runs, refuses to mutate in
// dry-run mode, and records every item outcome in the append-only audit log.
//
// Dependency direction: engine imports primitives, registry, registry/embedded,
// config, safety, store, and the standard library only. It never imports a
// presentation surface (cli, tui), monitor, or awake.
package engine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/registry/embedded"
	"github.com/lidessen/ddup/internal/safety"
	"github.com/lidessen/ddup/internal/store"
)

// DefaultCacheTTL is the scan cache lifetime used when a ScanRequest does not
// set CacheTTL.
const DefaultCacheTTL = 5 * time.Minute

// defaultAuditTimeout bounds each detached context used to persist audit
// records and cache invalidation for work that already mutated user state.
// The context is created when the persistence step starts, not when the
// execution starts, so a long execution cannot consume the deadline.
const defaultAuditTimeout = 5 * time.Second

// stateStore is the persistence surface the engine depends on. It is
// implemented by *store.Store; the narrow interface keeps the atomic
// invalidation contract explicit and lets tests wrap persistence.
type stateStore interface {
	RecordAudit(ctx context.Context, rec store.AuditRecord) (int64, error)
	GetScanCacheIfFresh(ctx context.Context, key, markerKey string) (*store.ScanCacheEntry, error)
	PutScanCacheIfFresh(ctx context.Context, key string, payload []byte, ttl time.Duration, markerKey string, scanStartedAt time.Time) (bool, error)
	MarkScanCachePending(ctx context.Context, key, markerKey string, markerTime time.Time, markerTTL time.Duration) error
	InvalidateScanCacheWithMarker(ctx context.Context, key, markerKey string, markerTime time.Time, markerTTL time.Duration) error
}

// invalidationKeyPrefix namespaces the shared-store invalidation markers that
// let engines without a shared generation map see a mutating execution.
const invalidationKeyPrefix = "engine:inv:"

// invalidationMarkerTTL keeps markers long enough to outlive any scan that
// could still be in flight when the invalidation happened.
const invalidationMarkerTTL = 24 * time.Hour

func invalidationKey(cacheKey string) string { return invalidationKeyPrefix + cacheKey }

// Options configures New. Every field is optional; New fills in safe defaults.
type Options struct {
	// Config is the user configuration. Nil uses config.DefaultConfig().
	Config *config.Config
	// Entries overrides Registry resolution. Nil resolves the embedded
	// built-ins with Config.Overrides and Config.Entries.
	Entries []registry.Entry
	// Guard is the path guard. Nil builds one from HomeDir and the
	// configured safety.extra_protected_paths.
	Guard *safety.PathGuard
	// Store is the local state database (audit log, scan cache). Nil disables
	// persistence.
	Store *store.Store
	// Primitives is the primitive set. Nil builds one with the engine's
	// guard, store, home, trash, and clock.
	Primitives *primitives.Set
	// LockPath is the mutating-run lock file. Empty derives it from the
	// store's database path, or ~/.ddup/state.lock for the home directory.
	LockPath string
	// HomeDir is the user's home directory. Empty uses the guard's home.
	HomeDir string
	// TrashDir is the Trash destination. Empty uses $HOME/.Trash.
	TrashDir string
	// OS is the platform used by the platform filter. Empty uses runtime.GOOS.
	OS string
	// Now is the clock. Nil uses time.Now.
	Now func() time.Time
	// LookPath resolves detect binaries. Nil uses exec.LookPath.
	LookPath func(string) (string, error)
	// LookupEnv resolves detect environment variables. Nil uses os.LookupEnv.
	LookupEnv func(string) (string, bool)
}

// Engine is the Scan → Plan → Execute orchestrator. It is safe for concurrent
// use; each phase keeps its own state.
type Engine struct {
	cfg        *config.Config
	policy     safety.Policy
	entries    []registry.Entry
	entryIndex map[string]int
	guard      *safety.PathGuard
	store      stateStore
	primitives *primitives.Set
	lockPath   string
	homeDir    string
	trashDir   string
	os         string
	now        func() time.Time
	lookPath   func(string) (string, error)
	lookupEnv  func(string) (string, bool)

	// genMu guards gens, the per-cache-key generation counters that stop an
	// in-flight scan from repopulating a cache entry a mutating execution
	// has already invalidated. Engines that share only a store rely on the
	// persisted invalidation markers instead.
	genMu sync.Mutex
	gens  map[string]uint64
	// auditTimeout bounds each detached persistence context. Tests shorten it.
	auditTimeout time.Duration
}

// New constructs an Engine with all collaborators wired up.
func New(opts Options) (*Engine, error) {
	cfg := config.DefaultConfig()
	if opts.Config != nil {
		c := *opts.Config
		cfg = &c
	}
	if cfg.Safety.MaxConcurrency < 1 {
		cfg.Safety.MaxConcurrency = config.DefaultMaxConcurrency
	}

	entries := opts.Entries
	if entries == nil {
		resolved, err := embedded.Resolve(cfg.Overrides, cfg.Entries)
		if err != nil {
			return nil, fmt.Errorf("engine: resolve registry: %w", err)
		}
		entries = resolved
	} else if err := registry.ValidateEntries(entries); err != nil {
		return nil, fmt.Errorf("engine: invalid entries: %w", err)
	}
	sorted := make([]registry.Entry, len(entries))
	copy(sorted, entries)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	index := make(map[string]int, len(sorted))
	for i := range sorted {
		if _, dup := index[sorted[i].ID]; dup {
			return nil, fmt.Errorf("engine: invalid entries: %w: %q", registry.ErrDuplicateID, sorted[i].ID)
		}
		index[sorted[i].ID] = i
	}

	now := opts.Now
	if now == nil {
		now = time.Now
	}

	guard := opts.Guard
	if guard == nil {
		g, err := safety.NewPathGuard(safety.Options{
			HomeDir:             opts.HomeDir,
			ExtraProtectedPaths: cfg.Safety.ExtraProtectedPaths,
		})
		if err != nil {
			return nil, fmt.Errorf("engine: build path guard: %w", err)
		}
		guard = g
	}

	home := opts.HomeDir
	if home == "" {
		home = guard.HomeDir()
	}
	trash := opts.TrashDir
	if trash == "" {
		trash = filepath.Join(home, ".Trash")
	}

	set := opts.Primitives
	if set == nil {
		s, err := primitives.NewSet(primitives.Dependencies{
			Guard:    guard,
			Store:    opts.Store,
			HomeDir:  home,
			TrashDir: trash,
			Now:      now,
		})
		if err != nil {
			return nil, fmt.Errorf("engine: build primitives: %w", err)
		}
		set = s
	}

	lockPath := opts.LockPath
	if lockPath == "" {
		if opts.Store != nil && isFileBacked(opts.Store.Path()) {
			lockPath = store.LockPathForDB(opts.Store.Path())
		} else {
			derived, err := store.DefaultLockPath(home)
			if err != nil {
				return nil, fmt.Errorf("engine: derive lock path: %w", err)
			}
			lockPath = derived
		}
	}

	osName := opts.OS
	if osName == "" {
		osName = runtime.GOOS
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	var state stateStore
	if opts.Store != nil {
		state = opts.Store
	}

	return &Engine{
		cfg:        cfg,
		policy:     cfg.Safety.Policy(),
		entries:    sorted,
		entryIndex: index,
		guard:      guard,
		store:      state,
		primitives: set,
		lockPath:   lockPath,
		homeDir:    home,
		trashDir:   trash,
		os:         osName,
		now:        now,
		lookPath:   lookPath,
		lookupEnv:  lookupEnv,
		gens:       make(map[string]uint64),

		auditTimeout: defaultAuditTimeout,
	}, nil
}

// generation returns the current cache generation for key.
func (e *Engine) generation(key string) uint64 {
	e.genMu.Lock()
	defer e.genMu.Unlock()
	return e.gens[key]
}

// bumpGeneration marks every scan snapshot taken so far for key as stale.
func (e *Engine) bumpGeneration(key string) {
	e.genMu.Lock()
	defer e.genMu.Unlock()
	e.gens[key]++
}

// invalidateScanCache atomically drops the stored payload and records a
// completed invalidation marker in the shared store, and bumps the key's
// generation in the same critical section. A scan that started before the
// invalidation can therefore never repopulate the cache with its pre-cleanup
// snapshot, whether it runs in this engine or in another engine sharing only
// the store.
func (e *Engine) invalidateScanCache(ctx context.Context, key string) error {
	e.genMu.Lock()
	defer e.genMu.Unlock()
	e.gens[key]++
	return e.store.InvalidateScanCacheWithMarker(ctx, key, invalidationKey(key), e.now().UTC(), invalidationMarkerTTL)
}

// markScanCachePending atomically drops the stored payload and records a
// pending mutation marker in the shared store, and bumps the key's generation.
// While the marker is pending (including after a crash before completion),
// scans neither serve the cached payload nor write a new one.
func (e *Engine) markScanCachePending(ctx context.Context, key string) error {
	e.genMu.Lock()
	defer e.genMu.Unlock()
	e.gens[key]++
	return e.store.MarkScanCachePending(ctx, key, invalidationKey(key), e.now().UTC(), invalidationMarkerTTL)
}

// Entries returns copies of the resolved Registry entries sorted by ID.
func (e *Engine) Entries() []registry.Entry {
	out := make([]registry.Entry, 0, len(e.entries))
	for _, entry := range e.entries {
		out = append(out, cloneEntry(entry))
	}
	return out
}

// Entry returns a copy of the resolved Registry entry with the given ID.
func (e *Engine) Entry(id string) (registry.Entry, bool) {
	i, ok := e.entryIndex[id]
	if !ok {
		return registry.Entry{}, false
	}
	return cloneEntry(e.entries[i]), true
}

// LockPath returns the lock file used by mutating executions.
func (e *Engine) LockPath() string { return e.lockPath }

// Policy returns the safety policy derived from the configuration.
func (e *Engine) Policy() safety.Policy { return e.policy }

// isFileBacked reports whether a store path is a real file (not an in-memory
// or file: URI database), and therefore has a sibling lock file.
func isFileBacked(path string) bool {
	if path == "" || path == ":memory:" {
		return false
	}
	return !strings.HasPrefix(path, "file:")
}

// concurrency resolves a requested worker limit against a default and the
// configured maximum. The result is always within [1, configured maximum].
func (e *Engine) concurrency(requested, def int) int {
	max := e.cfg.Safety.MaxConcurrency
	if max < 1 {
		max = config.DefaultMaxConcurrency
	}
	n := requested
	if n <= 0 {
		n = def
	}
	if n <= 0 {
		n = max
	}
	if n > max {
		n = max
	}
	if n < 1 {
		n = 1
	}
	return n
}

// entryByID returns the engine's authoritative descriptor for id.
func (e *Engine) entryByID(id string) (registry.Entry, bool) {
	i, ok := e.entryIndex[id]
	if !ok {
		return registry.Entry{}, false
	}
	return e.entries[i], true
}

// runBounded runs fn for indices 0..n-1 on at most limit goroutines. Indices
// are dispatched in order but complete in any order; callers keep results in
// pre-allocated slots so output order stays deterministic. It returns the
// error of ctx (nil unless ctx was cancelled).
func runBounded(ctx context.Context, limit, n int, fn func(context.Context, int)) error {
	if n <= 0 {
		return ctx.Err()
	}
	if limit < 1 {
		limit = 1
	}
	if limit > n {
		limit = n
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	indices := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < limit; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range indices {
				if runCtx.Err() != nil {
					continue
				}
				fn(runCtx, i)
			}
		}()
	}
dispatch:
	for i := 0; i < n; i++ {
		select {
		case indices <- i:
		case <-runCtx.Done():
			break dispatch
		}
	}
	close(indices)
	wg.Wait()
	return ctx.Err()
}

// progressEmitter serializes ProgressEvent callbacks and tracks the completed
// count for a phase.
type progressEmitter struct {
	mu    sync.Mutex
	fn    func(ProgressEvent)
	phase string
	now   func() time.Time
	total int
	done  int
}

func newProgressEmitter(fn func(ProgressEvent), phase string, now func() time.Time, total int) *progressEmitter {
	return &progressEmitter{fn: fn, phase: phase, now: now, total: total}
}

func (p *progressEmitter) emit(kind string, entry registry.Entry, bytes int64, cached bool, message, errMsg string) {
	if p == nil || p.fn == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch kind {
	case ProgressEntryCompleted, ProgressEntrySkipped, ProgressEntryFailed:
		p.done++
	}
	p.fn(ProgressEvent{
		Phase:     p.phase,
		Kind:      kind,
		EntryID:   entry.ID,
		EntryName: entry.Name,
		Completed: p.done,
		Total:     p.total,
		Bytes:     bytes,
		Cached:    cached,
		Message:   message,
		Error:     errMsg,
		Timestamp: p.now(),
	})
}

func (p *progressEmitter) started() {
	p.emit(ProgressStarted, registry.Entry{}, 0, false, "", "")
}

func (p *progressEmitter) entryStarted(entry registry.Entry) {
	p.emit(ProgressEntryStarted, entry, 0, false, "", "")
}

func (p *progressEmitter) entryCompleted(entry registry.Entry, bytes int64, cached bool, message string) {
	p.emit(ProgressEntryCompleted, entry, bytes, cached, message, "")
}

func (p *progressEmitter) entrySkipped(entry registry.Entry, message string) {
	p.emit(ProgressEntrySkipped, entry, 0, false, message, "")
}

func (p *progressEmitter) entryFailed(entry registry.Entry, errMsg string) {
	p.emit(ProgressEntryFailed, entry, 0, false, "", errMsg)
}

func (p *progressEmitter) completed(message string) {
	p.emit(ProgressCompleted, registry.Entry{}, 0, false, message, "")
}

// cloneEntry deep-copies the mutable parts of a Registry entry so engine state
// and surfaced models never share slices, maps, or spec pointers.
func cloneEntry(e registry.Entry) registry.Entry {
	out := e
	out.Platforms = cloneSlice(e.Platforms)
	out.Tags = cloneSlice(e.Tags)
	out.Detect.Binaries = cloneSlice(e.Detect.Binaries)
	out.Detect.Paths = cloneSlice(e.Detect.Paths)
	out.Detect.Bundles = cloneSlice(e.Detect.Bundles)
	out.Detect.Env = cloneSlice(e.Detect.Env)

	p := &out.Primitive
	if e.Primitive.FS != nil {
		s := *e.Primitive.FS
		s.Paths = cloneSlice(s.Paths)
		s.Patterns = cloneSlice(s.Patterns)
		s.Exclude = cloneSlice(s.Exclude)
		p.FS = &s
	}
	if e.Primitive.GitWorktree != nil {
		s := *e.Primitive.GitWorktree
		s.Paths = cloneSlice(s.Paths)
		s.IncludeMerged = clonePtr(s.IncludeMerged)
		s.IncludePrunable = clonePtr(s.IncludePrunable)
		s.IncludeStale = clonePtr(s.IncludeStale)
		p.GitWorktree = &s
	}
	if e.Primitive.Cmd != nil {
		s := *e.Primitive.Cmd
		s.Args = cloneSlice(s.Args)
		if s.Probe != nil {
			probe := *s.Probe
			probe.Args = cloneSlice(probe.Args)
			s.Probe = &probe
		}
		if s.Run != nil {
			run := *s.Run
			run.Args = cloneSlice(run.Args)
			s.Run = &run
		}
		p.Cmd = &s
	}
	if e.Primitive.AppBundle != nil {
		s := *e.Primitive.AppBundle
		s.BundleIDs = cloneSlice(s.BundleIDs)
		s.ScanPaths = cloneSlice(s.ScanPaths)
		s.CaskroomPaths = cloneSlice(s.CaskroomPaths)
		s.Caches = cloneSlice(s.Caches)
		p.AppBundle = &s
	}
	if e.Primitive.HTTPRelease != nil {
		s := *e.Primitive.HTTPRelease
		s.CurrentVersionArgs = cloneSlice(s.CurrentVersionArgs)
		if s.Headers != nil {
			headers := make(map[string]string, len(s.Headers))
			for k, v := range s.Headers {
				headers[k] = v
			}
			s.Headers = headers
		}
		p.HTTPRelease = &s
	}
	return out
}

func cloneSlice[T any](in []T) []T {
	if in == nil {
		return nil
	}
	return append([]T(nil), in...)
}

func cloneMap[K comparable, V any](in map[K]V) map[K]V {
	if in == nil {
		return nil
	}
	out := make(map[K]V, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// cloneItem copies the mutable parts of a primitive item so plans never share
// metadata maps with the scan report they were built from.
func cloneItem(it primitives.Item) primitives.Item {
	it.Metadata = cloneMap(it.Metadata)
	return it
}

func clonePtr[T any](in *T) *T {
	if in == nil {
		return nil
	}
	v := *in
	return &v
}
