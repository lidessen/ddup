import type { Child } from "meowjsx";
import { mapSignal, signal } from "meowjsx/signal";
import {
  conciseDiagnosticText,
  cpuUsageAvailable,
  diagnosticClauses,
  formatBytes,
  formatFixed,
  formatLatency,
  formatPercent,
  formatRate,
  formatRPM,
  formatTemperature,
  formatTimestamp,
  formatUptime,
  formatWatts,
  gpuAvailable,
  gpuDegradedText,
  healthBreakdownRows,
  healthDiagnosticEntries,
  healthTierKey,
  sortedProcesses,
  statusLabel,
  type ProcessSort,
} from "../format";
import { reviewScanAllInCleanup, runScanAll, scanAllError, scanAllReport, scanAllRunning } from "../maintenance-store";
import { progress } from "../operations-store";
import { gpuHistory, monitorError, refreshTelemetry, snapshot } from "../telemetry-store";
import type {
  CapabilityStatus,
  CPUStats,
  DiskStats,
  GPUStats,
  MemoryStats,
  NetworkStats,
  Snapshot,
  ThermalStats,
} from "../types";
import { Icon } from "./icons";
import { KeepAwakeCard } from "./keep-awake";
import { OverviewRunningAppsCard } from "./running-apps";
import { BluetoothBar, DiagnosticsDisclosure, ProgressBar, Sparkline, StatusBadge, ariaBool } from "./shared";

let scoreExpanded = false;
let activityExpanded = false;

export const processSort = signal<ProcessSort>("memory");

export function resetOverviewState(): void {
  processSort.value = "memory";
  scoreExpanded = activityExpanded = false;
}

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

function DegradedCopy({ title, text }: { title: string; text: string }) {
  return (
    <div class="metric-degraded" data-degraded="true">
      <strong>{title}</strong>
      <span>{text}</span>
    </div>
  );
}

/** Collapsible, collapsed-by-default diagnostics for an Overview card. */
function CardDiagnostics({
  id,
  status,
  diagnostic,
  compact = true,
}: {
  id: string;
  status: CapabilityStatus;
  diagnostic: string;
  compact?: boolean;
}) {
  const clauses = diagnosticClauses(diagnostic);
  if (clauses.length === 0) return null;
  return (
    <DiagnosticsDisclosure
      id={id}
      items={clauses.map(text => ({ status, diagnostic: text }))}
      compact={compact}
    />
  );
}

function Facts({ items }: { items: [string, string][] }) {
  return (
    <dl class="metric-facts">
      {items.map(([label, value]) => (
        <div>
          <dt>{label}</dt>
          <dd class="mono">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

function TelemetryCard({
  metric,
  icon,
  title,
  status,
  diagnostic,
  children,
}: {
  metric: string;
  icon: string;
  title: string;
  status: CapabilityStatus;
  diagnostic: string;
  children?: Child;
}) {
  return (
    <article class="panel telemetry-card" data-metric={metric} data-status={status}>
      <header class="telemetry-head">
        <h2>
          <Icon name={icon} />
          {title}
        </h2>
        {status !== "available" ? <StatusBadge status={status} /> : null}
      </header>
      <div class="telemetry-body">{children}</div>
      <CardDiagnostics id={`overview-${metric}-diagnostics`} status={status} diagnostic={diagnostic} />
    </article>
  );
}

function CpuCard({ cpu }: { cpu: CPUStats }) {
  const available = cpuUsageAvailable(cpu);
  const perCoreAvailable = cpu.per_core_status !== "unavailable" && cpu.per_core.length > 0;
  const tempAvailable = cpu.temp_celsius !== null && cpu.temp_status !== "unavailable";
  return (
    <TelemetryCard metric="cpu" icon="cpu" title="CPU" status={cpu.status} diagnostic={cpu.diagnostic}>
      {available ? (
        <div class="metric-headline">
          <span class="metric-value mono">{formatPercent(cpu.usage_percent)}</span>
          <span class="metric-unit">usage</span>
        </div>
      ) : (
        <DegradedCopy
          title="CPU usage not measured"
          text={conciseDiagnosticText(cpu.diagnostic, "CPU usage is unavailable on this host.")}
        />
      )}
      {perCoreAvailable ? (
        <div class="core-bars" aria-label="Per-core CPU usage">
          {cpu.per_core.map(core => (
            <span class="core-bar" title={`Core ${core.index}: ${formatPercent(core.usage_percent, 1)}`}>
              <span class="core-bar-fill" style={{ height: `${clampPercent(core.usage_percent)}%` }} />
            </span>
          ))}
        </div>
      ) : (
        <p class="degraded-copy">Per-core usage unavailable.</p>
      )}
      <Facts
        items={[
          ["Load avg", cpu.load_avg.length >= 3 ? cpu.load_avg.slice(0, 3).map(value => formatFixed(value, 2)).join("  ") : "—"],
          ["Temp", tempAvailable ? formatTemperature(cpu.temp_celsius) : "Unavailable"],
        ]}
      />
    </TelemetryCard>
  );
}

function GpuCard({ gpu }: { gpu: GPUStats }) {
  if (!gpuAvailable(gpu)) {
    return (
      <TelemetryCard metric="gpu" icon="gpu" title="GPU" status={gpu.status} diagnostic={gpu.diagnostic}>
        <DegradedCopy
          title="GPU metrics unavailable"
          text={conciseDiagnosticText(gpuDegradedText(gpu), "GPU utilization is not exposed on this Mac.")}
        />
      </TelemetryCard>
    );
  }
  const utilization = gpu.utilization_percent as number;
  return (
    <TelemetryCard metric="gpu" icon="gpu" title="GPU" status={gpu.status} diagnostic={gpu.diagnostic}>
      <div class="metric-headline">
        <span class="metric-value mono">{formatPercent(utilization)}</span>
        <span class="metric-unit">utilization</span>
      </div>
      <div class="gpu-sparkline">
        {mapSignal(gpuHistory, values => (
          <Sparkline values={values} label="GPU utilization history" />
        ))}
      </div>
      <Facts
        items={[
          ["Power", formatWatts(gpu.power_watts)],
          ["Memory", gpu.in_use_memory_bytes !== null ? formatBytes(gpu.in_use_memory_bytes) : "—"],
        ]}
      />
      <p class="metric-name muted">{gpu.name || "GPU"}</p>
    </TelemetryCard>
  );
}

function MemoryCard({ memory }: { memory: MemoryStats }) {
  if (memory.status === "unavailable") {
    return (
      <TelemetryCard metric="memory" icon="memory" title="Memory" status={memory.status} diagnostic={memory.diagnostic}>
        <DegradedCopy
          title="Memory metrics unavailable"
          text={conciseDiagnosticText(memory.diagnostic, "Memory telemetry is unavailable.")}
        />
      </TelemetryCard>
    );
  }
  return (
    <TelemetryCard metric="memory" icon="memory" title="Memory" status={memory.status} diagnostic={memory.diagnostic}>
      <div class="metric-headline">
        <span class="metric-value mono">{formatPercent(memory.used_percent)}</span>
        <span class="metric-unit">used</span>
      </div>
      <div
        class="meter"
        role="meter"
        aria-label="Memory usage"
        aria-valuemin="0"
        aria-valuemax="100"
        aria-valuenow={String(Math.round(memory.used_percent))}
      >
        <span class="meter-fill" style={{ width: `${clampPercent(memory.used_percent)}%` }} />
      </div>
      <div class="metric-line">
        <span class="mono">
          {formatBytes(memory.used_bytes)} / {formatBytes(memory.total_bytes)}
        </span>
        <span class="badge" data-tone={pressureTone(memory.pressure_level)} data-pressure={memory.pressure_level}>
          {memory.pressure_level}
        </span>
      </div>
      <Facts
        items={[
          ["App", formatBytes(memory.app_bytes)],
          ["Wired", formatBytes(memory.wired_bytes)],
          ["Compressed", formatBytes(memory.compressed_bytes)],
        ]}
      />
    </TelemetryCard>
  );
}

function DiskCard({ disk }: { disk: DiskStats }) {
  if (disk.status === "unavailable") {
    return (
      <TelemetryCard metric="disk" icon="disk" title="Disk" status={disk.status} diagnostic={disk.diagnostic}>
        <DegradedCopy
          title="Disk metrics unavailable"
          text={conciseDiagnosticText(disk.diagnostic, "Disk telemetry is unavailable.")}
        />
      </TelemetryCard>
    );
  }
  return (
    <TelemetryCard metric="disk" icon="disk" title="Disk" status={disk.status} diagnostic={disk.diagnostic}>
      <div class="metric-headline">
        <span class="metric-value mono">{formatBytes(disk.available_bytes)}</span>
        <span class="metric-unit">free</span>
      </div>
      <div
        class="meter"
        role="meter"
        aria-label="Disk usage"
        aria-valuemin="0"
        aria-valuemax="100"
        aria-valuenow={String(Math.round(disk.used_percent))}
      >
        <span class="meter-fill" style={{ width: `${clampPercent(disk.used_percent)}%` }} />
      </div>
      <div class="metric-line">
        <span class="mono">
          {formatBytes(disk.used_bytes)} used of {formatBytes(disk.total_bytes)}
        </span>
        <span class="muted mono">{disk.mount_point}</span>
      </div>
      <Facts items={[["Used", formatPercent(disk.used_percent)], ["Total", formatBytes(disk.total_bytes)]]} />
    </TelemetryCard>
  );
}

function NetworkCard({ network }: { network: NetworkStats }) {
  if (network.status === "unavailable") {
    return (
      <TelemetryCard metric="network" icon="network" title="Network" status={network.status} diagnostic={network.diagnostic}>
        <DegradedCopy
          title="Network metrics unavailable"
          text={conciseDiagnosticText(network.diagnostic, "Network telemetry is unavailable.")}
        />
      </TelemetryCard>
    );
  }
  return (
    <TelemetryCard metric="network" icon="network" title="Network" status={network.status} diagnostic={network.diagnostic}>
      <div class="metric-headline network-rates">
        <span class="metric-value mono net-rx">↓ {formatRate(network.rx_bytes_per_sec)}</span>
        <span class="metric-unit">Rx</span>
      </div>
      <div class="metric-line">
        <span class="mono net-tx">↑ {formatRate(network.tx_bytes_per_sec)}</span>
        <span class="muted">Tx</span>
      </div>
      <Facts
        items={[
          ["Interface", `${network.interface_type || "Unknown"} · ${network.active_interface || "—"}`],
          ["Latency", formatLatency(network.latency_ms)],
          ["State", network.connected ? "Connected" : "Disconnected"],
        ]}
      />
    </TelemetryCard>
  );
}

function ThermalCard({ thermal }: { thermal: ThermalStats }) {
  if (thermal.status === "unavailable") {
    return (
      <TelemetryCard metric="thermal" icon="thermal" title="Thermal" status={thermal.status} diagnostic={thermal.diagnostic}>
        <DegradedCopy
          title="Thermal metrics unavailable"
          text={conciseDiagnosticText(thermal.diagnostic, "Thermal telemetry is unavailable.")}
        />
      </TelemetryCard>
    );
  }
  return (
    <TelemetryCard metric="thermal" icon="thermal" title="Thermal" status={thermal.status} diagnostic={thermal.diagnostic}>
      <div class="metric-headline">
        <span class="metric-value mono">{formatTemperature(thermal.temp_celsius)}</span>
        <span class="badge" data-tone={thermalTone(thermal.thermal_level)}>{thermal.thermal_level}</span>
      </div>
      <Facts
        items={[
          ["Level", thermal.thermal_level || "Unknown"],
          ["Temp", formatTemperature(thermal.temp_celsius)],
          ["Fan", thermal.fan_rpm !== null ? formatRPM(thermal.fan_rpm) : "—"],
          [
            "Speed limit",
            thermal.cpu_speed_limit_percent !== null ? `${thermal.cpu_speed_limit_percent}%` : "—",
          ],
        ]}
      />
    </TelemetryCard>
  );
}

function HealthHero({ snapshot: snap }: { snapshot: Snapshot }) {
  const health = snap.health;
  const rows = healthBreakdownRows(health.breakdown);
  const degraded = healthDiagnosticEntries(snap);
  return (
    <section class="panel health-hero" data-tier={healthTierKey(health.tier)} aria-label="Health score">
      <div class="health-main">
        <div class="health-score" aria-label={`Health score ${health.score} out of 100`}>
          <span class="health-score-value mono">{String(health.score)}</span>
          <span class="health-score-max mono">/100</span>
        </div>
        <div class="health-copy">
          <div class="health-heading">
            <h1 class="view-title">System Health</h1>
            <span class="badge badge-tier" data-tier={healthTierKey(health.tier)}>
              {health.tier}
            </span>
          </div>
        </div>
      </div>
      <details class="score-details" open={scoreExpanded} onToggle={(event: Event) => { scoreExpanded = (event.currentTarget as HTMLDetailsElement).open; }}>
        <summary>Score details</summary>
        <div class="health-breakdown" aria-label="Health score breakdown">
          {rows.map(row => (
            <span class="breakdown-pill" data-deduction={row.deduction > 0 ? "true" : "false"}>
              <span>{row.label}</span>
              <span class="mono">{row.deduction > 0 ? `−${row.deduction}` : "0"}</span>
            </span>
          ))}
        </div>
        <div class="health-details">
          {health.reasons.length > 0 ? (
            <ul class="health-reasons">
              {health.reasons.map(reason => (
                <li>
                  <Icon name="alert" />
                  <span>{reason}</span>
                </li>
              ))}
            </ul>
          ) : (
            <p class="health-ok">
              <Icon name="check" />
              <span>No deductions — all measured inputs are healthy.</span>
            </p>
          )}
        </div>
      </details>
        <DiagnosticsDisclosure
          id="overview-health-degraded"
          summary={`${degraded.length} limited ${degraded.length === 1 ? "input" : "inputs"}`}
          items={degraded.map(item => ({
            label: item.label,
            status: item.status,
            diagnostic: item.diagnostic || "No diagnostic reported",
          }))}
        />
    </section>
  );
}

function TopProcessesCard({ snapshot: snap }: { snapshot: Snapshot }) {
  const stats = snap.top_processes;
  const unavailable = stats.status === "unavailable";
  return (
    <section class="panel processes-card" aria-label="Top processes">
      <header class="panel-head">
        <h2>
          <Icon name="terminal" />
          Top Processes
        </h2>
        <div class="segmented" role="group" aria-label="Sort processes">
          {(["memory", "cpu"] as const).map(mode => (
            <button
              type="button"
              class="seg-btn"
              data-sort={mode}
              aria-pressed={mapSignal(processSort, current => ariaBool(current === mode))}
              onClick={() => {
                processSort.value = mode;
              }}
            >
              {mode === "memory" ? "Memory" : "CPU %"}
            </button>
          ))}
        </div>
      </header>
      {unavailable ? (
        <DegradedCopy title="Process list unavailable" text={stats.diagnostic || "Process telemetry is unavailable."} />
      ) : (
        <div class="table-scroll">
          <table class="data-table process-table">
            <thead>
              <tr>
                <th class="num-col">PID</th>
                <th>Process</th>
                <th class="num-col">Memory</th>
                <th class="num-col">CPU</th>
              </tr>
            </thead>
            <tbody>
              {mapSignal(processSort, sort =>
                sortedProcesses(stats, sort).map(proc => (
                  <tr>
                    <td class="mono num-col">{String(proc.pid)}</td>
                    <td class="process-name">{proc.name}</td>
                    <td class="mono num-col">{formatBytes(proc.memory_bytes)}</td>
                    <td class="mono num-col">{formatPercent(proc.cpu_percent, 1)}</td>
                  </tr>
                )),
              )}
            </tbody>
          </table>
        </div>
      )}
      {stats.status === "degraded" && stats.diagnostic ? (
        <CardDiagnostics id="overview-processes-diagnostics" status={stats.status} diagnostic={stats.diagnostic} />
      ) : null}
    </section>
  );
}

function MaintenanceCard({ snapshot: snap }: { snapshot: Snapshot }) {
  const maintenance = snap.maintenance;
  const unavailable = maintenance.status === "unavailable";
  return (
    <section class="panel maintenance-card" aria-label="Maintenance summary">
      <header class="panel-head">
        <h2>
          <Icon name="spark" />
          Maintenance
        </h2>
        {maintenance.status !== "available" ? <StatusBadge status={maintenance.status} /> : null}
      </header>
      {unavailable ? (
        <DegradedCopy title="Maintenance history unavailable" text={maintenance.diagnostic || "Maintenance history is unavailable."} />
      ) : (
        <dl class="kpi-strip">
          <div>
            <dt>Total cleaned</dt>
            <dd class="mono">{formatBytes(maintenance.cleaned_bytes)}</dd>
          </div>
          <div>
            <dt>Upgrades</dt>
            <dd class="mono">{String(maintenance.upgraded_count)}</dd>
          </div>
          <div>
            <dt>Cleanup runs</dt>
            <dd class="mono">{String(maintenance.cleaned_runs)}</dd>
          </div>
        </dl>
      )}
      {maintenance.status === "degraded" && maintenance.diagnostic ? (
        <CardDiagnostics id="overview-maintenance-diagnostics" status={maintenance.status} diagnostic={maintenance.diagnostic} />
      ) : null}
      {!unavailable ? (
        <details class="last-activity" open={activityExpanded} onToggle={(event: Event) => { activityExpanded = (event.currentTarget as HTMLDetailsElement).open; }}>
          <summary>Last activity</summary>
          <dl class="kpi-strip">
          <div>
            <dt>Last cleanup</dt>
            <dd class="mono">{formatTimestamp(maintenance.last_cleanup_at)}</dd>
          </div>
          <div>
            <dt>Last upgrade</dt>
            <dd class="mono">{formatTimestamp(maintenance.last_upgrade_at)}</dd>
          </div>
          </dl>
        </details>
      ) : null}
      <div class="maintenance-actions">
        <button
          type="button"
          class="btn btn-primary"
          id="overview-scan-all"
          disabled={mapSignal(scanAllRunning, running => running)}
          onClick={() => void runScanAll()}
        >
          <Icon name="search" />
          {mapSignal(scanAllRunning, running => running ? "Scanning…" : "Scan All")}
        </button>
        <span class="muted">Read-only scan for cleanup and upgrades</span>
      </div>
      {mapSignal(scanAllRunning, running =>
        running ? mapSignal(progress, event => <ProgressBar event={event} label="Scanning all entries" running={running} />) : null,
      )}
      {mapSignal(scanAllError, error => (error ? <p class="error-copy" role="alert">{error}</p> : null))}
      {mapSignal(scanAllReport, report =>
        report ? (
          <p class="scan-result" role="status">
            Scanned {report.entries.length} {report.entries.length === 1 ? "entry" : "entries"} · {report.totalItems} items ·{" "}
            <span class="mono">{formatBytes(report.totalBytes)}</span> found ·{" "}
            <a
              href="#cleanup"
              onClick={(event?: Event) => {
                event?.preventDefault?.();
                reviewScanAllInCleanup();
              }}
            >
              Review in Cleanup
            </a>
          </p>
        ) : null,
      )}
    </section>
  );
}

function OverviewContent({ snapshot: snap }: { snapshot: Snapshot }) {
  const host = snap.host;
  return (
    <>
      <header class="view-head">
        <div>
          <h1 class="view-title-large">Monitor</h1>
          <dl class="host-strip" aria-label="Host summary">
            <div>
              <dt>Chip</dt>
              <dd>{host.chip_model || "—"}</dd>
            </div>
            <div>
              <dt>RAM</dt>
              <dd class="mono">{formatBytes(host.total_memory_bytes)}</dd>
            </div>
            <div>
              <dt>macOS</dt>
              <dd>{host.os_version || "—"}</dd>
            </div>
            <div>
              <dt>Uptime</dt>
              <dd class="mono">{formatUptime(host.uptime)}</dd>
            </div>
          </dl>
        </div>
        <button type="button" class="btn btn-quiet" onClick={() => void refreshTelemetry()}>
          <Icon name="refresh" />
          Refresh
        </button>
      </header>
      <HealthHero snapshot={snap} />
      <div class="telemetry-grid" aria-label="Live telemetry">
        <CpuCard cpu={snap.cpu} />
        <GpuCard gpu={snap.gpu} />
        <MemoryCard memory={snap.memory} />
        <DiskCard disk={snap.disk} />
        <NetworkCard network={snap.network} />
        <ThermalCard thermal={snap.thermal} />
      </div>
      <div class="ov-lower-row">
        <TopProcessesCard snapshot={snap} />
        <div class="ov-side-col">
          <BluetoothBar bluetooth={snap.bluetooth} />
          <OverviewRunningAppsCard />
          <KeepAwakeCard />
          <MaintenanceCard snapshot={snap} />
        </div>
      </div>
    </>
  );
}

export function OverviewView() {
  return (
    <section class="view view-overview" aria-label="Overview">
      {mapSignal(snapshot, snap =>
        snap ? (
          <OverviewContent snapshot={snap} />
        ) : (
          <section class="panel empty-panel" role="status">
            <div class="empty-title">Waiting for telemetry…</div>
            <p class="muted">Live host metrics appear as soon as the monitor answers.</p>
            {mapSignal(monitorError, error =>
              error ? (
                <p class="error-copy" role="alert">
                  {error}
                </p>
              ) : null,
            )}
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
