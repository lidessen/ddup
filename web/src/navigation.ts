// Hash routing for the six main workbench views plus the isolated #popover
// surface hosted in the menu bar flyout window.

import { signal } from "meowjsx/signal";

export type MainView = "overview" | "cleanup" | "upgrades" | "registry" | "history" | "settings";
export type View = MainView | "popover";

export interface ViewDefinition {
  readonly id: MainView;
  readonly label: string;
}

export const MAIN_VIEWS: readonly ViewDefinition[] = [
  { id: "overview", label: "Overview" },
  { id: "cleanup", label: "Cleanup" },
  { id: "upgrades", label: "Upgrades" },
  { id: "registry", label: "Registry" },
  { id: "history", label: "History" },
  { id: "settings", label: "Settings" },
];

const MAIN_VIEW_IDS = new Set<string>(MAIN_VIEWS.map(view => view.id));

export function isMainView(value: string): value is MainView {
  return MAIN_VIEW_IDS.has(value);
}

export function isPopoverView(value: string): boolean {
  return value === "popover";
}

export const activeView = signal<View>("overview");

/** Parses a location hash ("#cleanup", "#popover", or bare) into a view.
 * Unknown hashes fall back to the overview. */
export function parseView(hash: string): View {
  const path = hash
    .replace(/^#/, "")
    .split("?")[0]
    .split("/")
    .filter(Boolean)
    .join("/")
    .toLowerCase();
  if (path === "popover") return "popover";
  if (isMainView(path)) return path;
  return "overview";
}

/** Synchronizes the active view signal from a hash and returns the view. */
export function syncView(hash: string): View {
  const view = parseView(hash);
  activeView.value = view;
  return view;
}

/** Navigates to a view, optionally updating the page hash. Popover routes
 * stay isolated: navigating to a main view from the popover is ignored unless
 * explicitly allowed by the caller. */
export function navigateTo(view: View, options: { updateHash?: boolean } = { updateHash: true }): void {
  if (activeView.value === "popover" && view !== "popover") return;
  activeView.value = view;
  if (options.updateHash && typeof window !== "undefined" && typeof window.location !== "undefined") {
    const target = `#${view}`;
    if (window.location.hash !== target) window.location.hash = target;
  }
}

/** Handles a "ddup:navigate" event emitted by OpenMainWindow. The popover
 * ignores it so its own route never changes. */
export function applyNavigateEvent(view: string): void {
  if (activeView.value === "popover") return;
  const normalized = String(view || "").replace(/^#/, "").trim().toLowerCase();
  if (isMainView(normalized)) {
    activeView.value = normalized;
  } else if (normalized === "" || normalized === "overview") {
    activeView.value = "overview";
  }
}

/** Returns the route used when a view is opened as a standalone window. */
export function hashForView(view: View): string {
  return `#${view}`;
}
