// Pure formatting and view-model helpers shared by every DDUP surface.

import type {
  AuditRecord,
  AuditSummary,
  BluetoothDevice,
  CapabilityStatus,
  CPUStats,
  DiagnosticDTO,
  GPUStats,
  HealthBreakdown,
  HealthScore,
  ItemDTO,
  PlanDTO,
  PlanEntryDTO,
  ProcessInfo,
  ProcessStats,
  RegistryEntryDTO,
  SafetyConfigDTO,
  ScanEntryDTO,
  ScanReportDTO,
  Snapshot,
  Status,
} from "./types";

// ---- Error messages --------------------------------------------------------

export function errorMessage(error: unknown, fallback = "Unexpected error"): string {
  if (error instanceof Error && error.message) return error.message;
  if (typeof error === "string" && error.trim()) return error;
  if (error && typeof error === "object" && "message" in error) {
    const message = (error as { message?: unknown }).message;
    if (typeof message === "string" && message.trim()) return message;
  }
  return fallback;
}

// ---- Numbers, sizes, rates ------------------------------------------------

function trimTrailingZeros(text: string): string {
  if (!text.includes(".")) return text;
  return text.replace(/\.0+$/, "").replace(/(\.\d*?)0+$/, "$1");
}

function scaled(value: number, digits: number): string {
  return trimTrailingZeros(value.toFixed(digits));
}

const BYTE_UNITS = ["B", "KB", "MB", "GB", "TB", "PB"] as const;

/** Formats a byte count using binary units (1 KB = 1024 B). */
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes === 0) return "0 B";
  const sign = bytes < 0 ? "-" : "";
  let value = Math.abs(bytes);
  let unit = 0;
  while (value >= 1024 && unit < BYTE_UNITS.length - 1) {
    value /= 1024;
    unit += 1;
  }
  if (unit === 0) return `${sign}${Math.round(value)} B`;
  const digits = value >= 100 ? 0 : value >= 10 ? 1 : 2;
  return `${sign}${scaled(value, digits)} ${BYTE_UNITS[unit]}`;
}

/** Formats a byte count as whole megabytes, as macOS process lists do. */
export function formatMemoryMB(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 MB";
  return `${Math.round(bytes / (1024 * 1024))} MB`;
}

export function formatRate(bytesPerSecond: number): string {
  if (!Number.isFinite(bytesPerSecond) || bytesPerSecond <= 0) return "0 B/s";
  return `${formatBytes(bytesPerSecond)}/s`;
}

export function formatPercent(value: number, digits = 0): string {
  const safe = Number.isFinite(value) ? value : 0;
  return `${safe.toFixed(digits)}%`;
}

export function formatFixed(value: number, digits = 2): string {
  return (Number.isFinite(value) ? value : 0).toFixed(digits);
}

export function formatTemperature(celsius: number | null | undefined): string {
  if (celsius === null || celsius === undefined || !Number.isFinite(celsius)) return "—";
  return `${scaled(celsius, 1)}°C`;
}

export function formatWatts(watts: number | null | undefined): string {
  if (watts === null || watts === undefined || !Number.isFinite(watts)) return "—";
  return `${scaled(watts, 1)} W`;
}

export function formatRPM(rpm: number | null | undefined): string {
  if (rpm === null || rpm === undefined || !Number.isFinite(rpm)) return "—";
  return `${Math.round(rpm)} RPM`;
}

export function formatLatency(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms)) return "—";
  return `${scaled(ms, 1)} ms`;
}

/** Formats a Go time.Duration (nanoseconds) as a compact uptime. */
export function formatUptime(nanoseconds: number): string {
  if (!Number.isFinite(nanoseconds) || nanoseconds <= 0) return "—";
  const totalSeconds = Math.floor(nanoseconds / 1_000_000_000);
  const days = Math.floor(totalSeconds / 86_400);
  const hours = Math.floor((totalSeconds % 86_400) / 3_600);
  const minutes = Math.floor((totalSeconds % 3_600) / 60);
  const seconds = totalSeconds % 60;
  if (days > 0) return `${days}d ${hours}h ${minutes}m`;
  if (hours > 0) return `${hours}h ${minutes}m`;
  if (minutes > 0) return `${minutes}m ${seconds}s`;
  return `${seconds}s`;
}

function pad2(value: number): string {
  return String(value).padStart(2, "0");
}

/** Formats seconds as m:ss or h:mm:ss for live countdowns. */
export function formatCountdown(totalSeconds: number): string {
  const safe = Math.max(0, Math.floor(Number.isFinite(totalSeconds) ? totalSeconds : 0));
  const hours = Math.floor(safe / 3_600);
  const minutes = Math.floor((safe % 3_600) / 60);
  const seconds = safe % 60;
  if (hours > 0) return `${hours}:${pad2(minutes)}:${pad2(seconds)}`;
  return `${minutes}:${pad2(seconds)}`;
}

export function formatDurationLabel(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "Indefinite";
  if (seconds < 60) return `${Math.round(seconds)}s`;
  const minutes = Math.round(seconds / 60);
  if (minutes % 60 === 0) return `${minutes / 60}h`;
  if (minutes > 60) return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
  return `${minutes}m`;
}

// ---- Timestamps ------------------------------------------------------------

/** Parses a Go timestamp, treating the zero time ("0001-01-01…") as absent. */
export function parseTimestamp(value: string | undefined | null): Date | null {
  if (!value) return null;
  const trimmed = value.trim();
  if (!trimmed || trimmed.startsWith("0001-01-01")) return null;
  const date = new Date(trimmed);
  return Number.isNaN(date.getTime()) ? null : date;
}

export function isZeroTimestamp(value: string | undefined | null): boolean {
  return parseTimestamp(value) === null;
}

/** Formats a timestamp as local `YYYY-MM-DD HH:mm:ss`. */
export function formatTimestamp(value: string | undefined | null, fallback = "Never"): string {
  const date = parseTimestamp(value);
  if (!date) return fallback;
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())} ${pad2(date.getHours())}:${pad2(date.getMinutes())}:${pad2(date.getSeconds())}`;
}

/** Formats a timestamp as local `HH:mm` (used for expiry hints). */
export function formatClockTime(value: string | undefined | null, fallback = "—"): string {
  const date = parseTimestamp(value);
  if (!date) return fallback;
  return `${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
}

// ---- Health ----------------------------------------------------------------

export interface HealthBreakdownRow {
  key: "cpu" | "memory" | "disk" | "thermal" | "gpu";
  label: string;
  deduction: number;
}

export function healthTierKey(tier: string): string {
  const key = (tier || "").trim().toLowerCase();
  return key || "good";
}

export function healthBreakdownRows(breakdown: HealthBreakdown): HealthBreakdownRow[] {
  return [
    { key: "cpu", label: "CPU", deduction: breakdown.cpu },
    { key: "memory", label: "Memory", deduction: breakdown.memory },
    { key: "disk", label: "Disk", deduction: breakdown.disk },
    { key: "thermal", label: "Thermal", deduction: breakdown.thermal },
    { key: "gpu", label: "GPU", deduction: breakdown.gpu },
  ];
}

const DEGRADED_INPUT_LABELS: Record<string, string> = {
  cpu_usage: "CPU usage not measured",
};

export function healthDegradedLabels(health: HealthScore): string[] {
  const labels: string[] = [];
  for (const input of health.degraded_inputs ?? []) {
    const label = DEGRADED_INPUT_LABELS[input] ?? input.replace(/_/g, " ");
    if (!labels.includes(label)) labels.push(label);
  }
  // CPU usage that was not measured is also flagged on the CPU stats.
  return labels;
}

export interface DegradedCapability {
  key: string;
  label: string;
  status: CapabilityStatus;
  diagnostic: string;
}

/** Lists telemetry capabilities that are degraded or unavailable, with their
 * explicit diagnostics (C5/C7). */
export function degradedCapabilities(snapshot: Snapshot): DegradedCapability[] {
  const rows: DegradedCapability[] = [];
  const add = (key: string, label: string, status: CapabilityStatus, diagnostic: string) => {
    if (status !== "available") rows.push({ key, label, status, diagnostic });
  };
  add("host", "Host", snapshot.host.status, snapshot.host.diagnostic);
  add("cpu", "CPU", snapshot.cpu.status, snapshot.cpu.diagnostic);
  if (!snapshot.cpu.usage_available && snapshot.cpu.status !== "unavailable") {
    rows.push({
      key: "cpu-usage",
      label: "CPU usage",
      status: "unavailable",
      diagnostic: snapshot.cpu.diagnostic || "CPU usage was not measured on this host.",
    });
  }
  add("gpu", "GPU", snapshot.gpu.status, snapshot.gpu.diagnostic);
  add("memory", "Memory", snapshot.memory.status, snapshot.memory.diagnostic);
  add("disk", "Disk", snapshot.disk.status, snapshot.disk.diagnostic);
  add("network", "Network", snapshot.network.status, snapshot.network.diagnostic);
  add("thermal", "Thermal", snapshot.thermal.status, snapshot.thermal.diagnostic);
  add("bluetooth", "Bluetooth", snapshot.bluetooth.status, snapshot.bluetooth.diagnostic);
  add("processes", "Processes", snapshot.top_processes.status, snapshot.top_processes.diagnostic);
  add("media", "Camera & Microphone", snapshot.media.status, snapshot.media.diagnostic);
  add("maintenance", "Maintenance", snapshot.maintenance.status, snapshot.maintenance.diagnostic);
  return rows;
}

const DEGRADED_INPUT_CAPABILITY_KEYS: Record<string, string> = {
  cpu_usage: "cpu-usage",
};

/** Degraded capabilities plus explicit health.degraded_inputs scoring
 * exclusions. An input already represented by a degraded capability is merged
 * into that entry instead of listed twice. */
export function healthDiagnosticEntries(snapshot: Snapshot): DegradedCapability[] {
  const rows = degradedCapabilities(snapshot);
  const byKey = new Map(rows.map(row => [row.key, row]));
  const seenInputs = new Set<string>();
  for (const input of snapshot.health.degraded_inputs ?? []) {
    if (seenInputs.has(input)) continue;
    seenInputs.add(input);
    const label = DEGRADED_INPUT_LABELS[input] ?? input.replace(/_/g, " ");
    const exclusion = `${label} — excluded from health score`;
    const capabilityKey = DEGRADED_INPUT_CAPABILITY_KEYS[input];
    const existing = capabilityKey ? byKey.get(capabilityKey) : undefined;
    if (existing) {
      existing.diagnostic = existing.diagnostic ? `${exclusion}. ${existing.diagnostic}` : exclusion;
      continue;
    }
    rows.push({
      key: `input-${input}`,
      label,
      status: "unavailable",
      diagnostic: "Excluded from the health score because this input was not measured.",
    });
  }
  return rows;
}

/** Splits a joined capability diagnostic (for example
 * "load average unavailable; CPU temperature unavailable") into the individual
 * clauses so a collapsed disclosure can count and list them honestly. */
export function diagnosticClauses(diagnostic: string): string[] {
  return (diagnostic || "")
    .split(";")
    .map(part => part.trim())
    .filter(Boolean);
}

/** First diagnostic clause for compact inline copy; the full set stays
 * available in the collapsible diagnostics disclosure. */
export function conciseDiagnosticText(diagnostic: string, fallback: string): string {
  return diagnosticClauses(diagnostic)[0] || fallback;
}

export function cpuUsageAvailable(cpu: CPUStats): boolean {
  return cpu.status !== "unavailable" && cpu.usage_available;
}

export function gpuAvailable(gpu: GPUStats): boolean {
  return gpu.status !== "unavailable" && gpu.utilization_percent !== null;
}

export function gpuDegradedText(gpu: GPUStats): string {
  return gpu.diagnostic || "GPU utilization is not exposed on this Mac.";
}

// ---- Processes -------------------------------------------------------------

export type ProcessSort = "memory" | "cpu";

export function sortedProcesses(stats: ProcessStats, sort: ProcessSort): ProcessInfo[] {
  if (stats.status === "unavailable") return [];
  return sort === "cpu" ? stats.by_cpu : stats.by_memory;
}

/** Top processes by memory for the compact popover list. */
export function topProcessesCompact(stats: ProcessStats, limit = 5): ProcessInfo[] {
  if (stats.status === "unavailable") return [];
  const source = stats.by_memory.length > 0 ? stats.by_memory : stats.by_cpu;
  return source.slice(0, limit);
}

export function processMemoryText(process: ProcessInfo): string {
  return formatMemoryMB(process.memory_bytes);
}

export function processCpuText(process: ProcessInfo): string {
  return formatPercent(process.cpu_percent, 1);
}

// ---- Bluetooth / media -----------------------------------------------------

export function bluetoothBatteryLabel(device: BluetoothDevice): string {
  const parts: string[] = [];
  if (device.left_battery_percent !== null && device.left_battery_percent !== undefined) {
    parts.push(`L ${device.left_battery_percent}%`);
  }
  if (device.right_battery_percent !== null && device.right_battery_percent !== undefined) {
    parts.push(`R ${device.right_battery_percent}%`);
  }
  if (device.case_battery_percent !== null && device.case_battery_percent !== undefined) {
    parts.push(`Case ${device.case_battery_percent}%`);
  }
  if (parts.length > 0) return parts.join(" · ");
  if (device.battery_percent !== null && device.battery_percent !== undefined) {
    return `${device.battery_percent}%`;
  }
  return "—";
}

export interface MediaIndicator {
  key: "unknown" | "off" | "in-use";
  label: string;
  detail: string;
}

export function mediaIndicator(inUse: boolean | null, clients: string[]): MediaIndicator {
  if (inUse === null || inUse === undefined) {
    return { key: "unknown", label: "Unknown", detail: "Not reported by this host" };
  }
  if (inUse) {
    return {
      key: "in-use",
      label: "In use",
      detail: clients.length > 0 ? clients.join(", ") : "Active client",
    };
  }
  return { key: "off", label: "Off", detail: "No active client" };
}

// ---- Keep Awake ------------------------------------------------------------

export function awakeRemainingLabel(status: Status | null, nowMs: number): string {
  if (!status || !status.active) return "Off";
  const expires = parseTimestamp(status.expires_at);
  if (expires) {
    const remainingMs = expires.getTime() - nowMs;
    if (remainingMs <= 0) return "Expiring…";
    return formatCountdown(Math.ceil(remainingMs / 1000));
  }
  if (status.remaining > 0) {
    return formatCountdown(Math.ceil(status.remaining / 1_000_000_000));
  }
  return "Indefinite";
}

export function awakeIsIndefinite(status: Status | null): boolean {
  if (!status || !status.active) return false;
  return parseTimestamp(status.expires_at) === null && status.remaining <= 0;
}

export function awakeBackendLabel(status: Status | null): string {
  if (!status) return "—";
  const parts = [status.platform || "unknown"];
  if (status.backend) parts.push(status.backend);
  return parts.join(" · ");
}

// ---- Risk / status / plan --------------------------------------------------

export function riskLabel(risk: string): string {
  return (risk || "unknown").toLowerCase();
}

export function riskTone(risk: string): string {
  switch ((risk || "").toLowerCase()) {
    case "safe":
      return "good";
    case "caution":
      return "warn";
    case "destructive":
      return "bad";
    default:
      return "neutral";
  }
}

export function statusTone(status: string): string {
  switch ((status || "").toLowerCase()) {
    case "ok":
    case "success":
    case "succeeded":
    case "completed":
    case "scanned":
    case "executed":
    case "allowed":
    case "available":
      return "good";
    case "blocked":
    case "skipped":
    case "dry_run":
    case "degraded":
    case "confirm":
      return "warn";
    case "failed":
    case "error":
    case "unavailable":
    case "destructive":
      return "bad";
    default:
      return "neutral";
  }
}

export function statusLabel(status: string): string {
  const value = (status || "").trim();
  if (!value) return "Unknown";
  switch (value.toLowerCase()) {
    case "dry_run":
      return "Dry run";
    case "ok":
      return "OK";
    default:
      return value.charAt(0).toUpperCase() + value.slice(1);
  }
}

export function deletionModeLabel(mode: string): string {
  switch ((mode || "").toLowerCase()) {
    case "permanent":
      return "Permanent";
    case "trash":
      return "Trash";
    default:
      return mode || "Trash";
  }
}

export function deletionModeDetail(mode: string): string {
  return (mode || "").toLowerCase() === "permanent"
    ? "Permanently deleted — cannot be undone"
    : "Moved to Trash — recoverable until emptied";
}

export function planDecisionLabel(entry: PlanEntryDTO): string {
  switch (entry.decision) {
    case "allowed":
      return "Allowed";
    case "confirm":
      return "Needs confirmation";
    case "blocked":
      return "Blocked";
    default:
      return statusLabel(entry.decision);
  }
}

export function planDeletionMode(plan: PlanDTO): string {
  return plan.entries.find(entry => entry.deletionMode)?.deletionMode || "trash";
}

/** Entries whose risk tier needs explicit user confirmation before execute. */
export function planRiskEntries(plan: PlanDTO): PlanEntryDTO[] {
  return plan.entries.filter(entry => {
    if (!entry.requiresConfirmation) return false;
    const confirmable = entry.allowed || (entry.blockedReason ?? "").toLowerCase().includes("explicit confirmation");
    return confirmable && entry.items.some(item => item.selected);
  });
}

export function planNeedsRiskConfirmation(plan: PlanDTO): boolean {
  return planRiskEntries(plan).length > 0;
}

export function planHasExecutableItems(plan: PlanDTO): boolean {
  return plan.summary.executableItems > 0;
}

// ---- Cleanup ---------------------------------------------------------------

export function cleanupEntriesOf(scan: ScanReportDTO | null): ScanEntryDTO[] {
  if (!scan) return [];
  return scan.entries.filter(entry => entry.kind === "cleanup");
}

export function cleanupCategories(entries: ScanEntryDTO[]): string[] {
  const set = new Set<string>();
  for (const entry of entries) {
    if (entry.category) set.add(entry.category);
  }
  return [...set].sort((a, b) => a.localeCompare(b));
}

export function filterCleanupEntries(entries: ScanEntryDTO[], category: string, query: string): ScanEntryDTO[] {
  const needle = query.trim().toLowerCase();
  return entries.filter(entry => {
    if (category !== "all" && entry.category !== category) return false;
    if (!needle) return true;
    const haystack = [
      entry.entryId,
      entry.entryName,
      entry.category,
      entry.risk,
      ...entry.items.map(item => `${item.title} ${item.target} ${item.reason ?? ""}`),
    ].join(" ").toLowerCase();
    return haystack.includes(needle);
  });
}

export function cleanupSelectableEntryIds(entries: ScanEntryDTO[]): string[] {
  return entries
    .filter(entry => entry.status === "scanned" && entry.items.length > 0)
    .map(entry => entry.entryId);
}

export function cleanupSelectionBytes(entries: ScanEntryDTO[], selected: ReadonlySet<string>): number {
  return entries.reduce((total, entry) => (selected.has(entry.entryId) ? total + entry.totalBytes : total), 0);
}

/** Shows the FDA badge for entries that need Full Disk Access or carry a
 * degraded permission diagnostic. */
export function scanEntryNeedsFda(entry: ScanEntryDTO, registryEntry?: RegistryEntryDTO): boolean {
  if (registryEntry?.requiresFda) return true;
  return entry.diagnostics.some(diagnostic => diagnosticIsFdaOrDegraded(diagnostic));
}

export function diagnosticIsFdaOrDegraded(diagnostic: DiagnosticDTO): boolean {
  const level = (diagnostic.level || "").toLowerCase();
  const text = `${diagnostic.code ?? ""} ${diagnostic.message ?? ""}`.toLowerCase();
  if (level === "warning" || level === "error") return true;
  return text.includes("fda") || text.includes("full disk access") || text.includes("permission") || text.includes("not permitted");
}

export function scanEntryHasDegradedDiagnostic(entry: ScanEntryDTO): boolean {
  return entry.diagnostics.some(diagnostic => (diagnostic.level || "").toLowerCase() !== "info");
}

// ---- Upgrades --------------------------------------------------------------

export type UpgradeGroupId = "homebrew" | "apps" | "cli";

export const UPGRADE_GROUPS: readonly { id: UpgradeGroupId; label: string }[] = [
  { id: "homebrew", label: "Homebrew" },
  { id: "apps", label: "Apps" },
  { id: "cli", label: "CLI / Tools" },
];

export interface UpgradeGroupSource {
  id: string;
  name?: string;
  category?: string;
  tags?: readonly string[];
  primitiveType?: string;
}

export function upgradeGroupFor(entry: UpgradeGroupSource): UpgradeGroupId {
  const id = (entry.id || "").toLowerCase();
  const tags = (entry.tags ?? []).map(tag => tag.toLowerCase());
  const category = (entry.category || "").toLowerCase();
  if (id.startsWith("brew-") || tags.includes("homebrew")) return "homebrew";
  if (
    category === "app-updates" ||
    entry.primitiveType === "app.bundle" ||
    tags.includes("apps") ||
    tags.includes("app-store") ||
    tags.includes("mas") ||
    tags.includes("sparkle")
  ) {
    return "apps";
  }
  return "cli";
}

export function upgradeGroupLabel(group: UpgradeGroupId): string {
  return UPGRADE_GROUPS.find(item => item.id === group)?.label ?? group;
}

export function versionTransition(item: ItemDTO): string {
  const current = item.currentVersion?.trim() || "—";
  const latest = item.latestVersion?.trim() || "—";
  return `${current} → ${latest}`;
}

// ---- Registry --------------------------------------------------------------

export const PRIMITIVE_TYPES = ["fs", "git.worktree", "cmd", "app.bundle", "http.release"] as const;

export interface RegistryFilterState {
  kind: "all" | "cleanup" | "upgrade";
  category: string;
  primitive: string;
  risk: "all" | "safe" | "caution" | "destructive";
  search: string;
}

export const EMPTY_REGISTRY_FILTERS: RegistryFilterState = {
  kind: "all",
  category: "all",
  primitive: "all",
  risk: "all",
  search: "",
};

export function filterRegistryEntries(entries: RegistryEntryDTO[], filters: RegistryFilterState): RegistryEntryDTO[] {
  const needle = filters.search.trim().toLowerCase();
  return entries.filter(entry => {
    if (filters.kind !== "all" && entry.kind !== filters.kind) return false;
    if (filters.category !== "all" && entry.category !== filters.category) return false;
    if (filters.primitive !== "all" && entry.primitive.type !== filters.primitive) return false;
    if (filters.risk !== "all" && entry.risk !== filters.risk) return false;
    if (!needle) return true;
    const haystack = [
      entry.id,
      entry.name,
      entry.description,
      entry.category,
      entry.risk,
      entry.kind,
      entry.notes,
      entry.primitive.type,
      entry.primitive.summary,
      ...entry.tags,
      ...entry.platforms,
    ].join(" ").toLowerCase();
    return haystack.includes(needle);
  });
}

// ---- History ---------------------------------------------------------------

export type HistoryKindFilter = "all" | "cleanup" | "upgrade";
export type HistoryStatusFilter = "all" | "ok" | "failed" | "blocked" | "dry_run";

export interface HistoryFilterState {
  kind: HistoryKindFilter;
  status: HistoryStatusFilter;
  search: string;
}

export const EMPTY_HISTORY_FILTERS: HistoryFilterState = { kind: "all", status: "all", search: "" };

export function auditRecordMatches(record: AuditRecord, filters: HistoryFilterState): boolean {
  if (filters.kind !== "all" && record.kind !== filters.kind) return false;
  if (filters.status !== "all") {
    if (filters.status === "dry_run") {
      if (!record.dry_run && record.status !== "dry_run") return false;
    } else if ((record.status || "").toLowerCase() !== filters.status) {
      return false;
    }
  }
  const needle = filters.search.trim().toLowerCase();
  if (!needle) return true;
  const haystack = `${record.entry_id} ${record.target} ${record.action} ${record.error}`.toLowerCase();
  return haystack.includes(needle);
}

export function filterAuditRecords(records: AuditRecord[], filters: HistoryFilterState): AuditRecord[] {
  return records.filter(record => auditRecordMatches(record, filters));
}

export function latestActivityTimestamp(summary: AuditSummary): string {
  const cleanup = parseTimestamp(summary.last_cleanup_at);
  const upgrade = parseTimestamp(summary.last_upgrade_at);
  if (!cleanup && !upgrade) return "";
  if (!cleanup) return summary.last_upgrade_at;
  if (!upgrade) return summary.last_cleanup_at;
  return cleanup.getTime() >= upgrade.getTime() ? summary.last_cleanup_at : summary.last_upgrade_at;
}

// ---- Config rendering helpers ---------------------------------------------

export function configSafetyEquals(a: SafetyConfigDTO, b: SafetyConfigDTO): boolean {
  if (a.trashFirst !== b.trashFirst || a.allowDestructive !== b.allowDestructive || a.maxConcurrency !== b.maxConcurrency) {
    return false;
  }
  if (a.extraProtectedPaths.length !== b.extraProtectedPaths.length) return false;
  return a.extraProtectedPaths.every((path, index) => path === b.extraProtectedPaths[index]);
}

export function cloneSafety(safety: SafetyConfigDTO): SafetyConfigDTO {
  return {
    trashFirst: safety.trashFirst,
    allowDestructive: safety.allowDestructive,
    maxConcurrency: safety.maxConcurrency,
    extraProtectedPaths: [...safety.extraProtectedPaths],
  };
}

/** Renders a structured safety configuration in the requested single-file
 * format for the preview editor when the draft is still pristine. */
export function encodeSafetyConfig(safety: SafetyConfigDTO, format: "yaml" | "toml"): string {
  if (format === "toml") {
    const paths = safety.extraProtectedPaths.map(path => JSON.stringify(path)).join(", ");
    return [
      "version = 1",
      "",
      "[safety]",
      `trash_first = ${safety.trashFirst}`,
      `extra_protected_paths = [${paths}]`,
      `allow_destructive = ${safety.allowDestructive}`,
      `max_concurrency = ${safety.maxConcurrency}`,
      "",
    ].join("\n");
  }
  const lines = [
    "version: 1",
    "safety:",
    `  trash_first: ${safety.trashFirst}`,
  ];
  if (safety.extraProtectedPaths.length === 0) {
    lines.push("  extra_protected_paths: []");
  } else {
    lines.push("  extra_protected_paths:");
    for (const path of safety.extraProtectedPaths) lines.push(`    - ${JSON.stringify(path)}`);
  }
  lines.push(`  allow_destructive: ${safety.allowDestructive}`);
  lines.push(`  max_concurrency: ${safety.maxConcurrency}`);
  lines.push("overrides: {}");
  lines.push("entries: []");
  lines.push("");
  return lines.join("\n");
}
