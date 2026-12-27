import { mapSignal } from "meowjsx/signal";
import {
  deletionModeDetail,
  deletionModeLabel,
  formatBytes,
  formatTimestamp,
  planDecisionLabel,
  planDeletionMode,
  statusLabel,
  statusTone,
  versionTransition,
} from "../format";
import { progress, progressOperation } from "../operations-store";
import type { DiagnosticDTO, ExecuteReportDTO, PlanDTO, PlanEntryDTO, ScanEntryDTO } from "../types";
import {
  executeUpgradesAction,
  planUpgrades,
  scanUpgrades,
  setUpgradeEntrySelected,
  toggleUpgradeExpanded,
  toggleUpgradeItem,
  toggleUpgradeResult,
  upgradesCanExecute,
  upgradesCanPlan,
  upgradesExecuteError,
  upgradesExecuting,
  upgradesExpanded,
  upgradesGroups,
  upgradesOpenResults,
  upgradesPlan,
  upgradesPlanError,
  upgradesPlanning,
  upgradesReport,
  upgradesScan,
  upgradesScanError,
  upgradesScanning,
  upgradesSelected,
  upgradesSelectedCount,
} from "../upgrades-store";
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

function UpgradesProgress() {
  return (
    <div class="operation-progress">
      {mapSignal(progressOperation, operation =>
        mapSignal(upgradesScanning, scanning =>
          mapSignal(upgradesPlanning, planning =>
            mapSignal(upgradesExecuting, executing =>
              mapSignal(progress, event => {
                const mine =
                  operation === "upgrades-scan" || operation === "upgrades-plan" || operation === "upgrades-execute";
                const running = scanning || planning || executing;
                if (!mine && !running) return null;
                const label =
                  executing || operation === "upgrades-execute"
                    ? "Upgrading selected items"
                    : planning || operation === "upgrades-plan"
                      ? "Building upgrade plan"
                      : "Scanning upgrades";
                return <ProgressBar event={event} label={label} running={running} />;
              }),
            ),
          ),
        ),
      )}
    </div>
  );
}

function UpgradeItemRow({ entry, item }: { entry: ScanEntryDTO; item: ScanEntryDTO["items"][number] }) {
  return (
    <li class="upgrade-item" data-blocked={ariaBool(item.blocked)} data-item={item.id}>
      <input
        type="checkbox"
        class="entry-check"
        aria-label={`Select ${item.title}`}
        checked={mapSignal(upgradesSelected, selection => (selection[entry.entryId] ?? []).includes(item.id))}
        disabled={item.blocked}
        onChange={(event: Event) => toggleUpgradeItem(entry.entryId, item.id, (event.target as HTMLInputElement).checked)}
      />
      <div class="upgrade-item-copy">
        <div class="item-head">
          <span class="item-title">{item.title}</span>
          {item.blocked ? (
            <span class="badge badge-status" data-tone="warn">
              Blocked
            </span>
          ) : null}
        </div>
        <div class="item-meta muted">
          <span class="mono">{item.target}</span>
          {item.reason ? <span>{item.reason}</span> : null}
          {item.blockReason ? <span class="item-block-reason">Blocked: {item.blockReason}</span> : null}
        </div>
      </div>
      <span class="version-diff mono" data-testid="version-diff" aria-label={`Version ${item.currentVersion ?? "unknown"} to ${item.latestVersion ?? "unknown"}`}>
        {versionTransition(item)}
      </span>
    </li>
  );
}

function UpgradeEntryRow({ entry }: { entry: ScanEntryDTO }) {
  return (
    <li class="upgrade-entry" data-entry={entry.entryId} data-risk={entry.risk} data-status={entry.status}>
      <div class="cleanup-entry-main upgrade-entry-main">
        {mapSignal(upgradesSelected, selection => {
          const ids = selection[entry.entryId] ?? [];
          const allSelected = entry.items.length > 0 && entry.items.every(item => ids.includes(item.id) || item.blocked);
          return (
            <input
              type="checkbox"
              class="entry-check"
              aria-label={`Select all ${entry.entryName} items`}
              checked={allSelected}
              disabled={entry.items.length === 0}
              onChange={(event: Event) => setUpgradeEntrySelected(entry.entryId, (event.target as HTMLInputElement).checked)}
            />
          );
        })}
        <div class="entry-copy">
          <div class="entry-title-row">
            <span class="entry-name">{entry.entryName}</span>
            <span class="entry-id mono muted">{entry.entryId}</span>
            <span class="entry-category muted">{entry.category}</span>
          </div>
          <div class="entry-badges">
            <RiskBadge risk={entry.risk} />
            {entry.cached ? <span class="badge badge-neutral">Cached</span> : null}
            {entry.status !== "scanned" ? <StatusBadge status={entry.status} /> : null}
            {entry.diagnostics.length > 0 ? (
              <span class="badge badge-status" data-tone="warn">
                {entry.diagnostics.length} diagnostic{entry.diagnostics.length === 1 ? "" : "s"}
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
          <span class="entry-count muted mono">
            {entry.items.length} {entry.items.length === 1 ? "item" : "items"}
          </span>
          <button
            type="button"
            class="link-btn entry-toggle"
            aria-expanded={mapSignal(upgradesExpanded, ids => ariaBool(ids.has(entry.entryId)))}
            aria-controls={`upgrade-details-${entry.entryId}`}
            onClick={() => toggleUpgradeExpanded(entry.entryId)}
          >
            {mapSignal(upgradesExpanded, ids => (ids.has(entry.entryId) ? "Hide details" : "Details"))}
            <Icon name="chevron" />
          </button>
        </div>
      </div>
      {entry.items.length > 0 ? (
        <ul class="item-list upgrade-item-list">
          {entry.items.map(item => (
            <UpgradeItemRow entry={entry} item={item} />
          ))}
        </ul>
      ) : (
        <p class="muted upgrade-empty-entry">No outdated items found for this entry.</p>
      )}
      {mapSignal(upgradesExpanded, ids =>
        ids.has(entry.entryId) ? (
          <div class="cleanup-entry-details" id={`upgrade-details-${entry.entryId}`}>
            <ul class="item-list">
              {entry.items.map(item => (
                <li class="cleanup-item">
                  <div class="item-head">
                    <span class="item-title">{item.title}</span>
                    <span class="item-size mono">{formatBytes(item.bytes)}</span>
                  </div>
                  <div class="item-path mono">{item.target}</div>
                  <div class="item-meta muted">
                    <span class="version-diff mono">{versionTransition(item)}</span>
                    {item.modTime ? <span class="mono">{item.modTime}</span> : null}
                    {item.reason ? <span>{item.reason}</span> : null}
                  </div>
                </li>
              ))}
            </ul>
            <DiagnosticsList diagnostics={entry.diagnostics} />
          </div>
        ) : null,
      )}
    </li>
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
  const mode = planDeletionMode(plan);
  return (
    <section class="panel plan-panel" id="upgrades-plan-panel" aria-label="Upgrade plan preview">
      <header class="panel-head">
        <h2>
          <Icon name="shield" />
          Upgrade Plan Preview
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
          The plan has no upgrade entries to act on.
        </p>
      ) : (
        <ul class="plan-list">
          {plan.entries.map(entry => (
            <PlanEntryRow entry={entry} />
          ))}
        </ul>
      )}
    </section>
  );
}

function ExecuteReportPanel({ report }: { report: ExecuteReportDTO }) {
  return (
    <section class="panel report-panel" id="upgrades-report" aria-label="Upgrade execution report">
      <header class="panel-head">
        <h2>
          <Icon name="terminal" />
          Upgrade Log
        </h2>
        {report.dryRun ? <span class="badge badge-neutral">Dry run</span> : <StatusBadge status="completed" />}
      </header>
      <dl class="report-summary">
        <div>
          <dt>Entries</dt>
          <dd class="mono">{String(report.entries.length)}</dd>
        </div>
        <div>
          <dt>Audit records</dt>
          <dd class="mono">{String(report.auditRecords)}</dd>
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
            </div>
            {entry.reason ? <p class="muted">{entry.reason}</p> : null}
            {entry.error ? (
              <p class="error-copy" role="alert">
                {entry.error}
              </p>
            ) : null}
            {entry.results.length > 0 ? (
              <ul class="result-list">
                {entry.results.map(result => {
                  const key = `${entry.entryId}:${result.item.id}`;
                  return (
                    <li class="item-result" data-status={result.status} data-testid="upgrade-result">
                      <div class="item-result-head">
                        <span class="item-title">{result.item.title}</span>
                        <span class="version-diff mono">{versionTransition(result.item)}</span>
                        <span class="badge badge-status" data-tone={statusTone(result.status)}>
                          {statusLabel(result.status)}
                        </span>
                        <button
                          type="button"
                          class="link-btn"
                          aria-expanded={mapSignal(upgradesOpenResults, open => ariaBool(open.has(key)))}
                          aria-controls={`upgrade-output-${entry.entryId}-${result.item.id}`}
                          onClick={() => toggleUpgradeResult(key)}
                        >
                          {mapSignal(upgradesOpenResults, open => (open.has(key) ? "Hide output" : "Show output"))}
                          <Icon name="chevron" />
                        </button>
                      </div>
                      <div class="item-path mono">{result.item.target}</div>
                      {mapSignal(upgradesOpenResults, open =>
                        open.has(key) ? (
                          <pre class="result-output mono" id={`upgrade-output-${entry.entryId}-${result.item.id}`}>
                            {result.output || result.error || "No command output was captured."}
                          </pre>
                        ) : null,
                      )}
                      {result.error ? (
                        <p class="error-copy" role="alert">
                          {result.error}
                        </p>
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            ) : null}
            <DiagnosticsList diagnostics={entry.diagnostics} />
          </li>
        ))}
      </ul>
    </section>
  );
}

function UpgradesBody() {
  return (
    <>
      {mapSignal(upgradesScanError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      {mapSignal(upgradesGroups, groups => {
        if (!upgradesScan.value) {
          return (
            <section class="panel empty-panel" role="status">
              <div class="empty-title">Scan for available software updates</div>
              <p class="muted">
                Homebrew formulae and casks, Mac App Store and Sparkle apps, and CLI/toolchain packages are grouped
                together after a read-only scan.
              </p>
              <button type="button" class="btn btn-primary" onClick={() => void scanUpgrades()}>
                <Icon name="search" />
                Scan Upgrades
              </button>
            </section>
          );
        }
        if (groups.length === 0) {
          return (
            <section class="panel empty-panel" role="status">
              <div class="empty-title">Everything is up to date</div>
              <p class="muted">The upgrade scan found no outdated items.</p>
            </section>
          );
        }
        return (
          <div class="upgrade-groups">
            {groups.map(section => (
              <section class="panel upgrade-group" data-group={section.id} aria-label={section.label}>
                <header class="panel-head upgrade-group-head">
                  <h2>{section.label}</h2>
                  <span class="muted mono">
                    {section.count} {section.count === 1 ? "update" : "updates"}
                  </span>
                </header>
                <ul class="cleanup-list upgrade-list">
                  {section.entries.map(item => (
                    <UpgradeEntryRow entry={item.entry} />
                  ))}
                </ul>
              </section>
            ))}
          </div>
        );
      })}
      {mapSignal(upgradesPlanError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      {mapSignal(upgradesPlan, plan => (plan ? <PlanPanel plan={plan} /> : null))}
      {mapSignal(upgradesReport, report => (report ? <ExecuteReportPanel report={report} /> : null))}
    </>
  );
}

export function UpgradesView() {
  return (
    <section class="view view-upgrades" aria-label="Upgrades">
      <header class="view-head">
        <div>
          <p class="eyebrow">Workbench</p>
          <h1 class="view-title-large">Upgrades</h1>
          <p class="view-sub">Review outdated Homebrew packages, applications, and CLI tools before upgrading.</p>
        </div>
        <div class="view-actions">
          <button
            type="button"
            class="btn btn-quiet"
            id="upgrades-scan"
            disabled={mapSignal(upgradesScanning, running => running)}
            onClick={() => void scanUpgrades()}
          >
            <Icon name="search" />
            {mapSignal(upgradesScanning, scanning => (scanning ? "Scanning…" : "Scan Upgrades"))}
          </button>
          <button
            type="button"
            class="btn btn-primary"
            id="upgrades-plan-preview"
            disabled={mapSignal(upgradesCanPlan, allowed => !allowed)}
            onClick={() => void planUpgrades()}
          >
            <Icon name="shield" />
            {mapSignal(upgradesPlanning, planning => (planning ? "Planning…" : "Preview Plan"))}
          </button>
          <button
            type="button"
            class="btn btn-primary btn-danger"
            id="upgrades-execute"
            disabled={mapSignal(upgradesCanExecute, allowed => !allowed)}
            onClick={() => void executeUpgradesAction()}
          >
            <Icon name="upgrade" />
            {mapSignal(upgradesExecuting, running => (running ? "Upgrading…" : "Upgrade Selected"))}
          </button>
        </div>
      </header>
      <UpgradesProgress />
      {mapSignal(upgradesSelectedCount, count => (
        <p class="selection-summary muted">
          <span class="mono">{count}</span> {count === 1 ? "item" : "items"} selected for upgrade
        </p>
      ))}
      {mapSignal(upgradesExecuteError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      <UpgradesBody />
    </section>
  );
}
