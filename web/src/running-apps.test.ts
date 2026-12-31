import { beforeEach, describe, expect, test } from "bun:test";
import { h } from "meowjsx";
import { renderToHtml } from "meowjsx/web";
import * as preview from "./preview-bridge";
import { PopoverView } from "./blocks/popover-view";
import { OverviewView } from "./blocks/overview-view";
import { resetDisclosures } from "./blocks/shared";
import { installEventSubscriptions, resetOperationsState } from "./operations-store";
import {
  aggregateRunningApps,
  forceQuitNeedsAttention,
  loadRunningApps,
  lockCurrentRunningApps,
  offlineRunningLocks,
  quitRunningApp,
  resetRunningState,
  runningAppRows,
  runningNeedsAttention,
  runningSnapshot,
  runningSweepReport,
  sweepRunningApps,
  toggleRunningAppLock,
} from "./running-store";
import { refreshTelemetry, resetTelemetryState } from "./telemetry-store";

beforeEach(() => {
  preview.resetPreviewBridgeState();
  resetTelemetryState();
  resetOperationsState();
  resetRunningState();
  resetDisclosures();
});

describe("running store", () => {
  test("aggregates multi-instance apps and computes offline saved locks", async () => {
    const snap = await loadRunningApps();
    expect(snap).not.toBeNull();
    expect(runningSnapshot.value?.summary.total).toBeLessThan(snap!.apps.length);
    const helper = runningAppRows.value.find(row => row.key === "bundle:com.preview.helper");
    expect(helper).toBeDefined();
    expect(helper!.instanceCount).toBe(2);
    expect(helper!.memoryBytes).toBe(150 * 1024 ** 2);
    expect(helper!.hidden).toBe(true);
    const finder = runningAppRows.value.find(row => row.key === "bundle:com.apple.finder");
    expect(finder?.system).toBe(true);
    expect(finder?.protected).toBe(true);
    expect(offlineRunningLocks.value.map(lock => lock.lockKey)).toEqual(["bundle:com.preview.legacy"]);
  });

  test("aggregateRunningApps handles apps without a lock key", () => {
    const rows = aggregateRunningApps([
      {
        pid: 42,
        name: "No Key",
        bundleId: "",
        bundlePath: "",
        execPath: "",
        type: "foreground",
        hidden: false,
        inFront: false,
        cpuPercent: 0,
        rssBytes: 10,
        lockKey: "",
        locked: false,
        protected: false,
      },
    ]);
    expect(rows).toHaveLength(1);
    expect(rows[0].key).toBe("pid:42");
  });

  test("lock toggles, lock current, sweep, force quit and single quit update shared state", async () => {
    await loadRunningApps();
    const locked = await toggleRunningAppLock("bundle:com.apple.Safari", true);
    expect(locked?.summary.locked).toBe(2);
    expect(runningAppRows.value.find(row => row.key === "bundle:com.apple.Safari")?.locked).toBe(true);

    const current = await lockCurrentRunningApps(["bundle:com.preview.notes"]);
    expect(current?.summary.unlocked).toBe(1);
    expect(runningAppRows.value.find(row => row.key === "bundle:com.preview.notes")?.locked).toBe(false);

    // Unlock everything except one app so the sweep has targets.
    const snapshot = runningSnapshot.value!;
    for (const lock of snapshot.locks) {
      await toggleRunningAppLock(lock.lockKey, false);
    }
    const swept = await sweepRunningApps();
    expect(swept?.needsAttention.map(item => item.lockKey)).toEqual(["bundle:com.preview.stuck"]);
    expect(runningNeedsAttention.value.map(item => item.lockKey)).toEqual(["bundle:com.preview.stuck"]);
    expect(runningSweepReport.value).not.toBeNull();

    const forced = await forceQuitNeedsAttention();
    expect(forced?.force).toBe(true);
    expect(forced?.forceQuit).toBe(1);
    expect(forced?.needsAttention).toEqual([]);
    expect(runningNeedsAttention.value).toEqual([]);

  });

  test("single quit only targets one app", async () => {
    await loadRunningApps();
    const quit = await quitRunningApp("bundle:com.preview.notes");
    expect(quit?.targets.map(app => app.lockKey)).toEqual(["bundle:com.preview.notes"]);
    expect(quit?.results).toHaveLength(1);
    expect(quit?.results[0].status).toBe("terminated");
    expect(runningAppRows.value.some(row => row.key === "bundle:com.preview.notes")).toBe(false);
    expect(runningAppRows.value.some(row => row.key === "bundle:com.apple.Safari")).toBe(true);
  });

  test("running-apps events stay synchronized through event subscriptions", async () => {
    await loadRunningApps();
    const stop = installEventSubscriptions();
    await preview.setAppLock({ lockKey: "bundle:com.apple.Safari", locked: true });
    expect(runningSnapshot.value?.summary.locked).toBe(2);
    expect(runningAppRows.value.find(row => row.key === "bundle:com.apple.Safari")?.locked).toBe(true);
    await preview.sweepApps({ force: true, onlyKeys: ["bundle:com.preview.notes"] });
    expect(runningAppRows.value.some(row => row.key === "bundle:com.preview.notes")).toBe(false);
    stop();
  });
});

describe("running apps UI", () => {
  test("popover shows summary, Sweep, Lock All, badges and lock toggles", async () => {
    await refreshTelemetry();
    await loadRunningApps();
    const html = renderToHtml(h(PopoverView, null));
    expect(html).toContain("Running Apps");
    expect(html).toMatch(/\d+ unlocked ·/);
    expect(html).toContain("Sweep");
    expect(html).toContain("Lock All");
    expect(html).toContain("System");
    expect(html).toContain("Hidden");
    expect(html).toContain("Preview Helper");
    expect(html).toContain("150 MB");
    expect(html).toContain('aria-label="Lock Safari"');
    expect(html).toContain('aria-label="Unlock Kept Notes"');
    expect(html).toContain('class="popover-process-list running-list"');
  });

  test("overview card offers Lock Current, single quit, and offline saved-lock unlock", async () => {
    await refreshTelemetry();
    await loadRunningApps();
    const html = renderToHtml(h(OverviewView, null));
    expect(html).toContain("Running Apps");
    expect(html).toContain("Lock Current");
    expect(html).toContain("Sweep");
    expect(html).toContain('aria-label="Quit Safari"');
    expect(html).toContain("Saved locks (1 offline)");
    expect(html).toContain("Legacy Editor");
    expect(html).toContain('aria-label="Unlock Legacy Editor"');
    expect(html).toContain("running-offline-locks");
  });

  test("needs_attention leftovers render an inline Force Quit bar in both surfaces", async () => {
    await refreshTelemetry();
    await loadRunningApps();
    await sweepRunningApps();
    const popover = renderToHtml(h(PopoverView, null));
    const overview = renderToHtml(h(OverviewView, null));
    for (const html of [popover, overview]) {
      expect(html).toContain("Force Quit (1)");
      expect(html).toContain("still running");
      expect(html).toContain("1 app needs attention");
    }
    await forceQuitNeedsAttention();
    const after = renderToHtml(h(OverviewView, null));
    expect(after).not.toContain("Force Quit (");
    expect(after).toContain("1 app force-quit");
  });

  test("Sweep button is disabled when no unlocked apps remain", async () => {
    await refreshTelemetry();
    await loadRunningApps();
    await lockCurrentRunningApps();
    const html = renderToHtml(h(PopoverView, null));
    const sweepButton = html.match(/<button[^>]*class="btn btn-sm btn-primary running-sweep-btn"[^>]*>/)?.[0] ?? "";
    expect(sweepButton).toContain("disabled");
  });
});
