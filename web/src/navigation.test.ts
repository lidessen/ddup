import { afterEach, beforeEach, describe, expect, test } from "bun:test";
import {
  activeView,
  applyNavigateEvent,
  hashForView,
  isMainView,
  isPopoverView,
  MAIN_VIEWS,
  navigateTo,
  parseView,
  syncView,
} from "./navigation";
import { hostSurface, resolveHashView, titlebarModeFor } from "./App";

beforeEach(() => {
  activeView.value = "overview";
});

afterEach(() => {
  activeView.value = "overview";
});

describe("hash parsing", () => {
  test("parses all six main views and popover", () => {
    expect(MAIN_VIEWS.map(view => view.id)).toEqual([
      "overview",
      "cleanup",
      "upgrades",
      "registry",
      "history",
      "settings",
    ]);
    expect(MAIN_VIEWS.map(view => view.label)).toEqual([
      "Overview",
      "Cleanup",
      "Upgrades",
      "Registry",
      "History",
      "Settings",
    ]);
    for (const view of MAIN_VIEWS) {
      expect(parseView(`#${view.id}`)).toBe(view.id);
      expect(parseView(view.id)).toBe(view.id);
    }
    expect(parseView("#popover")).toBe("popover");
    expect(parseView("popover")).toBe("popover");
    expect(parseView("#Popover/")).toBe("popover");
    expect(parseView("#settings?tab=safety")).toBe("settings");
    expect(parseView("#/cleanup/")).toBe("cleanup");
  });

  test("unknown and empty hashes fall back to overview", () => {
    expect(parseView("")).toBe("overview");
    expect(parseView("#")).toBe("overview");
    expect(parseView("#unknown")).toBe("overview");
    expect(parseView("#overview/extra")).toBe("overview");
  });

  test("isMainView and isPopoverView guard the route sets", () => {
    for (const view of MAIN_VIEWS) expect(isMainView(view.id)).toBe(true);
    expect(isMainView("popover")).toBe(false);
    expect(isMainView("bogus")).toBe(false);
    expect(isPopoverView("popover")).toBe(true);
    expect(isPopoverView("overview")).toBe(false);
    expect(hashForView("settings")).toBe("#settings");
    expect(hashForView("popover")).toBe("#popover");
  });
});

describe("active view signal and navigation", () => {
  test("syncView updates the signal and returns the view", () => {
    expect(syncView("#registry")).toBe("registry");
    expect(activeView.value).toBe("registry");
    expect(syncView("#popover")).toBe("popover");
    expect(activeView.value).toBe("popover");
    expect(syncView("#nope")).toBe("overview");
    expect(activeView.value).toBe("overview");
  });

  test("navigateTo updates the signal and window location hash", () => {
    const previous = (globalThis as { window?: unknown }).window;
    const location = { hash: "#overview" };
    (globalThis as { window?: unknown }).window = { location };
    try {
      navigateTo("history");
      expect(activeView.value).toBe("history");
      expect(location.hash).toBe("#history");

      navigateTo("upgrades", { updateHash: false });
      expect(activeView.value).toBe("upgrades");
      expect(location.hash).toBe("#history");

      navigateTo("popover");
      expect(activeView.value).toBe("popover");
      expect(location.hash).toBe("#popover");
    } finally {
      (globalThis as { window?: unknown }).window = previous;
    }
  });

  test("popover route ignores main-view navigation while active", () => {
    const previous = (globalThis as { window?: unknown }).window;
    const location = { hash: "#popover" };
    (globalThis as { window?: unknown }).window = { location };
    try {
      activeView.value = "popover";
      navigateTo("cleanup");
      expect(activeView.value).toBe("popover");
      expect(location.hash).toBe("#popover");

      navigateTo("overview");
      expect(activeView.value).toBe("popover");

      applyNavigateEvent("history");
      expect(activeView.value).toBe("popover");

      // Returning to a main route only happens through an explicit hash sync.
      expect(syncView("#overview")).toBe("overview");
      expect(activeView.value).toBe("overview");
    } finally {
      (globalThis as { window?: unknown }).window = previous;
    }
  });

  test("applyNavigateEvent handles bridge navigate payloads for main views", () => {
    applyNavigateEvent("cleanup");
    expect(activeView.value).toBe("cleanup");
    applyNavigateEvent("#registry");
    expect(activeView.value).toBe("registry");
    applyNavigateEvent("  History ");
    expect(activeView.value).toBe("history");
    applyNavigateEvent("settings");
    expect(activeView.value).toBe("settings");
    applyNavigateEvent("");
    expect(activeView.value).toBe("overview");
    applyNavigateEvent("upgrades");
    expect(activeView.value).toBe("upgrades");
    applyNavigateEvent("overview");
    expect(activeView.value).toBe("overview");
    applyNavigateEvent("not-a-view");
    expect(activeView.value).toBe("overview");
  });

  test("resolveHashView isolates a popover window from main routes", () => {
    expect(resolveHashView("popover", "#cleanup")).toBe("popover");
    expect(resolveHashView("popover", "#settings")).toBe("popover");
    expect(resolveHashView("popover", "#popover")).toBe("popover");
    expect(resolveHashView("popover", "")).toBe("popover");
    expect(resolveHashView("overview", "#cleanup")).toBe("cleanup");
    expect(resolveHashView("cleanup", "#settings?x=1")).toBe("settings");
    expect(resolveHashView("cleanup", "#unknown")).toBe("overview");
    expect(resolveHashView("overview", "#popover")).toBe("popover");
  });

  test("host surface and titlebar mode default to preview in a plain browser", () => {
    expect(hostSurface()).toBe("preview");
    expect(titlebarModeFor("overview")).toBe("default");
    expect(titlebarModeFor("popover")).toBe("default");
  });
});
