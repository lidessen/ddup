package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ErrClosed is returned by summary queries when the store handle is nil or
// has no open database.
var ErrClosed = errors.New("store: closed")

// successfulAuditStatusesSQL selects audit rows whose status represents a
// completed, non-dry-run operation. Status matching is case-insensitive;
// failed, error, skipped, partial, dry-run, and unknown statuses are excluded.
const successfulAuditStatusesSQL = `LOWER(status) IN ('ok', 'success', 'succeeded', 'completed')`

// cleanupSessionWindow is the maximum gap between unkeyed cleanup rows that
// still groups them into a single run. Engine runs normally finish within
// seconds; a one-minute window keeps separate manual cleanups distinct while
// tolerating per-entry timestamp jitter when metadata has no run_id.
const cleanupSessionWindow = time.Minute

// AuditSummary aggregates the append-only audit log without QueryAudit's
// DefaultLimit row cap.
//
// Both aggregation queries run inside a single read-only transaction, so the
// totals/timestamps and the cleanup run count always observe the same database
// snapshot even when RecordAudit appends concurrently.
//
// Only non-dry-run rows with a successful status (case-insensitive "ok",
// "success", "succeeded", or "completed") contribute. CleanedBytes sums
// bytes_reclaimed for successful cleanup rows; UpgradedCount counts successful
// upgrade rows; LastCleanupAt and LastUpgradeAt are the newest successful
// row timestamps (UTC, zero when none exist).
//
// CleanedRuns counts distinct successful cleanup runs:
//   - Rows whose metadata_json object contains a non-empty run_id (string or
//     JSON number) are grouped by that run_id.
//   - Rows without a usable run_id are clustered by timestamp: timestamps are
//     sorted ascending and consecutive rows within cleanupSessionWindow
//     belong to the same session; a larger gap starts a new session.
//
// Keyed and unkeyed rows are counted independently because an unkeyed row
// cannot be safely merged into a keyed run without guessing.
type AuditSummary struct {
	CleanedBytes  int64     `json:"cleaned_bytes"`
	UpgradedCount int64     `json:"upgraded_count"`
	CleanedRuns   int64     `json:"cleaned_runs"`
	LastCleanupAt time.Time `json:"last_cleanup_at"`
	LastUpgradeAt time.Time `json:"last_upgrade_at"`
}

// AuditSummary aggregates audit_log directly via SQL. It is nil-safe and
// safe to call on a closed store (returning an error wrapping ErrClosed for a
// nil handle and the driver's closed-database error after Close).
func (s *Store) AuditSummary(ctx context.Context) (AuditSummary, error) {
	if s == nil || s.db == nil {
		return AuditSummary{}, fmt.Errorf("store: audit summary: %w", ErrClosed)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// One read-only transaction pins a single WAL snapshot for both queries;
	// without it a concurrent append committed between them would let the
	// run count disagree with the totals.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return AuditSummary{}, fmt.Errorf("store: audit summary: begin read transaction: %w", err)
	}
	defer tx.Rollback()

	var summary AuditSummary
	var lastCleanup, lastUpgrade sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(CASE WHEN kind = 'cleanup' THEN bytes_reclaimed ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN kind = 'upgrade' THEN 1 ELSE 0 END), 0),
		MAX(CASE WHEN kind = 'cleanup' THEN created_at END),
		MAX(CASE WHEN kind = 'upgrade' THEN created_at END)
		FROM audit_log
		WHERE dry_run = 0 AND `+successfulAuditStatusesSQL,
	).Scan(&summary.CleanedBytes, &summary.UpgradedCount, &lastCleanup, &lastUpgrade)
	if err != nil {
		return AuditSummary{}, fmt.Errorf("store: audit summary: %w", err)
	}

	if lastCleanup.Valid && lastCleanup.String != "" {
		t, err := parseTime(lastCleanup.String)
		if err != nil {
			return AuditSummary{}, fmt.Errorf("store: parse last cleanup time: %w", err)
		}
		summary.LastCleanupAt = t.UTC()
	}
	if lastUpgrade.Valid && lastUpgrade.String != "" {
		t, err := parseTime(lastUpgrade.String)
		if err != nil {
			return AuditSummary{}, fmt.Errorf("store: parse last upgrade time: %w", err)
		}
		summary.LastUpgradeAt = t.UTC()
	}

	runs, err := cleanupRuns(ctx, tx)
	if err != nil {
		return AuditSummary{}, err
	}
	summary.CleanedRuns = runs
	return summary, nil
}

// cleanupRuns counts distinct successful cleanup runs inside the caller's
// read transaction so it shares the totals query's snapshot.
func cleanupRuns(ctx context.Context, tx *sql.Tx) (int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT metadata_json, created_at
		FROM audit_log
		WHERE kind = 'cleanup' AND dry_run = 0 AND `+successfulAuditStatusesSQL+`
		ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return 0, fmt.Errorf("store: query cleanup runs: %w", err)
	}
	defer rows.Close()

	runIDs := make(map[string]struct{})
	var unkeyed []time.Time
	for rows.Next() {
		var metadataJSON, created string
		if err := rows.Scan(&metadataJSON, &created); err != nil {
			return 0, fmt.Errorf("store: scan cleanup run row: %w", err)
		}
		ts, err := parseTime(created)
		if err != nil {
			return 0, fmt.Errorf("store: parse cleanup run created_at: %w", err)
		}
		if id := extractRunID(metadataJSON); id != "" {
			runIDs[id] = struct{}{}
			continue
		}
		unkeyed = append(unkeyed, ts.UTC())
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("store: iterate cleanup run rows: %w", err)
	}

	sort.Slice(unkeyed, func(i, j int) bool { return unkeyed[i].Before(unkeyed[j]) })
	runs := int64(len(runIDs))
	var prev time.Time
	open := false
	for _, ts := range unkeyed {
		if !open || ts.Sub(prev) > cleanupSessionWindow {
			runs++
			open = true
		}
		prev = ts
	}
	return runs, nil
}

// extractRunID returns a trimmed run_id from a metadata JSON object, accepting
// string or numeric values. Empty, null, non-scalar, and malformed metadata
// yield "" so callers fall back to timestamp clustering.
func extractRunID(metadataJSON string) string {
	dec := json.NewDecoder(strings.NewReader(metadataJSON))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return ""
	}
	switch v := obj["run_id"].(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return strings.TrimSpace(v.String())
	default:
		return ""
	}
}
