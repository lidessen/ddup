package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
	"github.com/lidessen/ddup/internal/store"
)

// LockHeldError reports that another DDUP run holds the mutating state lock.
// It always wraps store.ErrLockHeld so callers can use errors.Is.
type LockHeldError struct {
	// Path is the lock file that could not be acquired.
	Path string
	// Owner is the metadata read from the lock file, when readable.
	Owner store.LockMetadata
	// OwnerKnown reports whether Owner was read successfully.
	OwnerKnown bool
}

func (e *LockHeldError) Error() string {
	if e.OwnerKnown {
		return fmt.Sprintf("engine: state lock %q is held by another ddup run (pid %d, acquired %s): %v",
			e.Path, e.Owner.PID, e.Owner.AcquiredAt.Format("2006-01-02T15:04:05Z07:00"), store.ErrLockHeld)
	}
	return fmt.Sprintf("engine: state lock %q is held by another ddup run: %v", e.Path, store.ErrLockHeld)
}

// Unwrap exposes store.ErrLockHeld.
func (e *LockHeldError) Unwrap() error { return store.ErrLockHeld }

func newLockHeldError(path string) *LockHeldError {
	err := &LockHeldError{Path: path}
	if meta, readErr := store.ReadLockMetadata(path); readErr == nil {
		err.Owner = meta
		err.OwnerKnown = meta.PID != 0
	}
	return err
}

// problemCollector gathers persistence problems from concurrent workers.
type problemCollector struct {
	mu       sync.Mutex
	problems []Problem
}

func (p *problemCollector) add(problem Problem) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.problems = append(p.problems, problem)
}

func (p *problemCollector) list() []Problem {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Problem(nil), p.problems...)
}

// auditWriter serializes audit-log writes and remembers the first failure so
// the run can stop instead of mutating further state without an audit trail.
type auditWriter struct {
	store   stateStore
	mu      sync.Mutex
	count   int
	err     error
	onError func(error)
}

func (a *auditWriter) record(ctx context.Context, rec store.AuditRecord) {
	if a == nil || a.store == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return
	}
	if _, err := a.store.RecordAudit(ctx, rec); err != nil {
		a.setFailure(err)
		return
	}
	a.count++
}

// fail records a failure that happened before the audit row could be built.
func (a *auditWriter) fail(err error) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setFailure(err)
}

// setFailure stores the first failure and notifies the run. The caller must
// hold a.mu.
func (a *auditWriter) setFailure(err error) {
	if a.err != nil {
		return
	}
	a.err = err
	if a.onError != nil {
		a.onError(err)
	}
}

func (a *auditWriter) failure() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}

func (a *auditWriter) records() int {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.count
}

// executeRun is the shared state of one Execute call.
type executeRun struct {
	engine   *Engine
	dryRun   bool
	req      ExecuteRequest
	confirm  confirmation
	emit     *progressEmitter
	audit    *auditWriter
	problems *problemCollector
	osName   string
	// parentCtx is the caller's context. Persistence never uses it directly:
	// each persistence step gets its own bounded, detached context created at
	// the moment it runs, so cancellation cannot drop an audit trail and a
	// long execution cannot eat into the persistence deadline.
	parentCtx context.Context
}

// persist runs fn with a fresh bounded context detached from the run context.
func (r *executeRun) persist(fn func(context.Context)) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.parentCtx), r.engine.auditTimeout)
	defer cancel()
	fn(ctx)
}

// Execute runs a plan.
//
// Dry-run guarantee: when req.DryRun or plan.DryRun is set, Execute never
// mutates user state, never acquires the mutating process lock, and forces
// primitives.ExecuteOptions.DryRun. Progress events and audit records (with
// DryRun: true) are still produced.
//
// Defense in depth: the plan is never trusted. Entry descriptors are looked up
// in the engine's own resolved Registry by ID, safety policy and confirmation
// are re-evaluated, and items that were blocked during scan stay blocked
// unless req.Force is set.
//
// Mutating runs hold an exclusive, non-blocking flock on the engine's lock
// path for the whole run and fail fast with *LockHeldError on contention.
//
// Item and entry failures are reported as data (report entries, item results,
// audit records). The returned error is reserved for unusable input, lock
// contention, cancellation, and persistence failures.
func (e *Engine) Execute(ctx context.Context, plan *Plan, req ExecuteRequest) (report *ExecuteReport, err error) {
	if plan == nil {
		return nil, ErrNilPlan
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("engine: execute: %w", ctxErr)
	}

	planned, entries, err := e.resolvePlan(plan)
	if err != nil {
		return nil, err
	}

	dryRun := req.DryRun || plan.DryRun
	osName := plan.OS
	if osName == "" {
		osName = e.os
	}

	report = &ExecuteReport{
		DryRun:    dryRun,
		Entries:   make([]EntryExecution, len(planned)),
		StartedAt: e.now(),
	}
	for i, pe := range planned {
		report.Entries[i] = EntryExecution{
			EntryID:   pe.Entry.ID,
			EntryName: pe.Entry.Name,
			Status:    ExecStatusAborted,
		}
	}

	problems := &problemCollector{}
	var lock *store.ProcessLock
	if !dryRun {
		acquired, lockErr := store.TryAcquireProcessLock(e.lockPath)
		if lockErr != nil {
			if errors.Is(lockErr, store.ErrLockHeld) {
				return nil, newLockHeldError(e.lockPath)
			}
			return nil, fmt.Errorf("engine: acquire state lock %q: %w", e.lockPath, lockErr)
		}
		lock = acquired
		defer func() {
			if releaseErr := lock.Release(); releaseErr != nil {
				problems.add(Problem{Stage: StageLockRelease, Err: releaseErr})
				err = errors.Join(err, fmt.Errorf("engine: release state lock %q: %w", e.lockPath, releaseErr))
			}
		}()
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	audit := &auditWriter{store: e.store}
	audit.onError = func(auditErr error) {
		problems.add(Problem{Stage: StageAudit, Err: auditErr})
		cancel()
	}

	run := &executeRun{
		engine:    e,
		dryRun:    dryRun,
		req:       req,
		confirm:   newConfirmation(req.ConfirmDestructive, req.ConfirmCaution, req.ConfirmedEntryIDs, req.RequireCautionConfirmation),
		emit:      newProgressEmitter(req.OnProgress, PhaseExecute, e.now, len(planned)),
		audit:     audit,
		problems:  problems,
		osName:    osName,
		parentCtx: ctx,
	}
	run.emit.started()

	def := 1
	if dryRun {
		def = e.cfg.Safety.MaxConcurrency
	}
	limit := e.concurrency(req.MaxConcurrency, def)
	runBounded(runCtx, limit, len(planned), func(ctx context.Context, i int) {
		report.Entries[i] = run.entry(ctx, planned[i], entries[i])
	})

	report.FinishedAt = e.now()
	report.AuditRecords = audit.records()
	report.Problems = problems.list()
	for _, ex := range report.Entries {
		report.BytesReclaimed += ex.BytesReclaimed
	}

	auditErr := audit.failure()
	message := ""
	switch {
	case auditErr != nil:
		message = "execution stopped after an audit failure"
	case ctx.Err() != nil:
		message = "execution stopped: " + ctx.Err().Error()
	}
	abortReason := message
	if abortReason == "" {
		abortReason = "execution stopped before this entry started"
	}
	for i := range report.Entries {
		if report.Entries[i].Status == ExecStatusAborted {
			report.Entries[i].Reason = abortReason
		}
	}
	run.emit.completed(message)

	switch {
	case ctx.Err() != nil:
		err = fmt.Errorf("engine: execute: %w", ctx.Err())
		if auditErr != nil {
			err = errors.Join(err, fmt.Errorf("engine: audit log write failed: %w", auditErr))
		}
	case auditErr != nil:
		err = fmt.Errorf("engine: audit log write failed: %w", auditErr)
	}
	if err == nil {
		for _, p := range report.Problems {
			err = errors.Join(err, fmt.Errorf("engine: %s: %w", p.Stage, p.Err))
		}
	}
	return report, err
}

// resolvePlan validates the plan against the engine's own Registry and
// returns the planned entries sorted by ID together with the authoritative
// descriptors. Duplicate or unknown entry IDs fail before any work starts.
func (e *Engine) resolvePlan(plan *Plan) ([]PlannedEntry, []registry.Entry, error) {
	planned := make([]PlannedEntry, 0, len(plan.Entries))
	planned = append(planned, plan.Entries...)
	sort.SliceStable(planned, func(i, j int) bool { return planned[i].Entry.ID < planned[j].Entry.ID })

	entries := make([]registry.Entry, len(planned))
	seen := make(map[string]struct{}, len(planned))
	for i, pe := range planned {
		id := pe.Entry.ID
		if _, dup := seen[id]; dup {
			return nil, nil, fmt.Errorf("%w: entry %q appears more than once", ErrInvalidPlan, id)
		}
		seen[id] = struct{}{}
		entry, ok := e.entryByID(id)
		if !ok {
			return nil, nil, fmt.Errorf("%w: plan references %q", ErrUnknownEntry, id)
		}
		entries[i] = entry
	}
	return planned, entries, nil
}

// entry executes one planned entry.
func (r *executeRun) entry(ctx context.Context, pe PlannedEntry, entry registry.Entry) EntryExecution {
	e := r.engine
	out := EntryExecution{EntryID: entry.ID, EntryName: entry.Name}
	r.emit.entryStarted(entry)

	var selectedPlanned []PlannedItem
	var executable []primitives.Item
	var blocked []PlannedItem
	selectedIDs := make(map[string]bool)
	for _, pi := range pe.Items {
		if !pi.Selected {
			continue
		}
		selectedPlanned = append(selectedPlanned, pi)
		// The plan's own Blocked flag is a preview that also reflects the
		// entry-level policy block, which is re-evaluated below. Only the scan
		// item's blocked state is authoritative here, so tampering with the
		// plan cannot unblock a dirty worktree.
		if pi.Item.Blocked && !r.req.Force {
			blocked = append(blocked, pi)
			continue
		}
		executable = append(executable, pi.Item)
		selectedIDs[pi.Item.ID] = true
		if pi.Item.Bytes > 0 {
			out.EstimatedBytes += pi.Item.Bytes
		}
	}
	if len(selectedPlanned) == 0 {
		out.Status = ExecStatusSkipped
		out.Reason = "no selected items"
		r.emit.entrySkipped(entry, out.Reason)
		return out
	}

	risk, err := entry.Risk.ToSafetyRisk()
	if err != nil {
		return r.failEntry(entry, out, e.policy.DeletionMode(), err)
	}
	decision, err := e.policy.Evaluate(risk)
	if err != nil {
		return r.failEntry(entry, out, e.policy.DeletionMode(), err)
	}
	mode := decision.DeletionMode

	allowed, _, _, reason := e.gate(entry.ID, decision, r.confirm)
	if !allowed {
		out.Status = ExecStatusBlocked
		out.Reason = reason
		r.persist(func(pctx context.Context) {
			for _, pi := range selectedPlanned {
				r.recordItem(pctx, entry, mode, pi.Item, "", primitives.StatusBlocked, reason, 0, "", "")
			}
		})
		r.emit.entrySkipped(entry, reason)
		return out
	}

	if len(blocked) > 0 {
		r.persist(func(pctx context.Context) {
			for _, pi := range blocked {
				itemReason := pi.BlockReason
				if itemReason == "" {
					itemReason = blockReasonFor(pi.Item)
				}
				r.recordItem(pctx, entry, mode, pi.Item, "", primitives.StatusBlocked, itemReason, 0, "", "")
			}
		})
	}
	if len(executable) == 0 {
		out.Status = ExecStatusSkipped
		out.Reason = "all selected items are blocked"
		r.emit.entrySkipped(entry, out.Reason)
		return out
	}

	prim, err := e.primitives.Get(entry.Primitive.Type)
	if err != nil {
		return r.failEntry(entry, out, mode, err)
	}

	opts := primitives.ExecuteOptions{
		DryRun:          r.dryRun,
		DeletionMode:    mode,
		Force:           r.req.Force,
		SelectedItemIDs: selectedIDs,
	}
	// From here on the entry may mutate state: every scan snapshot taken so
	// far for this cache key is stale and must not be written back. The
	// payload is dropped and a pending mutation marker recorded atomically in
	// the shared store, so engines that do not share this process's
	// generation map refuse to serve or cache data until this run completes
	// (or until its marker is superseded after a crash).
	if !r.dryRun && e.store != nil {
		r.persist(func(pctx context.Context) {
			if err := e.markScanCachePending(pctx, e.scanCacheKey(entry, r.osName)); err != nil {
				r.problems.add(Problem{Stage: StageCacheInvalidation, EntryID: entry.ID, Err: err})
			}
		})
	}
	res, execErr := prim.Execute(ctx, entry, executable, opts)

	// A primitive may return a partial result together with an error (for
	// example cancellation after the first item already mutated disk). Every
	// completed item is audited and the cache is invalidated regardless.
	//
	// Audit persistence and cache invalidation each get their own fresh,
	// bounded, detached context created after execution returned, so a long
	// execution cannot consume either deadline and slow audit writes cannot
	// exhaust the invalidation deadline.
	r.persist(func(pctx context.Context) {
		if res != nil {
			out.Results = res.Results
			out.BytesReclaimed = res.BytesReclaimed
			out.Diagnostics = res.Diagnostics
			for _, itemResult := range res.Results {
				r.recordResult(pctx, entry, mode, itemResult)
			}
		}
		switch {
		case execErr != nil && len(out.Results) == 0:
			r.recordItem(pctx, entry, mode, primitives.Item{ID: entry.ID, Title: entry.Name},
				intendedAction(entry, primitives.Item{}, mode), primitives.StatusFailed, execErr.Error(), 0, "", "")
		case execErr == nil && len(out.Results) == 0:
			status := primitives.StatusOK
			if r.dryRun {
				status = primitives.StatusDryRun
			}
			r.recordItem(pctx, entry, mode, primitives.Item{ID: entry.ID, Title: entry.Name},
				intendedAction(entry, primitives.Item{}, mode), status, "", 0, "", "")
		}
	})
	r.persist(func(pctx context.Context) {
		r.invalidateCache(pctx, entry)
	})

	if execErr != nil {
		out.Status = ExecStatusFailed
		out.Error = execErr.Error()
		r.emit.entryFailed(entry, out.Error)
		return out
	}
	if r.dryRun {
		out.Status = ExecStatusDryRun
		r.emit.entryCompleted(entry, out.EstimatedBytes, false, "dry run")
		return out
	}
	out.Status = ExecStatusExecuted
	r.emit.entryCompleted(entry, out.BytesReclaimed, false, "")
	return out
}

// failEntry records an entry that could not be executed at all.
func (r *executeRun) failEntry(entry registry.Entry, out EntryExecution, mode safety.DeletionMode, err error) EntryExecution {
	out.Status = ExecStatusFailed
	out.Error = err.Error()
	r.persist(func(pctx context.Context) {
		r.recordItem(pctx, entry, mode, primitives.Item{ID: entry.ID, Title: entry.Name},
			intendedAction(entry, primitives.Item{}, mode), primitives.StatusFailed, out.Error, 0, "", "")
	})
	r.emit.entryFailed(entry, out.Error)
	return out
}

// invalidateCache drops the entry's scan cache after a mutating execution so
// later scans never serve pre-cleanup state, and records the invalidation in
// the shared store. It runs with the caller's bounded, non-canceled context so
// cancellation cannot leave stale state behind.
func (r *executeRun) invalidateCache(ctx context.Context, entry registry.Entry) {
	e := r.engine
	if r.dryRun || e.store == nil {
		return
	}
	key := e.scanCacheKey(entry, r.osName)
	if err := e.invalidateScanCache(ctx, key); err != nil {
		r.problems.add(Problem{Stage: StageCacheInvalidation, EntryID: entry.ID, Err: err})
	}
}

func (r *executeRun) recordResult(ctx context.Context, entry registry.Entry, mode safety.DeletionMode, res primitives.ItemResult) {
	action := res.Action
	if action == "" {
		action = intendedAction(entry, res.Item, mode)
	}
	bytes := res.BytesReclaimed
	if bytes < 0 {
		bytes = 0
	}
	r.recordItem(ctx, entry, mode, res.Item, action, res.Status, res.Error, bytes, res.TrashPath, res.Output)
}

// recordItem appends one audit row with the caller's bounded, non-canceled
// context: a mutation that already happened must be recorded even when the run
// itself was cancelled.
func (r *executeRun) recordItem(ctx context.Context, entry registry.Entry, mode safety.DeletionMode, item primitives.Item, action, status, errMsg string, bytes int64, trashPath, output string) {
	target := item.Target
	if target == "" {
		target = item.ID
	}
	if action == "" {
		action = intendedAction(entry, item, mode)
	}
	metadata, err := auditMetadata(item, trashPath, output)
	if err != nil {
		r.problems.add(Problem{Stage: StageAudit, EntryID: entry.ID, Err: err})
		r.audit.fail(err)
		return
	}
	r.audit.record(ctx, store.AuditRecord{
		EntryID:        entry.ID,
		Kind:           string(entry.Kind),
		Action:         action,
		Risk:           string(entry.Risk),
		Target:         target,
		BytesReclaimed: bytes,
		Status:         status,
		DryRun:         r.dryRun,
		Error:          errMsg,
		MetadataJSON:   metadata,
	})
}

// auditMetadata renders the audit metadata document for one item result.
func auditMetadata(item primitives.Item, trashPath, output string) (string, error) {
	meta := map[string]any{}
	if len(item.Metadata) > 0 {
		meta["item"] = item.Metadata
	}
	if trashPath != "" {
		meta["trash_path"] = trashPath
	}
	if output != "" {
		meta["output"] = output
	}
	if item.CurrentVersion != "" {
		meta["current_version"] = item.CurrentVersion
	}
	if item.LatestVersion != "" {
		meta["latest_version"] = item.LatestVersion
	}
	if len(meta) == 0 {
		return "{}", nil
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return "", fmt.Errorf("encode audit metadata for %q: %w", item.ID, err)
	}
	return string(data), nil
}

// intendedAction names the action an item would receive. Filesystem deletions
// always follow the policy's deletion mode, never the descriptor's fs.action.
func intendedAction(entry registry.Entry, item primitives.Item, mode safety.DeletionMode) string {
	switch entry.Primitive.Type {
	case registry.PrimitiveFS:
		if mode == safety.DeletionPermanent {
			return primitives.ActionRemove
		}
		return primitives.ActionTrash
	case registry.PrimitiveGitWorktree:
		if entry.Primitive.GitWorktree != nil {
			switch entry.Primitive.GitWorktree.Command {
			case "prune":
				return primitives.ActionWorktreePrune
			case "remove":
				return primitives.ActionWorktreeRemove
			case "remove-and-prune":
				return primitives.ActionWorktreeRemoveAndPrune
			}
		}
	case registry.PrimitiveCmd:
		return primitives.ActionRun
	case registry.PrimitiveAppBundle, registry.PrimitiveHTTPRelease:
		if action := item.Metadata["action"]; action != "" {
			return action
		}
		return primitives.ActionUpgrade
	}
	if action := item.Metadata["action"]; action != "" {
		return action
	}
	return string(entry.Primitive.Type)
}
