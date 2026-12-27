import { mapSignal, signal } from "meowjsx/signal";
import { bluetoothBatteryLabel, diagnosticClauses, mediaIndicator, riskLabel, riskTone, statusLabel, statusTone } from "../format";
import { progressPercent, progressLabel } from "../operations-store";
import type { BluetoothStats, CapabilityStatus, ProgressEventDTO } from "../types";
import { Icon } from "./icons";

export const ariaBool = (value: boolean): "true" | "false" => (value ? "true" : "false");

/** Focus the newly rendered review or receipt, never the execution button. */
export async function revealOutcome(request: Promise<unknown>, panelId: string) {
  if (!await request || typeof document === "undefined") return;
  requestAnimationFrame(() => {
    const panel = document.getElementById(panelId);
    panel?.focus({ preventScroll: true });
    panel?.scrollIntoView({ block: "start" });
  });
}

export function RiskBadge({ risk }: { risk: string }) {
  return (
    <span class="badge badge-risk" data-risk={riskLabel(risk)} data-tone={riskTone(risk)}>
      {riskLabel(risk)}
    </span>
  );
}

export function StatusBadge({ status, label }: { status: string; label?: string }) {
  return (
    <span class="badge badge-status" data-tone={statusTone(status)}>
      {label ?? statusLabel(status)}
    </span>
  );
}

export function ToneBadge({ tone, children }: { tone: string; children?: unknown }) {
  return (
    <span class="badge" data-tone={tone}>
      {children as never}
    </span>
  );
}

export interface ProgressBarProps {
  event: ProgressEventDTO | null;
  label: string;
  running: boolean;
}

export function ProgressBar({ event, label, running }: ProgressBarProps) {
  if (!running && !event) return null;
  const percent = progressPercent(event);
  return (
    <div class="progress" data-running={ariaBool(running)} role="status" aria-live="polite" aria-label={label}>
      <div class="progress-head">
        <span class="progress-label">{progressLabel(event, label)}</span>
        <span class="progress-pct mono">{event ? `${Math.round(percent)}%` : "…"}</span>
      </div>
      <div
        class="progress-track"
        role="progressbar"
        aria-label={label}
        aria-valuemin="0"
        aria-valuemax={String(event?.total ?? 0)}
        aria-valuenow={String(event?.completed ?? 0)}
      >
        <span class="progress-fill" style={{ width: `${event ? percent : 0}%` }} />
      </div>
    </div>
  );
}

// ---- Collapsible degraded diagnostics ------------------------------------

export interface DisclosureItem {
  label?: string;
  status?: CapabilityStatus;
  diagnostic: string;
}

/** Open/closed state for diagnostic disclosures, keyed by a stable id. Every
 * disclosure starts collapsed so primary metrics stay above the fold. */
export const expandedDisclosures = signal<Record<string, boolean>>({});

export function isDisclosureOpen(id: string): boolean {
  return Boolean(expandedDisclosures.value[id]);
}

export function setDisclosureOpen(id: string, open: boolean): void {
  expandedDisclosures.value = { ...expandedDisclosures.value, [id]: open };
}

export function toggleDisclosure(id: string): void {
  setDisclosureOpen(id, !isDisclosureOpen(id));
}

export function resetDisclosures(): void {
  expandedDisclosures.value = {};
}

/** Concise degraded-sensor badge that reveals the full, honest diagnostics on
 * click (C5/C7). The panel stays in the DOM as `hidden` so assistive tech and
 * serialized views retain the complete truth while the card stays metric-first. */
export function DiagnosticsDisclosure({
  id,
  summary,
  items,
  compact = false,
}: {
  id: string;
  summary?: string;
  items: DisclosureItem[];
  compact?: boolean;
}) {
  if (items.length === 0) return null;
  const resolvedSummary = summary ?? `${items.length} ${items.length === 1 ? "diagnostic" : "diagnostics"}`;
  return (
    <div
      class={compact ? "diag-disclosure diag-compact" : "diag-disclosure"}
      data-disclosure={id}
      data-expanded={mapSignal(expandedDisclosures, map => ariaBool(Boolean(map[id])))}
      data-degraded="true"
    >
      <button
        type="button"
        class="diag-toggle"
        aria-expanded={mapSignal(expandedDisclosures, map => ariaBool(Boolean(map[id])))}
        aria-controls={`${id}-panel`}
        onClick={() => toggleDisclosure(id)}
      >
        <Icon name="alert" />
        <span class="diag-summary">{resolvedSummary}</span>
        <Icon name="chevron" class="diag-chevron" />
      </button>
      <ul class="diag-panel" id={`${id}-panel`} hidden={mapSignal(expandedDisclosures, map => !map[id])}>
        {items.map(item => (
          <li class="diag-item" data-status={item.status ?? "degraded"}>
            {item.label ? (
              <span class="diag-item-head">
                <strong>{item.label}</strong>
                {item.status ? (
                  <span class="badge badge-status" data-tone={statusTone(item.status)}>
                    {statusLabel(item.status)}
                  </span>
                ) : null}
              </span>
            ) : null}
            <span class="diag-item-text">{item.diagnostic || "No diagnostic reported"}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

// ---- Sparkline ------------------------------------------------------------

export const SPARKLINE_PADDING = 2;
/** Utilisation is displayed as whole percentages, so the sparkline quantizes to
 * the same precision before scaling; sub-percent idle noise near zero must not
 * be stretched into full-height spikes. */
export const SPARKLINE_DISPLAY_QUANTUM = 1;

export interface SparklinePoint {
  x: number;
  y: number;
}

export interface SparklineGeometry {
  width: number;
  height: number;
  top: number;
  baseline: number;
  flat: boolean;
  points: SparklinePoint[];
}

function clampPercentValue(value: number): number {
  if (!Number.isFinite(value)) return 0;
  return Math.min(100, Math.max(0, value));
}

/** Pure coordinate math for the sparkline. Percentages are clamped to 0..100
 * and normalized to the chart's padded box while preserving raw fractional
 * values, so fractional non-zero trends stay smooth. A series whose samples
 * all display as 0% (exact zeros or sub-percent idle noise) renders on the
 * bottom zero baseline instead of being stretched full-height, and a flat
 * series sits at its honest percentage. */
export function sparklineGeometry(values: number[], width = 118, height = 30): SparklineGeometry {
  const baseline = Math.max(SPARKLINE_PADDING, height - SPARKLINE_PADDING);
  const top = Math.min(baseline, SPARKLINE_PADDING);
  if (values.length < 2) {
    return { width, height, top, baseline, flat: true, points: [] };
  }
  const samples = values.map(clampPercentValue);
  const allDisplayZero = samples.every(
    value => Math.round(value / SPARKLINE_DISPLAY_QUANTUM) * SPARKLINE_DISPLAY_QUANTUM === 0,
  );
  const lo = Math.min(...samples);
  const hi = Math.max(...samples);
  const flat = allDisplayZero || hi === lo;
  const usable = Math.max(0, baseline - top);
  const points = samples.map((value, index) => {
    const x = (index / (samples.length - 1)) * width;
    let y: number;
    if (allDisplayZero) {
      y = baseline;
    } else if (flat) {
      // A flat non-zero series has no range to normalize: it sits at its
      // honest percentage height.
      y = baseline - (value / 100) * usable;
    } else {
      y = baseline - ((value - lo) / (hi - lo)) * usable;
    }
    return { x, y: Math.min(baseline, Math.max(top, y)) };
  });
  return { width, height, top, baseline, flat, points };
}

export function Sparkline({
  values,
  label,
  width = 118,
  height = 30,
}: {
  values: number[];
  label: string;
  width?: number;
  height?: number;
}) {
  if (values.length < 2) {
    return (
      <div class="sparkline sparkline-empty muted" aria-label={label}>
        Collecting samples…
      </div>
    );
  }
  const points = sparklineGeometry(values, width, height)
    .points.map(point => `${point.x.toFixed(2)},${point.y.toFixed(2)}`)
    .join(" ");
  return (
    <svg
      class="sparkline"
      viewBox={`0 0 ${width} ${height}`}
      preserveAspectRatio="none"
      role="img"
      aria-label={label}
    >
      <polyline fill="none" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round" stroke-linecap="round" points={points} />
    </svg>
  );
}

export function BluetoothBar({ bluetooth, compact = false }: { bluetooth: BluetoothStats; compact?: boolean }) {
  if (!bluetooth.devices || bluetooth.devices.length === 0) return null;
  if (compact) {
    return (
      <section class="bt-bar bt-bar-compact" aria-label="Bluetooth devices" data-testid="bluetooth-bar">
        <div class="bt-compact-title">
          <Icon name="bluetooth" />
          <span>Bluetooth</span>
        </div>
        <div class="bt-compact-devices">
          {bluetooth.devices.map(device => (
            <div class="bt-device" data-connected={ariaBool(device.connected)}>
              <span class="bt-name">{device.name}</span>
              <span class="bt-battery mono">{bluetoothBatteryLabel(device)}</span>
            </div>
          ))}
        </div>
      </section>
    );
  }
  return (
    <section class="panel bt-bar" aria-label="Bluetooth devices" data-testid="bluetooth-bar">
      <header class="panel-head">
        <h2>
          <Icon name="bluetooth" />
          Bluetooth
        </h2>
        <span class="muted">
          {bluetooth.status === "available"
            ? `${bluetooth.devices.length} ${bluetooth.devices.length === 1 ? "device" : "devices"}`
            : statusLabel(bluetooth.status)}
        </span>
      </header>
      {bluetooth.status !== "available" && bluetooth.diagnostic ? (
        <DiagnosticsDisclosure
          id="bluetooth-diagnostics"
          items={diagnosticClauses(bluetooth.diagnostic).map(text => ({ status: bluetooth.status, diagnostic: text }))}
        />
      ) : null}
      <ul class="bt-list">
        {bluetooth.devices.map(device => (
          <li class="bt-device" data-connected={ariaBool(device.connected)}>
            <span class="bt-identity">
              <span class="bt-name">{device.name}</span>
              <span class="bt-kind muted">{device.kind}</span>
            </span>
            <span class="bt-battery mono">{bluetoothBatteryLabel(device)}</span>
            <span class="bt-state" data-tone={device.connected ? "good" : "neutral"}>
              {device.connected ? "Connected" : "Disconnected"}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}

export function MediaPill({
  kind,
  inUse,
  clients,
  diagnostic,
}: {
  kind: "camera" | "mic";
  inUse: boolean | null;
  clients: string[];
  diagnostic?: string;
}) {
  const indicator = mediaIndicator(inUse, clients);
  const label = kind === "camera" ? "Camera" : "Mic";
  return (
    <span
      class="media-pill"
      data-media={kind}
      data-state={indicator.key}
      title={diagnostic || indicator.detail}
      aria-label={`${label}: ${indicator.label}`}
    >
      <Icon name={kind} />
      <span class="media-label">{label}</span>
      <span class="media-state" data-tone={indicator.key === "in-use" ? "warn" : indicator.key === "off" ? "good" : "neutral"}>
        {indicator.label}
      </span>
    </span>
  );
}

// Progress helpers are re-exported for compact surfaces that render text
// without a full ProgressBar.
export { progressLabel, progressPercent };
