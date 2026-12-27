// Upgrades workspace: scan, per-item selection, plan preview, and execution.

import { derived, signal } from "meowjsx/signal";
import * as bridgeApi from "./bridge";
import {
  errorMessage,
  UPGRADE_GROUPS,
  upgradeGroupFor,
  type UpgradeGroupId,
} from "./format";
import { beginOperation, endOperation } from "./operations-store";
import { ensureRegistryLoaded, registry } from "./registry-store";
import { refreshTelemetry } from "./telemetry-store";
import type { ExecuteReportDTO, ItemDTO, PlanDTO, ScanEntryDTO, ScanReportDTO } from "./types";

export interface UpgradeEntryItems {
  entry: ScanEntryDTO;
  items: ItemDTO[];
}

export interface UpgradeGroupSection {
  id: UpgradeGroupId;
  label: string;
  entries: UpgradeEntryItems[];
  count: number;
}

export const upgradesScan = signal<ScanReportDTO | null>(null);
export const upgradesScanning = signal(false);
export const upgradesScanError = signal("");
export const upgradesSelected = signal<Record<string, string[]>>({});
export const upgradesExpanded = signal<ReadonlySet<string>>(new Set());
export const upgradesPlan = signal<PlanDTO | null>(null);
export const upgradesPlanning = signal(false);
export const upgradesPlanError = signal("");
export const upgradesExecuting = signal(false);
export const upgradesExecuteError = signal("");
export const upgradesReport = signal<ExecuteReportDTO | null>(null);
export const upgradesOpenResults = signal<ReadonlySet<string>>(new Set());

export function invalidateUpgradesPlan(): void {
  upgradesPlan.value = null;
  upgradesPlanError.value = "";
  upgradesReport.value = null;
  upgradesExecuteError.value = "";
}

function selectAllUpgradeItems(scan: ScanReportDTO): Record<string, string[]> {
  const selection: Record<string, string[]> = {};
  for (const entry of scan.entries) {
    if (entry.kind !== "upgrade" || entry.items.length === 0) continue;
    selection[entry.entryId] = entry.items.map(item => item.id);
  }
  return selection;
}

export const upgradesGroups = derived<UpgradeGroupSection[]>(() => {
  const scan = upgradesScan.value;
  if (!scan) return [];
  const registryByID = new Map((registry.value?.entries ?? []).map(entry => [entry.id, entry]));
  const sections: UpgradeGroupSection[] = UPGRADE_GROUPS.map(group => ({
    id: group.id,
    label: group.label,
    entries: [],
    count: 0,
  }));
  for (const entry of scan.entries) {
    if (entry.kind !== "upgrade") continue;
    const registryEntry = registryByID.get(entry.entryId);
    const groupId = upgradeGroupFor({
      id: entry.entryId,
      name: entry.entryName,
      category: registryEntry?.category ?? entry.category,
      tags: registryEntry?.tags,
      primitiveType: registryEntry?.primitive.type,
    });
    if (entry.items.length === 0 && entry.diagnostics.length === 0) continue;
    const section = sections.find(item => item.id === groupId);
    if (!section) continue;
    section.entries.push({ entry, items: entry.items });
    section.count += entry.items.length;
  }
  return sections.filter(section => section.entries.length > 0);
});

export const upgradesSelectedCount = derived(() => {
  let count = 0;
  for (const ids of Object.values(upgradesSelected.value)) count += ids.length;
  return count;
});

export const upgradesCanPlan = derived(
  () => upgradesSelectedCount.value > 0 && !upgradesScanning.value && !upgradesPlanning.value && !upgradesExecuting.value,
);

export const upgradesCanExecute = derived(
  () => upgradesSelectedCount.value > 0 && !upgradesScanning.value && !upgradesPlanning.value && !upgradesExecuting.value,
);

export function isUpgradeItemSelected(entryId: string, itemId: string): boolean {
  return (upgradesSelected.value[entryId] ?? []).includes(itemId);
}

export function toggleUpgradeItem(entryId: string, itemId: string, selected?: boolean): void {
  const current = upgradesSelected.value[entryId] ?? [];
  const want = selected ?? !current.includes(itemId);
  const next = new Set(current);
  if (want) next.add(itemId);
  else next.delete(itemId);
  const updated: Record<string, string[]> = { ...upgradesSelected.value };
  if (next.size > 0) updated[entryId] = [...next];
  else delete updated[entryId];
  upgradesSelected.value = updated;
  invalidateUpgradesPlan();
}

export function setUpgradeEntrySelected(entryId: string, selected: boolean): void {
  const scan = upgradesScan.value;
  const entry = scan?.entries.find(item => item.entryId === entryId);
  const updated: Record<string, string[]> = { ...upgradesSelected.value };
  if (selected && entry && entry.items.length > 0) updated[entryId] = entry.items.map(item => item.id);
  else delete updated[entryId];
  upgradesSelected.value = updated;
  invalidateUpgradesPlan();
}

export function toggleUpgradeExpanded(entryId: string): void {
  const next = new Set(upgradesExpanded.value);
  if (next.has(entryId)) next.delete(entryId);
  else next.add(entryId);
  upgradesExpanded.value = next;
}

export function toggleUpgradeResult(key: string): void {
  const next = new Set(upgradesOpenResults.value);
  if (next.has(key)) next.delete(key);
  else next.add(key);
  upgradesOpenResults.value = next;
}

export function upgradeSelectionPayload(): { entryIds: string[]; itemIds: Record<string, string[]> } {
  const scan = upgradesScan.value;
  const entryIds: string[] = [];
  const itemIds: Record<string, string[]> = {};
  if (!scan) return { entryIds, itemIds };
  for (const entry of scan.entries) {
    if (entry.kind !== "upgrade") continue;
    const selectedSet = new Set(upgradesSelected.value[entry.entryId] ?? []);
    const ordered = entry.items.filter(item => selectedSet.has(item.id)).map(item => item.id);
    if (ordered.length === 0) continue;
    entryIds.push(entry.entryId);
    itemIds[entry.entryId] = ordered;
  }
  return { entryIds, itemIds };
}

export async function scanUpgrades(): Promise<ScanReportDTO | null> {
  if (upgradesScanning.value) return null;
  upgradesScanning.value = true;
  upgradesScanError.value = "";
  invalidateUpgradesPlan();
  beginOperation("upgrades-scan");
  try {
    const [report] = await Promise.all([
      bridgeApi.scan({ kind: "upgrade" }),
      ensureRegistryLoaded().catch(() => null),
    ]);
    upgradesScan.value = report;
    upgradesSelected.value = selectAllUpgradeItems(report);
    upgradesExpanded.value = new Set();
    upgradesOpenResults.value = new Set();
    return report;
  } catch (error) {
    upgradesScanError.value = errorMessage(error, "Upgrade scan failed");
    return null;
  } finally {
    endOperation("upgrades-scan");
    upgradesScanning.value = false;
  }
}

export async function planUpgrades(): Promise<PlanDTO | null> {
  if (upgradesPlanning.value || upgradesExecuting.value) return null;
  const scan = upgradesScan.value;
  if (!scan) {
    upgradesPlanError.value = "Run Scan Upgrades before previewing a plan.";
    return null;
  }
  const payload = upgradeSelectionPayload();
  if (payload.entryIds.length === 0) {
    upgradesPlanError.value = "Select at least one upgrade item.";
    return null;
  }
  upgradesPlanning.value = true;
  upgradesPlanError.value = "";
  upgradesReport.value = null;
  upgradesExecuteError.value = "";
  beginOperation("upgrades-plan");
  try {
    const plan = await bridgeApi.plan({
      scanId: scan.scanId,
      entryIds: payload.entryIds,
      itemIds: payload.itemIds,
      dryRun: true,
      includeBlocked: true,
      confirmCaution: true,
    });
    upgradesPlan.value = plan;
    return plan;
  } catch (error) {
    upgradesPlanError.value = errorMessage(error, "Could not build an upgrade plan");
    return null;
  } finally {
    endOperation("upgrades-plan");
    upgradesPlanning.value = false;
  }
}

export async function executeUpgradesAction(): Promise<ExecuteReportDTO | null> {
  if (upgradesExecuting.value) return null;
  const scan = upgradesScan.value;
  if (!scan) {
    upgradesExecuteError.value = "Run Scan Upgrades first.";
    return null;
  }
  const payload = upgradeSelectionPayload();
  if (payload.entryIds.length === 0) {
    upgradesExecuteError.value = "Select at least one upgrade item.";
    return null;
  }
  upgradesExecuting.value = true;
  upgradesExecuteError.value = "";
  upgradesReport.value = null;
  beginOperation("upgrades-execute");
  try {
    const report = await bridgeApi.executeUpgrade({
      scanId: scan.scanId,
      entryIds: payload.entryIds,
      itemIds: payload.itemIds,
      confirmCaution: true,
    });
    upgradesReport.value = report;
    upgradesPlan.value = null;
    const openKeys = new Set<string>();
    for (const entry of report.entries) {
      for (const result of entry.results) openKeys.add(`${entry.entryId}:${result.item.id}`);
    }
    upgradesOpenResults.value = openKeys;
    void refreshTelemetry();
    return report;
  } catch (error) {
    upgradesExecuteError.value = errorMessage(error, "Upgrade execution failed");
    return null;
  } finally {
    endOperation("upgrades-execute");
    upgradesExecuting.value = false;
  }
}

/** Resets all upgrade state (used by tests). */
export function resetUpgradesState(): void {
  upgradesScan.value = null;
  upgradesScanning.value = false;
  upgradesScanError.value = "";
  upgradesSelected.value = {};
  upgradesExpanded.value = new Set();
  upgradesPlan.value = null;
  upgradesPlanning.value = false;
  upgradesPlanError.value = "";
  upgradesExecuting.value = false;
  upgradesExecuteError.value = "";
  upgradesReport.value = null;
  upgradesOpenResults.value = new Set();
}
