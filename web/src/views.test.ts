import { beforeEach, describe, expect, test } from "bun:test";
import { h } from "meowjsx";
import { renderToHtml } from "meowjsx/web";
import * as preview from "./preview-bridge";
import { CleanupView } from "./blocks/cleanup-view";
import { HistoryView } from "./blocks/history-view";
import { SettingsView } from "./blocks/settings-view";
import { UpgradesView } from "./blocks/upgrades-view";
import {
  addSafetyProtectedPath,
  config,
  ensureRegistryLoaded,
  loadConfig,
  registry,
  registryError,
  resetRegistryState,
  safetyDraft,
  saveSafetyDraft,
  setSafetyDraft,
} from "./registry-store";
import {
  cleanupPlan,
  cleanupScan,
  cleanupSelectableIds,
  cleanupSelectedIds,
  discardCleanupPlan,
  planCleanup,
  resetCleanupState,
  scanCleanup,
} from "./cleanup-store";
import {
  invalidateUpgradesPlan,
  planUpgrades,
  resetUpgradesState,
  scanUpgrades,
  setUpgradeEntrySelected,
  toggleUpgradeItem,
  upgradesPlan,
  upgradesReport,
  upgradesScan,
  upgradesSelectedCount,
} from "./upgrades-store";
import { historyResponse, loadHistory, resetHistoryState } from "./history-store";
import { resetTelemetryState } from "./telemetry-store";
import { resetOperationsState } from "./operations-store";
import { resetSettingsState } from "./settings-store";

beforeEach(() => {
  preview.resetPreviewBridgeState();
  resetRegistryState();
  resetHistoryState();
  resetCleanupState();
  resetUpgradesState();
  resetSettingsState();
  resetTelemetryState();
  resetOperationsState();
});

describe("scan scope isolation", () => {
  test("cleanup scan scope lists cleanup rules only and upgrade scope lists upgrade rules only", async () => {
    await ensureRegistryLoaded();

    const cleanup = renderToHtml(h(CleanupView, null));
    expect(cleanup).toContain("Homebrew Cache");
    expect(cleanup).toContain("Xcode Derived Data");
    expect(cleanup).not.toContain("Homebrew Formulae");
    expect(cleanup).not.toContain("Bun CLI");
    expect(cleanup).not.toContain("Mac App Store Apps");

    const upgrades = renderToHtml(h(UpgradesView, null));
    expect(upgrades).toContain("Homebrew Formulae");
    expect(upgrades).toContain("Bun CLI");
    expect(upgrades).toContain("Mac App Store Apps");
    expect(upgrades).not.toContain("Homebrew Cache");
    expect(upgrades).not.toContain("npm Cache");
    expect(upgrades).not.toContain("Xcode Derived Data");
  });

  test("disabling a rule removes it from its own scope without hiding the other kind", async () => {
    await ensureRegistryLoaded();
    const base = registry.value!;
    registry.value = {
      ...base,
      entries: base.entries.map(entry =>
        entry.id === "homebrew-cache" ? { ...entry, enabled: false } : entry,
      ),
    };

    const cleanup = renderToHtml(h(CleanupView, null));
    expect(cleanup).not.toContain("Homebrew Cache");
    expect(cleanup).toContain("Xcode Derived Data");

    const upgrades = renderToHtml(h(UpgradesView, null));
    expect(upgrades).toContain("Homebrew Formulae");
  });

  test("all-disabled and registry-error states replace the scope instead of leaking rules", async () => {
    await ensureRegistryLoaded();
    const base = registry.value!;

    registry.value = {
      ...base,
      entries: base.entries.map(entry => (entry.kind === "cleanup" ? { ...entry, enabled: false } : entry)),
    };
    const empty = renderToHtml(h(CleanupView, null));
    expect(empty).toContain('href="#registry"');
    expect(empty).not.toContain("Homebrew Cache");
    expect(empty).not.toContain("Xcode Derived Data");
    expect(empty).not.toContain('role="alert"');

    registry.value = null;
    registryError.value = "registry unavailable";
    const errored = renderToHtml(h(CleanupView, null));
    expect(errored).toContain('role="alert"');
    expect(errored).toContain("registry unavailable");
    expect(errored).not.toContain("Homebrew Cache");
    expect(errored).not.toContain("Xcode Derived Data");
  });
});

describe("dry-run plan state", () => {
  test("cleanup plan is a dry-run of scanned entries and discarding it keeps the selection", async () => {
    await scanCleanup();
    const plan = await planCleanup();
    expect(plan).not.toBeNull();
    expect(plan!.dryRun).toBe(true);
    expect(plan!.scanId).toBe(cleanupScan.value!.scanId);
    expect(plan!.entries.length).toBeGreaterThan(0);
    expect(plan!.entries.every(entry => entry.kind === "cleanup")).toBe(true);
    expect(plan!.summary.totalEntries).toBe(plan!.entries.length);
    expect(plan!.summary.executableEntries).toBe(
      plan!.entries.filter(entry => entry.allowed && entry.items.some(item => item.executable)).length,
    );

    discardCleanupPlan();
    expect(cleanupPlan.value).toBeNull();
    expect(cleanupScan.value).not.toBeNull();
    expect(cleanupSelectableIds.value.length).toBeGreaterThan(0);
    expect(cleanupSelectedIds.value.size).toBe(cleanupSelectableIds.value.length);
  });

  test("upgrade plan includes only selected entries and items and invalidates without dropping selection", async () => {
    await scanUpgrades();
    setUpgradeEntrySelected("brew-casks", false);
    toggleUpgradeItem("brew-formulae", "brew-formulae:jq", false);
    const selectedCount = upgradesSelectedCount.value;

    const plan = await planUpgrades();
    expect(plan).not.toBeNull();
    expect(plan!.dryRun).toBe(true);
    expect(plan!.scanId).toBe(upgradesScan.value!.scanId);
    expect(plan!.entries.every(entry => entry.kind === "upgrade")).toBe(true);
    expect(plan!.entries.map(entry => entry.entryId)).not.toContain("brew-casks");
    const brew = plan!.entries.find(entry => entry.entryId === "brew-formulae");
    expect(brew).toBeDefined();
    const jq = brew!.items.find(item => item.item.id === "brew-formulae:jq");
    expect(jq?.selected).toBe(false);
    expect(jq?.executable).toBe(false);
    expect(plan!.summary.totalItems).toBe(selectedCount);
    expect(plan!.summary.executableItems).toBe(selectedCount);
    expect(plan!.summary.executableEntries).toBe(plan!.entries.length);

    invalidateUpgradesPlan();
    expect(upgradesPlan.value).toBeNull();
    expect(upgradesReport.value).toBeNull();
    expect(upgradesScan.value).not.toBeNull();
    expect(upgradesSelectedCount.value).toBe(selectedCount);
  });
});

describe("protected path safety", () => {
  test("protected paths are trimmed, unique, shown in settings, and invalid paths cannot be saved", async () => {
    await loadConfig();
    setSafetyDraft({ maxConcurrency: 6 });

    expect(addSafetyProtectedPath("  ~/Projects  ")).toBe(true);
    expect(addSafetyProtectedPath("~/Projects")).toBe(false);
    expect(addSafetyProtectedPath("   ")).toBe(false);
    expect(safetyDraft.value.extraProtectedPaths).toEqual(["~/Projects"]);

    const html = renderToHtml(h(SettingsView, null));
    expect(html).toContain('aria-label="Remove protected path ~/Projects"');

    const saved = await saveSafetyDraft();
    expect(saved?.valid).toBe(true);
    expect(saved?.saved).toBe(true);
    expect(safetyDraft.value.extraProtectedPaths).toEqual(["~/Projects"]);

    setSafetyDraft({ extraProtectedPaths: ["relative/path"] });
    const rejected = await saveSafetyDraft();
    expect(rejected?.valid).toBe(false);
    expect(rejected?.saved).toBe(false);
    expect(safetyDraft.value.extraProtectedPaths).toEqual(["relative/path"]);
    expect(config.value?.safety.extraProtectedPaths).toEqual(["~/Projects"]);
  });
});

describe("HTML escaping contract", () => {
  test("untrusted history text is escaped in rendered markup", async () => {
    await loadHistory();
    const base = historyResponse.value!;
    const payload = '<img src=x onerror="alert(1)">';
    historyResponse.value = {
      ...base,
      records: [{ ...base.records[0], entry_id: payload, target: payload, error: payload }],
    };

    const html = renderToHtml(h(HistoryView, null));
    expect(html).not.toContain(payload);
    expect(html).not.toContain("<img");
    expect(html).toContain("&lt;img");
  });
});
