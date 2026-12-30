package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/store"
)

// abortedScanReason is recorded for entries that were never scanned because
// the scan was cancelled.
const abortedScanReason = "scan aborted: context canceled"

// Scan runs a strictly read-only scan of the selected Registry entries.
//
// It never acquires the mutating process lock and never mutates filesystem,
// Git, or external state. Unmatched entries (platform mismatch or unmet detect
// preconditions) are recorded as skipped with an explicit reason instead of
// failing the scan. Entry scan errors are recorded per entry.
//
// Output is deterministic: entries are sorted by ID regardless of completion
// order. When ctx is cancelled the partial report is returned together with
// the context error.
func (e *Engine) Scan(ctx context.Context, req ScanRequest) (*ScanReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("engine: scan: %w", err)
	}
	entries, err := e.selectEntries(req)
	if err != nil {
		return nil, err
	}
	osName := req.OS
	if osName == "" {
		osName = e.os
	}

	report := &ScanReport{
		Entries:   make([]EntryScan, len(entries)),
		OS:        osName,
		StartedAt: e.now(),
	}
	for i, entry := range entries {
		report.Entries[i] = EntryScan{
			Entry:      cloneEntry(entry),
			Status:     ScanStatusSkipped,
			SkipReason: abortedScanReason,
		}
	}

	emit := newProgressEmitter(req.OnProgress, PhaseScan, e.now, len(entries))
	emit.started()

	limit := e.concurrency(req.MaxConcurrency, e.cfg.Safety.MaxConcurrency)
	runErr := runBounded(ctx, limit, len(entries), func(ctx context.Context, i int) {
		report.Entries[i] = e.scanEntry(ctx, entries[i], osName, req, emit)
	})

	report.FinishedAt = e.now()
	for _, es := range report.Entries {
		if es.Status == ScanStatusScanned && es.Result != nil {
			report.TotalItems += len(es.Result.Items)
			report.TotalBytes += es.Result.TotalBytes
		}
	}

	message := ""
	if runErr != nil {
		message = "scan aborted: " + runErr.Error()
	}
	emit.completed(message)

	if runErr != nil {
		return report, fmt.Errorf("engine: scan: %w", runErr)
	}
	return report, nil
}

// selectEntries applies the request's selection filters and returns the
// matching entries sorted by ID. Platform filtering is not applied here:
// platform-mismatched entries are reported as skipped by Scan.
func (e *Engine) selectEntries(req ScanRequest) ([]registry.Entry, error) {
	if req.Kind != "" && req.Kind != registry.KindCleanup && req.Kind != registry.KindUpgrade {
		return nil, fmt.Errorf("%w: kind %q must be cleanup or upgrade", ErrInvalidFilter, req.Kind)
	}

	var wanted map[string]struct{}
	if len(req.EntryIDs) > 0 {
		wanted = make(map[string]struct{}, len(req.EntryIDs))
		for _, id := range req.EntryIDs {
			if _, ok := e.entryIndex[id]; !ok {
				return nil, fmt.Errorf("%w: %q", ErrUnknownEntry, id)
			}
			if _, ok := wanted[id]; ok {
				return nil, fmt.Errorf("%w: duplicate entry id %q", ErrInvalidFilter, id)
			}
			wanted[id] = struct{}{}
		}
	}
	categories := toSet(req.Categories)
	tags := toSet(req.Tags)

	out := make([]registry.Entry, 0, len(e.entries))
	for _, entry := range e.entries {
		if wanted != nil {
			if _, ok := wanted[entry.ID]; !ok {
				continue
			}
		}
		if !entry.EnabledByDefault && !req.IncludeDisabled {
			if wanted != nil {
				return nil, fmt.Errorf("%w: %q (set IncludeDisabled to scan it)", ErrEntryDisabled, entry.ID)
			}
			continue
		}
		if req.Kind != "" && entry.Kind != req.Kind {
			continue
		}
		if categories != nil {
			if _, ok := categories[entry.Category]; !ok {
				continue
			}
		}
		if tags != nil && !hasAnyTag(entry.Tags, tags) {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

func toSet(values []string) map[string]struct{} {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(values))
	for _, v := range values {
		out[v] = struct{}{}
	}
	return out
}

func hasAnyTag(entryTags []string, wanted map[string]struct{}) bool {
	for _, t := range entryTags {
		if _, ok := wanted[t]; ok {
			return true
		}
	}
	return false
}

// platformMatches reports whether the entry applies to osName. An entry
// without a platform list applies everywhere.
func platformMatches(platforms []string, osName string) bool {
	if len(platforms) == 0 {
		return true
	}
	for _, p := range platforms {
		if p == osName {
			return true
		}
	}
	return false
}

// scanEntry scans a single entry: platform filter, detect preconditions, scan
// cache, then the primitive. It always emits exactly one terminal progress
// event.
func (e *Engine) scanEntry(ctx context.Context, entry registry.Entry, osName string, req ScanRequest, emit *progressEmitter) EntryScan {
	out := EntryScan{Entry: cloneEntry(entry)}
	emit.entryStarted(entry)

	fail := func(err error) EntryScan {
		out.Status = ScanStatusFailed
		out.Error = err.Error()
		emit.entryFailed(entry, out.Error)
		return out
	}
	skip := func(reason string) EntryScan {
		out.Status = ScanStatusSkipped
		out.SkipReason = reason
		emit.entrySkipped(entry, reason)
		return out
	}

	if !platformMatches(entry.Platforms, osName) {
		return skip(fmt.Sprintf("platform mismatch: entry supports %s, current platform is %s",
			strings.Join(entry.Platforms, ", "), osName))
	}

	reason, ok, detectDiags, err := e.detect(ctx, entry)
	out.Diagnostics = append(out.Diagnostics, detectDiags...)
	if err != nil {
		return fail(err)
	}
	if !ok {
		return skip(reason)
	}
	if len(req.EntryIDs) == 0 {
		if managedReason := e.managedUpgradeSkipReason(entry); managedReason != "" {
			return skip(managedReason)
		}
	}

	key := e.scanCacheKey(entry, osName)
	useCache := e.store != nil && req.UseCache
	if useCache && !req.BypassCache {
		cached, diags := e.readScanCache(ctx, key, entry.ID)
		out.Diagnostics = append(out.Diagnostics, diags...)
		if cached != nil {
			out.Status = ScanStatusScanned
			out.Cached = true
			out.Result = cached
			emit.entryCompleted(entry, cached.TotalBytes, true, "served from scan cache")
			return out
		}
	}

	prim, err := e.primitives.Get(entry.Primitive.Type)
	if err != nil {
		return fail(err)
	}
	// Snapshot the cache generation and the scan start time before scanning:
	// if a mutating execution touches this entry while the scan is in flight,
	// the result is stale and must not be cached.
	gen := e.generation(key)
	scanStartedAt := e.now().UTC()
	res, err := prim.Scan(ctx, entry)
	if err != nil {
		return fail(err)
	}
	if res == nil {
		return fail(fmt.Errorf("engine: entry %q: primitive %q returned no scan result", entry.ID, entry.Primitive.Type))
	}
	if res.EntryID == "" {
		res.EntryID = entry.ID
	}
	out.Result = res
	if res.Skipped {
		out.Status = ScanStatusSkipped
		out.SkipReason = res.SkipReason
		emit.entrySkipped(entry, res.SkipReason)
		return out
	}
	out.Status = ScanStatusScanned

	if useCache {
		if diag := e.writeScanCache(ctx, key, gen, scanStartedAt, res, req.CacheTTL); diag != nil {
			out.Diagnostics = append(out.Diagnostics, *diag)
		}
	}
	emit.entryCompleted(entry, res.TotalBytes, false, "")
	return out
}

// detect evaluates an entry's non-destructive detect preconditions.
//
// Every non-empty detect list must be satisfied, and categories combine with
// AND. Within a list, binaries and environment variables must all be present
// (they are requirements), while paths and application bundles need at least
// one match (they are alternative locations or targets).
//
// The returned diagnostics carry non-fatal discovery observations (for
// example unreadable application folders) so they are never silently dropped.
func (e *Engine) detect(ctx context.Context, entry registry.Entry) (reason string, ok bool, diags []primitives.Diagnostic, err error) {
	d := entry.Detect

	for _, bin := range d.Binaries {
		if _, lookErr := e.lookPath(bin); lookErr != nil {
			return fmt.Sprintf("required binary %q not found", bin), false, nil, nil
		}
	}

	if len(d.Paths) > 0 {
		found := false
		var problems []string
		for _, raw := range d.Paths {
			expanded, expandErr := e.guard.Expand(raw)
			if expandErr != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", raw, expandErr))
				continue
			}
			_, statErr := os.Stat(expanded)
			switch {
			case statErr == nil:
				found = true
			case errors.Is(statErr, os.ErrNotExist):
				// Not present; try the next alternative.
			default:
				// The path cannot be proven absent (e.g. permission denied):
				// treat it as present and let the scan surface diagnostics.
				found = true
			}
		}
		if !found {
			if len(problems) > 0 {
				return fmt.Sprintf("none of the required paths exist (%s)", strings.Join(problems, "; ")), false, nil, nil
			}
			return fmt.Sprintf("none of the required paths exist: %s", strings.Join(d.Paths, ", ")), false, nil, nil
		}
	}

	if len(d.Bundles) > 0 {
		found, bundleDiags, bundleErr := e.detectBundles(ctx, entry)
		if bundleErr != nil {
			if ctx.Err() != nil {
				return "", false, bundleDiags, ctx.Err()
			}
			return fmt.Sprintf("application bundle discovery failed: %v", bundleErr), false, bundleDiags, nil
		}
		if !found {
			reason := fmt.Sprintf("none of the required application bundles are installed: %s",
				strings.Join(d.Bundles, ", "))
			if len(bundleDiags) > 0 {
				reason += " (" + bundleDiags[0].Message + ")"
			}
			return reason, false, bundleDiags, nil
		}
		diags = append(diags, bundleDiags...)
	}

	for _, name := range d.Env {
		value, present := e.lookupEnv(name)
		if !present || value == "" {
			return fmt.Sprintf("required environment variable %q is not set", name), false, diags, nil
		}
	}

	return "", true, diags, nil
}

// managedUpgradeSkipReason reports when a standalone semver-probed CLI upgrade
// entry (e.g. claude-cli or codex-cli) targets a binary already owned by
// Homebrew or mise, avoiding redundant or conflicting upgrades when scanning
// all upgrade entries. Explicit --id selections bypass this check.
func (e *Engine) managedUpgradeSkipReason(entry registry.Entry) string {
	if entry.Kind != registry.KindUpgrade || entry.Primitive.Type != registry.PrimitiveCmd ||
		entry.Primitive.Cmd == nil || entry.Primitive.Cmd.Probe == nil ||
		entry.Primitive.Cmd.Probe.Parser != "semver" {
		return ""
	}
	cmdName := strings.TrimSpace(entry.Primitive.Cmd.Probe.Command)
	if cmdName == "" {
		return ""
	}
	binPath, err := e.lookPath(cmdName)
	if err != nil || binPath == "" {
		return ""
	}
	candidates := []string{filepath.ToSlash(binPath)}
	if resolved, rerr := filepath.EvalSymlinks(binPath); rerr == nil && resolved != "" {
		candidates = append(candidates, filepath.ToSlash(resolved))
	}
	for _, p := range candidates {
		if strings.Contains(p, "/Caskroom/") || strings.Contains(p, "/Cellar/") {
			return fmt.Sprintf("binary %q is managed by Homebrew; upgrade via brew-casks or brew-formulae", cmdName)
		}
		if strings.Contains(p, "/mise/shims/") || strings.Contains(p, "/mise/installs/") {
			return fmt.Sprintf("binary %q is managed by mise; upgrade via mise-tools", cmdName)
		}
	}
	return ""
}

// detectBundles reports whether at least one of the entry's detect bundles is
// installed. Discovery reuses the read-only app.bundle primitive so bundle
// identifier matching (including binary plists) has exactly one implementation.
func (e *Engine) detectBundles(ctx context.Context, entry registry.Entry) (bool, []primitives.Diagnostic, error) {
	var scanPaths []string
	if entry.Primitive.AppBundle != nil {
		scanPaths = entry.Primitive.AppBundle.ScanPaths
	}
	ids, diags, err := e.primitives.DiscoverBundleIDs(ctx, scanPaths, entry.Detect.Bundles)
	if err != nil {
		return false, diags, err
	}
	return len(ids) > 0, diags, nil
}

// scanCacheKey derives a stable cache key for one entry on one platform.
//
// The key covers the scan-relevant parts of the descriptor (primitive spec,
// detect spec, kind, platform list, FDA flag), the platform, the home
// directory, and the guard's protection roots, so cross-configuration or
// cross-platform data is never served.
func (e *Engine) scanCacheKey(entry registry.Entry, osName string) string {
	fingerprint := struct {
		Schema  int             `json:"schema"`
		Entry   scanFingerprint `json:"entry"`
		OS      string          `json:"os"`
		Home    string          `json:"home"`
		Exact   []string        `json:"guard_exact"`
		Subtree []string        `json:"guard_subtree"`
	}{
		Schema: 1,
		Entry: scanFingerprint{
			ID:          entry.ID,
			Kind:        entry.Kind,
			Risk:        entry.Risk,
			Platforms:   entry.Platforms,
			RequiresFDA: entry.RequiresFDA,
			Detect:      entry.Detect,
			Primitive:   entry.Primitive,
		},
		OS:      osName,
		Home:    e.homeDir,
		Exact:   e.guard.ExactProtectedRoots(),
		Subtree: e.guard.SubtreeProtectedRoots(),
	}
	data, err := json.Marshal(fingerprint)
	if err != nil {
		// json.Marshal cannot fail for these types; fall back to a stable
		// textual rendering rather than silently sharing a key.
		data = []byte(fmt.Sprintf("%#v", fingerprint))
	}
	sum := sha256.Sum256(data)
	return "engine.scan:v1:" + entry.ID + ":" + hex.EncodeToString(sum[:16])
}

type scanFingerprint struct {
	ID          string                 `json:"id"`
	Kind        registry.Kind          `json:"kind"`
	Risk        registry.Risk          `json:"risk"`
	Platforms   []string               `json:"platforms"`
	RequiresFDA bool                   `json:"requires_fda"`
	Detect      registry.DetectSpec    `json:"detect"`
	Primitive   registry.PrimitiveSpec `json:"primitive"`
}

// readScanCache returns a cached scan result, or nil when the cache misses,
// is expired, was invalidated by a marker, or holds an unusable payload. Read
// failures are reported as engine diagnostics and never fail the scan.
func (e *Engine) readScanCache(ctx context.Context, key, entryID string) (*primitives.ScanResult, []primitives.Diagnostic) {
	entry, err := e.store.GetScanCacheIfFresh(ctx, key, invalidationKey(key))
	if err != nil {
		if errors.Is(err, store.ErrCacheMiss) || errors.Is(err, store.ErrCacheExpired) {
			return nil, nil
		}
		return nil, []primitives.Diagnostic{{
			Level:   primitives.LevelWarn,
			Code:    CodeScanCacheReadFailed,
			Message: err.Error(),
			Target:  entryID,
		}}
	}
	var res primitives.ScanResult
	if err := json.Unmarshal(entry.Payload, &res); err != nil || res.EntryID != entryID {
		return nil, []primitives.Diagnostic{{
			Level:   primitives.LevelWarn,
			Code:    CodeScanCacheReadFailed,
			Message: fmt.Sprintf("discarding unusable scan cache payload for %q", entryID),
			Target:  entryID,
		}}
	}
	return &res, nil
}

// writeScanCache stores a fresh scan result, but only while neither this
// engine's generation nor the shared store's invalidation marker says the
// snapshot is stale. A mutating execution bumps the generation and atomically
// deletes the payload plus records a marker before it runs and again when it
// finishes, and the store checks the marker and writes the payload in one
// transaction, so an in-flight scan (in this engine or in another engine
// sharing only the store) can never repopulate the cache with pre-cleanup
// state. Write failures are reported as engine diagnostics and never fail the
// scan.
func (e *Engine) writeScanCache(ctx context.Context, key string, gen uint64, scanStartedAt time.Time, res *primitives.ScanResult, ttl time.Duration) *primitives.Diagnostic {
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	payload, err := json.Marshal(res)
	if err != nil {
		return &primitives.Diagnostic{
			Level:   primitives.LevelWarn,
			Code:    CodeScanCacheWriteFailed,
			Message: err.Error(),
			Target:  res.EntryID,
		}
	}
	e.genMu.Lock()
	defer e.genMu.Unlock()
	if e.gens[key] != gen {
		// The snapshot is stale: a mutating execution invalidated this key
		// while the scan was running.
		return nil
	}
	if _, err := e.store.PutScanCacheIfFresh(ctx, key, payload, ttl, invalidationKey(key), scanStartedAt); err != nil {
		return &primitives.Diagnostic{
			Level:   primitives.LevelWarn,
			Code:    CodeScanCacheWriteFailed,
			Message: err.Error(),
			Target:  res.EntryID,
		}
	}
	return nil
}
