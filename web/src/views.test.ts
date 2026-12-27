import { beforeEach, describe, expect, test } from "bun:test";
import { h } from "meowjsx";
import { renderToHtml } from "meowjsx/web";
import * as preview from "./preview-bridge";
import { App, hostSurface, titlebarModeFor } from "./App";
import { activeView } from "./navigation";
import { CleanupView } from "./blocks/cleanup-view";
import { HistoryView } from "./blocks/history-view";
import { OverviewView } from "./blocks/overview-view";
import { PopoverView } from "./blocks/popover-view";
import { RegistryView } from "./blocks/registry-view";
import { SettingsView } from "./blocks/settings-view";
import { Shell } from "./blocks/shell";
import { resetDisclosures } from "./blocks/shared";
import { UpgradesView } from "./blocks/upgrades-view";
import {
  addSafetyProtectedPath,
  ensureRegistryLoaded,
  loadConfig,
  patchRegistryFilter,
  resetRegistryState,
  setRegistryTab,
  setSafetyDraft,
} from "./registry-store";
import { loadHistory, resetHistoryState } from "./history-store";
import { resetCleanupState } from "./cleanup-store";
import { planUpgrades, resetUpgradesState, scanUpgrades } from "./upgrades-store";
import { resetSettingsState, setInterfaceFont, setThemeMode } from "./settings-store";
import { applySnapshot, refreshTelemetry, resetTelemetryState, snapshot } from "./telemetry-store";
import { resetOperationsState } from "./operations-store";
import { resetMaintenanceState } from "./maintenance-store";

beforeEach(() => {
  preview.resetPreviewBridgeState();
  resetRegistryState();
  resetHistoryState();
  resetCleanupState();
  resetUpgradesState();
  resetSettingsState();
  resetTelemetryState();
  resetOperationsState();
  resetMaintenanceState();
  resetDisclosures();
  activeView.value = "overview";
});

const countOccurrences = (text: string, needle: string): number => text.split(needle).length - 1;

describe("upgrades view", () => {
  test("renders grouped upgrades, version diffs, and action buttons", async () => {
    await ensureRegistryLoaded();
    await scanUpgrades();
    const html = renderToHtml(h(UpgradesView, null));
    expect(html).toContain('class="view view-upgrades"');
    expect(html).toContain("Homebrew");
    expect(html).toContain("Apps");
    expect(html).toContain("CLI / Tools");
    expect(html).toContain('data-group="homebrew"');
    expect(html).toContain('data-group="apps"');
    expect(html).toContain('data-group="cli"');
    expect(html).toContain("2.47.1 → 2.48.1");
    expect(html).toContain("version-diff");
    expect(html).toContain('type="checkbox"');
    expect(html).toContain("Scan Upgrades");
    expect(html).toContain("Preview Plan");
    expect(html).toContain("Upgrade Selected");
    expect(html).toContain("items selected for upgrade");
  });

  test("renders plan preview and expandable command output log after execution", async () => {
    await ensureRegistryLoaded();
    await scanUpgrades();
    await planUpgrades();
    const planHtml = renderToHtml(h(UpgradesView, null));
    expect(planHtml).toContain("Upgrade Plan Preview");
    expect(planHtml).toContain("Homebrew Formulae");

    const { executeUpgradesAction } = await import("./upgrades-store");
    await executeUpgradesAction();
    const logHtml = renderToHtml(h(UpgradesView, null));
    expect(logHtml).toContain("Upgrade Log");
    expect(logHtml).toContain("result-output");
    expect(logHtml).toContain("Upgrading git");
    expect(logHtml).toContain("Hide output");
  });

  test("shows the empty state before a scan", () => {
    const html = renderToHtml(h(UpgradesView, null));
    expect(html).toContain("Scan for available software updates");
    expect(html).toContain("Scan Upgrades");
  });
});

describe("registry view", () => {
  test("renders rules browser with filters, badges, detect preconditions and primitive spec", async () => {
    await ensureRegistryLoaded();
    await loadConfig();
    const html = renderToHtml(h(RegistryView, null));
    expect(html).toContain('class="view view-registry"');
    expect(html).toContain("Rules Browser");
    expect(html).toContain("Config Editor");
    expect(html).toContain("homebrew-cache");
    expect(html).toContain("Builtin");
    expect(html).toContain("Enabled");
    expect(html).toContain("Detect preconditions &amp; primitive spec");
    expect(html).toContain("primitive-spec");
    expect(html).toContain("registry-filter-kind");
    expect(html).toContain("registry-filter-category");
    expect(html).toContain("registry-filter-primitive");
    expect(html).toContain("registry-filter-risk");
    expect(html).toContain("registry-search");
    expect(html).toContain("brew");

    patchRegistryFilter({ kind: "cleanup", risk: "destructive", search: "xcode" });
    const filtered = renderToHtml(h(RegistryView, null));
    expect(filtered).toContain("xcode-archives");
    expect(filtered).not.toContain('data-entry="brew-formulae"');
  });

  test("renders the single-file config editor with format selector and conflict banner", async () => {
    await ensureRegistryLoaded();
    await loadConfig();
    setRegistryTab("config");
    const html = renderToHtml(h(RegistryView, null));
    expect(html).toContain('id="config-editor"');
    expect(html).toContain('id="config-format"');
    expect(html).toContain('value="yaml"');
    expect(html).toContain('value="toml"');
    expect(html).toContain('id="config-validate"');
    expect(html).toContain('id="config-save"');
    expect(html).toContain("Validate");
    expect(html).toContain("Save Config");
    expect(html).toContain("config.yaml");
    expect(html).toContain("In sync");

    preview.previewSimulateConfigConflict(true);
    await loadConfig();
    const conflict = renderToHtml(h(RegistryView, null));
    expect(conflict).toContain("config-conflict");
    expect(conflict).toContain("Configuration conflict");
    expect(conflict).toContain("multiple config files");
  });
});

describe("history view", () => {
  test("renders summary KPIs, filters and the audit log table", async () => {
    await loadHistory();
    const html = renderToHtml(h(HistoryView, null));
    expect(html).toContain('class="view view-history"');
    expect(html).toContain("Total Reclaimed");
    expect(html).toContain("Total Upgraded");
    expect(html).toContain("Cleanup Runs");
    expect(html).toContain("Last Activity");
    expect(html).toContain("2.44 GB");
    expect(html).toContain("history-kind-filter");
    expect(html).toContain("history-status-filter");
    expect(html).toContain("history-search");
    expect(html).toContain("audit-table");
    expect(countOccurrences(html, 'data-testid="audit-row"')).toBe(6);
    expect(html).toContain("npm-cache");
    expect(html).toContain("homebrew-cache");
  });

  test("re-renders with filtered rows", async () => {
    await loadHistory();
    const { setHistoryFilter } = await import("./history-store");
    setHistoryFilter({ kind: "upgrade" });
    const html = renderToHtml(h(HistoryView, null));
    expect(countOccurrences(html, 'data-testid="audit-row"')).toBe(2);
    expect(html).toContain("brew-formulae");
    expect(html).not.toContain("homebrew-cache");
  });
});

describe("settings view", () => {
  test("renders appearance, safety policy controls and Keep Awake defaults", async () => {
    await loadConfig();
    setSafetyDraft({ maxConcurrency: 6 });
    addSafetyProtectedPath("~/Projects");
    const html = renderToHtml(h(SettingsView, null));
    expect(html).toContain('class="view view-settings"');
    expect(html).toContain("Theme mode");
    expect(html).toContain('data-mode="system"');
    expect(html).toContain('data-mode="light"');
    expect(html).toContain('data-mode="dark"');
    expect(html).toContain("Interface font");
    expect(html).toContain('data-font="inter"');
    expect(html).toContain('data-font="geist"');
    expect(html).toContain("Safety Policy");
    expect(html).toContain('id="settings-trash-first"');
    expect(html).toContain('id="settings-allow-destructive"');
    expect(html).toContain('id="settings-max-concurrency"');
    expect(html).toContain("~/Projects");
    expect(html).toContain('id="settings-protected-path-input"');
    expect(html).toContain('id="settings-add-protected-path"');
    expect(html).toContain('id="settings-save-safety"');
    expect(html).toContain("Save Safety Policy");
    expect(html).toContain("Keep Awake Defaults");
    expect(html).toContain('id="settings-awake-prevent-display"');
    expect(html).toContain("Unsaved changes");
    expect(html).toContain("ValidateAndSaveConfig");
  });
});

describe("popover view", () => {
  test("renders the 376px compact surface with health, host capsule, metrics, bluetooth, processes, quick bar and stats", async () => {
    await refreshTelemetry();
    const html = renderToHtml(h(PopoverView, null));
    expect(html).toContain('id="popover"');
    expect(html).toContain('class="view-popover"');
    expect(html).toContain("System Health");
    expect(html).toContain("Apple M3 Max");
    expect(html).toContain("64 GB");
    expect(html).toContain("macOS 15.3");
    expect(html).toContain("host-capsule");
    expect(countOccurrences(html, 'class="popover-cell"')).toBe(6);
    expect(html).toContain('data-metric="cpu"');
    expect(html).toContain('data-metric="gpu"');
    expect(html).toContain('data-metric="memory"');
    expect(html).toContain('data-metric="disk"');
    expect(html).toContain('data-metric="network"');
    expect(html).toContain('data-metric="thermal"');
    expect(html).toContain("gpu-sparkline");
    expect(html).toContain("AirPods Pro");
    expect(html).toContain("Top Processes");
    expect(html).toContain("Xcode");
    expect(html).toContain("Camera");
    expect(html).toContain("Mic");
    expect(html).toContain('id="popover-awake-toggle"');
    expect(html).toContain('data-preset="1800"');
    expect(html).toContain("popover-open-main");
    expect(html).toContain("Open DDUP");
    expect(html).toContain("popover-stats");
    expect(html).toContain("Cleaned");
    expect(html).toContain("Upgraded");
    expect(html).toContain("Runs");
  });

  test("hides the Bluetooth bar when no devices are present and degrades GPU honestly", async () => {
    await refreshTelemetry();
    const base = snapshot.value!;
    applySnapshot({
      ...base,
      timestamp: new Date(Date.now() + 5000).toISOString(),
      bluetooth: { ...base.bluetooth, devices: [] },
      gpu: {
        ...base.gpu,
        status: "unavailable",
        utilization_percent: null,
        power_watts: null,
        diagnostic: "GPU counters are not exposed on this Mac.",
      },
    });
    const html = renderToHtml(h(PopoverView, null));
    expect(html).not.toContain("AirPods Pro");
    expect(html).not.toContain('data-testid="bluetooth-bar"');
    expect(html).toContain("GPU counters are not exposed on this Mac.");
    expect(html).toContain('data-degraded="true"');
  });

  test("shows a waiting state before telemetry arrives", () => {
    const html = renderToHtml(h(PopoverView, null));
    expect(html).toContain("Waiting for telemetry");
  });
});

describe("overview, cleanup, shell and App shell", () => {
  test("overview and cleanup views render their workbench surfaces", async () => {
    await refreshTelemetry();
    const overview = renderToHtml(h(OverviewView, null));
    expect(overview).toContain('class="view view-overview"');
    expect(overview).toContain("System Health");
    expect(overview).toContain("Top Processes");
    expect(overview).toContain("Keep Awake");

    const cleanup = renderToHtml(h(CleanupView, null));
    expect(cleanup).toContain('class="view view-cleanup"');
    expect(cleanup).toContain("Scan Cleanup");
    expect(cleanup).toContain("Run a scan to find reclaimable space");
  });

  test("shell renders the Crabbro Pearl header with six nav tabs, awake pill and appearance switch", async () => {
    await refreshTelemetry();
    const html = renderToHtml(h(Shell, null));
    expect(html).toContain('class="bar"');
    expect(html).toContain('aria-label="DDUP"');
    expect(html).toContain("bar-identity");
    expect(html).toContain("nav-tabs");
    for (const view of ["overview", "cleanup", "upgrades", "registry", "history", "settings"]) {
      expect(html).toContain(`data-view="${view}"`);
    }
    expect(countOccurrences(html, 'class="nav-tab"')).toBe(6);
    expect(html).toContain('id="ddup-awake-pill"');
    expect(html).toContain('id="ddup-appearance-toggle"');
    expect(html).toContain('data-current="day"');
    expect(html).toContain('id="main-view"');
    expect(html).toContain('class="view view-overview"');

    activeView.value = "upgrades";
    setThemeMode("dark");
    const darkHtml = renderToHtml(h(Shell, null));
    expect(countOccurrences(darkHtml, 'class="nav-tab"')).toBe(6);
    expect(darkHtml).toContain('data-view="upgrades"');
    expect(darkHtml).toContain('aria-current="page"');
    expect(darkHtml).toContain('data-current="night"');
    expect(darkHtml).toContain('class="view view-upgrades"');
  });

  test("App binds appearance, font, host and surface attributes around shell and popover", () => {
    const html = renderToHtml(h(App, null));
    expect(html).toContain('id="ddup-pearl"');
    expect(html).toContain('data-appearance="day"');
    expect(html).toContain('data-font="system"');
    expect(html).toContain('data-host="preview"');
    expect(html).toContain('data-titlebar="default"');
    expect(html).toContain('data-surface="workbench"');
    expect(html).toContain('class="pearl-sprite"');
    expect(html).toContain('class="shell"');

    setThemeMode("dark");
    setInterfaceFont("Geist");
    activeView.value = "history";
    const night = renderToHtml(h(App, null));
    expect(night).toContain('data-appearance="night"');
    expect(night).toContain('data-font="geist"');
    expect(night).toContain('class="view view-history"');

    activeView.value = "popover";
    const popover = renderToHtml(h(App, null));
    expect(popover).toContain('data-surface="popover"');
    expect(popover).toContain('data-titlebar="default"');
    expect(popover).toContain('id="popover"');
    expect(popover).not.toContain('id="main-view"');
  });

  test("desktop host marks hidden-macos titlebar for main views only", () => {
    const previous = (globalThis as { window?: unknown }).window;
    const runtime = {
      call: () => Promise.resolve(),
      on: () => () => {},
      platform: "darwin",
      version: "0.2.0",
    };
    (globalThis as { window?: unknown }).window = { mygo: runtime, location: { hash: "" } };
    try {
      expect(hostSurface()).toBe("desktop");
      expect(titlebarModeFor("overview")).toBe("hidden-macos");
      expect(titlebarModeFor("popover")).toBe("default");
      const html = renderToHtml(h(App, null));
      expect(html).toContain('data-host="desktop"');
      expect(html).toContain('data-titlebar="hidden-macos"');
      activeView.value = "popover";
      const popover = renderToHtml(h(App, null));
      expect(popover).toContain('data-titlebar="default"');
    } finally {
      (globalThis as { window?: unknown }).window = previous;
    }
  });
});
