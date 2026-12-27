import { bluetoothBatteryLabel, mediaIndicator, riskLabel, riskTone, statusLabel, statusTone } from "../format";
import { progressPercent, progressLabel } from "../operations-store";
import type { BluetoothStats, ProgressEventDTO } from "../types";
import { Icon } from "./icons";

export const ariaBool = (value: boolean): "true" | "false" => (value ? "true" : "false");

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
  const lo = Math.min(...values);
  const hi = Math.max(...values);
  const span = hi - lo || 1;
  const points = values
    .map((value, index) => {
      const x = (index / (values.length - 1)) * width;
      const y = height - 2 - ((value - lo) / span) * (height - 4);
      return `${x.toFixed(2)},${y.toFixed(2)}`;
    })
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
      {bluetooth.status !== "available" && bluetooth.diagnostic ? <p class="degraded-copy">{bluetooth.diagnostic}</p> : null}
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
