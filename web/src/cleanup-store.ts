// Cleanup workspace: scan, selection, dry-run plan preview, and execution.

import { derived, signal } from "meowjsx/signal";
import * as bridgeApi from "./bridge";
import {
  cleanupEntriesOf,
  cleanupSelectableEntryIds,
  errorMessage,
  planNeedsRiskConfirmation,
} from "./format";
import { activeOperation, beginOperation, endOperation } from "./operations-store";
import { ensureRegistryLoaded } from "./registry-store";
import { refreshTelemetry } from "./telemetry-store";
import type { ExecuteReportDTO, PlanDTO, ScanEntryDTO, ScanReportDTO } from "./types";

export const cleanupScan = signal<ScanReportDTO | null>(null);
export const cleanupScanning = signal(false);
export const cleanupScanError = signal("");
export const cleanupBypassCache = signal(false);
export const cleanupCategory = signal("all");
export const cleanupQuery = signal("");
export const cleanupSelectedIds = signal<ReadonlySet<string>>(new Set());
export const cleanupExpandedIds = signal<ReadonlySet<string>>(new Set());
export const cleanupPlan = signal<PlanDTO | null>(null);
export const cleanupPlanning = signal(false);
export const cleanupPlanError = signal("");
export const cleanupRiskConfirmed = signal(false);
export const cleanupExecuting = signal(false);
export const cleanupExecuteError = signal("");
export const cleanupReport = signal<ExecuteReportDTO | null>(null);

export const cleanupEntries = derived<ScanEntryDTO[]>(() => cleanupEntriesOf(cleanupScan.value));
export const cleanupSelectableIds = derived<string[]>(() => cleanupSelectableEntryIds(cleanupEntries.value));
export const cleanupPlanNeedsConfirmation = derived(() => {
  const plan = cleanupPlan.value;
  return plan ? planNeedsRiskConfirmation(plan) : false;
});
export const cleanupCanPlan = derived(
  () => cleanupSelectedIds.value.size > 0 && !cleanupScanning.value && !cleanupPlanning.value && !cleanupExecuting.value,
);
export const cleanupCanExecute = derived(() => {
  const plan = cleanupPlan.value;
  if (!plan || cleanupScanning.value || cleanupPlanning.value || cleanupExecuting.value) return false;
  if (planNeedsRiskConfirmation(plan) && !cleanupRiskConfirmed.value) return false;
  return true;
});

function invalidateCleanupPlan(): void {
  cleanupPlan.value = null;
  cleanupRiskConfirmed.value = false;
  cleanupPlanError.value = "";
  cleanupReport.value = null;
  cleanupExecuteError.value = "";
}

export function toggleCleanupEntry(entryId: string, selected?: boolean): void {
  const next = new Set(cleanupSelectedIds.value);
  const want = selected ?? !next.has(entryId);
  if (want) next.add(entryId);
  else next.delete(entryId);
  cleanupSelectedIds.value = next;
  invalidateCleanupPlan();
}

export function setAllCleanupSelected(selected: boolean): void {
  cleanupSelectedIds.value = selected ? new Set(cleanupSelectableIds.value) : new Set<string>();
  invalidateCleanupPlan();
}

export function toggleCleanupExpanded(entryId: string): void {
  const next = new Set(cleanupExpandedIds.value);
  if (next.has(entryId)) next.delete(entryId);
  else next.add(entryId);
  cleanupExpandedIds.value = next;
}

export function setCleanupBypassCache(enabled: boolean): void {
  cleanupBypassCache.value = enabled;
}

export function setCleanupCategory(category: string): void {
  cleanupCategory.value = category;
}

export function setCleanupQuery(query: string): void {
  cleanupQuery.value = query;
}

export async function scanCleanup(options: { bypassCache?: boolean } = {}): Promise<ScanReportDTO | null> {
  if (cleanupScanning.value) return null;
  cleanupScanning.value = true;
  cleanupScanError.value = "";
  cleanupPlan.value = null;
  cleanupPlanError.value = "";
  cleanupRiskConfirmed.value = false;
  cleanupReport.value = null;
  cleanupExecuteError.value = "";
  beginOperation("cleanup-scan");
  const bypass = options.bypassCache ?? cleanupBypassCache.value;
  try {
    const [report] = await Promise.all([
      bridgeApi.scan({ kind: "cleanup", bypassCache: bypass }),
      ensureRegistryLoaded().catch(() => null),
    ]);
    cleanupScan.value = report;
    const entries = cleanupEntriesOf(report);
    cleanupSelectedIds.value = new Set(cleanupSelectableEntryIds(entries));
    cleanupExpandedIds.value = new Set();
    const categories = new Set(entries.map(entry => entry.category));
    if (cleanupCategory.value !== "all" && !categories.has(cleanupCategory.value)) {
      cleanupCategory.value = "all";
    }
    return report;
  } catch (error) {
    cleanupScanError.value = errorMessage(error, "Cleanup scan failed");
    return null;
  } finally {
    endOperation("cleanup-scan");
    cleanupScanning.value = false;
  }
}

function cleanupOperationInProgress(): boolean {
  if (cleanupScanning.value || cleanupPlanning.value || cleanupExecuting.value) return true;
  switch (activeOperation.value) {
    case "cleanup-scan":
    case "cleanup-plan":
    case "cleanup-execute":
    case "scan-all":
      return true;
    default:
      return false;
  }
}

/** Adopts a Scan All report for cleanup review without running a new scan.
 * Refuses to overwrite an in-progress cleanup or scan operation. */
export function adoptCleanupScan(report: ScanReportDTO): boolean {
  if (cleanupOperationInProgress()) return false;
  const entries = cleanupEntriesOf(report);
  cleanupScan.value = { ...report, entries };
  cleanupScanError.value = "";
  cleanupPlan.value = null;
  cleanupPlanError.value = "";
  cleanupRiskConfirmed.value = false;
  cleanupReport.value = null;
  cleanupExecuteError.value = "";
  cleanupCategory.value = "all";
  cleanupQuery.value = "";
  cleanupExpandedIds.value = new Set();
  cleanupSelectedIds.value = new Set(cleanupSelectableEntryIds(entries));
  return true;
}

export async function planCleanup(): Promise<PlanDTO | null> {
  if (cleanupPlanning.value || cleanupExecuting.value) return null;
  const scan = cleanupScan.value;
  if (!scan) {
    cleanupPlanError.value = "Run Scan Cleanup before previewing a plan.";
    return null;
  }
  const entryIds = cleanupSelectableIds.value.filter(id => cleanupSelectedIds.value.has(id));
  if (entryIds.length === 0) {
    cleanupPlanError.value = "Select at least one cleanup entry.";
    return null;
  }
  cleanupPlanning.value = true;
  cleanupPlanError.value = "";
  cleanupRiskConfirmed.value = false;
  cleanupReport.value = null;
  cleanupExecuteError.value = "";
  beginOperation("cleanup-plan");
  try {
    const plan = await bridgeApi.plan({
      scanId: scan.scanId,
      entryIds,
      dryRun: true,
      includeBlocked: true,
    });
    cleanupPlan.value = plan;
    return plan;
  } catch (error) {
    cleanupPlanError.value = errorMessage(error, "Could not build a cleanup plan");
    return null;
  } finally {
    endOperation("cleanup-plan");
    cleanupPlanning.value = false;
  }
}

export function setCleanupRiskConfirmed(confirmed: boolean): void {
  cleanupRiskConfirmed.value = confirmed;
}

export function discardCleanupPlan(): void {
  cleanupPlan.value = null;
  cleanupRiskConfirmed.value = false;
  cleanupPlanError.value = "";
  cleanupExecuteError.value = "";
}

export async function executeCleanupAction(): Promise<ExecuteReportDTO | null> {
  if (cleanupExecuting.value) return null;
  const plan = cleanupPlan.value;
  if (!plan) {
    cleanupExecuteError.value = "Preview a plan before executing.";
    return null;
  }
  if (planNeedsRiskConfirmation(plan) && !cleanupRiskConfirmed.value) {
    cleanupExecuteError.value = "Confirm the caution/destructive entries before executing.";
    return null;
  }
  cleanupExecuting.value = true;
  cleanupExecuteError.value = "";
  cleanupReport.value = null;
  beginOperation("cleanup-execute");
  try {
    // Execute from the scan rather than the stored dry-run plan: the engine
    // treats a plan built with dryRun=true as a dry run forever.
    const report = await bridgeApi.executeCleanup({
      scanId: plan.scanId,
      entryIds: plan.entries.map(entry => entry.entryId),
      confirmCaution: cleanupRiskConfirmed.value,
      confirmDestructive: cleanupRiskConfirmed.value,
      requireCautionConfirmation: true,
    });
    cleanupReport.value = report;
    cleanupPlan.value = null;
    cleanupRiskConfirmed.value = false;
    void refreshTelemetry();
    return report;
  } catch (error) {
    cleanupExecuteError.value = errorMessage(error, "Cleanup execution failed");
    return null;
  } finally {
    endOperation("cleanup-execute");
    cleanupExecuting.value = false;
  }
}

/** Resets all cleanup state (used by tests). */
export function resetCleanupState(): void {
  cleanupScan.value = null;
  cleanupScanning.value = false;
  cleanupScanError.value = "";
  cleanupBypassCache.value = false;
  cleanupCategory.value = "all";
  cleanupQuery.value = "";
  cleanupSelectedIds.value = new Set();
  cleanupExpandedIds.value = new Set();
  cleanupPlan.value = null;
  cleanupPlanning.value = false;
  cleanupPlanError.value = "";
  cleanupRiskConfirmed.value = false;
  cleanupExecuting.value = false;
  cleanupExecuteError.value = "";
  cleanupReport.value = null;
}
