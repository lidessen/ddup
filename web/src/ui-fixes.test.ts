import { beforeEach, describe, expect, test } from "bun:test";
import { h } from "meowjsx";
import { renderToHtml } from "meowjsx/web";
import * as preview from "./preview-bridge";
import { App } from "./App";
import { activeView } from "./navigation";
import { OverviewView } from "./blocks/overview-view";
import { PopoverView } from "./blocks/popover-view";
import { Shell } from "./blocks/shell";
import { KeepAwakeQuickPill } from "./blocks/keep-awake";
import {
  DiagnosticsDisclosure,
  Sparkline,
  expandedDisclosures,
  isDisclosureOpen,
  resetDisclosures,
  sparklineGeometry,
  toggleDisclosure,
  SPARKLINE_PADDING,
} from "./blocks/shared";
import {
  appearance,
  resetSettingsState,
  setThemeMode,
  themeMode,
  toggleAppearance,
} from "./settings-store";
import {
  applySnapshot,
  awakeActive,
  refreshTelemetry,
  resetTelemetryState,
  snapshot,
} from "./telemetry-store";
import type { Snapshot } from "./types";

interface VNodeLike {
  type: unknown;
  props?: Record<string, unknown>;
}

function collectVNodes(node: unknown, out: VNodeLike[] = []): VNodeLike[] {
  if (node === null || node === undefined) return out;
  if (Array.isArray(node)) {
    for (const child of node) collectVNodes(child, out);
    return out;
  }
  if (typeof node === "object") {
    const vnode = node as VNodeLike;
    if (vnode.type) {
      out.push(vnode);
      if (vnode.props && vnode.props.children !== undefined) {
        collectVNodes(vnode.props.children, out);
      }
    }
  }
  return out;
}

function findByProp(nodes: VNodeLike[], prop: string, value: unknown): VNodeLike | undefined {
  return nodes.find(node => node.props && node.props[prop] === value);
}

function deferredSnapshot(base: Snapshot, mutate: (draft: Snapshot) => void): Snapshot {
  const next = JSON.parse(JSON.stringify(base)) as Snapshot;
  mutate(next);
  next.timestamp = new Date(Date.parse(base.timestamp) + 5_000).toISOString();
  return next;
}

interface DomStub {
  root: { style: Record<string, string>; dataset: Record<string, string> };
  store: Map<string, string>;
  restore: () => void;
}

function installDomStub(): DomStub {
  const g = globalThis as unknown as {
    document?: unknown;
    localStorage?: unknown;
  };
  const previousDocument = g.document;
  const previousStorage = g.localStorage;
  const store = new Map<string, string>();
  const root = { style: {}, dataset: {} };
  g.document = { documentElement: root };
  g.localStorage = {
    getItem: (key: string) => store.get(key) ?? null,
    setItem: (key: string, value: string) => {
      store.set(key, value);
    },
    removeItem: (key: string) => {
      store.delete(key);
    },
  };
  return {
    root,
    store,
    restore: () => {
      g.document = previousDocument;
      g.localStorage = previousStorage;
    },
  };
}

beforeEach(() => {
  preview.resetPreviewBridgeState();
  resetSettingsState();
  resetTelemetryState();
  resetDisclosures();
  activeView.value = "overview";
});

describe("sparkline geometry", () => {
  test("all-zero GPU history renders a flat line on the bottom baseline", () => {
    const geometry = sparklineGeometry([0, 0, 0, 0, 0], 118, 22);
    expect(geometry.flat).toBe(true);
    expect(geometry.baseline).toBe(22 - SPARKLINE_PADDING);
    const ys = geometry.points.map(point => point.y);
    expect(ys.every(y => y === geometry.baseline)).toBe(true);
    expect(new Set(ys).size).toBe(1);
    expect(geometry.points[0].x).toBe(0);
    expect(geometry.points[geometry.points.length - 1].x).toBe(118);

    const html = renderToHtml(h(Sparkline, { values: [0, 0, 0, 0], label: "GPU utilization history", width: 118, height: 22 }));
    expect(html).toContain('points="0.00,20.00 39.33,20.00 78.67,20.00 118.00,20.00"');
  });

  test("sub-percent idle noise displayed as 0% stays flat at the zero baseline", () => {
    for (const values of [
      [0, 0.04, 0, 0.02, 0.01],
      [0.0, 0.2, 0.4, 0.1],
    ]) {
      const geometry = sparklineGeometry(values, 118, 30);
      expect(geometry.flat).toBe(true);
      const ys = geometry.points.map(point => point.y);
      expect(new Set(ys).size).toBe(1);
      expect(ys[0]).toBe(30 - SPARKLINE_PADDING);
    }
  });

  test("fractional non-zero series keep smooth monotonic coordinates without step quantization", () => {
    for (const values of [
      [18.1, 18.2, 18.4],
      [18.4, 18.5, 18.6],
    ]) {
      const geometry = sparklineGeometry(values, 118, 30);
      expect(geometry.flat).toBe(false);
      const ys = geometry.points.map(point => point.y);
      expect(new Set(ys).size).toBe(values.length);
      for (let i = 1; i < ys.length; i += 1) {
        // Higher utilization draws higher on the chart (smaller y).
        expect(ys[i]).toBeLessThan(ys[i - 1]);
      }
      // Fractional deltas remain proportional instead of collapsing to a
      // single full-height step.
      const expectedRatio = (values[1] - values[0]) / (values[2] - values[1]);
      expect(Math.abs((ys[0] - ys[1]) / (ys[1] - ys[2]) - expectedRatio)).toBeLessThan(1e-6);
    }
  });

  test("flat non-zero, single-point, empty and non-finite edge cases stay honest", () => {
    const flat = sparklineGeometry([50, 50, 50], 118, 30);
    expect(flat.flat).toBe(true);
    expect(new Set(flat.points.map(point => point.y)).size).toBe(1);
    expect(flat.points[0].y).toBeGreaterThanOrEqual(flat.top);
    expect(flat.points[0].y).toBeLessThanOrEqual(flat.baseline);

    expect(sparklineGeometry([], 118, 30).points).toHaveLength(0);
    expect(sparklineGeometry([42], 118, 30).points).toHaveLength(0);
    expect(renderToHtml(h(Sparkline, { values: [], label: "empty" }))).toContain("Collecting samples");
    expect(renderToHtml(h(Sparkline, { values: [42], label: "single" }))).toContain("Collecting samples");

    const sanitized = renderToHtml(h(Sparkline, { values: [Number.NaN, 0, 0, Number.POSITIVE_INFINITY] as number[], label: "non-finite" }));
    expect(sanitized).not.toContain("NaN");
    expect(sanitized).not.toContain("Infinity");
  });

  test("mixed non-zero series scales monotonically and clamps out-of-range values", () => {
    const mixed = sparklineGeometry([0, 50, 100], 118, 30);
    expect(mixed.flat).toBe(false);
    expect(mixed.points).toHaveLength(3);
    expect(mixed.points[0].y).toBe(mixed.baseline);
    expect(mixed.points[2].y).toBe(mixed.top);
    expect(mixed.points[1].y).toBeGreaterThan(mixed.points[2].y);
    expect(mixed.points[1].y).toBeLessThan(mixed.points[0].y);
    expect(mixed.points[1].x).toBe(59);

    const clamped = sparklineGeometry([-20, 150, 50], 118, 30);
    expect(clamped.points[0].y).toBe(mixed.points[0].y);
    expect(clamped.points[1].y).toBe(mixed.points[2].y);
    expect(clamped.points[2].y).toBe(mixed.points[1].y);
  });
});

describe("collapsible degraded diagnostics", () => {
  test("is collapsed by default, retains full diagnostics in the hidden panel, and expands on click", () => {
    const items = [
      { status: "degraded" as const, diagnostic: "GPU power and temperature unavailable zero-root (SMC/powermetrics require root)" },
      { status: "degraded" as const, diagnostic: "GPU tiler utilization unavailable" },
    ];
    const html = renderToHtml(h(DiagnosticsDisclosure, { id: "test-diag", summary: "2 diagnostics", items }));
    expect(html).toContain('data-disclosure="test-diag"');
    expect(html).toContain('data-expanded="false"');
    expect(html).toContain('aria-expanded="false"');
    expect(html).toContain('id="test-diag-panel" hidden');
    // The full honest diagnostic text is present in the collapsed panel.
    expect(html).toContain("GPU power and temperature unavailable zero-root");
    expect(isDisclosureOpen("test-diag")).toBe(false);

    // Invoke the actual toggle button handler from the VNode tree.
    const vnode = DiagnosticsDisclosure({
      id: "test-diag",
      summary: "2 diagnostics",
      items,
    }) as unknown;
    const button = findByProp(collectVNodes(vnode), "class", "diag-toggle");
    expect(button).toBeDefined();
    expect(typeof button?.props?.onClick).toBe("function");
    (button?.props?.onClick as () => void)();
    expect(isDisclosureOpen("test-diag")).toBe(true);

    const expanded = renderToHtml(h(DiagnosticsDisclosure, { id: "test-diag", summary: "2 diagnostics", items }));
    expect(expanded).toContain('data-expanded="true"');
    expect(expanded).toContain('aria-expanded="true"');
    expect(expanded).not.toContain('id="test-diag-panel" hidden');
    expect(expanded).toContain("GPU tiler utilization unavailable");

    toggleDisclosure("test-diag");
    expect(isDisclosureOpen("test-diag")).toBe(false);
    expect(expandedDisclosures.value["test-diag"]).toBe(false);
  });
});

describe("overview degraded hierarchy", () => {
  test("CPU and GPU keep metrics first and collapse repeated zero-root diagnostics", async () => {
    await refreshTelemetry();
    const base = snapshot.value!;
    const cpuDiagnostic = [
      "per-core CPU usage unavailable (requires Mach host_processor_info / privileged telemetry)",
      "user/system CPU split unavailable (ps reports total CPU time only)",
      "CPU temperature unavailable (SMC sensors require root)",
      "CPU usage derived from per-process CPU-time deltas via ps",
    ].join("; ");
    const gpuDiagnostic = [
      "GPU renderer utilization unavailable",
      "GPU tiler utilization unavailable",
      "GPU in-use memory unavailable",
      "GPU power and temperature unavailable zero-root (SMC/powermetrics require root)",
    ].join("; ");
    applySnapshot(
      deferredSnapshot(base, draft => {
        draft.cpu.status = "degraded";
        draft.cpu.diagnostic = cpuDiagnostic;
        draft.gpu.status = "degraded";
        draft.gpu.diagnostic = gpuDiagnostic;
        draft.gpu.utilization_percent = 19;
        draft.thermal.status = "degraded";
        draft.thermal.diagnostic = "temperature sensor unavailable zero-root (SMC requires root); fan speed unavailable zero-root (SMC requires root)";
      }),
    );

    const html = renderToHtml(h(OverviewView, null));
    const cpuCard = html.slice(html.indexOf('data-metric="cpu"'), html.indexOf('data-metric="gpu"'));
    const gpuCard = html.slice(html.indexOf('data-metric="gpu"'), html.indexOf('data-metric="memory"'));

    // Primary metrics render before any diagnostic disclosure.
    expect(cpuCard.indexOf("metric-value")).toBeGreaterThanOrEqual(0);
    expect(cpuCard.indexOf("metric-value")).toBeLessThan(cpuCard.indexOf('data-disclosure="overview-cpu-diagnostics"'));
    expect(gpuCard.indexOf("19%")).toBeGreaterThanOrEqual(0);
    expect(gpuCard.indexOf("19%")).toBeLessThan(gpuCard.indexOf('data-disclosure="overview-gpu-diagnostics"'));

    // The long diagnostic is not inline above the metric; it lives in a collapsed panel.
    expect(cpuCard).toContain('data-disclosure="overview-cpu-diagnostics"');
    expect(cpuCard).toContain('data-expanded="false"');
    expect(cpuCard).toContain('id="overview-cpu-diagnostics-panel" hidden');
    expect(cpuCard).toContain("4 diagnostics");
    expect(cpuCard).toContain("per-core CPU usage unavailable");
    expect(gpuCard).toContain("4 diagnostics");
    expect(gpuCard).toContain("GPU power and temperature unavailable zero-root");

    // System Health collapses degraded inputs into one count/badge disclosure.
    expect(html).toContain('data-disclosure="overview-health-degraded"');
    expect(html).toContain('data-expanded="false"');
    expect(html).toMatch(/\d+ limited inputs/);
    expect(html).toContain('id="overview-health-degraded-panel" hidden');

    // Expanding reveals the full diagnostics.
    toggleDisclosure("overview-cpu-diagnostics");
    toggleDisclosure("overview-health-degraded");
    const expanded = renderToHtml(h(OverviewView, null));
    expect(expanded).toContain('data-disclosure="overview-cpu-diagnostics" data-expanded="true"');
    expect(expanded).not.toContain('id="overview-cpu-diagnostics-panel" hidden');
    expect(expanded).toContain('id="overview-health-degraded-panel"');
    expect(expanded).toContain("fan speed unavailable zero-root");
    expect(expanded).toContain("CPU temperature unavailable");
  });

  test("System Health disclosure includes scoring exclusions and dedupes capability entries", async () => {
    await refreshTelemetry();
    const base = snapshot.value!;
    applySnapshot(
      deferredSnapshot(base, draft => {
        draft.cpu.status = "degraded";
        draft.cpu.usage_available = false;
        draft.cpu.diagnostic = "CPU temperature unavailable";
        draft.gpu.status = "degraded";
        draft.gpu.diagnostic = "GPU tiler utilization unavailable";
        draft.health.degraded_inputs = ["cpu_usage", "cpu_usage", "custom_input"];
      }),
    );

    const collapsed = renderToHtml(h(OverviewView, null));
    const healthCollapsed = collapsed.slice(
      collapsed.indexOf('class="panel health-hero"'),
      collapsed.indexOf('data-metric="cpu"'),
    );
    expect(healthCollapsed).toContain('data-disclosure="overview-health-degraded"');
    expect(healthCollapsed).toContain('data-expanded="false"');
    expect(healthCollapsed).toContain('id="overview-health-degraded-panel" hidden');
    expect(healthCollapsed).toContain("4 limited inputs");

    toggleDisclosure("overview-health-degraded");
    const expanded = renderToHtml(h(OverviewView, null));
    const healthExpanded = expanded.slice(
      expanded.indexOf('class="panel health-hero"'),
      expanded.indexOf('data-metric="cpu"'),
    );
    expect(healthExpanded).toContain('data-disclosure="overview-health-degraded" data-expanded="true"');
    expect(healthExpanded).not.toContain('id="overview-health-degraded-panel" hidden');
    expect(healthExpanded).toContain("CPU usage not measured");
    expect(healthExpanded).toContain("excluded from health score");
    expect(healthExpanded).toContain("custom input");
    expect(healthExpanded).toContain("GPU tiler utilization unavailable");
    // cpu_usage is merged into the existing CPU usage capability row instead
    // of being listed twice.
    expect(healthExpanded.split("CPU usage not measured").length - 1).toBe(1);
  });

  test("popover keeps compact cells metric-first with collapsed diagnostics", async () => {
    await refreshTelemetry();
    const base = snapshot.value!;
    const gpuDiagnostic = "GPU renderer utilization unavailable; GPU power and temperature unavailable zero-root (SMC/powermetrics require root)";
    applySnapshot(
      deferredSnapshot(base, draft => {
        draft.gpu.status = "degraded";
        draft.gpu.diagnostic = gpuDiagnostic;
        draft.gpu.utilization_percent = 19;
      }),
    );

    const html = renderToHtml(h(PopoverView, null));
    const gpuCell = html.slice(html.indexOf('data-metric="gpu"'), html.indexOf('data-metric="memory"'));
    expect(gpuCell).toContain("19%");
    expect(gpuCell).toContain('data-disclosure="popover-gpu-diagnostics"');
    expect(gpuCell).toContain('data-expanded="false"');
    expect(gpuCell).toContain('id="popover-gpu-diagnostics-panel" hidden');
    expect(gpuCell.indexOf("19%")).toBeLessThan(gpuCell.indexOf('data-disclosure="popover-gpu-diagnostics"'));

    toggleDisclosure("popover-gpu-diagnostics");
    const expanded = renderToHtml(h(PopoverView, null));
    const expandedCell = expanded.slice(expanded.indexOf('data-metric="gpu"'), expanded.indexOf('data-metric="memory"'));
    expect(expandedCell).toContain('data-expanded="true"');
    expect(expandedCell).toContain("GPU power and temperature unavailable zero-root");
  });
});

describe("topbar appearance and Keep Awake controls", () => {
  test("topbar interactive controls are explicitly marked non-draggable", async () => {
    await refreshTelemetry();
    const previous = (globalThis as { window?: unknown }).window;
    (globalThis as { window?: unknown }).window = {
      mygo: { call: () => Promise.resolve(), on: () => () => {}, platform: "darwin", version: "0.2.0" },
      location: { hash: "" },
    };
    try {
      const html = renderToHtml(h(App, null));
      expect(html).toContain('data-host="desktop"');
      expect(html).toContain('data-titlebar="hidden-macos"');
      expect(html).toContain('class="nav-tab" data-view="overview" data-app-region="no-drag"');
      expect(html).toContain('class="awake-pill" data-app-region="no-drag"');
      expect(html).toContain('class="appearance-toggle" data-app-region="no-drag"');

      const shell = Shell() as unknown;
      const tabs = collectVNodes(shell).filter(node => node.props?.class === "nav-tab");
      expect(tabs).toHaveLength(6);
      expect(tabs.every(tab => tab.props?.["data-app-region"] === "no-drag")).toBe(true);
      expect(tabs.every(tab => typeof tab.props?.onClick === "function")).toBe(true);

      const appearanceButton = findByProp(collectVNodes(shell), "id", "ddup-appearance-toggle");
      expect(appearanceButton?.props?.["data-app-region"]).toBe("no-drag");
      const pillVNode = KeepAwakeQuickPill() as unknown as VNodeLike;
      expect(pillVNode.props?.["data-app-region"]).toBe("no-drag");
    } finally {
      (globalThis as { window?: unknown }).window = previous;
    }
  });

  test("Day/Night toggle updates appearance, document root data-appearance, and persistence immediately", () => {
    const dom = installDomStub();
    try {
      setThemeMode("light");
      expect(appearance.value).toBe("day");
      expect(dom.root.dataset.appearance).toBe("day");
      expect(dom.root.style.colorScheme).toBe("light");
      expect(dom.store.get("ddup.theme-mode")).toBe("light");
      expect(renderToHtml(h(App, null))).toContain('id="ddup-pearl" data-appearance="day"');

      // Invoke the real topbar button handler from the rendered Shell tree.
      const shell = Shell() as unknown;
      const toggleButton = findByProp(collectVNodes(shell), "id", "ddup-appearance-toggle");
      expect(typeof toggleButton?.props?.onClick).toBe("function");
      (toggleButton?.props?.onClick as () => void)();

      expect(themeMode.value).toBe("dark");
      expect(appearance.value).toBe("night");
      expect(dom.root.dataset.appearance).toBe("night");
      expect(dom.root.style.colorScheme).toBe("dark");
      expect(dom.store.get("ddup.theme-mode")).toBe("dark");
      const nightHtml = renderToHtml(h(App, null));
      expect(nightHtml).toContain('data-appearance="night"');
      expect(nightHtml).toContain('id="ddup-appearance-toggle"');
      expect(nightHtml).toContain('data-current="night"');
      expect(nightHtml).toContain('aria-label="Switch to day appearance"');
      expect(nightHtml).toContain('href="#ddup-ico-sun"');

      toggleAppearance();
      expect(appearance.value).toBe("day");
      expect(dom.root.dataset.appearance).toBe("day");
      expect(dom.root.style.colorScheme).toBe("light");
      expect(dom.store.get("ddup.theme-mode")).toBe("light");
      expect(renderToHtml(h(App, null))).toContain('data-appearance="day"');
    } finally {
      dom.restore();
      resetSettingsState();
    }
  });

  test("Keep Awake quick pill click toggles active state and re-renders immediately", async () => {
    await refreshTelemetry();
    expect(awakeActive.value).toBe(false);

    const pill = KeepAwakeQuickPill() as unknown as VNodeLike;
    expect(pill.props?.["data-app-region"]).toBe("no-drag");
    expect(typeof pill.props?.onClick).toBe("function");

    (pill.props?.onClick as () => void)();
    await new Promise(resolve => setTimeout(resolve, 0));
    expect(awakeActive.value).toBe(true);
    const activeHtml = renderToHtml(h(Shell, null));
    expect(activeHtml).toContain('id="ddup-awake-pill"');
    expect(activeHtml).toContain('aria-checked="true"');
    expect(activeHtml).toContain('data-active="true"');

    const activePill = KeepAwakeQuickPill() as unknown as VNodeLike;
    (activePill.props?.onClick as () => void)();
    await new Promise(resolve => setTimeout(resolve, 0));
    expect(awakeActive.value).toBe(false);
    const idleHtml = renderToHtml(h(Shell, null));
    expect(idleHtml).toContain('aria-checked="false"');
    expect(idleHtml).toContain('data-active="false"');
  });
});
