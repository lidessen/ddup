import { mapSignal } from "meowjsx/signal";
import { formatBytes, formatPercent } from "../format";
import {
  forceQuitNeedsAttention,
  loadRunningApps,
  lockCurrentRunningApps,
  offlineRunningLocks,
  quitRunningApp,
  runningAppRows,
  runningBusy,
  runningError,
  runningNeedsAttention,
  runningSweepBusy,
  runningSweepError,
  runningSweepReport,
  runningSnapshot,
  runningSummary,
  sweepRunningApps,
  toggleRunningAppLock,
  type RunningAppRow,
} from "../running-store";
import type { SweepReportDTO } from "../types";
import { Icon } from "./icons";
import { ariaBool } from "./shared";

function plural(count: number, noun: string): string {
  return `${count} ${count === 1 ? noun : `${noun}s`}`;
}

function sweepFeedbackText(report: SweepReportDTO): string {
  if (report.dryRun) return `Dry run · ${plural(report.targets.length, "app")} targeted`;
  if (report.results.length === 0) {
    return report.targets.length === 0 ? "No unlocked apps to sweep." : "Nothing was quit.";
  }
  const attention = report.needsAttention.length || report.results.filter(r => r.status === "needs_attention").length;
  const parts: string[] = [];
  const quit = report.terminated + report.forceQuit;
  if (quit > 0) parts.push(report.force ? `${plural(quit, "app")} force-quit` : `${plural(quit, "app")} quit`);
  if (report.alreadyExited > 0) parts.push(`${report.alreadyExited} already exited`);
  if (report.failed > 0) parts.push(`${report.failed} failed`);
  if (attention > 0) parts.push(`${plural(attention, "app")} ${attention === 1 ? "needs" : "need"} attention`);
  return parts.join(" · ") || "Sweep finished";
}

function RunningFeedback() {
  return (
    <>
      {mapSignal(runningSweepReport, report =>
        report ? (
          <div class="running-feedback" role="status">
            <span class="running-feedback-text">{sweepFeedbackText(report)}</span>
            {mapSignal(runningNeedsAttention, attention =>
              attention.length > 0 ? (
                <span class="running-attention">
                  <span class="muted">{plural(attention.length, "app")} still running</span>
                  <button
                    type="button"
                    class="btn btn-sm btn-danger running-force-quit"
                    disabled={mapSignal(runningSweepBusy, busy => busy)}
                    onClick={() => void forceQuitNeedsAttention()}
                  >
                    Force Quit ({attention.length})
                  </button>
                </span>
              ) : null,
            )}
          </div>
        ) : null,
      )}
      {mapSignal(runningSweepError, error =>
        error ? (
          <p class="error-copy running-error" role="alert">
            {error}
          </p>
        ) : null,
      )}
    </>
  );
}

function RunningBadges({ row }: { row: RunningAppRow }) {
  return (
    <>
      {row.system ? (
        <span class="badge running-badge" data-tone="neutral" title={row.protectReason || "Protected system app"}>
          System
        </span>
      ) : null}
      {row.hidden ? (
        <span class="badge running-badge" data-tone="neutral" title="Hidden app">
          Hidden
        </span>
      ) : null}
      {row.instanceCount > 1 ? (
        <span class="badge running-badge" data-tone="neutral" title={`${row.instanceCount} instances`}>
          {row.instanceCount}×
        </span>
      ) : null}
    </>
  );
}

function LockToggleButton({ row }: { row: RunningAppRow }) {
  return (
    <button
      type="button"
      class="icon-btn running-lock-toggle"
      aria-label={row.locked ? `Unlock ${row.name}` : `Lock ${row.name}`}
      aria-pressed={ariaBool(row.locked)}
      title={row.locked ? "Locked — click to unlock" : "Unlock — click to lock"}
      data-locked={ariaBool(row.locked)}
      disabled={mapSignal(runningBusy, busy => busy)}
      onClick={() => void toggleRunningAppLock(row.key, !row.locked)}
    >
      <Icon name={row.locked ? "lock" : "unlock"} />
    </button>
  );
}

function RunningStatusNote({ compact = false }: { compact?: boolean }) {
  return mapSignal(runningSnapshot, snap => {
    if (!snap) {
      return <p class={`muted running-empty${compact ? " running-empty-compact" : ""}`}>Loading running apps…</p>;
    }
    if (!snap.supported) {
      return (
        <p class="degraded-copy running-unsupported" role="status">
          {snap.diagnostic || "Running apps are not supported on this host."}
        </p>
      );
    }
    return null;
  });
}

export function PopoverRunningApps() {
  return (
    <section class="popover-section popover-running" aria-label="Running Apps">
      <header class="popover-section-head">
        <h2>
          <Icon name="lock" />
          Running Apps
        </h2>
        <span class="muted mono running-summary">
          {mapSignal(runningSummary, summary => `${summary.unlocked} unlocked · ${formatBytes(summary.reclaimableBytes)}`)}
        </span>
      </header>
      <div class="running-actions popover-running-actions">
        <button
          type="button"
          class="btn btn-sm btn-primary running-sweep-btn"
          disabled={mapSignal(runningSummary, summary =>
            mapSignal(runningSweepBusy, sweeping =>
              mapSignal(runningBusy, busy => summary.unlocked === 0 || sweeping || busy),
            ),
          )}
          onClick={() => void sweepRunningApps()}
        >
          <Icon name="spark" />
          {mapSignal(runningSweepBusy, sweeping => (sweeping ? "Sweeping…" : "Sweep"))}
        </button>
        <button
          type="button"
          class="btn btn-sm btn-quiet running-lock-all"
          disabled={mapSignal(runningBusy, busy => mapSignal(runningSummary, summary => busy || summary.total === 0))}
          onClick={() => void lockCurrentRunningApps()}
        >
          <Icon name="lock" />
          Lock All
        </button>
      </div>
      <RunningFeedback />
      <RunningStatusNote compact />
      {mapSignal(runningError, error =>
        error ? (
          <p class="error-copy running-error" role="alert">
            {error}
          </p>
        ) : null,
      )}
      {mapSignal(runningSnapshot, snap =>
        snap && snap.supported ? (
          mapSignal(runningAppRows, rows =>
            rows.length === 0 ? (
              <p class="muted running-empty">No Foreground apps are running.</p>
            ) : (
              <ul class="popover-process-list running-list">
                {rows.map(row => (
                  <li class="popover-process running-row" data-locked={ariaBool(row.locked)} data-protected={ariaBool(row.protected)}>
                    <span class="process-name running-name">
                      {row.name}
                      <RunningBadges row={row} />
                    </span>
                    <span class="mono process-mem">{formatBytes(row.memoryBytes)}</span>
                    <LockToggleButton row={row} />
                  </li>
                ))}
              </ul>
            ),
          )
        ) : null,
      )}
    </section>
  );
}

export function OverviewRunningAppsCard() {
  return (
    <section class="panel running-card" aria-label="Running Apps">
      <header class="panel-head">
        <h2>
          <Icon name="lock" />
          Running Apps
        </h2>
        <span class="muted mono running-summary">
          {mapSignal(runningSummary, summary => `${summary.unlocked} unlocked · ${formatBytes(summary.reclaimableBytes)}`)}
        </span>
      </header>
      <div class="running-actions overview-running-actions">
        <button
          type="button"
          class="btn btn-sm btn-primary running-sweep-btn"
          disabled={mapSignal(runningSummary, summary =>
            mapSignal(runningSweepBusy, sweeping =>
              mapSignal(runningBusy, busy => summary.unlocked === 0 || sweeping || busy),
            ),
          )}
          onClick={() => void sweepRunningApps()}
        >
          <Icon name="spark" />
          {mapSignal(runningSweepBusy, sweeping => (sweeping ? "Sweeping…" : "Sweep"))}
        </button>
        <button
          type="button"
          class="btn btn-sm btn-quiet running-lock-current"
          disabled={mapSignal(runningBusy, busy => mapSignal(runningSummary, summary => busy || summary.total === 0))}
          onClick={() => void lockCurrentRunningApps()}
        >
          <Icon name="lock" />
          Lock Current
        </button>
        <button
          type="button"
          class="btn btn-sm btn-quiet running-refresh-btn"
          disabled={mapSignal(runningBusy, busy => busy)}
          onClick={() => void loadRunningApps()}
        >
          <Icon name="refresh" />
          Refresh
        </button>
      </div>
      <RunningFeedback />
      <RunningStatusNote />
      {mapSignal(runningError, error =>
        error ? (
          <p class="error-copy running-error" role="alert">
            {error}
          </p>
        ) : null,
      )}
      {mapSignal(runningSnapshot, snap =>
        snap && snap.supported ? (
          mapSignal(runningAppRows, rows =>
            rows.length === 0 ? (
              <p class="muted running-empty">No Foreground apps are running.</p>
            ) : (
              <div class="table-scroll running-table-wrap">
                <table class="data-table running-table">
                  <thead>
                    <tr>
                      <th>App</th>
                      <th class="num-col">Memory</th>
                      <th class="num-col">CPU</th>
                      <th class="num-col">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map(row => (
                      <tr class="running-row" data-locked={ariaBool(row.locked)} data-protected={ariaBool(row.protected)}>
                        <td class="process-name running-name">
                          {row.name}
                          <RunningBadges row={row} />
                        </td>
                        <td class="mono num-col">{formatBytes(row.memoryBytes)}</td>
                        <td class="mono num-col">{formatPercent(row.cpuPercent, 1)}</td>
                        <td class="num-col running-row-actions">
                          <LockToggleButton row={row} />
                          <button
                            type="button"
                            class="icon-btn running-quit-btn"
                            aria-label={`Quit ${row.name}`}
                            title={row.protected ? row.protectReason || "Protected app" : row.locked ? "Unlock to quit" : "Quit app"}
                            disabled={mapSignal(runningSweepBusy, sweeping => row.protected || row.locked || sweeping)}
                            onClick={() => void quitRunningApp(row.key)}
                          >
                            <Icon name="power" />
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ),
          )
        ) : null,
      )}
      <details class="running-offline-locks">
        <summary>
          {mapSignal(offlineRunningLocks, locks => `Saved locks (${locks.length} offline)`)}
        </summary>
        {mapSignal(offlineRunningLocks, locks =>
          locks.length === 0 ? (
            <p class="muted running-empty">No saved locks for non-running apps.</p>
          ) : (
            <ul class="running-offline-list">
              {locks.map(lock => (
                <li class="running-offline-row" data-lock-key={lock.lockKey}>
                  <span class="running-offline-copy">
                    <span class="process-name">{lock.appName || lock.bundleId || lock.lockKey}</span>
                    <span class="muted mono">{lock.bundleId || lock.lockKey}</span>
                  </span>
                  <button
                    type="button"
                    class="btn btn-sm btn-quiet running-offline-unlock"
                    aria-label={`Unlock ${lock.appName || lock.lockKey}`}
                    disabled={mapSignal(runningBusy, busy => busy)}
                    onClick={() => void toggleRunningAppLock(lock.lockKey, false)}
                  >
                    <Icon name="unlock" />
                    Unlock
                  </button>
                </li>
              ))}
            </ul>
          ),
        )}
      </details>
    </section>
  );
}
