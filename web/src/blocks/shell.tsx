import { mapSignal } from "meowjsx/signal";
import { activeView, MAIN_VIEWS, navigateTo, type View } from "../navigation";
import { appearance, toggleAppearance } from "../settings-store";
import { CleanupView } from "./cleanup-view";
import { HistoryView } from "./history-view";
import { DdupMark, Icon, ViewIcon } from "./icons";
import { KeepAwakeQuickPill } from "./keep-awake";
import { OverviewView } from "./overview-view";
import { RegistryView } from "./registry-view";
import { SettingsView } from "./settings-view";
import { UpgradesView } from "./upgrades-view";
import { ariaBool } from "./shared";

/** Switches the main workbench body for the active main view. */
export function MainViewSwitch({ view }: { view: View }) {
  switch (view) {
    case "cleanup":
      return <CleanupView />;
    case "upgrades":
      return <UpgradesView />;
    case "registry":
      return <RegistryView />;
    case "history":
      return <HistoryView />;
    case "settings":
      return <SettingsView />;
    case "overview":
    default:
      return <OverviewView />;
  }
}

/** Crabbro Pearl workbench shell: titlebar-safe header, six-view navigation,
 * quick Keep Awake control, Day/Night switcher, and the main view body. */
export function Shell() {
  return (
    <div class="shell" data-shell="pearl">
      <header class="bar" aria-label="DDUP toolbar">
        <div class="bar-identity">
          <DdupMark />
          <span class="bar-name">DDUP</span>
        </div>
        <nav class="nav-tabs" aria-label="Main views">
          {MAIN_VIEWS.map(view => (
            <button
              type="button"
              class="nav-tab"
              data-view={view.id}
              data-app-region="no-drag"
              aria-current={mapSignal(activeView, current => (current === view.id ? "page" : "false"))}
              data-active={mapSignal(activeView, current => ariaBool(current === view.id))}
              onClick={() => navigateTo(view.id)}
            >
              <ViewIcon view={view.id} />
              <span class="nav-tab-label">{view.label}</span>
            </button>
          ))}
        </nav>
        <div class="bar-actions">
          <KeepAwakeQuickPill />
          <button
            type="button"
            id="ddup-appearance-toggle"
            class="appearance-toggle"
            data-app-region="no-drag"
            aria-label={mapSignal(appearance, mode => (mode === "night" ? "Switch to day appearance" : "Switch to night appearance"))}
            data-current={mapSignal(appearance, mode => mode)}
            onClick={() => toggleAppearance()}
          >
            {mapSignal(appearance, mode => (
              <>
                <Icon name={mode === "night" ? "sun" : "moon"} />
                <span>{mode === "night" ? "Day" : "Night"}</span>
              </>
            ))}
          </button>
        </div>
      </header>
      <main class="main-view" id="main-view">
        {mapSignal(activeView, view => (
          <MainViewSwitch view={view} />
        ))}
      </main>
    </div>
  );
}
