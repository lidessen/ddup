import { beforeEach, describe, expect, test } from "bun:test";
import { h } from "meowjsx";
import { renderToHtml } from "meowjsx/web";
import * as preview from "./preview-bridge";
import { bridge } from "./bridge";
import { activeView } from "./navigation";
import { formatBytes, cleanupSelectionBytes } from "./format";
import { CleanupView } from "./blocks/cleanup-view";
import { OverviewView } from "./blocks/overview-view";
import {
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
  cleanupSelectableIds,
  cleanupSelectedIds,
  planCleanup,
  resetCleanupState,
  scanCleanup,
  setCleanupCategory,
  setCleanupQuery,
  setCleanupRiskConfirmed,
  toggleCleanupExpanded,
} from "./cleanup-store";
import {
  resetMaintenanceState,
  reviewScanAllInCleanup,
  runScanAll,
  scanAllError,
  scanAllReport,
  scanAllRunning,
} from "./maintenance-store";
import {
  beginOperation,
  endOperation,
  resetOperationsState,
} from "./operations-store";
import { refreshTelemetry, resetTelemetryState } from "./telemetry-store";
import type { ScanReportDTO } from "./types";

interface VNodeLike {
  type: unknown;
  props?: Record<string, unknown>;
}

function collectVNodes(node: unknown, out: VNodeLike[] = []): VNodeLike[] {
  if (node === null || node === undefined) return out;
  if (Array.isArray(node)) {
    for (const child of node) collectVNodes(child, out);
    return out;
  }
  if (typeof node === "object") {
    if ("value" in node && typeof (node as { subscribe?: unknown }).subscribe === "function") {
      collectVNodes((node as { value: unknown }).value, out);
      return out;
    }
    const vnode = node as VNodeLike;
    if (vnode.type) {
      out.push(vnode);
      if (typeof vnode.type === "function") {
        collectVNodes((vnode.type as (props: Record<string, unknown>) => unknown)(vnode.props ?? {}), out);
      } else if (vnode.props && vnode.props.children !== undefined) {
        collectVNodes(vnode.props.children, out);
      }
    }
  }
  return out;
}

function findVNodeByProp(node: unknown, prop: string, value: unknown): VNodeLike | undefined {
  return collectVNodes(node).find(candidate => candidate.props && candidate.props[prop] === value);
}

beforeEach(() => {
  preview.resetPreviewBridgeState();
  resetCleanupState();
  resetMaintenanceState();
  resetOperationsState();
  resetTelemetryState();
  activeView.value = "overview";
});

describe("cleanup and overview wording", () => {
  test("cleanup selection summary says selected size without changing the byte total", async () => {
    await scanCleanup();
    const html = renderToHtml(h(CleanupView, null));
    const selectedCount = cleanupSelectedIds.value.size;
    const selectableCount = cleanupSelectableIds.value.length;
    const total = formatBytes(cleanupSelectionBytes(cleanupEntries.value, cleanupSelectedIds.value));
    expect(html).toContain(`${selectedCount} of ${selectableCount} selected`);
    expect(html).toContain(`<span class="mono">${total}</span> selected size`);
    expect(html).not.toContain("</span> reclaimable");
  });

  test("overview scan result reports found bytes while plan Estimated excludes blocked items", async () => {
    await refreshTelemetry();
    const report = await runScanAll();
    expect(report).not.toBeNull();
    const html = renderToHtml(h(OverviewView, null));
    expect(html).toContain(`<span class="mono">${formatBytes(report!.totalBytes)}</span> found`);
    expect(html).not.toContain("</span> reclaimable");
    expect(html).toContain("Review in Cleanup");

    expect(reviewScanAllInCleanup()).toBe(true);
    const plan = await planCleanup();
    expect(plan).not.toBeNull();
    const allSelectedBytes = plan!.entries
      .flatMap(entry => entry.items)
      .filter(item => item.selected)
      .reduce((sum, item) => sum + item.item.bytes, 0);
    const executableBytes = plan!.entries
      .flatMap(entry => entry.items)
      .filter(item => item.executable)
      .reduce((sum, item) => sum + item.item.bytes, 0);
    expect(plan!.summary.blockedItems).toBeGreaterThan(0);
    expect(allSelectedBytes).toBeGreaterThan(executableBytes);
    expect(plan!.summary.estimatedBytes).toBe(executableBytes);
  });
});

describe("Review in Cleanup handoff", () => {
  test("clicking Review in Cleanup adopts the Scan All scanId and clears stale cleanup state", async () => {
    await refreshTelemetry();
    await scanCleanup();
    const oldScan = cleanupScan.value!;
    await planCleanup();
    setCleanupRiskConfirmed(true);
    setCleanupCategory("xcode");
    setCleanupQuery("derived");
    toggleCleanupExpanded("homebrew-cache");
    cleanupPlanError.value = "stale plan error";
    cleanupExecuteError.value = "stale execute error";
    cleanupScanError.value = "stale scan error";

    const scanAll = await runScanAll();
    expect(scanAll).not.toBeNull();
    expect(scanAllReport.value?.scanId).toBe(scanAll!.scanId);
    // Scan completion alone must not touch cleanup state.
    expect(cleanupScan.value).toBe(oldScan);
    expect(cleanupPlan.value).not.toBeNull();
    expect(cleanupRiskConfirmed.value).toBe(true);
    expect(cleanupCategory.value).toBe("xcode");
    expect(cleanupQuery.value).toBe("derived");

    const originalPlan = bridge.plan;
    const originalExecute = bridge.executeCleanup;
    const originalScan = bridge.scan;
    let planCalls = 0;
    let executeCalls = 0;
    let scanCalls = 0;
    bridge.plan = request => {
      planCalls += 1;
      return originalPlan(request);
    };
    bridge.executeCleanup = request => {
      executeCalls += 1;
      return originalExecute(request);
    };
    bridge.scan = request => {
      scanCalls += 1;
      return originalScan(request);
    };
    try {
      const link = findVNodeByProp(OverviewView(), "href", "#cleanup");
      expect(link).toBeDefined();
      expect(typeof link?.props?.onClick).toBe("function");
      let prevented = false;
      (link?.props?.onClick as (event?: { preventDefault: () => void }) => void)({
        preventDefault: () => {
          prevented = true;
        },
      });
      expect(prevented).toBe(true);
      expect(activeView.value).toBe("cleanup");

      expect(cleanupScan.value?.scanId).toBe(scanAll!.scanId);
      expect(cleanupScan.value?.scanId).not.toBe(oldScan.scanId);
      expect(cleanupScan.value?.entries.every(entry => entry.kind === "cleanup")).toBe(true);
      expect(cleanupEntries.value.length).toBeGreaterThan(0);
      expect(cleanupPlan.value).toBeNull();
      expect(cleanupRiskConfirmed.value).toBe(false);
      expect(cleanupCategory.value).toBe("all");
      expect(cleanupQuery.value).toBe("");
      expect(cleanupExpandedIds.value.size).toBe(0);
      expect(cleanupPlanError.value).toBe("");
      expect(cleanupExecuteError.value).toBe("");
      expect(cleanupScanError.value).toBe("");
      expect(cleanupReport.value).toBeNull();
      expect(cleanupSelectedIds.value.size).toBe(cleanupSelectableIds.value.length);
      expect(cleanupExecuting.value).toBe(false);
      // Handoff neither rescans nor previews nor executes automatically.
      expect(scanCalls).toBe(0);
      expect(planCalls).toBe(0);
      expect(executeCalls).toBe(0);
    } finally {
      bridge.plan = originalPlan;
      bridge.executeCleanup = originalExecute;
      bridge.scan = originalScan;
    }

    const plan = await planCleanup();
    expect(plan).not.toBeNull();
    expect(plan!.scanId).toBe(scanAll!.scanId);
    expect(plan!.entries.every(entry => entry.kind === "cleanup")).toBe(true);
  });

  test("handoff is refused while a cleanup operation is in progress", async () => {
    await refreshTelemetry();
    await scanCleanup();
    const oldScan = cleanupScan.value!;
    await planCleanup();
    const stalePlan = cleanupPlan.value!;
    cleanupRiskConfirmed.value = true;
    setCleanupCategory("xcode");
    setCleanupQuery("derived");
    const scanAll = await runScanAll();
    expect(scanAll).not.toBeNull();

    for (const flag of [cleanupScanning, cleanupPlanning, cleanupExecuting]) {
      flag.value = true;
      expect(reviewScanAllInCleanup()).toBe(false);
      expect(cleanupScan.value).toBe(oldScan);
      expect(cleanupPlan.value).toBe(stalePlan);
      expect(cleanupRiskConfirmed.value).toBe(true);
      expect(cleanupCategory.value).toBe("xcode");
      expect(cleanupQuery.value).toBe("derived");
      flag.value = false;
    }

    beginOperation("cleanup-execute");
    try {
      expect(reviewScanAllInCleanup()).toBe(false);
      expect(cleanupScan.value).toBe(oldScan);
      expect(cleanupPlan.value).toBe(stalePlan);
    } finally {
      endOperation("cleanup-execute");
    }
  });

  test("Review in Cleanup only hands off on an explicit click", async () => {
    await refreshTelemetry();
    const report = await runScanAll();
    expect(report).not.toBeNull();
    expect(cleanupScan.value).toBeNull();
    expect(cleanupSelectedIds.value.size).toBe(0);
    expect(cleanupPlan.value).toBeNull();
  });

  test("Scan All failure or a new scan hides the previous report", async () => {
    await refreshTelemetry();
    const first = await runScanAll();
    expect(first).not.toBeNull();
    expect(scanAllReport.value?.scanId).toBe(first!.scanId);

    const originalScan = bridge.scan;
    let rejectScan: ((error: Error) => void) | undefined;
    bridge.scan = () =>
      new Promise<ScanReportDTO>((_, reject) => {
        rejectScan = reject;
      });
    try {
      const pending = runScanAll();
      // Starting a new scan clears the previous report immediately.
      expect(scanAllReport.value).toBeNull();
      expect(scanAllRunning.value).toBe(true);
      const duringHtml = renderToHtml(h(OverviewView, null));
      expect(duringHtml).not.toContain('class="scan-result"');
      expect(duringHtml).not.toContain("Review in Cleanup");
      rejectScan!(new Error("scan exploded"));
      expect(await pending).toBeNull();
      expect(scanAllReport.value).toBeNull();
      expect(scanAllError.value).toContain("scan exploded");
      expect(scanAllRunning.value).toBe(false);
      const afterHtml = renderToHtml(h(OverviewView, null));
      expect(afterHtml).not.toContain('class="scan-result"');
      expect(afterHtml).not.toContain("Review in Cleanup");
      expect(afterHtml).toContain("scan exploded");
    } finally {
      bridge.scan = originalScan;
    }
  });
});
