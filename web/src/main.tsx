import "./styles.css";
import "./pearl-surface.css";
import "./workbench.css";
import "./desktop.css";

import { createRuntime } from "meowjsx";
import { createWebRenderer } from "meowjsx/web";
import { createMeowtail } from "meowtail";
import { createMeowtailTheme } from "meowtail/web";
import { defineMeowtailTheme } from "meowtail/theme";

import { App, resolveHashView } from "./App";
import { isPreviewMode } from "./bridge";
import { loadHistory } from "./history-store";
import { activeView, parseView, syncView, type View } from "./navigation";
import { installEventSubscriptions } from "./operations-store";
import { ensureConfigLoaded, ensureRegistryLoaded } from "./registry-store";
import { loadRunningApps } from "./running-store";
import { initSettings } from "./settings-store";
import { refreshSnapshot, refreshTelemetry, resetAwakeControlsToDefaults, tickClock } from "./telemetry-store";

function loadForView(view: View): void {
  switch (view) {
    case "cleanup":
    case "upgrades":
      void ensureRegistryLoaded();
      break;
    case "registry":
      void ensureRegistryLoaded();
      void ensureConfigLoaded();
      break;
    case "history":
      void loadHistory();
      break;
    case "settings":
      void ensureConfigLoaded();
      break;
    case "overview":
    case "popover":
      void loadRunningApps();
      break;
    default:
      break;
  }
}

function restorePopoverHash(): void {
  try {
    window.history.replaceState(null, "", "#popover");
  } catch {
    window.location.hash = "#popover";
  }
}

function installHashRouting(): () => void {
  const onHashChange = () => {
    const raw = window.location.hash;
    const current = activeView.value;
    const next = resolveHashView(current, raw);
    if (current === "popover" && next === "popover" && parseView(raw) !== "popover") {
      restorePopoverHash();
      return;
    }
    syncView(`#${next}`);
  };
  window.addEventListener("hashchange", onHashChange);
  return () => window.removeEventListener("hashchange", onHashChange);
}

function syncHashWithActiveView(): () => void {
  return activeView.subscribe(view => {
    if (view === "popover") return;
    const target = `#${view}`;
    if (window.location.hash === target) return;
    try {
      window.history.replaceState(null, "", target);
    } catch {
      window.location.hash = target;
    }
  });
}

async function boot(): Promise<void> {
  initSettings();
  resetAwakeControlsToDefaults();

  const root = document.getElementById("app");
  if (!root) throw new Error("DDUP: missing #app root");

  syncView(window.location.hash || "#cleanup");

  const stopEvents = installEventSubscriptions();
  const stopHashRouting = installHashRouting();
  const stopHashSync = syncHashWithActiveView();
  const stopViewLoads = activeView.subscribe(view => loadForView(view));

  void refreshTelemetry();
  loadForView(activeView.value);

  const clockTimer = window.setInterval(() => tickClock(), 1_000);
  const previewTimer = isPreviewMode() ? window.setInterval(() => void refreshSnapshot(), 2_000) : null;

  if (import.meta.hot) {
    import.meta.hot.dispose(() => {
      stopEvents();
      stopHashRouting();
      stopHashSync();
      stopViewLoads();
      window.clearInterval(clockTimer);
      if (previewTimer !== null) window.clearInterval(previewTimer);
    });
  }

  const theme = createMeowtailTheme({
    theme: defineMeowtailTheme(),
    tailwind: false,
    page: false,
  });
  const runtime = createRuntime({
    plugins: [createMeowtail(), theme],
  });
  await theme.ready;
  createWebRenderer(runtime).render(<App />, root);
}

void boot().catch(error => {
  console.error("DDUP: failed to start", error);
  const root = document.getElementById("app");
  if (root) {
    root.textContent = error instanceof Error && error.message ? error.message : "DDUP failed to start";
  }
});
