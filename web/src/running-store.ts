// Running Apps lock + sweep state shared by the Popover and Overview card.
// Updates are pushed through the "ddup:running-apps" event instead of being
// polled in the telemetry loop.

import { derived, signal } from "meowjsx/signal";
import * as bridgeApi from "./bridge";
import { errorMessage } from "./format";
import type {
  LockCurrentAppsRequestDTO,
  RunningAppDTO,
  RunningAppsSnapshotDTO,
  RunningAppsSummaryDTO,
  SweepAppsRequestDTO,
  SweepReportDTO,
  SweepResultDTO,
} from "./types";

export const runningSnapshot = signal<RunningAppsSnapshotDTO | null>(null);
export const runningError = signal("");
export const runningBusy = signal(false);
export const runningSweepReport = signal<SweepReportDTO | null>(null);
export const runningSweepError = signal("");
export const runningSweepBusy = signal(false);

export interface RunningAppRow {
  key: string;
  name: string;
  bundleId: string;
  bundlePath: string;
  pids: number[];
  instanceCount: number;
  memoryBytes: number;
  cpuPercent: number;
  locked: boolean;
  protected: boolean;
  system: boolean;
  hidden: boolean;
  protectReason: string;
}

const EMPTY_SUMMARY: RunningAppsSummaryDTO = {
  total: 0,
  locked: 0,
  protected: 0,
  unlocked: 0,
  reclaimableBytes: 0,
};

function normalizeKey(key: string): string {
  return key.trim().toLowerCase();
}

export function appRowKey(app: RunningAppDTO): string {
  return app.lockKey || `pid:${app.pid}`;
}

/** Aggregates multiple instances of one app (same lock key) into one row. */
export function aggregateRunningApps(apps: RunningAppDTO[]): RunningAppRow[] {
  const groups = new Map<string, RunningAppRow>();
  for (const app of apps) {
    const key = appRowKey(app);
    const id = normalizeKey(key);
    let row = groups.get(id);
    if (!row) {
      row = {
        key,
        name: app.name || app.bundleId || key,
        bundleId: app.bundleId || "",
        bundlePath: app.bundlePath || "",
        pids: [],
        instanceCount: 0,
        memoryBytes: 0,
        cpuPercent: 0,
        locked: false,
        protected: false,
        system: false,
        hidden: false,
        protectReason: "",
      };
      groups.set(id, row);
    }
    row.pids.push(app.pid);
    row.instanceCount += 1;
    row.memoryBytes += app.rssBytes || 0;
    row.cpuPercent += app.cpuPercent || 0;
    row.locked = row.locked || app.locked;
    row.protected = row.protected || app.protected;
    row.system = row.system || app.protected;
    row.hidden = row.hidden || app.hidden;
    if (!row.protectReason && app.protectReason) row.protectReason = app.protectReason;
    if ((!row.name || row.name === row.bundleId) && app.name) row.name = app.name;
    if (!row.bundleId && app.bundleId) row.bundleId = app.bundleId;
    if (!row.bundlePath && app.bundlePath) row.bundlePath = app.bundlePath;
  }
  return [...groups.values()].sort((a, b) => {
    if (b.memoryBytes !== a.memoryBytes) return b.memoryBytes - a.memoryBytes;
    return a.name.localeCompare(b.name);
  });
}

export const runningSummary = derived<RunningAppsSummaryDTO>(
  () => runningSnapshot.value?.summary ?? EMPTY_SUMMARY,
);

export const runningAppRows = derived<RunningAppRow[]>(() =>
  aggregateRunningApps(runningSnapshot.value?.apps ?? []),
);

/** Saved locks whose app is not currently running (available for offline unlock). */
export const offlineRunningLocks = derived(() => {
  const active = new Set<string>();
  for (const app of runningSnapshot.value?.apps ?? []) {
    active.add(normalizeKey(appRowKey(app)));
  }
  return (runningSnapshot.value?.locks ?? []).filter(lock => !active.has(normalizeKey(lock.lockKey)));
});

/** Distinct needs_attention targets from the latest sweep report. */
export const runningNeedsAttention = derived<SweepResultDTO[]>(() => {
  const report = runningSweepReport.value;
  if (!report) return [];
  const results =
    report.needsAttention && report.needsAttention.length > 0
      ? report.needsAttention
      : report.results.filter(result => result.status === "needs_attention");
  const seen = new Set<string>();
  const out: SweepResultDTO[] = [];
  for (const result of results) {
    const key = result.lockKey || `pid:${result.pid}`;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push({ ...result, lockKey: key });
  }
  return out;
});

export function applyRunningAppsSnapshot(next: RunningAppsSnapshotDTO): void {
  runningSnapshot.value = next;
  runningError.value = "";
}

export async function loadRunningApps(): Promise<RunningAppsSnapshotDTO | null> {
  runningBusy.value = true;
  runningError.value = "";
  try {
    const snapshot = await bridgeApi.getRunningApps();
    applyRunningAppsSnapshot(snapshot);
    return snapshot;
  } catch (error) {
    runningError.value = errorMessage(error, "Running apps are unavailable");
    return null;
  } finally {
    runningBusy.value = false;
  }
}

export async function toggleRunningAppLock(
  lockKey: string,
  locked: boolean,
): Promise<RunningAppsSnapshotDTO | null> {
  if (runningBusy.value) return null;
  runningBusy.value = true;
  runningError.value = "";
  try {
    const snapshot = await bridgeApi.setAppLock({ lockKey, locked });
    applyRunningAppsSnapshot(snapshot);
    return snapshot;
  } catch (error) {
    runningError.value = errorMessage(error, "Could not update the app lock");
    return null;
  } finally {
    runningBusy.value = false;
  }
}

export async function lockCurrentRunningApps(
  excludeKeys: string[] = [],
): Promise<RunningAppsSnapshotDTO | null> {
  if (runningBusy.value) return null;
  runningBusy.value = true;
  runningError.value = "";
  const req: LockCurrentAppsRequestDTO = excludeKeys.length > 0 ? { excludeKeys } : {};
  try {
    const snapshot = await bridgeApi.lockCurrentApps(req);
    applyRunningAppsSnapshot(snapshot);
    return snapshot;
  } catch (error) {
    runningError.value = errorMessage(error, "Could not lock current apps");
    return null;
  } finally {
    runningBusy.value = false;
  }
}

export async function sweepRunningApps(
  req: SweepAppsRequestDTO = {},
): Promise<SweepReportDTO | null> {
  if (runningSweepBusy.value) return null;
  runningSweepBusy.value = true;
  runningSweepError.value = "";
  runningSweepReport.value = null;
  try {
    const report = await bridgeApi.sweepApps(req);
    runningSweepReport.value = report;
    if (!req.dryRun) {
      try {
        applyRunningAppsSnapshot(await bridgeApi.getRunningApps());
      } catch {
        // The event broadcast still refreshes connected windows; the sweep
        // result itself is valid even if the follow-up read fails.
      }
    }
    return report;
  } catch (error) {
    runningSweepError.value = errorMessage(error, "Sweep failed");
    return null;
  } finally {
    runningSweepBusy.value = false;
  }
}

/** Quit a single running app through the same safe sweep pipeline. */
export async function quitRunningApp(lockKey: string): Promise<SweepReportDTO | null> {
  return sweepRunningApps({ onlyKeys: [lockKey] });
}

/** Force-quit only the leftovers from the latest sweep report. */
export async function forceQuitNeedsAttention(): Promise<SweepReportDTO | null> {
  const keys = runningNeedsAttention.value.map(item => item.lockKey).filter(Boolean);
  if (keys.length === 0) return null;
  return sweepRunningApps({ onlyKeys: keys, force: true });
}

export function resetRunningState(): void {
  runningSnapshot.value = null;
  runningError.value = "";
  runningBusy.value = false;
  runningSweepReport.value = null;
  runningSweepError.value = "";
  runningSweepBusy.value = false;
}

// Convenience aliases matching the naming used by the other stores/tests.
export const refreshRunningApps = loadRunningApps;
export const resetRunningAppsState = resetRunningState;
export const runningAppsSnapshot = runningSnapshot;
