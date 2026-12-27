import { beforeEach, describe, expect, test } from "bun:test";
import * as preview from "./preview-bridge";
import { activeView } from "./navigation";
import {
  cleanupBypassCache,
  cleanupCanExecute,
  cleanupCanPlan,
  cleanupCategory,
  cleanupExecuteError,
  cleanupExecuting,
  cleanupExpandedIds,
  cleanupPlan,
  cleanupPlanError,
  cleanupPlanNeedsConfirmation,
  cleanupQuery,
  cleanupReport,
  cleanupRiskConfirmed,
  cleanupScan,
  cleanupScanning,
  cleanupSelectableIds,
  cleanupSelectedIds,
  discardCleanupPlan,
  executeCleanupAction,
  planCleanup,
  resetCleanupState,
  scanCleanup,
  setAllCleanupSelected,
  setCleanupBypassCache,
  setCleanupCategory,
  setCleanupQuery,
  setCleanupRiskConfirmed,
  toggleCleanupEntry,
  toggleCleanupExpanded,
} from "./cleanup-store";
import {
  executeUpgradesAction,
  planUpgrades,
  resetUpgradesState,
  scanUpgrades,
  setUpgradeEntrySelected,
  toggleUpgradeExpanded,
  toggleUpgradeItem,
  toggleUpgradeResult,
  upgradesCanExecute,
  upgradesCanPlan,
  upgradesExecuteError,
  upgradesExpanded,
  upgradesGroups,
  upgradesOpenResults,
  upgradesPlan,
  upgradesPlanError,
  upgradesReport,
  upgradesScan,
  upgradesSelected,
  upgradesSelectedCount,
} from "./upgrades-store";
import {
  addSafetyProtectedPath,
  config,
  configDraft,
  configDirty,
  configEdited,
  configFormat,
  configResult,
  ensureConfigLoaded,
  ensureRegistryLoaded,
  filteredRegistry,
  loadConfig,
  loadRegistry,
  patchRegistryFilter,
  registry,
  registryFilters,
  registryTab,
  removeSafetyProtectedPath,
  resetRegistryFilters,
  resetRegistryState,
  resetSafetyDraft,
  safetyDraft,
  safetyDraftDirty,
  safetyResult,
  saveConfig,
  saveSafetyDraft,
  setConfigDraft,
  setConfigFormat,
  setRegistryTab,
  setSafetyDraft,
  validateConfig,
} from "./registry-store";
import {
  filteredHistoryRecords,
  historyFilters,
  historyResponse,
  loadHistory,
  resetHistoryFilters,
  resetHistoryState,
  setHistoryFilter,
} from "./history-store";
import {
  appearance,
  interfaceFont,
  keepAwakeDefaults,
  resetSettingsState,
  resolveAppearance,
  setInterfaceFont,
  setKeepAwakeDefaults,
  setSystemScheme,
  setThemeMode,
  theme,
  themeMode,
  toggleAppearance,
} from "./settings-store";
import {
  applyAwake,
  applySnapshot,
  applyTelemetryEvent,
  awake,
  awakeActive,
  awakeControlsDisabled,
  awakeDuration,
  awakePreventDisplay,
  awakeRemainingText,
  gpuHistory,
  lastTelemetryAt,
  refreshAwake,
  refreshTelemetry,
  resetAwakeControlsToDefaults,
  resetTelemetryState,
  setAwakeControlDuration,
  setAwakePreventDisplay,
  snapshot,
  tickClock,
  toggleKeepAwake,
  quickToggleAwake,
} from "./telemetry-store";
import {
  activeOperation,
  beginOperation,
  endOperation,
  installEventSubscriptions,
  progress,
  progressLabel,
  progressOperation,
  progressPercent,
  resetOperationsState,
} from "./operations-store";
import {
  resetMaintenanceState,
  runScanAll,
  scanAllReport,
  scanAllRunning,
} from "./maintenance-store";

beforeEach(() => {
  preview.resetPreviewBridgeState();
  resetCleanupState();
  resetUpgradesState();
  resetRegistryState();
  resetHistoryState();
  resetSettingsState();
  resetTelemetryState();
  resetOperationsState();
  resetMaintenanceState();
  activeView.value = "overview";
});

describe("cleanup store", () => {
  test("scan selects all selectable entries and filters by category and query", async () => {
    const report = await scanCleanup();
    expect(report).not.toBeNull();
    expect(cleanupScan.value?.scanId).toBe(report?.scanId);
    expect(cleanupScanning.value).toBe(false);
    expect(cleanupSelectableIds.value).toHaveLength(9);
    expect(cleanupSelectedIds.value.size).toBe(9);
    expect(cleanupCanPlan.value).toBe(true);

    setCleanupCategory("xcode");
    expect(cleanupCategory.value).toBe("xcode");
    setCleanupQuery("derived");
    expect(cleanupQuery.value).toBe("derived");
    setCleanupQuery("");
    setCleanupCategory("all");

    toggleCleanupEntry("homebrew-cache", false);
    expect(cleanupSelectedIds.value.has("homebrew-cache")).toBe(false);
    expect(cleanupCanPlan.value).toBe(true);
    setAllCleanupSelected(false);
    expect(cleanupSelectedIds.value.size).toBe(0);
    expect(cleanupCanPlan.value).toBe(false);
    setAllCleanupSelected(true);
    expect(cleanupSelectedIds.value.size).toBe(9);

    toggleCleanupExpanded("homebrew-cache");
    expect(cleanupExpandedIds.value.has("homebrew-cache")).toBe(true);
    toggleCleanupExpanded("homebrew-cache");
    expect(cleanupExpandedIds.value.has("homebrew-cache")).toBe(false);

    setCleanupBypassCache(true);
    expect(cleanupBypassCache.value).toBe(true);
    const bypassReport = await scanCleanup();
    expect(bypassReport?.entries.every(entry => !entry.cached)).toBe(true);
  });

  test("plan, confirmation, execute, and discard flow", async () => {
    expect(await planCleanup()).toBeNull();
    expect(cleanupPlanError.value).toContain("Run Scan Cleanup");
    expect(await executeCleanupAction()).toBeNull();
    expect(cleanupExecuteError.value).toContain("Preview a plan before executing");

    await scanCleanup();
    const plan = await planCleanup();
    expect(plan).not.toBeNull();
    expect(plan?.dryRun).toBe(true);
    expect(cleanupPlan.value?.planId).toBe(plan?.planId);
    expect(cleanupPlanNeedsConfirmation.value).toBe(true);
    expect(cleanupCanExecute.value).toBe(false);

    setCleanupRiskConfirmed(true);
    expect(cleanupCanExecute.value).toBe(true);
    const report = await executeCleanupAction();
    expect(report).not.toBeNull();
    expect(report?.kind).toBe("cleanup");
    expect(report?.bytesReclaimed).toBeGreaterThan(0);
    expect(cleanupReport.value?.planId).toBe(report?.planId);
    expect(cleanupPlan.value).toBeNull();
    expect(cleanupRiskConfirmed.value).toBe(false);
    expect(cleanupExecuting.value).toBe(false);

    // A dry-run plan can be discarded without executing.
    await scanCleanup();
    await planCleanup();
    discardCleanupPlan();
    expect(cleanupPlan.value).toBeNull();
    expect(cleanupPlanError.value).toBe("");
  });

  test("execute rejects an empty selection after deselecting all", async () => {
    await scanCleanup();
    setAllCleanupSelected(false);
    expect(await planCleanup()).toBeNull();
    expect(cleanupPlanError.value).toContain("Select at least one cleanup entry");
  });
});

describe("upgrades store", () => {
  test("scan groups entries into Homebrew, Apps and CLI / Tools and selects all items", async () => {
    const report = await scanUpgrades();
    expect(report).not.toBeNull();
    expect(upgradesScan.value?.entries.every(entry => entry.kind === "upgrade")).toBe(true);
    expect(upgradesGroups.value.map(section => section.label)).toEqual(["Homebrew", "Apps", "CLI / Tools"]);
    expect(upgradesGroups.value.every(section => section.count > 0)).toBe(true);
    const total = upgradesGroups.value.reduce((sum, section) => sum + section.count, 0);
    expect(upgradesSelectedCount.value).toBe(total);
    expect(upgradesCanPlan.value).toBe(true);
    expect(upgradesCanExecute.value).toBe(true);
  });

  test("selection toggles update payload state and invalidate plans", async () => {
    await scanUpgrades();
    const before = upgradesSelectedCount.value;
    toggleUpgradeItem("brew-formulae", "brew-formulae:git", false);
    expect(upgradesSelectedCount.value).toBe(before - 1);
    expect(upgradesSelected.value["brew-formulae"]).not.toContain("brew-formulae:git");
    toggleUpgradeItem("brew-formulae", "brew-formulae:git", true);
    expect(upgradesSelectedCount.value).toBe(before);

    setUpgradeEntrySelected("brew-formulae", false);
    expect(upgradesSelected.value["brew-formulae"]).toBeUndefined();
    expect(upgradesSelectedCount.value).toBe(before - 3);
    setUpgradeEntrySelected("brew-formulae", true);
    expect(upgradesSelected.value["brew-formulae"]).toHaveLength(3);
    expect(upgradesSelectedCount.value).toBe(before);

    toggleUpgradeExpanded("brew-formulae");
    expect(upgradesExpanded.value.has("brew-formulae")).toBe(true);
    toggleUpgradeExpanded("brew-formulae");
    expect(upgradesExpanded.value.has("brew-formulae")).toBe(false);

    toggleUpgradeResult("brew-formulae:brew-formulae:git");
    expect(upgradesOpenResults.value.has("brew-formulae:brew-formulae:git")).toBe(true);
    toggleUpgradeResult("brew-formulae:brew-formulae:git");
    expect(upgradesOpenResults.value.has("brew-formulae:brew-formulae:git")).toBe(false);
  });

  test("plan preview and execution flow with live progress and log state", async () => {
    expect(await planUpgrades()).toBeNull();
    expect(upgradesPlanError.value).toContain("Run Scan Upgrades");
    expect(await executeUpgradesAction()).toBeNull();
    expect(upgradesExecuteError.value).toContain("Run Scan Upgrades first");

    await scanUpgrades();
    const plan = await planUpgrades();
    expect(plan?.dryRun).toBe(true);
    expect(upgradesPlan.value?.planId).toBe(plan?.planId);
    expect(plan?.entries.every(entry => entry.kind === "upgrade")).toBe(true);

    const report = await executeUpgradesAction();
    expect(report?.kind).toBe("upgrade");
    expect(report?.entries.length).toBeGreaterThan(0);
    expect(upgradesReport.value?.planId).toBe(report?.planId);
    expect(upgradesPlan.value).toBeNull();
    expect(upgradesOpenResults.value.size).toBeGreaterThan(0);
    for (const key of upgradesOpenResults.value) expect(key).toContain(":");

    // Selection changes after execution invalidate the report.
    toggleUpgradeItem("bun-cli", "bun-cli:bun", false);
    expect(upgradesReport.value).toBeNull();
  });
});

describe("registry and config store", () => {
  test("loads and filters registry rules, and caches the registry load", async () => {
    const first = await ensureRegistryLoaded();
    expect(first).not.toBeNull();
    expect(await ensureRegistryLoaded()).toBe(first);
    expect(registry.value?.entries.length).toBeGreaterThan(10);

    patchRegistryFilter({ kind: "cleanup" });
    expect(filteredRegistry.value.every(entry => entry.kind === "cleanup")).toBe(true);
    const cleanupCount = filteredRegistry.value.length;
    patchRegistryFilter({ risk: "destructive" });
    expect(filteredRegistry.value.length).toBeLessThan(cleanupCount);
    expect(filteredRegistry.value.every(entry => entry.risk === "destructive")).toBe(true);
    patchRegistryFilter({ search: "xcode" });
    expect(filteredRegistry.value.every(entry => entry.kind === "cleanup" && entry.risk === "destructive")).toBe(true);
    expect(filteredRegistry.value.map(entry => entry.id)).toContain("xcode-archives");

    resetRegistryFilters();
    expect(registryFilters.value).toEqual({
      kind: "all",
      category: "all",
      primitive: "all",
      risk: "all",
      search: "",
    });
    setRegistryTab("config");
    expect(registryTab.value).toBe("config");
    await loadRegistry();
    expect(registry.value?.entries.length).toBeGreaterThan(10);
  });

  test("config draft, validateOnly, save, and invalid rejection", async () => {
    const view = await loadConfig();
    expect(view).not.toBeNull();
    expect(config.value?.exists).toBe(false);
    expect(configDraft.value).toBe(config.value?.raw);
    expect(configDirty.value).toBe(false);
    expect(configEdited.value).toBe(false);

    setConfigDraft("version: 1\n");
    expect(configDirty.value).toBe(true);
    expect(configEdited.value).toBe(true);

    const validated = await validateConfig();
    expect(validated?.valid).toBe(true);
    expect(validated?.saved).toBe(false);
    expect(configResult.value?.valid).toBe(true);
    expect(config.value?.exists).toBe(false);

    const saved = await saveConfig();
    expect(saved?.valid).toBe(true);
    expect(saved?.saved).toBe(true);
    expect(config.value?.exists).toBe(true);
    expect(configDraft.value).toBe("version: 1\n");
    expect(configDirty.value).toBe(false);
    expect(configResult.value?.saved).toBe(true);

    setConfigDraft("version: 999\n");
    const rejected = await saveConfig();
    expect(rejected?.valid).toBe(false);
    expect(rejected?.saved).toBe(false);
    expect(configResult.value?.errors.some(error => error.includes("unsupported config version"))).toBe(true);
    expect(config.value?.raw).toBe("version: 1\n");
  });

  test("format selector re-renders pristine drafts and saves TOML", async () => {
    await loadConfig();
    setConfigFormat("toml");
    expect(configFormat.value).toBe("toml");
    expect(configDraft.value).toContain("[safety]");
    expect(configDraft.value).toContain("trash_first = true");
    expect(configDirty.value).toBe(true);
    const saved = await saveConfig();
    expect(saved?.saved).toBe(true);
    expect(saved?.format).toBe("toml");
    expect(config.value?.format).toBe("toml");
    expect(config.value?.path.endsWith("config.toml")).toBe(true);
    expect(configDirty.value).toBe(false);

    // An edited draft is not overwritten when the format selector changes.
    setConfigDraft("version = 1\n");
    setConfigFormat("yaml");
    expect(configDraft.value).toBe("version = 1\n");
  });

  test("safety draft add/remove/reset and ValidateAndSaveConfig persistence", async () => {
    await loadConfig();
    expect(safetyDraftDirty.value).toBe(false);

    setSafetyDraft({ trashFirst: false, allowDestructive: true, maxConcurrency: 3 });
    expect(safetyDraft.value.trashFirst).toBe(false);
    expect(safetyDraft.value.allowDestructive).toBe(true);
    expect(safetyDraft.value.maxConcurrency).toBe(3);
    expect(safetyDraftDirty.value).toBe(true);

    expect(addSafetyProtectedPath("  ~/Projects  ")).toBe(true);
    expect(addSafetyProtectedPath("~/Projects")).toBe(false);
    expect(addSafetyProtectedPath("   ")).toBe(false);
    expect(safetyDraft.value.extraProtectedPaths).toEqual(["~/Projects"]);
    expect(addSafetyProtectedPath("/Volumes/Archive")).toBe(true);
    removeSafetyProtectedPath(0);
    expect(safetyDraft.value.extraProtectedPaths).toEqual(["/Volumes/Archive"]);

    resetSafetyDraft();
    expect(safetyDraft.value).toEqual(config.value?.safety);
    expect(safetyDraftDirty.value).toBe(false);
    expect(safetyResult.value).toBeNull();

    setSafetyDraft({ maxConcurrency: 6, extraProtectedPaths: ["~/Projects"] });
    const saved = await saveSafetyDraft();
    expect(saved?.valid).toBe(true);
    expect(saved?.saved).toBe(true);
    expect(safetyResult.value?.saved).toBe(true);
    expect(config.value?.safety.maxConcurrency).toBe(6);
    expect(config.value?.safety.extraProtectedPaths).toEqual(["~/Projects"]);
    expect(safetyDraftDirty.value).toBe(false);

    setSafetyDraft({ maxConcurrency: 0 });
    const invalid = await saveSafetyDraft();
    expect(invalid?.valid).toBe(false);
    expect(invalid?.saved).toBe(false);
    expect(safetyResult.value?.errors.some(error => error.includes("max_concurrency must be >= 1"))).toBe(true);
    expect(config.value?.safety.maxConcurrency).toBe(6);
  });
});

describe("history store", () => {
  test("loads records and filters by kind, status and search", async () => {
    const response = await loadHistory();
    expect(response?.records).toHaveLength(6);
    expect(historyResponse.value?.records).toHaveLength(6);
    expect(filteredHistoryRecords.value).toHaveLength(6);

    setHistoryFilter({ kind: "upgrade" });
    expect(historyFilters.value.kind).toBe("upgrade");
    expect(filteredHistoryRecords.value).toHaveLength(2);
    expect(filteredHistoryRecords.value.every(record => record.kind === "upgrade")).toBe(true);

    setHistoryFilter({ status: "failed" });
    expect(filteredHistoryRecords.value.map(record => record.entry_id)).toEqual(["claude-cli"]);

    resetHistoryFilters();
    setHistoryFilter({ search: "timeout" });
    expect(filteredHistoryRecords.value).toHaveLength(1);
    expect(filteredHistoryRecords.value[0].error).toContain("timeout");

    resetHistoryFilters();
    expect(historyFilters.value).toEqual({ kind: "all", status: "all", search: "" });
    expect(filteredHistoryRecords.value).toHaveLength(6);
  });
});

describe("settings store", () => {
  test("resolves appearance from theme mode and system scheme", () => {
    expect(resolveAppearance("system", "light")).toBe("day");
    expect(resolveAppearance("system", "dark")).toBe("night");
    expect(resolveAppearance("light", "dark")).toBe("day");
    expect(resolveAppearance("dark", "light")).toBe("night");

    setSystemScheme("dark");
    expect(themeMode.value).toBe("system");
    expect(appearance.value).toBe("night");
    expect(theme.value).toBe("dark");
    setThemeMode("light");
    expect(appearance.value).toBe("day");
    expect(theme.value).toBe("light");
    toggleAppearance();
    expect(appearance.value).toBe("night");
    toggleAppearance();
    expect(appearance.value).toBe("day");
  });

  test("interface font and Keep Awake defaults update and ignore invalid values", () => {
    expect(interfaceFont.value).toBe("System");
    setInterfaceFont("Geist");
    expect(interfaceFont.value).toBe("Geist");
    setInterfaceFont("Inter");
    expect(interfaceFont.value).toBe("Inter");
    setInterfaceFont("Comic Sans" as "Inter");
    expect(interfaceFont.value).toBe("Inter");

    expect(keepAwakeDefaults.value).toEqual({ durationSeconds: 0, preventDisplay: false });
    setKeepAwakeDefaults({ durationSeconds: 3600.9, preventDisplay: true });
    expect(keepAwakeDefaults.value).toEqual({ durationSeconds: 3600, preventDisplay: true });
    setKeepAwakeDefaults({ durationSeconds: -1, preventDisplay: false });
    expect(keepAwakeDefaults.value).toEqual({ durationSeconds: 3600, preventDisplay: false });
  });
});

describe("telemetry store", () => {
  test("applySnapshot seeds GPU history and deduplicates identical timestamps", async () => {
    const first = await preview.getMonitorSnapshot();
    applySnapshot(first);
    expect(snapshot.value?.timestamp).toBe(first.timestamp);
    expect(gpuHistory.value).toHaveLength(24);
    expect(gpuHistory.value[gpuHistory.value.length - 1]).toBe(first.gpu.utilization_percent as number);

    const historyRef = gpuHistory.value;
    applySnapshot({ ...first });
    expect(gpuHistory.value).toBe(historyRef);

    const second = {
      ...first,
      timestamp: new Date(Date.now() + 1_000).toISOString(),
      gpu: { ...first.gpu, utilization_percent: 42.5 },
    };
    expect(second.timestamp).not.toBe(first.timestamp);
    applySnapshot(second);
    expect(gpuHistory.value).not.toBe(historyRef);
    expect(gpuHistory.value[gpuHistory.value.length - 1]).toBe(42.5);
  });

  test("refreshTelemetry, refreshAwake and telemetry events update shared state", async () => {
    await refreshTelemetry();
    expect(snapshot.value).not.toBeNull();
    expect(awake.value?.active).toBe(false);
    expect(lastTelemetryAt.value).toBeGreaterThan(0);

    await refreshAwake();
    expect(awake.value?.supported).toBe(true);

    applyTelemetryEvent({
      snapshot: snapshot.value!,
      awake: {
        active: true,
        prevent_display: false,
        remaining: 0,
        platform: "darwin",
        supported: true,
        backend: "caffeinate",
      },
    });
    expect(awakeActive.value).toBe(true);
  });

  test("Keep Awake controls use defaults and update the active assertion", async () => {
    setKeepAwakeDefaults({ durationSeconds: 1800, preventDisplay: true });
    resetAwakeControlsToDefaults();
    expect(awakeDuration.value).toBe(1800);
    expect(awakePreventDisplay.value).toBe(true);

    const started = await toggleKeepAwake();
    expect(started?.active).toBe(true);
    expect(started?.prevent_display).toBe(true);
    expect(started?.expires_at).toBeDefined();
    expect(awakeActive.value).toBe(true);

    await setAwakeControlDuration(60);
    expect(awakeDuration.value).toBe(60);
    await setAwakeControlDuration(120);
    expect(awake.value?.active).toBe(true);
    expect(awake.value?.expires_at).toBeDefined();

    await setAwakePreventDisplay(false);
    expect(awakePreventDisplay.value).toBe(false);
    expect(awake.value?.prevent_display).toBe(false);

    tickClock(Date.now());
    expect(awakeRemainingText.value).not.toBe("Off");

    const stopped = await quickToggleAwake();
    expect(stopped?.active).toBe(false);
    expect(awakeActive.value).toBe(false);

    applyAwake({
      active: false,
      prevent_display: false,
      remaining: 0,
      platform: "darwin",
      supported: false,
      backend: "",
      diagnostic: "unsupported host",
    });
    expect(awakeControlsDisabled.value).toBe(true);
  });
});

describe("operations and maintenance stores", () => {
  test("progress helpers and operation lifecycle", () => {
    expect(progressPercent(null)).toBe(0);
    expect(progressPercent({ phase: "scan", kind: "cleanup", completed: 1, total: 4, bytes: 0, cached: false, timestamp: "" })).toBe(25);
    expect(progressPercent({ phase: "scan", kind: "cleanup", completed: 1, total: 0, bytes: 0, cached: false, timestamp: "" })).toBe(100);
    expect(progressPercent({ phase: "scan", kind: "cleanup", completed: -1, total: 0, bytes: 0, cached: false, timestamp: "" })).toBe(0);
    expect(
      progressLabel(
        {
          phase: "execute",
          kind: "upgrade",
          entryName: "Homebrew Formulae",
          completed: 1,
          total: 2,
          bytes: 1536,
          cached: true,
          message: "done",
          timestamp: "",
        },
        "idle",
      ),
    ).toBe("Upgrading · 1/2 · Homebrew Formulae · 1.5 KB · cached · done");
    expect(progressLabel(null, "idle")).toBe("idle");

    beginOperation("one");
    expect(activeOperation.value).toBe("one");
    expect(progressOperation.value).toBe("one");
    beginOperation("two");
    endOperation("one");
    expect(activeOperation.value).toBe("two");
    endOperation("two");
    expect(activeOperation.value).toBeNull();
  });

  test("installEventSubscriptions routes progress, telemetry, awake and navigate events", async () => {
    const dispose = installEventSubscriptions();
    try {
      beginOperation("cleanup-scan");
      await preview.scan({ kind: "cleanup" });
      expect(progress.value?.phase).toBe("scan");
      expect(progressOperation.value).toBe("cleanup-scan");
      endOperation("cleanup-scan");

      await preview.getMonitorSnapshot();
      expect(snapshot.value).not.toBeNull();

      await preview.setAwake({ active: true });
      expect(awake.value?.active).toBe(true);

      await preview.openMainWindow("history");
      expect(activeView.value).toBe("history");
    } finally {
      dispose();
    }

    await preview.setAwake({ active: false });
    expect(awake.value?.active).toBe(true);
    await preview.openMainWindow("settings");
    expect(activeView.value).toBe("history");
  });

  test("runScanAll scans every enabled entry and resets cleanly", async () => {
    const report = await runScanAll();
    expect(report).not.toBeNull();
    expect(scanAllReport.value?.scanId).toBe(report?.scanId);
    expect(scanAllRunning.value).toBe(false);
    expect(report?.entries.some(entry => entry.kind === "cleanup")).toBe(true);
    expect(report?.entries.some(entry => entry.kind === "upgrade")).toBe(true);
    resetMaintenanceState();
    expect(scanAllReport.value).toBeNull();
  });
});
