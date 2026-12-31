import { mapSignal } from "meowjsx/signal";
import { openMainWindow } from "../bridge";
import {
  conciseDiagnosticText,
  cpuUsageAvailable,
  diagnosticClauses,
  formatBytes,
  formatPercent,
  formatRate,
  formatRPM,
  formatTemperature,
  formatUptime,
  formatWatts,
  gpuAvailable,
  gpuDegradedText,
  healthTierKey,
  processCpuText,
  processMemoryText,
  topProcessesCompact,
} from "../format";
import { POPOVER_DURATION_PRESETS } from "../settings-store";
import {
  awake,
  awakeActive,
  awakeBusy,
  awakeControlsDisabled,
  awakeDuration,
  awakeError,
  awakeRemainingText,
  gpuHistory,
  monitorError,
  refreshTelemetry,
  setAwakeControlDuration,
  snapshot,
  toggleKeepAwake,
} from "../telemetry-store";
import type { CPUStats, CapabilityStatus, DiskStats, GPUStats, MemoryStats, NetworkStats, Snapshot, ThermalStats } from "../types";
import { DdupMark, Icon } from "./icons";
import { PopoverRunningApps } from "./running-apps";
import { BluetoothBar, DiagnosticsDisclosure, MediaPill, Sparkline, ariaBool } from "./shared";

function clampPercent(value: number): number {
  if (!Number.isFinite(value)) return 0;
  return Math.min(100, Math.max(0, value));
}

function pressureTone(level: string): string {
  switch ((level || "").toLowerCase()) {
    case "normal":
      return "good";
    case "warning":
      return "warn";
    case "critical":
      return "bad";
    default:
      return "neutral";
  }
}

function thermalTone(level: string): string {
  switch ((level || "").toLowerCase()) {
    case "normal":
      return "good";
    case "fair":
      return "warn";
    case "serious":
    case "critical":
      return "bad";
    default:
      return "neutral";
  }
}

function PopoverDegraded({ text }: { text: string }) {
  return (
    <div class="metric-degraded popover-degraded" data-degraded="true">
      <strong>Degraded</strong>
      <span>{text}</span>
    </div>
  );
}

/** Compact collapsed diagnostics for a popover cell, keeping the metric first. */
function CellDiagnostics({
  id,
  status,
  diagnostic,
}: {
  id: string;
  status: CapabilityStatus;
  diagnostic: string;
}) {
  const clauses = diagnosticClauses(diagnostic);
  if (clauses.length === 0) return null;
  return (
    <DiagnosticsDisclosure
      id={id}
      items={clauses.map(text => ({ status, diagnostic: text }))}
      compact
    />
  );
}

function HostCapsule({ snap }: { snap: Snapshot }) {
  const host = snap.host;
  return (
    <div class="host-capsule" aria-label="Host summary">
      <span>{host.chip_model || "—"}</span>
      <span class="capsule-sep">·</span>
      <span class="mono">{formatBytes(host.total_memory_bytes)}</span>
      <span class="capsule-sep">·</span>
      <span>{host.os_version || "—"}</span>
      <span class="capsule-sep">·</span>
      <span class="mono">{formatUptime(host.uptime)}</span>
    </div>
  );
}

function CpuCell({ cpu }: { cpu: CPUStats }) {
  const available = cpuUsageAvailable(cpu);
  const perCoreAvailable = cpu.per_core_status !== "unavailable" && cpu.per_core.length > 0;
  const tempAvailable = cpu.temp_celsius !== null && cpu.temp_status !== "unavailable";
  return (
    <article class="popover-cell" data-metric="cpu">
      <header class="popover-cell-head">
        <h2>
          <Icon name="cpu" />
          CPU
        </h2>
        <span class="mono popover-cell-meta">{tempAvailable ? formatTemperature(cpu.temp_celsius) : "—"}</span>
      </header>
      {available ? (
        <>
          <div class="popover-cell-value mono">{formatPercent(cpu.usage_percent)}</div>
          {perCoreAvailable ? (
            <div class="core-bars popover-core-bars" aria-label="Per-core CPU usage">
              {cpu.per_core.map(core => (
                <span class="core-bar" title={`Core ${core.index}: ${formatPercent(core.usage_percent, 1)}`}>
                  <span class="core-bar-fill" style={{ height: `${clampPercent(core.usage_percent)}%` }} />
                </span>
              ))}
            </div>
          ) : (
            <span class="muted popover-note">Per-core unavailable</span>
          )}
        </>
      ) : (
        <PopoverDegraded text={conciseDiagnosticText(cpu.diagnostic, "CPU usage not measured")} />
      )}
      <CellDiagnostics id="popover-cpu-diagnostics" status={cpu.status} diagnostic={cpu.diagnostic} />
    </article>
  );
}

function GpuCell({ gpu }: { gpu: GPUStats }) {
  if (!gpuAvailable(gpu)) {
    return (
      <article class="popover-cell" data-metric="gpu">
        <header class="popover-cell-head">
          <h2>
            <Icon name="gpu" />
            GPU
          </h2>
        </header>
        <PopoverDegraded text={conciseDiagnosticText(gpuDegradedText(gpu), "GPU utilization is not exposed on this Mac.")} />
        <CellDiagnostics id="popover-gpu-diagnostics" status={gpu.status} diagnostic={gpu.diagnostic} />
      </article>
    );
  }
  return (
    <article class="popover-cell" data-metric="gpu">
      <header class="popover-cell-head">
        <h2>
          <Icon name="gpu" />
          GPU
        </h2>
        <span class="mono popover-cell-meta">{formatWatts(gpu.power_watts)}</span>
      </header>
      <div class="popover-cell-value mono">{formatPercent(gpu.utilization_percent as number)}</div>
      <div class="gpu-sparkline popover-sparkline">
        {mapSignal(gpuHistory, values => (
          <Sparkline values={values} label="GPU utilization history" width={118} height={22} />
        ))}
      </div>
      <CellDiagnostics id="popover-gpu-diagnostics" status={gpu.status} diagnostic={gpu.diagnostic} />
    </article>
  );
}

function MemoryCell({ memory }: { memory: MemoryStats }) {
  if (memory.status === "unavailable") {
    return (
      <article class="popover-cell" data-metric="memory">
        <header class="popover-cell-head">
          <h2>
            <Icon name="memory" />
            Memory
          </h2>
        </header>
        <PopoverDegraded text={conciseDiagnosticText(memory.diagnostic, "Memory metrics unavailable")} />
        <CellDiagnostics id="popover-memory-diagnostics" status={memory.status} diagnostic={memory.diagnostic} />
      </article>
    );
  }
  return (
    <article class="popover-cell" data-metric="memory">
      <header class="popover-cell-head">
        <h2>
          <Icon name="memory" />
          Memory
        </h2>
        <span class="badge" data-tone={pressureTone(memory.pressure_level)} data-pressure={memory.pressure_level}>
          {memory.pressure_level}
        </span>
      </header>
      <div class="popover-cell-value mono">{formatPercent(memory.used_percent)}</div>
      <div
        class="meter popover-meter"
        role="meter"
        aria-label="Memory pressure"
        aria-valuemin="0"
        aria-valuemax="100"
        aria-valuenow={String(Math.round(memory.used_percent))}
      >
        <span class="meter-fill" style={{ width: `${clampPercent(memory.used_percent)}%` }} />
      </div>
      <span class="muted popover-note mono">
        {formatBytes(memory.used_bytes)} / {formatBytes(memory.total_bytes)}
      </span>
      <CellDiagnostics id="popover-memory-diagnostics" status={memory.status} diagnostic={memory.diagnostic} />
    </article>
  );
}

function DiskCell({ disk }: { disk: DiskStats }) {
  if (disk.status === "unavailable") {
    return (
      <article class="popover-cell" data-metric="disk">
        <header class="popover-cell-head">
          <h2>
            <Icon name="disk" />
            Disk
          </h2>
        </header>
        <PopoverDegraded text={conciseDiagnosticText(disk.diagnostic, "Disk metrics unavailable")} />
        <CellDiagnostics id="popover-disk-diagnostics" status={disk.status} diagnostic={disk.diagnostic} />
      </article>
    );
  }
  return (
    <article class="popover-cell" data-metric="disk">
      <header class="popover-cell-head">
        <h2>
          <Icon name="disk" />
          Disk
        </h2>
        <span class="mono popover-cell-meta">{formatPercent(disk.used_percent)}</span>
      </header>
      <div class="popover-cell-value mono">{formatBytes(disk.available_bytes)}</div>
      <div
        class="meter popover-meter"
        role="meter"
        aria-label="Disk usage"
        aria-valuemin="0"
        aria-valuemax="100"
        aria-valuenow={String(Math.round(disk.used_percent))}
      >
        <span class="meter-fill" style={{ width: `${clampPercent(disk.used_percent)}%` }} />
      </div>
      <span class="muted popover-note">free on {disk.mount_point}</span>
      <CellDiagnostics id="popover-disk-diagnostics" status={disk.status} diagnostic={disk.diagnostic} />
    </article>
  );
}

function NetworkCell({ network }: { network: NetworkStats }) {
  if (network.status === "unavailable") {
    return (
      <article class="popover-cell" data-metric="network">
        <header class="popover-cell-head">
          <h2>
            <Icon name="network" />
            Network
          </h2>
        </header>
        <PopoverDegraded text={conciseDiagnosticText(network.diagnostic, "Network telemetry unavailable")} />
        <CellDiagnostics id="popover-network-diagnostics" status={network.status} diagnostic={network.diagnostic} />
      </article>
    );
  }
  return (
    <article class="popover-cell" data-metric="network">
      <header class="popover-cell-head">
        <h2>
          <Icon name="network" />
          {network.interface_type || "Network"}
        </h2>
        <span class="badge" data-tone={network.connected ? "good" : "neutral"}>
          {network.connected ? "Online" : "Offline"}
        </span>
      </header>
      <div class="popover-net-rates mono">
        <span class="net-rx">↓ {formatRate(network.rx_bytes_per_sec)}</span>
        <span class="net-tx">↑ {formatRate(network.tx_bytes_per_sec)}</span>
      </div>
      <span class="muted popover-note mono">{network.active_interface || "—"}</span>
      <CellDiagnostics id="popover-network-diagnostics" status={network.status} diagnostic={network.diagnostic} />
    </article>
  );
}

function ThermalCell({ thermal }: { thermal: ThermalStats }) {
  if (thermal.status === "unavailable") {
    return (
      <article class="popover-cell" data-metric="thermal">
        <header class="popover-cell-head">
          <h2>
            <Icon name="thermal" />
            Thermal
          </h2>
        </header>
        <PopoverDegraded text={conciseDiagnosticText(thermal.diagnostic, "Thermal telemetry unavailable")} />
        <CellDiagnostics id="popover-thermal-diagnostics" status={thermal.status} diagnostic={thermal.diagnostic} />
      </article>
    );
  }
  return (
    <article class="popover-cell" data-metric="thermal">
      <header class="popover-cell-head">
        <h2>
          <Icon name="thermal" />
          Thermal
        </h2>
        <span class="badge" data-tone={thermalTone(thermal.thermal_level)}>
          {thermal.thermal_level || "Unknown"}
        </span>
      </header>
      <div class="popover-cell-value mono">{formatTemperature(thermal.temp_celsius)}</div>
      <span class="muted popover-note mono">Fan {formatRPM(thermal.fan_rpm)}</span>
      <CellDiagnostics id="popover-thermal-diagnostics" status={thermal.status} diagnostic={thermal.diagnostic} />
    </article>
  );
}

function PopoverProcesses({ snap }: { snap: Snapshot }) {
  const stats = snap.top_processes;
  const processes = topProcessesCompact(stats, 5);
  return (
    <section class="popover-section popover-processes" aria-label="Top processes">
      <header class="popover-section-head">
        <h2>
          <Icon name="terminal" />
          Top Processes
        </h2>
        <span class="muted">Memory · CPU</span>
      </header>
      {stats.status === "unavailable" ? (
        <p class="degraded-copy">{stats.diagnostic || "Process list unavailable."}</p>
      ) : processes.length === 0 ? (
        <p class="muted">No process samples yet.</p>
      ) : (
        <ul class="popover-process-list">
          {processes.map(proc => (
            <li class="popover-process">
              <span class="process-name">{proc.name}</span>
              <span class="mono process-mem">{processMemoryText(proc)}</span>
              <span class="mono process-cpu">{processCpuText(proc)}</span>
            </li>
          ))}
        </ul>
      )}
      {stats.status === "degraded" && stats.diagnostic ? <p class="degraded-copy">{stats.diagnostic}</p> : null}
    </section>
  );
}

function PopoverQuickBar({ snap }: { snap: Snapshot }) {
  return (
    <div class="popover-quickbar" aria-label="Quick controls">
      <div class="popover-media">
        <MediaPill
          kind="camera"
          inUse={snap.media.camera_in_use}
          clients={snap.media.camera_clients}
          diagnostic={snap.media.diagnostic}
        />
        <MediaPill kind="mic" inUse={snap.media.mic_in_use} clients={snap.media.mic_clients} diagnostic={snap.media.diagnostic} />
      </div>
      <div class="popover-awake">
        <button
          type="button"
          id="popover-awake-toggle"
          class="awake-pill popover-awake-toggle"
          role="switch"
          aria-label="Keep Awake"
          aria-checked={mapSignal(awakeActive, ariaBool)}
          aria-busy={mapSignal(awakeBusy, ariaBool)}
          data-active={mapSignal(awakeActive, ariaBool)}
          disabled={mapSignal(awakeControlsDisabled, disabled => disabled)}
          onClick={() => void toggleKeepAwake()}
        >
          <Icon name="coffee" />
          <span>Keep Awake</span>
          <span class="mono popover-awake-remaining">{mapSignal(awakeRemainingText, text => text)}</span>
        </button>
        <div class="duration-presets popover-durations" role="group" aria-label="Keep Awake duration">
          {POPOVER_DURATION_PRESETS.map(preset => (
            <button
              type="button"
              class="preset-btn"
              data-preset={String(preset.seconds)}
              title={preset.seconds === 0 ? "Indefinite" : preset.label}
              aria-pressed={mapSignal(awakeDuration, seconds => ariaBool(seconds === preset.seconds))}
              disabled={mapSignal(awakeControlsDisabled, disabled => disabled)}
              onClick={() => void setAwakeControlDuration(preset.seconds)}
            >
              {preset.label}
            </button>
          ))}
        </div>
        {mapSignal(awake, status =>
          status && !status.supported ? (
            <p class="awake-warning" role="status">
              {status.diagnostic || "Keep Awake is not supported on this host."}
            </p>
          ) : null,
        )}
        {mapSignal(awakeError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      </div>
      <button
        type="button"
        class="btn btn-primary popover-open-main"
        id="popover-open-main"
        onClick={() => void openMainWindow("overview")}
      >
        <Icon name="overview" />
        Open DDUP
      </button>
    </div>
  );
}

function PopoverStats({ snap }: { snap: Snapshot }) {
  const maintenance = snap.maintenance;
  return (
    <footer class="popover-stats" aria-label="Cumulative maintenance">
      {maintenance.status === "unavailable" ? (
        <span class="degraded-copy">{maintenance.diagnostic || "Maintenance stats unavailable."}</span>
      ) : (
        <>
          <div>
            <span class="muted">Cleaned</span>
            <span class="mono">{formatBytes(maintenance.cleaned_bytes)}</span>
          </div>
          <div>
            <span class="muted">Upgraded</span>
            <span class="mono">{String(maintenance.upgraded_count)}</span>
          </div>
          <div>
            <span class="muted">Runs</span>
            <span class="mono">{String(maintenance.cleaned_runs)}</span>
          </div>
        </>
      )}
    </footer>
  );
}

function PopoverContent({ snap }: { snap: Snapshot }) {
  const health = snap.health;
  return (
    <div class="popover-shell">
      <div class="popover-scroll">
        <header class="popover-head">
          <div class="popover-brand">
            <DdupMark />
            <span>DDUP</span>
          </div>
          <button type="button" class="icon-btn" aria-label="Refresh telemetry" onClick={() => void refreshTelemetry()}>
            <Icon name="refresh" />
          </button>
        </header>
        <section class="popover-health" data-tier={healthTierKey(health.tier)} aria-label="Health score">
          <div class="health-score popover-score" aria-label={`Health score ${health.score} out of 100`}>
            <span class="health-score-value mono">{String(health.score)}</span>
            <span class="health-score-max mono">/100</span>
          </div>
          <div class="popover-health-copy">
            <div class="popover-health-title">
              <span class="health-title">System Health</span>
              <span class="badge badge-tier" data-tier={healthTierKey(health.tier)}>
                {health.tier}
              </span>
            </div>
            <HostCapsule snap={snap} />
            {health.reasons.length > 0 ? (
              <p class="popover-health-reason muted">{health.reasons[0]}</p>
            ) : (
              <p class="popover-health-reason muted">All measured inputs healthy</p>
            )}
          </div>
        </section>
        <div class="popover-grid" aria-label="Live telemetry">
          <CpuCell cpu={snap.cpu} />
          <GpuCell gpu={snap.gpu} />
          <MemoryCell memory={snap.memory} />
          <DiskCell disk={snap.disk} />
          <NetworkCell network={snap.network} />
          <ThermalCell thermal={snap.thermal} />
        </div>
        <BluetoothBar bluetooth={snap.bluetooth} compact />
        <PopoverRunningApps />
        <PopoverProcesses snap={snap} />
      </div>
      <div class="popover-footer">
        <PopoverQuickBar snap={snap} />
        <PopoverStats snap={snap} />
      </div>
    </div>
  );
}

export function PopoverView() {
  return (
    <section id="popover" class="view-popover" aria-label="DDUP status popover">
      {mapSignal(snapshot, snap =>
        snap ? (
          <PopoverContent snap={snap} />
        ) : (
          <section class="panel empty-panel popover-empty" role="status">
            <div class="empty-title">Waiting for telemetry…</div>
            <p class="muted">Live host metrics appear as soon as the monitor answers.</p>
            {mapSignal(monitorError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
            <button type="button" class="btn btn-quiet" onClick={() => void refreshTelemetry()}>
              <Icon name="refresh" />
              Refresh
            </button>
          </section>
        ),
      )}
    </section>
  );
}
