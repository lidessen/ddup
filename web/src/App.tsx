import { mapSignal } from "meowjsx/signal";
import { hasLiveRuntime } from "./bridge";
import { activeView, parseView, type View } from "./navigation";
import { appearance, interfaceFont } from "./settings-store";
import { Sprite } from "./blocks/icons";
import { PopoverView } from "./blocks/popover-view";
import { Shell } from "./blocks/shell";

export type HostSurface = "desktop" | "preview";
export type TitlebarMode = "hidden-macos" | "default";

/** The MyGo runtime marks the desktop host; a plain browser is preview mode. */
export function hostSurface(): HostSurface {
  return hasLiveRuntime() ? "desktop" : "preview";
}

function isMacDesktop(): boolean {
  if (!hasLiveRuntime()) return false;
  const runtime = typeof window !== "undefined" ? window.mygo : undefined;
  const platform = typeof runtime?.platform === "string" ? runtime.platform.toLowerCase() : "";
  if (platform) return platform.includes("darwin") || platform.includes("mac");
  if (typeof navigator !== "undefined") {
    return /mac/i.test(navigator.platform || "") || /mac os x/i.test(navigator.userAgent || "");
  }
  // The MyGo desktop host is macOS-first and configures the main window with
  // a hidden title bar; without platform metadata, treat it as macOS.
  return true;
}

/** Main-window pages reserve the traffic-light inset; flyouts do not. */
export function titlebarModeFor(view: View): TitlebarMode {
  if (view === "popover") return "default";
  return isMacDesktop() ? "hidden-macos" : "default";
}

/** Hash-change resolution: a popover window stays isolated on #popover and
 * ignores main-workbench routes. */
export function resolveHashView(current: View, hash: string): View {
  const next = parseView(hash);
  if (current === "popover" && next !== "popover") return "popover";
  return next;
}

export function App() {
  return mapSignal(appearance, mode =>
    mapSignal(interfaceFont, font =>
      mapSignal(activeView, view => (
        <div
          id="ddup-pearl"
          data-appearance={mode}
          data-font={font.toLowerCase()}
          data-host={hostSurface()}
          data-titlebar={titlebarModeFor(view)}
          data-surface={view === "popover" ? "popover" : "workbench"}
        >
          <Sprite />
          {view === "popover" ? <PopoverView /> : <Shell />}
        </div>
      )),
    ),
  );
}
