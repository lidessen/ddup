import { beforeEach, describe, expect, test } from "bun:test";
import * as preview from "./preview-bridge";
import type { ProgressEventDTO, RunningAppsSnapshotDTO, Status, TelemetryEventDTO } from "./types";
import { DEFAULT_SAFETY } from "./preview-config";

beforeEach(() => {
  preview.resetPreviewBridgeState();
});

describe("preview bridge events", () => {
  test("progress subscriptions receive scan/plan/execute events and detach", async () => {
    const events: ProgressEventDTO[] = [];
    const off = preview.onProgress(event => events.push(event));
    await preview.scan({ kind: "cleanup" });
    expect(events.length).toBeGreaterThan(1);
    expect(events[0].phase).toBe("scan");
    expect(events[events.length - 1].completed).toBe(events[events.length - 1].total);
    off();
    const seen = events.length;
    await preview.scan({ kind: "upgrade" });
    expect(events.length).toBe(seen);

    const planEvents: ProgressEventDTO[] = [];
    preview.onProgress(event => planEvents.push(event));
    const upgradeScan = await preview.scan({ entryIds: ["brew-formulae"] });
    await preview.plan({ scanId: upgradeScan.scanId, entryIds: ["brew-formulae"], confirmCaution: true });
    expect(planEvents.length).toBeGreaterThan(0);
    await preview.executeUpgrade({ scanId: upgradeScan.scanId, entryIds: ["brew-formulae"], confirmCaution: true });
    expect(planEvents.some(event => event.phase === "execute")).toBe(true);
  });

  test("telemetry, awake, navigate and running-apps events emit and detach", async () => {
    const telemetry: TelemetryEventDTO[] = [];
    const awake: Status[] = [];
    const navigated: string[] = [];
    const offTelemetry = preview.onTelemetry(event => telemetry.push(event));
    const offAwake = preview.onAwake(status => awake.push(status));
    const offNavigate = preview.onNavigate(view => navigated.push(view));

    await preview.getMonitorSnapshot();
    expect(telemetry).toHaveLength(1);
    expect(telemetry[0].snapshot.host.chip_model).toBe("Apple M3 Max");
    expect(telemetry[0].awake.active).toBe(false);

    await preview.setAwake({ active: true, durationSeconds: 60 });
    expect(awake).toHaveLength(1);
    expect(awake[0].active).toBe(true);

    await preview.openMainWindow("history");
    expect(navigated).toEqual(["history"]);

    offTelemetry();
    offAwake();
    offNavigate();
    await preview.getMonitorSnapshot();
    await preview.setAwake({ active: false });
    await preview.openMainWindow("cleanup");
    expect(telemetry).toHaveLength(1);
    expect(awake).toHaveLength(1);
    expect(navigated).toEqual(["history"]);
  });
});

describe("scan", () => {
  test("filters by kind, entry id and cache mode", async () => {
    const cleanup = await preview.scan({ kind: "cleanup" });
    expect(cleanup.os).toBe("darwin");
    expect(cleanup.entries.length).toBeGreaterThan(0);
    expect(cleanup.entries.every(entry => entry.kind === "cleanup")).toBe(true);
    expect(cleanup.entries.map(entry => entry.entryId)).toContain("homebrew-cache");
    expect(cleanup.totalItems).toBeGreaterThan(0);
    expect(cleanup.totalBytes).toBeGreaterThan(0);

    const upgrades = await preview.scan({ kind: "upgrade", useCache: true });
    expect(upgrades.entries.every(entry => entry.kind === "upgrade")).toBe(true);
    expect(upgrades.entries.every(entry => entry.cached)).toBe(true);

    const single = await preview.scan({ entryIds: ["brew-formulae"], kind: "upgrade" });
    expect(single.entries).toHaveLength(1);
    expect(single.entries[0].items.map(item => item.id)).toEqual([
      "brew-formulae:git",
      "brew-formulae:jq",
      "brew-formulae:ripgrep",
    ]);
  });

  test("rejects invalid kinds and unknown entries", async () => {
    await expect(preview.scan({ kind: "bogus" })).rejects.toThrow("must be cleanup or upgrade");
    await expect(preview.scan({ entryIds: ["missing-entry"] })).rejects.toThrow("unknown entry");
    await expect(preview.scan({ entryIds: ["brew-formulae", "brew-formulae"] })).rejects.toThrow("duplicate entry id");
  });
});

describe("plan", () => {
  test("selects items and honours confirmation policy", async () => {
    const scan = await preview.scan({ kind: "upgrade" });
    const plan = await preview.plan({
      scanId: scan.scanId,
      entryIds: ["brew-formulae"],
      itemIds: { "brew-formulae": ["brew-formulae:git"] },
      dryRun: true,
      confirmCaution: true,
    });
    expect(plan.scanId).toBe(scan.scanId);
    expect(plan.dryRun).toBe(true);
    expect(plan.entries).toHaveLength(1);
    const entry = plan.entries[0];
    expect(entry.entryId).toBe("brew-formulae");
    expect(entry.decision).toBe("allowed");
    expect(entry.deletionMode).toBe("trash");
    expect(entry.items.filter(item => item.selected).map(item => item.item.id)).toEqual(["brew-formulae:git"]);
    expect(plan.summary.executableEntries).toBe(1);
    expect(plan.summary.executableItems).toBe(1);

    const confirm = await preview.plan({
      scanId: scan.scanId,
      entryIds: ["brew-formulae"],
      requireCautionConfirmation: true,
    });
    expect(confirm.entries[0].decision).toBe("blocked");
    expect(confirm.entries[0].allowed).toBe(false);
    expect(confirm.entries[0].blockedReason).toContain("explicit confirmation");
  });

  test("blocks destructive entries unless policy allows and user confirms", async () => {
    const scan = await preview.scan({ kind: "cleanup" });
    const blocked = await preview.plan({ scanId: scan.scanId, entryIds: ["xcode-archives"] });
    expect(blocked.entries[0].allowed).toBe(false);
    expect(blocked.entries[0].decision).toBe("blocked");
    expect(blocked.entries[0].blockedReason).toContain("allow_destructive");

    const saved = await preview.validateAndSaveConfig({
      safety: { ...DEFAULT_SAFETY, allowDestructive: true },
    });
    expect(saved.saved).toBe(true);
    const secondScan = await preview.scan({ kind: "cleanup" });
    const stillNeedsConfirm = await preview.plan({ scanId: secondScan.scanId, entryIds: ["xcode-archives"] });
    expect(stillNeedsConfirm.entries[0].allowed).toBe(false);
    expect(stillNeedsConfirm.entries[0].blockedReason).toContain("destructive entry requires explicit confirmation");

    const allowed = await preview.plan({
      scanId: secondScan.scanId,
      entryIds: ["xcode-archives"],
      confirmDestructive: true,
    });
    expect(allowed.entries[0].allowed).toBe(true);
    expect(allowed.entries[0].decision).toBe("allowed");
  });

  test("rejects invalid kind and unknown scan or item", async () => {
    await expect(preview.plan({ kind: "bogus" })).rejects.toThrow("must be cleanup or upgrade");
    const scan = await preview.scan({ kind: "cleanup" });
    await expect(preview.plan({ scanId: "scan-404" })).rejects.toThrow("unknown scan id");
    await expect(
      preview.plan({ scanId: scan.scanId, entryIds: ["homebrew-cache"], itemIds: { "homebrew-cache": ["nope"] } }),
    ).rejects.toThrow("unknown item");
    await expect(preview.plan({ scanId: scan.scanId, entryIds: ["missing"] })).rejects.toThrow("not part of the scan report");
  });
});

describe("executeCleanup and executeUpgrade", () => {
  test("executeCleanup supports dry run then real Trash-first execution", async () => {
    const scan = await preview.scan({ entryIds: ["homebrew-cache"] });
    const before = await preview.getHistory({ limit: 100 });

    const dry = await preview.executeCleanup({ scanId: scan.scanId, entryIds: ["homebrew-cache"], dryRun: true });
    expect(dry.dryRun).toBe(true);
    expect(dry.kind).toBe("cleanup");
    expect(dry.bytesReclaimed).toBe(0);
    expect(dry.entries[0].status).toBe("dry_run");
    expect(dry.entries[0].results.every(result => result.status === "dry_run")).toBe(true);
    expect(dry.entries[0].results[0].output).toContain("Dry run");

    const real = await preview.executeCleanup({ scanId: scan.scanId, entryIds: ["homebrew-cache"] });
    expect(real.dryRun).toBe(false);
    expect(real.bytesReclaimed).toBeGreaterThan(0);
    expect(real.entries[0].status).toBe("executed");
    for (const result of real.entries[0].results) {
      expect(result.status).toBe("ok");
      expect(result.bytesReclaimed).toBeGreaterThan(0);
      expect(result.trashPath || "").toContain("~/.Trash/");
      expect(result.output).toContain("Moved to Trash");
    }
    const after = await preview.getHistory({ limit: 100 });
    expect(after.records.length).toBeGreaterThan(before.records.length);
    expect(after.summary.cleaned_bytes).toBeGreaterThan(before.summary.cleaned_bytes);

    const rescan = await preview.scan({ entryIds: ["homebrew-cache"] });
    expect(rescan.entries[0].items).toEqual([]);
  });

  test("executeUpgrade runs upgrade entries and returns command output", async () => {
    const scan = await preview.scan({ kind: "upgrade" });
    const report = await preview.executeUpgrade({
      scanId: scan.scanId,
      entryIds: ["brew-formulae"],
      itemIds: { "brew-formulae": ["brew-formulae:git"] },
      confirmCaution: true,
    });
    expect(report.kind).toBe("upgrade");
    expect(report.dryRun).toBe(false);
    expect(report.auditRecords).toBeGreaterThan(0);
    expect(report.entries).toHaveLength(1);
    expect(report.entries[0].status).toBe("executed");
    expect(report.entries[0].results).toHaveLength(1);
    expect(report.entries[0].results[0].item.title).toBe("git");
    expect(report.entries[0].results[0].output).toContain("Upgrading git");
    expect(report.entries[0].results[0].output).toContain("Cellar/git");

    const rescan = await preview.scan({ entryIds: ["brew-formulae"] });
    expect(rescan.entries[0].items.map(item => item.id)).not.toContain("brew-formulae:git");
    expect(rescan.entries[0].items.map(item => item.id)).toContain("brew-formulae:jq");
  });

  test("execute methods reject wrong-kind entries", async () => {
    const cleanupScan = await preview.scan({ kind: "cleanup" });
    await expect(
      preview.executeUpgrade({ scanId: cleanupScan.scanId, entryIds: ["homebrew-cache"] }),
    ).rejects.toThrow("only executes upgrade entries");

    const upgradeScan = await preview.scan({ kind: "upgrade" });
    await expect(
      preview.executeCleanup({ scanId: upgradeScan.scanId, entryIds: ["brew-formulae"] }),
    ).rejects.toThrow("only executes cleanup entries");
  });
});

describe("registry and single-file config", () => {
  test("getRegistry returns entries, categories and counts", async () => {
    const view = await preview.getRegistry();
    expect(view.entries.length).toBeGreaterThan(10);
    expect(view.categories).toContain("package-managers");
    expect(view.categories).toContain("app-updates");
    expect(view.categories).toEqual([...view.categories].sort((a, b) => a.localeCompare(b)));
    expect(view.counts.total).toBe(view.entries.length);
    expect(view.counts.cleanup + view.counts.upgrade).toBe(view.counts.total);
    expect(view.counts.safe + view.counts.caution + view.counts.destructive).toBe(view.counts.total);
    expect(view.counts.builtin).toBe(view.counts.total);
    const formula = view.entries.find(entry => entry.id === "brew-formulae");
    expect(formula?.kind).toBe("upgrade");
    expect(formula?.primitive.type).toBe("cmd");
    expect(formula?.detect.binaries).toContain("brew");
  });

  test("getConfig reports the uncreated default and validateOnly does not persist", async () => {
    const initial = await preview.getConfig();
    expect(initial.exists).toBe(false);
    expect(initial.format).toBe("yaml");
    expect(initial.path.endsWith("config.yaml")).toBe(true);
    expect(initial.safety).toEqual(DEFAULT_SAFETY);
    expect(initial.raw).toBe(initial.defaultContent);
    expect(initial.conflict).toBeFalsy();

    const draft = initial.defaultContent.replace("max_concurrency: 4", "max_concurrency: 7");
    const validated = await preview.validateAndSaveConfig({ rawContent: draft, format: "yaml", validateOnly: true });
    expect(validated.valid).toBe(true);
    expect(validated.saved).toBe(false);
    expect(validated.config.safety.maxConcurrency).toBe(7);
    const unchanged = await preview.getConfig();
    expect(unchanged.exists).toBe(false);
    expect(unchanged.safety.maxConcurrency).toBe(4);
  });

  test("saves safety patches, raw YAML and TOML, and enforces one file format", async () => {
    const saved = await preview.validateAndSaveConfig({
      safety: { trashFirst: false, allowDestructive: true, maxConcurrency: 5, extraProtectedPaths: ["~/Projects"] },
    });
    expect(saved.valid).toBe(true);
    expect(saved.saved).toBe(true);
    expect(saved.format).toBe("yaml");
    expect(saved.config.exists).toBe(true);
    expect(saved.config.safety).toEqual({
      trashFirst: false,
      allowDestructive: true,
      maxConcurrency: 5,
      extraProtectedPaths: ["~/Projects"],
    });
    const view = await preview.getConfig();
    expect(view.exists).toBe(true);
    expect(view.safety.maxConcurrency).toBe(5);

    const toml = await preview.validateAndSaveConfig({
      rawContent: "version = 1\n\n[safety]\ntrash_first = true\nallow_destructive = false\nmax_concurrency = 2\n",
      format: "toml",
    });
    expect(toml.valid).toBe(false);
    expect(toml.errors[0]).toContain("cannot save toml content");
  });

  test("saves TOML when no config exists yet and rejects later YAML saves", async () => {
    const toml = await preview.validateAndSaveConfig({
      rawContent: "version = 1\n\n[safety]\ntrash_first = false\nallow_destructive = false\nmax_concurrency = 2\n",
      format: "toml",
    });
    expect(toml.valid).toBe(true);
    expect(toml.saved).toBe(true);
    expect(toml.format).toBe("toml");
    expect(toml.path.endsWith("config.toml")).toBe(true);
    expect(toml.config.safety.trashFirst).toBe(false);
    expect(toml.config.safety.maxConcurrency).toBe(2);

    const yaml = await preview.validateAndSaveConfig({ rawContent: "version: 1\n", format: "yaml" });
    expect(yaml.valid).toBe(false);
    expect(yaml.errors[0]).toContain("cannot save yaml content");
  });

  test("rejects risk downgrades, unknown fields and invalid safety values", async () => {
    const downgrade = await preview.validateAndSaveConfig({
      format: "yaml",
      validateOnly: true,
      rawContent: [
        "version: 1",
        "safety:",
        "  trash_first: true",
        "  extra_protected_paths: []",
        "  allow_destructive: false",
        "  max_concurrency: 4",
        "overrides:",
        "  brew-formulae:",
        "    risk: safe",
        "",
      ].join("\n"),
    });
    expect(downgrade.valid).toBe(false);
    expect(downgrade.errors.some(error => error.includes("cannot downgrade risk"))).toBe(true);
    expect(downgrade.errors.some(error => error.includes("brew-formulae"))).toBe(true);

    const destructiveDowngrade = await preview.validateAndSaveConfig({
      format: "yaml",
      validateOnly: true,
      rawContent: "version: 1\noverrides:\n  xcode-archives:\n    risk: caution\n",
    });
    expect(destructiveDowngrade.valid).toBe(false);
    expect(destructiveDowngrade.errors.some(error => error.includes("cannot downgrade risk"))).toBe(true);

    const unknownField = await preview.validateAndSaveConfig({
      format: "yaml",
      validateOnly: true,
      rawContent: "version: 1\nbogus: true\n",
    });
    expect(unknownField.valid).toBe(false);
    expect(unknownField.errors.some(error => error.includes("bogus"))).toBe(true);

    const unknownOverride = await preview.validateAndSaveConfig({
      format: "yaml",
      validateOnly: true,
      rawContent: "version: 1\noverrides:\n  no-such-rule:\n    enabled: false\n",
    });
    expect(unknownOverride.valid).toBe(false);
    expect(unknownOverride.errors.some(error => error.includes("unknown entry"))).toBe(true);

    const badSafety = await preview.validateAndSaveConfig({
      safety: { trashFirst: true, allowDestructive: false, maxConcurrency: 0, extraProtectedPaths: ["relative/path"] },
      validateOnly: true,
    });
    expect(badSafety.valid).toBe(false);
    expect(badSafety.errors.some(error => error.includes("max_concurrency must be >= 1"))).toBe(true);
    expect(badSafety.errors.some(error => error.includes("extra_protected_paths"))).toBe(true);

    const both = await preview.validateAndSaveConfig({
      rawContent: "version: 1\n",
      safety: DEFAULT_SAFETY,
      validateOnly: true,
    });
    expect(both.valid).toBe(false);
    expect(both.errors[0]).toContain("not both");
    const neither = await preview.validateAndSaveConfig({ validateOnly: true });
    expect(neither.valid).toBe(false);
    expect(neither.errors[0]).toContain("rawContent or safety is required");
  });

  test("conflict banner state blocks validation and saving until cleared", async () => {
    preview.previewSimulateConfigConflict(true);
    const view = await preview.getConfig();
    expect(view.conflict).toBe(true);
    expect(view.error).toContain("multiple config files");

    const blocked = await preview.validateAndSaveConfig({ safety: DEFAULT_SAFETY });
    expect(blocked.valid).toBe(false);
    expect(blocked.saved).toBe(false);
    expect(blocked.errors[0]).toContain("multiple config files");

    preview.previewSimulateConfigConflict(false);
    const cleared = await preview.getConfig();
    expect(cleared.conflict).toBeFalsy();
    expect(cleared.error).toBeFalsy();
    const saved = await preview.validateAndSaveConfig({ safety: DEFAULT_SAFETY });
    expect(saved.valid).toBe(true);
    expect(saved.saved).toBe(true);
  });
});

describe("history", () => {
  test("returns seeded audit records newest first with a summary", async () => {
    const response = await preview.getHistory({ limit: 100 });
    expect(response.records).toHaveLength(6);
    expect(response.total).toBe(6);
    expect(response.limit).toBe(100);
    expect(response.records.map(record => record.id)).toEqual([6, 5, 4, 3, 2, 1]);
    expect(response.summary.cleaned_bytes).toBe(1_020_000_000 + 1_600_000_000);
    expect(response.summary.cleaned_runs).toBe(1);
    expect(response.summary.upgraded_count).toBe(1);
    expect(response.summary.last_cleanup_at).not.toBe("0001-01-01T00:00:00Z");
    expect(response.summary.last_upgrade_at).not.toBe("0001-01-01T00:00:00Z");
  });

  test("filters by kind, status, entry and limit", async () => {
    const cleanup = await preview.getHistory({ kind: "cleanup" });
    expect(cleanup.records.every(record => record.kind === "cleanup")).toBe(true);
    expect(cleanup.records).toHaveLength(4);
    expect(cleanup.summary.cleaned_bytes).toBe(1_020_000_000 + 1_600_000_000);

    const failed = await preview.getHistory({ status: "failed" });
    expect(failed.records.map(record => record.id)).toEqual([3]);

    const entry = await preview.getHistory({ entryId: "brew-formulae" });
    expect(entry.records.map(record => record.id)).toEqual([4]);

    const limited = await preview.getHistory({ limit: 2 });
    expect(limited.records).toHaveLength(2);
    expect(limited.total).toBe(2);
    expect(limited.limit).toBe(2);
  });
});

describe("monitor snapshot", () => {
  test("returns a complete honest macOS snapshot", async () => {
    const snapshot = await preview.getMonitorSnapshot();
    expect(snapshot.timestamp).toBeTruthy();
    expect(snapshot.host.chip_model).toBe("Apple M3 Max");
    expect(snapshot.host.os_version).toContain("macOS");
    expect(snapshot.host.uptime).toBeGreaterThan(0);
    expect(snapshot.health.score).toBeGreaterThanOrEqual(0);
    expect(snapshot.health.score).toBeLessThanOrEqual(100);
    expect(snapshot.cpu.per_core).toHaveLength(12);
    expect(snapshot.cpu.per_core_status).toBe("available");
    expect(snapshot.cpu.temp_celsius).not.toBeNull();
    expect(snapshot.gpu.status).toBe("available");
    expect(snapshot.gpu.utilization_percent).not.toBeNull();
    expect(snapshot.gpu.power_watts).not.toBeNull();
    expect(snapshot.memory.pressure_level).toBe("Normal");
    expect(snapshot.disk.available_bytes).toBeGreaterThan(0);
    expect(snapshot.network.connected).toBe(true);
    expect(snapshot.thermal.fan_rpm).not.toBeNull();
    expect(snapshot.bluetooth.devices.length).toBeGreaterThan(0);
    expect(snapshot.bluetooth.devices[0].left_battery_percent).not.toBeNull();
    expect(snapshot.top_processes.by_memory.length).toBeGreaterThan(0);
    expect(snapshot.top_processes.by_cpu[0].cpu_percent).toBeGreaterThanOrEqual(snapshot.top_processes.by_cpu[1].cpu_percent);
    expect(snapshot.media.camera_in_use).toBe(false);
    expect(snapshot.media.mic_in_use).toBe(true);
    expect(snapshot.maintenance.cleaned_runs).toBe(1);
  });

  test("GPU preview seed is a defensive copy", () => {
    const seed = preview.getPreviewGpuHistorySeed();
    expect(seed).toHaveLength(24);
    seed.push(999);
    expect(preview.getPreviewGpuHistorySeed()).toHaveLength(24);
  });
});

describe("Keep Awake", () => {
  test("getAwakeStatus starts inactive on a supported platform", async () => {
    const status = await preview.getAwakeStatus();
    expect(status.active).toBe(false);
    expect(status.supported).toBe(true);
    expect(status.platform).toBe("darwin");
    expect(status.backend).toBe("caffeinate");
    expect(status.remaining).toBe(0);
    expect(status.expires_at).toBeUndefined();
  });

  test("setAwake starts, times out, and stops an assertion", async () => {
    const active = await preview.setAwake({ active: true, preventDisplay: true, durationSeconds: 60 });
    expect(active.active).toBe(true);
    expect(active.prevent_display).toBe(true);
    expect(active.started_at).toBeDefined();
    expect(active.expires_at).toBeDefined();
    expect(active.remaining).toBeGreaterThan(0);
    const checked = await preview.getAwakeStatus();
    expect(checked.active).toBe(true);

    const stopped = await preview.setAwake({ active: false });
    expect(stopped.active).toBe(false);
    expect(stopped.prevent_display).toBe(false);
    expect(stopped.expires_at).toBeUndefined();
  });

  test("toggleAwake flips state and applies duration", async () => {
    const first = await preview.toggleAwake({ durationSeconds: 30, preventDisplay: false });
    expect(first.active).toBe(true);
    expect(first.expires_at).toBeDefined();
    expect(first.remaining).toBeGreaterThan(0);

    const second = await preview.toggleAwake({});
    expect(second.active).toBe(false);

    const indefinite = await preview.toggleAwake({ durationSeconds: 0 });
    expect(indefinite.active).toBe(true);
    expect(indefinite.expires_at).toBeUndefined();
    expect(indefinite.remaining).toBe(0);
  });
});

describe("openMainWindow", () => {
  test("records the target view and defaults to overview", async () => {
    expect(preview.previewLastOpenedView()).toBeNull();
    await preview.openMainWindow("registry");
    expect(preview.previewLastOpenedView()).toBe("registry");
    await preview.openMainWindow("");
    expect(preview.previewLastOpenedView()).toBe("overview");
  });
});

describe("Running Apps", () => {
  test("snapshot includes foreground apps, saved locks and summary counts", async () => {
    const snap = await preview.getRunningApps();
    expect(snap.supported).toBe(true);
    expect(snap.platform).toBe("darwin");
    expect(snap.apps.length).toBeGreaterThan(3);
    expect(snap.apps.every(app => app.type === "foreground")).toBe(true);
    expect(snap.locks.map(lock => lock.lockKey)).toContain("bundle:com.preview.kept");
    expect(snap.locks.map(lock => lock.lockKey)).toContain("bundle:com.preview.legacy");
    expect(snap.summary.total).toBeGreaterThan(0);
    expect(snap.summary.protected).toBe(2);
    expect(snap.summary.unlocked).toBeGreaterThan(0);
    expect(snap.summary.reclaimableBytes).toBeGreaterThan(0);
    const kept = snap.apps.find(app => app.lockKey === "bundle:com.preview.kept");
    expect(kept?.locked).toBe(true);
  });

  test("setAppLock locks/unlocks single apps and emits snapshots", async () => {
    const events: RunningAppsSnapshotDTO[] = [];
    const off = preview.onRunningApps(snapshot => events.push(snapshot));
    const locked = await preview.setAppLock({ lockKey: "bundle:com.apple.Safari", locked: true });
    expect(locked.summary.locked).toBe(2);
    expect(locked.apps.find(app => app.lockKey === "bundle:com.apple.Safari")?.locked).toBe(true);
    expect(events).toHaveLength(1);

    const unlocked = await preview.setAppLock({ lockKey: "bundle:com.preview.legacy", locked: false });
    expect(unlocked.locks.map(lock => lock.lockKey)).not.toContain("bundle:com.preview.legacy");
    expect(unlocked.summary.locked).toBe(2);
    expect(events).toHaveLength(2);

    await expect(preview.setAppLock({ lockKey: "bundle:missing", locked: true })).rejects.toThrow("running app not found");
    off();
    await preview.setAppLock({ pid: 700, locked: false });
    expect(events).toHaveLength(2);
  });

  test("lockCurrentApps locks all non-protected unlocked apps with exclusions", async () => {
    const events: RunningAppsSnapshotDTO[] = [];
    const off = preview.onRunningApps(snapshot => events.push(snapshot));
    const snap = await preview.lockCurrentApps({ excludeKeys: ["bundle:com.apple.Safari"] });
    expect(snap.summary.unlocked).toBe(1);
    expect(snap.apps.find(app => app.lockKey === "bundle:com.apple.Safari")?.locked).toBe(false);
    expect(snap.apps.find(app => app.lockKey === "bundle:com.apple.finder")?.locked).toBe(false);
    expect(snap.apps.find(app => app.lockKey === "bundle:com.preview.stuck")?.locked).toBe(true);
    expect(events).toHaveLength(1);
    off();
  });

  test("sweepApps previews, skips protected/locked/excluded, and force-quits only needs_attention", async () => {
    const events: RunningAppsSnapshotDTO[] = [];
    const off = preview.onRunningApps(snapshot => events.push(snapshot));
    const before = await preview.getRunningApps();

    const dry = await preview.sweepApps({
      dryRun: true,
      excludeKeys: ["bundle:com.apple.Safari"],
    });
    expect(dry.dryRun).toBe(true);
    expect(dry.results).toEqual([]);
    expect(dry.targets.map(app => app.lockKey)).not.toContain("bundle:com.apple.Safari");
    expect(dry.targets.map(app => app.lockKey)).not.toContain("bundle:com.preview.kept");
    expect(dry.targets.map(app => app.lockKey)).not.toContain("bundle:com.apple.finder");
    expect(dry.skipped.some(skip => skip.reason === "protected")).toBe(true);
    expect(dry.skipped.some(skip => skip.reason === "locked")).toBe(true);
    expect(events).toHaveLength(0);

    const real = await preview.sweepApps({});
    expect(real.dryRun).toBe(false);
    expect(real.results.length).toBeGreaterThan(0);
    expect(real.needsAttention.map(item => item.lockKey)).toEqual(["bundle:com.preview.stuck"]);
    expect(real.terminated).toBeGreaterThan(0);
    expect(events).toHaveLength(1);

    const after = await preview.getRunningApps();
    expect(after.summary.total).toBeLessThan(before.summary.total);
    expect(after.apps.some(app => app.lockKey === "bundle:com.apple.Safari")).toBe(false);
    expect(after.apps.some(app => app.lockKey === "bundle:com.preview.stuck")).toBe(true);

    const forced = await preview.sweepApps({
      force: true,
      onlyKeys: ["bundle:com.preview.stuck"],
    });
    expect(forced.force).toBe(true);
    expect(forced.forceQuit).toBe(1);
    expect(forced.needsAttention).toEqual([]);
    expect(events).toHaveLength(2);
    expect((await preview.getRunningApps()).apps.some(app => app.lockKey === "bundle:com.preview.stuck")).toBe(false);
    off();
  });
});
