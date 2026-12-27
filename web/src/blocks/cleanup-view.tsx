import { mapSignal } from "meowjsx/signal";
import {
  cleanupCategories,
  cleanupEntriesOf,
  cleanupSelectionBytes,
  deletionModeDetail,
  deletionModeLabel,
  filterCleanupEntries,
  formatBytes,
  formatPercent,
  formatTimestamp,
  planDecisionLabel,
  planDeletionMode,
  planRiskEntries,
  riskTone,
  scanEntryNeedsFda,
  statusLabel,
  statusTone,
} from "../format";
import {
  cleanupBypassCache,
  cleanupCanExecute,
  cleanupCanPlan,
  cleanupCategory,
  cleanupEntries,
  cleanupExecuteError,
  cleanupExecuting,
  cleanupExpandedIds,
  cleanupPlan,
  cleanupPlanError,
  cleanupPlanning,
  cleanupQuery,
  cleanupReport,
  cleanupRiskConfirmed,
  cleanupScan,
  cleanupScanError,
  cleanupScanning,
  cleanupSelectedIds,
  cleanupSelectableIds,
  discardCleanupPlan,
  executeCleanupAction,
  planCleanup,
  scanCleanup,
  setAllCleanupSelected,
  setCleanupBypassCache,
  setCleanupCategory,
  setCleanupQuery,
  setCleanupRiskConfirmed,
  toggleCleanupEntry,
  toggleCleanupExpanded,
} from "../cleanup-store";
import { progress, progressOperation } from "../operations-store";
import { registry } from "../registry-store";
import type { DiagnosticDTO, ExecuteReportDTO, PlanDTO, PlanEntryDTO, ScanEntryDTO } from "../types";
import { Icon } from "./icons";
import { ProgressBar, RiskBadge, StatusBadge, ariaBool } from "./shared";

function DiagnosticsList({ diagnostics }: { diagnostics: DiagnosticDTO[] }) {
  if (!diagnostics || diagnostics.length === 0) return null;
  return (
    <ul class="diagnostic-list" aria-label="Diagnostics">
      {diagnostics.map(diagnostic => (
        <li data-level={diagnostic.level}>
          <span class="badge" data-tone={(diagnostic.level || "").toLowerCase() === "error" ? "bad" : "warn"}>
            {diagnostic.level || "info"}
          </span>
          <span class="diag-code mono">{diagnostic.code}</span>
          <span>{diagnostic.message}</span>
          {diagnostic.target ? <span class="muted mono">{diagnostic.target}</span> : null}
        </li>
      ))}
    </ul>
  );
}

function ProgressGate() {
  return (
    <div class="operation-progress">
      {mapSignal(progressOperation, operation =>
        mapSignal(cleanupScanning, scanning =>
          mapSignal(cleanupExecuting, executing =>
            mapSignal(progress, event => {
              const mine = operation === "cleanup-scan" || operation === "cleanup-execute";
              const running = scanning || executing;
              if (!mine && !running) return null;
              return (
                <ProgressBar
                  event={event}
                  label={executing || operation === "cleanup-execute" ? "Executing cleanup" : "Scanning cleanup"}
                  running={running}
                />
              );
            }),
          ),
        ),
      )}
    </div>
  );
}

function EntryRow({ entry }: { entry: ScanEntryDTO }) {
  const selectable = entry.status === "scanned" && entry.items.length > 0;
  return (
    <li class="cleanup-entry" data-entry={entry.entryId} data-risk={entry.risk} data-status={entry.status}>
      <div class="cleanup-entry-main">
        <input
          type="checkbox"
          class="entry-check"
          aria-label={`Select ${entry.entryName}`}
          checked={mapSignal(cleanupSelectedIds, ids => ids.has(entry.entryId))}
          disabled={!selectable}
          onChange={(event: Event) => toggleCleanupEntry(entry.entryId, (event.target as HTMLInputElement).checked)}
        />
        <div class="entry-copy">
          <div class="entry-title-row">
            <span class="entry-name">{entry.entryName}</span>
            <span class="entry-id mono muted">{entry.entryId}</span>
            <span class="entry-category muted">{entry.category}</span>
          </div>
          <div class="entry-badges">
            <RiskBadge risk={entry.risk} />
            {mapSignal(registry, view =>
              scanEntryNeedsFda(entry, view?.entries.find(item => item.id === entry.entryId)) ? (
                <span class="badge badge-fda" data-testid="fda-badge" title="Requires Full Disk Access">
                  FDA
                </span>
              ) : null,
            )}
            {entry.status !== "scanned" ? <StatusBadge status={entry.status} /> : null}
            {entry.cached ? <span class="badge badge-neutral">Cached</span> : null}
            {entry.items.some(item => item.blocked) ? (
              <span class="badge badge-status" data-tone="warn">
                Blocked items
              </span>
            ) : null}
          </div>
          {entry.skipReason ? <p class="entry-note muted">Skipped: {entry.skipReason}</p> : null}
          {entry.error ? (
            <p class="error-copy" role="alert">
              {entry.error}
            </p>
          ) : null}
        </div>
        <div class="entry-metrics">
          <span class="entry-size mono">{formatBytes(entry.totalBytes)}</span>
          <span class="entry-count muted mono">
            {entry.items.length} {entry.items.length === 1 ? "item" : "items"}
          </span>
          <button
            type="button"
            class="link-btn entry-toggle"
            aria-expanded={mapSignal(cleanupExpandedIds, ids => ariaBool(ids.has(entry.entryId)))}
            aria-controls={`cleanup-details-${entry.entryId}`}
            onClick={() => toggleCleanupExpanded(entry.entryId)}
          >
            {mapSignal(cleanupExpandedIds, ids => (ids.has(entry.entryId) ? "Hide details" : "Details"))}
            <Icon name="chevron" />
          </button>
        </div>
      </div>
      {mapSignal(cleanupExpandedIds, ids =>
        ids.has(entry.entryId) ? (
          <div class="cleanup-entry-details" id={`cleanup-details-${entry.entryId}`}>
            {entry.items.length > 0 ? (
              <ul class="item-list">
                {entry.items.map(item => (
                  <li class="cleanup-item" data-blocked={ariaBool(item.blocked)}>
                    <div class="item-head">
                      <span class="item-title">{item.title}</span>
                      {item.blocked ? <span class="badge badge-status" data-tone="warn">Blocked</span> : null}
                      <span class="item-size mono">{formatBytes(item.bytes)}</span>
                    </div>
                    <div class="item-path mono">{item.target}</div>
                    <div class="item-meta muted">
                      {item.modTime ? <span class="mono">{formatTimestamp(item.modTime, "—")}</span> : null}
                      {item.reason ? <span>{item.reason}</span> : null}
                      {item.blockReason ? <span class="item-block-reason">Blocked: {item.blockReason}</span> : null}
                    </div>
                  </li>
                ))}
              </ul>
            ) : (
              <p class="muted">No items discovered for this entry.</p>
            )}
            <DiagnosticsList diagnostics={entry.diagnostics} />
          </div>
        ) : null,
      )}
    </li>
  );
}

function EntryList({ scan }: { scan: NonNullable<typeof cleanupScan.value> }) {
  const entries = cleanupEntriesOf(scan);
  if (entries.length === 0) {
    return (
      <div class="panel empty-panel" role="status">
        <div class="empty-title">No cleanup entries</div>
        <p class="muted">The scan returned no cleanup entries.</p>
      </div>
    );
  }
  const categories = cleanupCategories(entries);
  return (
    <>
      <div class="toolbar cleanup-toolbar">
        <div class="filter-pills" role="group" aria-label="Cleanup category filter">
          {["all", ...categories].map(category => (
            <button
              type="button"
              class="filter-pill"
              data-category={category}
              aria-pressed={mapSignal(cleanupCategory, current => ariaBool(current === category))}
              onClick={() => setCleanupCategory(category)}
            >
              {category === "all" ? "All" : category}
            </button>
          ))}
        </div>
        <div class="search-box">
          <Icon name="search" />
          <input
            type="search"
            id="cleanup-search"
            aria-label="Search cleanup entries"
            placeholder="Search cleanup entries"
            value={cleanupQuery}
            onInput={(event: Event) => setCleanupQuery((event.target as HTMLInputElement).value)}
          />
        </div>
        <div class="toolbar-actions">
          {mapSignal(cleanupSelectedIds, ids => {
            const selectable = cleanupSelectableIds.value;
            const allSelected = selectable.length > 0 && selectable.every(id => ids.has(id));
            return (
              <label class="check-row inline">
                <input
                  type="checkbox"
                  id="cleanup-select-all"
                  checked={allSelected}
                  disabled={selectable.length === 0}
                  onChange={(event: Event) => setAllCleanupSelected((event.target as HTMLInputElement).checked)}
                />
                <span>Select all</span>
              </label>
            );
          })}
          <button
            type="button"
            class="btn btn-primary"
            id="cleanup-plan-preview"
            disabled={mapSignal(cleanupCanPlan, allowed => !allowed)}
            onClick={() => void planCleanup()}
          >
            <Icon name="shield" />
            {mapSignal(cleanupPlanning, planning => (planning ? "Planning…" : "Preview Plan"))}
          </button>
        </div>
      </div>
      <div class="selection-summary muted">
        {mapSignal(cleanupSelectedIds, ids => (
          <>
            {cleanupSelectableIds.value.filter(id => ids.has(id)).length} of {cleanupSelectableIds.value.length} selected ·{" "}
            <span class="mono">{formatBytes(cleanupSelectionBytes(entries, ids))}</span> reclaimable
          </>
        ))}
      </div>
      <ul class="cleanup-list">
        {mapSignal(cleanupQuery, query =>
          mapSignal(cleanupCategory, category => {
            const visible = filterCleanupEntries(entries, category, query);
            if (visible.length === 0) {
              return (
                <li class="empty-panel" role="status">
                  <div class="empty-title">No entries match the current filter</div>
                  <button
                    type="button"
                    class="btn btn-quiet"
                    onClick={() => {
                      setCleanupQuery("");
                      setCleanupCategory("all");
                    }}
                  >
                    Clear filters
                  </button>
                </li>
              );
            }
            return visible.map(entry => <EntryRow entry={entry} />);
          }),
        )}
      </ul>
    </>
  );
}

function PlanEntryRow({ entry }: { entry: PlanEntryDTO }) {
  const executable = entry.items.filter(item => item.executable).length;
  return (
    <li class="plan-entry" data-decision={entry.decision} data-risk={entry.risk}>
      <div class="plan-entry-main">
        <div class="plan-entry-copy">
          <span class="entry-name">{entry.entryName}</span>
          <span class="entry-id mono muted">{entry.entryId}</span>
        </div>
        <div class="plan-entry-badges">
          <RiskBadge risk={entry.risk} />
          <span class="badge badge-status" data-tone={statusTone(entry.decision)}>
            {planDecisionLabel(entry)}
          </span>
          <span class="badge badge-neutral" data-deletion={entry.deletionMode}>
            {deletionModeLabel(entry.deletionMode)}
          </span>
        </div>
        <div class="plan-entry-metrics">
          <span class="mono">{formatBytes(entry.estimatedBytes)}</span>
          <span class="muted mono">
            {executable}/{entry.items.length} items
          </span>
        </div>
      </div>
      {entry.blockedReason ? (
        <p class="plan-blocked-reason">
          <Icon name="alert" />
          {entry.blockedReason}
        </p>
      ) : null}
      {entry.items.some(item => item.blocked) ? (
        <ul class="plan-item-list">
          {entry.items
            .filter(item => item.blocked)
            .map(item => (
              <li class="muted">
                <span class="mono">{item.item.target}</span> — {item.blockReason || "blocked"}
              </li>
            ))}
        </ul>
      ) : null}
      <DiagnosticsList diagnostics={entry.diagnostics} />
    </li>
  );
}

function PlanPanel({ plan }: { plan: PlanDTO }) {
  const riskEntries = planRiskEntries(plan);
  const mode = planDeletionMode(plan);
  return (
    <section class="panel plan-panel" id="cleanup-plan-panel" aria-label="Dry-run plan preview">
      <header class="panel-head">
        <h2>
          <Icon name="shield" />
          Dry-Run Plan Preview
        </h2>
        <span class="muted mono">{plan.planId}</span>
      </header>
      <dl class="plan-summary">
        <div>
          <dt>Executable entries</dt>
          <dd class="mono">
            {plan.summary.executableEntries} / {plan.summary.totalEntries}
          </dd>
        </div>
        <div>
          <dt>Blocked entries</dt>
          <dd class="mono">{plan.summary.blockedEntries}</dd>
        </div>
        <div>
          <dt>Executable items</dt>
          <dd class="mono">
            {plan.summary.executableItems} / {plan.summary.totalItems}
          </dd>
        </div>
        <div>
          <dt>Blocked items</dt>
          <dd class="mono">{plan.summary.blockedItems}</dd>
        </div>
        <div>
          <dt>Estimated</dt>
          <dd class="mono">{formatBytes(plan.summary.estimatedBytes)}</dd>
        </div>
        <div>
          <dt>Deletion mode</dt>
          <dd>
            <span class="badge badge-neutral" data-deletion={mode}>
              {deletionModeLabel(mode)}
            </span>{" "}
            <span class="muted">{deletionModeDetail(mode)}</span>
          </dd>
        </div>
      </dl>
      {plan.entries.length === 0 ? (
        <p class="muted" role="status">
          The plan has no entries to act on.
        </p>
      ) : (
        <ul class="plan-list">
          {plan.entries.map(entry => (
            <PlanEntryRow entry={entry} />
          ))}
        </ul>
      )}
      {riskEntries.length > 0 ? (
        <label class="check-row confirm-row" for="cleanup-confirm-risk">
          <input
            type="checkbox"
            id="cleanup-confirm-risk"
            checked={mapSignal(cleanupRiskConfirmed, value => value)}
            onChange={(event: Event) => setCleanupRiskConfirmed((event.target as HTMLInputElement).checked)}
          />
          <span>
            I understand the risks and confirm the {riskEntries.length}{" "}
            {riskEntries.length === 1 ? "caution/destructive entry" : "caution/destructive entries"} (
            {riskEntries.map(entry => entry.entryName).join(", ")}).
          </span>
        </label>
      ) : null}
      <div class="plan-actions">
        <button
          type="button"
          class="btn btn-primary btn-danger"
          id="cleanup-execute"
          disabled={mapSignal(cleanupCanExecute, allowed => !allowed)}
          onClick={() => void executeCleanupAction()}
        >
          <Icon name="trash" />
          {mapSignal(cleanupExecuting, running => (running ? "Executing…" : "Execute Cleanup"))}
        </button>
        <button type="button" class="btn btn-quiet" disabled={mapSignal(cleanupExecuting, running => running)} onClick={() => discardCleanupPlan()}>
          Discard Plan
        </button>
      </div>
      {mapSignal(cleanupExecuteError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
    </section>
  );
}

function ExecuteReportPanel({ report }: { report: ExecuteReportDTO }) {
  return (
    <section class="panel report-panel" id="cleanup-report" aria-label="Cleanup execution report">
      <header class="panel-head">
        <h2>
          <Icon name="check" />
          Execution Report
        </h2>
        {report.dryRun ? <span class="badge badge-neutral">Dry run</span> : <StatusBadge status="completed" />}
      </header>
      <dl class="report-summary">
        <div>
          <dt>Bytes reclaimed</dt>
          <dd class="mono">{formatBytes(report.bytesReclaimed)}</dd>
        </div>
        <div>
          <dt>Audit records</dt>
          <dd class="mono">{String(report.auditRecords)}</dd>
        </div>
        <div>
          <dt>Entries</dt>
          <dd class="mono">{String(report.entries.length)}</dd>
        </div>
        <div>
          <dt>Finished</dt>
          <dd class="mono">{formatTimestamp(report.finishedAt)}</dd>
        </div>
      </dl>
      {report.problems.length > 0 ? (
        <ul class="diagnostic-list">
          {report.problems.map(problem => (
            <li data-level="error">
              <span class="badge" data-tone="bad">
                {problem.stage}
              </span>
              <span>{problem.message}</span>
              {problem.entryId ? <span class="mono muted">{problem.entryId}</span> : null}
            </li>
          ))}
        </ul>
      ) : null}
      <ul class="report-entries">
        {report.entries.map(entry => (
          <li class="report-entry" data-entry={entry.entryId} data-status={entry.status}>
            <div class="report-entry-head">
              <span class="entry-name">{entry.entryName}</span>
              <RiskBadge risk={entry.risk} />
              <StatusBadge status={entry.status} />
              <span class="mono report-bytes">{formatBytes(entry.bytesReclaimed)}</span>
            </div>
            {entry.reason ? <p class="muted">{entry.reason}</p> : null}
            {entry.error ? (
              <p class="error-copy" role="alert">
                {entry.error}
              </p>
            ) : null}
            {entry.results.length > 0 ? (
              <ul class="result-list">
                {entry.results.map(result => (
                  <li class="item-result" data-status={result.status}>
                    <div class="item-result-head">
                      <span class="item-title">{result.item.title}</span>
                      <span class="badge badge-status" data-tone={statusTone(result.status)}>
                        {statusLabel(result.status)}
                      </span>
                      <span class="muted mono">{result.action || "—"}</span>
                      <span class="mono">{formatBytes(result.bytesReclaimed)}</span>
                    </div>
                    <div class="item-path mono">{result.item.target}</div>
                    {result.trashPath ? (
                      <div class="trash-path mono">
                        Trash: <span>{result.trashPath}</span>
                      </div>
                    ) : null}
                    {result.output ? <pre class="result-output mono">{result.output}</pre> : null}
                    {result.error ? (
                      <p class="error-copy" role="alert">
                        {result.error}
                      </p>
                    ) : null}
                  </li>
                ))}
              </ul>
            ) : null}
            <DiagnosticsList diagnostics={entry.diagnostics} />
          </li>
        ))}
      </ul>
      {report.diagnostics.length > 0 && report.entries.every(entry => entry.diagnostics.length === 0) ? (
        <DiagnosticsList diagnostics={report.diagnostics} />
      ) : null}
    </section>
  );
}

function CleanupBody() {
  return (
    <>
      {mapSignal(cleanupScanError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      {mapSignal(cleanupScan, scan => {
        if (!scan) {
          return (
            <section class="panel empty-panel" role="status">
              <div class="empty-title">Run a scan to find reclaimable space</div>
              <p class="muted">
                Every cleanup entry is scanned read-only first. Nothing is changed until you preview a plan and execute it.
              </p>
              <button type="button" class="btn btn-primary" onClick={() => void scanCleanup()}>
                <Icon name="search" />
                Scan Cleanup
              </button>
            </section>
          );
        }
        return <EntryList scan={scan} />;
      })}
      {mapSignal(cleanupPlanError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      {mapSignal(cleanupPlan, plan => (plan ? <PlanPanel plan={plan} /> : null))}
      {mapSignal(cleanupReport, report => (report ? <ExecuteReportPanel report={report} /> : null))}
    </>
  );
}

export function CleanupView() {
  return (
    <section class="view view-cleanup" aria-label="Cleanup">
      <header class="view-head">
        <div>
          <p class="eyebrow">Workbench</p>
          <h1 class="view-title-large">Cleanup</h1>
          <p class="view-sub">Reclaim disk space with Trash-first safety and explicit previews.</p>
        </div>
        <div class="view-actions">
          <label class="check-row inline">
            <input
              type="checkbox"
              id="cleanup-bypass-cache"
              checked={mapSignal(cleanupBypassCache, value => value)}
              onChange={(event: Event) => setCleanupBypassCache((event.target as HTMLInputElement).checked)}
            />
            <span>Bypass cache</span>
          </label>
          <button
            type="button"
            class="btn btn-primary"
            id="cleanup-scan"
            disabled={mapSignal(cleanupScanning, scanning => scanning)}
            onClick={() => void scanCleanup()}
          >
            <Icon name="search" />
            {mapSignal(cleanupScanning, scanning => (scanning ? "Scanning…" : "Scan Cleanup"))}
          </button>
        </div>
      </header>
      <ProgressGate />
      <CleanupBody />
      <div class="sr-only" aria-live="polite">
        {mapSignal(cleanupEntries, entries => `${entries.length} cleanup entries`)}
      </div>
      <div class="sr-only">
        {mapSignal(cleanupScanning, scanning => (scanning ? formatPercent(0) : ""))}
      </div>
    </section>
  );
}
