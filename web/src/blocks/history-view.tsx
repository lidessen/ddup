import { mapSignal } from "meowjsx/signal";
import {
  formatBytes,
  formatTimestamp,
  latestActivityTimestamp,
  type HistoryKindFilter,
  type HistoryStatusFilter,
} from "../format";
import {
  filteredHistoryRecords,
  historyError,
  historyFilters,
  historyLoading,
  historyResponse,
  loadHistory,
  resetHistoryFilters,
  setHistoryFilter,
} from "../history-store";
import type { AuditRecord } from "../types";
import { Icon } from "./icons";
import { RiskBadge, StatusBadge } from "./shared";

function HistorySummary() {
  return mapSignal(historyResponse, response => {
    const summary = response?.summary;
    const lastActivity = summary ? latestActivityTimestamp(summary) : "";
    return (
      <dl class="history-kpis" aria-label="History summary">
        <div class="kpi-card">
          <dt>Total Reclaimed</dt>
          <dd class="mono">{summary ? formatBytes(summary.cleaned_bytes) : "—"}</dd>
        </div>
        <div class="kpi-card">
          <dt>Total Upgraded</dt>
          <dd class="mono">{summary ? String(summary.upgraded_count) : "—"}</dd>
        </div>
        <div class="kpi-card">
          <dt>Cleanup Runs</dt>
          <dd class="mono">{summary ? String(summary.cleaned_runs) : "—"}</dd>
        </div>
        <div class="kpi-card">
          <dt>Last Activity</dt>
          <dd class="mono">{summary ? formatTimestamp(lastActivity, "Never") : "Never"}</dd>
        </div>
      </dl>
    );
  });
}

function HistoryFilters() {
  return (
    <div class="toolbar history-filters" role="group" aria-label="History filters">
      <label class="field-inline">
        <span>Kind</span>
        <select
          id="history-kind-filter"
          aria-label="Filter by kind"
          value={mapSignal(historyFilters, filters => filters.kind)}
          onChange={(event: Event) =>
            setHistoryFilter({ kind: (event.target as HTMLSelectElement).value as HistoryKindFilter })
          }
        >
          <option value="all">All kinds</option>
          <option value="cleanup">Cleanup</option>
          <option value="upgrade">Upgrade</option>
        </select>
      </label>
      <label class="field-inline">
        <span>Status</span>
        <select
          id="history-status-filter"
          aria-label="Filter by status"
          value={mapSignal(historyFilters, filters => filters.status)}
          onChange={(event: Event) =>
            setHistoryFilter({ status: (event.target as HTMLSelectElement).value as HistoryStatusFilter })
          }
        >
          <option value="all">All statuses</option>
          <option value="ok">OK</option>
          <option value="failed">Failed</option>
          <option value="blocked">Blocked</option>
          <option value="dry_run">Dry run</option>
        </select>
      </label>
      <div class="search-box">
        <Icon name="search" />
        <input
          type="search"
          id="history-search"
          aria-label="Search audit log"
          placeholder="Search entry, target, action, error…"
          value={mapSignal(historyFilters, filters => filters.search)}
          onInput={(event: Event) => setHistoryFilter({ search: (event.target as HTMLInputElement).value })}
        />
      </div>
      <button type="button" class="btn btn-quiet" onClick={() => resetHistoryFilters()}>
        Clear filters
      </button>
    </div>
  );
}

function statusForRecord(record: AuditRecord): string {
  if (record.dry_run && record.status !== "dry_run") return "dry_run";
  return record.status;
}

function AuditTable() {
  return mapSignal(filteredHistoryRecords, records => {
    if (records.length === 0) {
      return (
        <section class="panel empty-panel" role="status">
          <div class="empty-title">No audit records match the current filters</div>
          <p class="muted">Completed, failed, blocked, and dry-run operations are recorded here.</p>
          <button type="button" class="btn btn-quiet" onClick={() => resetHistoryFilters()}>
            Clear filters
          </button>
        </section>
      );
    }
    return (
      <div class="panel table-panel">
        <div class="table-scroll">
          <table class="data-table audit-table">
            <thead>
              <tr>
                <th>Time</th>
                <th>Kind</th>
                <th>Entry</th>
                <th>Action</th>
                <th>Target</th>
                <th>Risk</th>
                <th>Status</th>
                <th class="num-col">Reclaimed</th>
                <th>Error</th>
              </tr>
            </thead>
            <tbody>
              {records.map(record => (
                <tr data-testid="audit-row" data-record={record.id}>
                  <td class="mono timestamp-col">{formatTimestamp(record.created_at, "—")}</td>
                  <td>
                    <span class="badge badge-neutral">{record.kind}</span>
                  </td>
                  <td class="mono entry-id-col">{record.entry_id}</td>
                  <td>{record.action || "—"}</td>
                  <td class="mono target-col" title={record.target}>
                    {record.target || "—"}
                  </td>
                  <td>
                    <RiskBadge risk={record.risk} />
                  </td>
                  <td>
                    <StatusBadge status={statusForRecord(record)} />
                  </td>
                  <td class="mono num-col">{formatBytes(record.bytes_reclaimed)}</td>
                  <td class="error-col" title={record.error}>
                    {record.error ? record.error : <span class="muted">—</span>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    );
  });
}

export function HistoryView() {
  return (
    <section class="view view-history" aria-label="History">
      <header class="view-head">
        <div>
          <p class="eyebrow">Workbench</p>
          <h1 class="view-title-large">History</h1>
          <p class="view-sub">Every cleanup, upgrade, dry run, and blocked action from the local audit log.</p>
        </div>
        <div class="view-actions">
          <button
            type="button"
            class="btn btn-quiet"
            id="history-refresh"
            disabled={mapSignal(historyLoading, loading => loading)}
            onClick={() => void loadHistory()}
          >
            <Icon name="refresh" />
            {mapSignal(historyLoading, loading => (loading ? "Loading…" : "Refresh"))}
          </button>
        </div>
      </header>
      <HistorySummary />
      <HistoryFilters />
      <div class="history-count muted">
        {mapSignal(filteredHistoryRecords, records => (
          <>
            Showing <span class="mono">{records.length}</span>{" "}
            {mapSignal(historyResponse, response =>
              response ? (
                <>
                  of <span class="mono">{response.records.length}</span> loaded records
                </>
              ) : null,
            )}
          </>
        ))}
      </div>
      {mapSignal(historyError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      {mapSignal(historyLoading, loading =>
        loading && !historyResponse.value ? <p class="muted" role="status">Loading audit history…</p> : null,
      )}
      <AuditTable />
      <div class="sr-only" aria-live="polite">
        {mapSignal(filteredHistoryRecords, records => `${records.length} audit records`)}
      </div>
    </section>
  );
}
