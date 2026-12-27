import { describe, expect, test } from "bun:test";
import {
  auditRecordMatches,
  awakeBackendLabel,
  awakeIsIndefinite,
  awakeRemainingLabel,
  bluetoothBatteryLabel,
  cleanupCategories,
  cleanupEntriesOf,
  cleanupSelectableEntryIds,
  cleanupSelectionBytes,
  cloneSafety,
  configSafetyEquals,
  cpuUsageAvailable,
  deletionModeDetail,
  deletionModeLabel,
  diagnosticIsFdaOrDegraded,
  encodeSafetyConfig,
  errorMessage,
  filterAuditRecords,
  filterCleanupEntries,
  filterRegistryEntries,
  formatBytes,
  formatClockTime,
  formatCountdown,
  formatDurationLabel,
  formatFixed,
  formatLatency,
  formatMemoryMB,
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
  healthDegradedLabels,
  healthTierKey,
  isZeroTimestamp,
  latestActivityTimestamp,
  mediaIndicator,
  parseTimestamp,
  planDecisionLabel,
  planDeletionMode,
  planNeedsRiskConfirmation,
  planRiskEntries,
  processCpuText,
  processMemoryText,
  riskLabel,
  riskTone,
  scanEntryNeedsFda,
  sortedProcesses,
  statusLabel,
  statusTone,
  topProcessesCompact,
  upgradeGroupFor,
  upgradeGroupLabel,
  versionTransition,
} from "./format";
import type {
  AuditRecord,
  AuditSummary,
  BluetoothDevice,
  CPUStats,
  GPUStats,
  ItemDTO,
  PlanDTO,
  PlanEntryDTO,
  ProcessInfo,
  RegistryEntryDTO,
  SafetyConfigDTO,
  ScanEntryDTO,
  Status,
} from "./types";

function item(overrides: Partial<ItemDTO> = {}): ItemDTO {
  return {
    id: "item-1",
    title: "Item",
    target: "/tmp/item",
    kind: "cleanup",
    bytes: 0,
    blocked: false,
    ...overrides,
  };
}

function scanEntry(overrides: Partial<ScanEntryDTO> = {}): ScanEntryDTO {
  return {
    entryId: "entry-1",
    entryName: "Entry",
    kind: "cleanup",
    category: "cache",
    risk: "safe",
    status: "scanned",
    cached: false,
    totalBytes: 0,
    items: [],
    diagnostics: [],
    ...overrides,
  };
}

function planEntry(overrides: Partial<PlanEntryDTO> = {}): PlanEntryDTO {
  return {
    entryId: "entry-1",
    entryName: "Entry",
    kind: "cleanup",
    category: "cache",
    risk: "safe",
    decision: "allowed",
    allowed: true,
    requiresConfirmation: false,
    confirmed: false,
    deletionMode: "trash",
    estimatedBytes: 0,
    cached: false,
    items: [],
    diagnostics: [],
    ...overrides,
  };
}

function plan(entries: PlanEntryDTO[]): PlanDTO {
  return {
    planId: "plan-1",
    scanId: "scan-1",
    dryRun: true,
    os: "darwin",
    summary: {
      totalEntries: entries.length,
      executableEntries: entries.length,
      blockedEntries: 0,
      totalItems: 0,
      executableItems: 0,
      blockedItems: 0,
      estimatedBytes: 0,
    },
    entries,
    generatedAt: new Date().toISOString(),
  };
}

function auditRecord(overrides: Partial<AuditRecord> = {}): AuditRecord {
  return {
    id: 1,
    entry_id: "npm-cache",
    kind: "cleanup",
    action: "trash",
    risk: "safe",
    target: "~/.npm/_cacache",
    bytes_reclaimed: 1024,
    status: "ok",
    dry_run: false,
    error: "",
    metadata_json: "{}",
    created_at: "2026-01-02T03:04:05Z",
    ...overrides,
  };
}

function registryEntry(overrides: Partial<RegistryEntryDTO> = {}): RegistryEntryDTO {
  return {
    id: "npm-cache",
    name: "npm cache",
    description: "npm cache files",
    kind: "cleanup",
    category: "package-managers",
    risk: "safe",
    enabled: true,
    enabledByDefault: true,
    platforms: ["darwin"],
    tags: ["node"],
    requiresFda: false,
    notes: "",
    detect: { binaries: ["npm"], paths: [], bundles: [], env: [] },
    primitive: { type: "fs", summary: "remove paths", spec: {} },
    source: "builtin",
    overridden: false,
    ...overrides,
  };
}

describe("format numbers and sizes", () => {
  test("errorMessage prefers Error messages then strings then fallback", () => {
    expect(errorMessage(new Error("boom"))).toBe("boom");
    expect(errorMessage("plain")).toBe("plain");
    expect(errorMessage({ message: "shape" })).toBe("shape");
    expect(errorMessage(null, "fallback")).toBe("fallback");
    expect(errorMessage(new Error(""), "fallback")).toBe("fallback");
  });

  test("formatBytes uses binary units and trims trailing zeros", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(512)).toBe("512 B");
    expect(formatBytes(1024)).toBe("1 KB");
    expect(formatBytes(1536)).toBe("1.5 KB");
    expect(formatBytes(1024 ** 2 * 1.25)).toBe("1.25 MB");
    expect(formatBytes(100 * 1024 ** 2)).toBe("100 MB");
    expect(formatBytes(1024 ** 3 * 2)).toBe("2 GB");
    expect(formatBytes(-1024)).toBe("-1 KB");
    expect(formatBytes(NaN)).toBe("0 B");
  });

  test("formatMemoryMB, rates, percents and fixed numbers", () => {
    expect(formatMemoryMB(0)).toBe("0 MB");
    expect(formatMemoryMB(5 * 1024 * 1024)).toBe("5 MB");
    expect(formatMemoryMB(1024 * 1024 * 2.6)).toBe("3 MB");
    expect(formatRate(1536)).toBe("1.5 KB/s");
    expect(formatRate(0)).toBe("0 B/s");
    expect(formatPercent(42.66, 1)).toBe("42.7%");
    expect(formatPercent(NaN)).toBe("0%");
    expect(formatFixed(1.2345)).toBe("1.23");
    expect(formatFixed(NaN, 1)).toBe("0.0");
  });

  test("temperature, watts, RPM and latency format null as em dash", () => {
    expect(formatTemperature(48.24)).toBe("48.2°C");
    expect(formatTemperature(null)).toBe("—");
    expect(formatTemperature(undefined)).toBe("—");
    expect(formatWatts(7.44)).toBe("7.4 W");
    expect(formatWatts(null)).toBe("—");
    expect(formatRPM(1640.4)).toBe("1640 RPM");
    expect(formatRPM(null)).toBe("—");
    expect(formatLatency(18.44)).toBe("18.4 ms");
    expect(formatLatency(null)).toBe("—");
  });
});

describe("format durations and timestamps", () => {
  test("formatUptime renders Go nanoseconds compactly", () => {
    expect(formatUptime(0)).toBe("—");
    expect(formatUptime(45 * 1e9)).toBe("45s");
    expect(formatUptime(90 * 1e9)).toBe("1m 30s");
    expect(formatUptime(3661 * 1e9)).toBe("1h 1m");
    expect(formatUptime(90061 * 1e9)).toBe("1d 1h 1m");
  });

  test("formatCountdown and formatDurationLabel", () => {
    expect(formatCountdown(0)).toBe("0:00");
    expect(formatCountdown(65)).toBe("1:05");
    expect(formatCountdown(3661)).toBe("1:01:01");
    expect(formatCountdown(-4)).toBe("0:00");
    expect(formatDurationLabel(0)).toBe("Indefinite");
    expect(formatDurationLabel(30)).toBe("30s");
    expect(formatDurationLabel(60)).toBe("1m");
    expect(formatDurationLabel(3600)).toBe("1h");
    expect(formatDurationLabel(5400)).toBe("1h 30m");
  });

  test("timestamps treat Go zero time as absent and format locally", () => {
    const date = new Date(2026, 0, 2, 3, 4, 9);
    expect(parseTimestamp(date.toISOString())?.getTime()).toBe(date.getTime());
    expect(parseTimestamp("0001-01-01T00:00:00Z")).toBeNull();
    expect(parseTimestamp("")).toBeNull();
    expect(parseTimestamp("not-a-date")).toBeNull();
    expect(isZeroTimestamp("0001-01-01T00:00:00Z")).toBe(true);
    expect(formatTimestamp(date.toISOString())).toBe("2026-01-02 03:04:09");
    expect(formatTimestamp("0001-01-01T00:00:00Z", "Never")).toBe("Never");
    expect(formatPaddedClock(date)).toBe("03:04");
  });
});

function formatPaddedClock(date: Date): string {
  return formatClockTime(date.toISOString());
}

describe("health and capability helpers", () => {
  test("health breakdown rows and degraded input labels", () => {
    const rows = healthBreakdownRows({ cpu: 1, memory: 2, disk: 3, thermal: 4, gpu: 5, total: 15 });
    expect(rows.map(row => `${row.key}:${row.deduction}`)).toEqual([
      "cpu:1",
      "memory:2",
      "disk:3",
      "thermal:4",
      "gpu:5",
    ]);
    expect(healthTierKey("Excellent")).toBe("excellent");
    expect(healthTierKey("")).toBe("good");
    expect(
      healthDegradedLabels({
        score: 90,
        tier: "Good",
        reasons: [],
        degraded_inputs: ["cpu_usage", "custom_input"],
        breakdown: { cpu: 0, memory: 0, disk: 0, thermal: 0, gpu: 0, total: 0 },
      }),
    ).toEqual(["CPU usage not measured", "custom input"]);
  });

  test("CPU and GPU availability reflect honest degradation", () => {
    const cpu = { status: "available", usage_available: true, diagnostic: "" } as CPUStats;
    expect(cpuUsageAvailable(cpu)).toBe(true);
    expect(cpuUsageAvailable({ ...cpu, usage_available: false })).toBe(false);
    expect(cpuUsageAvailable({ ...cpu, status: "unavailable" })).toBe(false);

    const gpu = { status: "available", utilization_percent: 12.5, diagnostic: "" } as GPUStats;
    expect(gpuAvailable(gpu)).toBe(true);
    expect(gpuAvailable({ ...gpu, utilization_percent: null })).toBe(false);
    expect(gpuAvailable({ ...gpu, status: "unavailable" })).toBe(false);
    expect(gpuDegradedText({ ...gpu, diagnostic: "No GPU counters" })).toBe("No GPU counters");
    expect(gpuDegradedText({ ...gpu, diagnostic: "" })).toContain("GPU utilization");
  });
});

describe("processes, bluetooth and media", () => {
  const procs: ProcessInfo[] = [
    { pid: 1, name: "Xcode", memory_bytes: 4 * 1024 * 1024, cpu_percent: 18.4 },
    { pid: 2, name: "Safari", memory_bytes: 2 * 1024 * 1024, cpu_percent: 6.2 },
  ];

  test("sortedProcesses and topProcessesCompact", () => {
    const stats = {
      by_cpu: [procs[1], procs[0]],
      by_memory: procs,
      limit: 2,
      status: "available" as const,
      diagnostic: "",
    };
    expect(sortedProcesses(stats, "memory").map(p => p.name)).toEqual(["Xcode", "Safari"]);
    expect(sortedProcesses(stats, "cpu").map(p => p.name)).toEqual(["Safari", "Xcode"]);
    expect(topProcessesCompact(stats, 1).map(p => p.name)).toEqual(["Xcode"]);
    expect(sortedProcesses({ ...stats, status: "unavailable" }, "memory")).toEqual([]);
    expect(processMemoryText(procs[0])).toBe("4 MB");
    expect(processCpuText(procs[0])).toBe("18.4%");
  });

  test("bluetoothBatteryLabel prefers component batteries then percent", () => {
    const base: BluetoothDevice = {
      name: "AirPods",
      address: "AA",
      kind: "AirPods",
      connected: true,
      battery_percent: 55,
      left_battery_percent: 78,
      right_battery_percent: 74,
      case_battery_percent: 65,
    };
    expect(bluetoothBatteryLabel(base)).toBe("L 78% · R 74% · Case 65%");
    expect(bluetoothBatteryLabel({ ...base, left_battery_percent: null, right_battery_percent: null, case_battery_percent: null })).toBe("55%");
    expect(bluetoothBatteryLabel({ ...base, battery_percent: null, left_battery_percent: null, right_battery_percent: null, case_battery_percent: null })).toBe("—");
  });

  test("mediaIndicator reports unknown, in use, and off honestly", () => {
    expect(mediaIndicator(null, [])).toEqual({ key: "unknown", label: "Unknown", detail: "Not reported by this host" });
    expect(mediaIndicator(true, ["Zoom"])).toEqual({ key: "in-use", label: "In use", detail: "Zoom" });
    expect(mediaIndicator(true, [])).toEqual({ key: "in-use", label: "In use", detail: "Active client" });
    expect(mediaIndicator(false, [])).toEqual({ key: "off", label: "Off", detail: "No active client" });
  });
});

describe("Keep Awake formatting", () => {
  const status: Status = {
    active: true,
    prevent_display: false,
    remaining: 0,
    platform: "darwin",
    supported: true,
    backend: "caffeinate",
  };

  test("remaining label handles indefinite, timer and expiry", () => {
    expect(awakeRemainingLabel(null, Date.now())).toBe("Off");
    expect(awakeRemainingLabel(status, Date.now())).toBe("Indefinite");
    expect(awakeIsIndefinite(status)).toBe(true);
    const now = Date.now();
    const expires = new Date(now + 90_000).toISOString();
    expect(awakeRemainingLabel({ ...status, expires_at: expires }, now)).toBe("1:30");
    expect(awakeRemainingLabel({ ...status, expires_at: new Date(now - 1000).toISOString() }, now)).toBe("Expiring…");
    expect(awakeRemainingLabel({ ...status, remaining: 125 * 1e9 }, now)).toBe("2:05");
    expect(awakeIsIndefinite({ ...status, remaining: 10 * 1e9 })).toBe(false);
    expect(awakeBackendLabel(status)).toBe("darwin · caffeinate");
    expect(awakeBackendLabel(null)).toBe("—");
  });
});

describe("risk, status, and plan view-models", () => {
  test("risk and status labels and tones", () => {
    expect(riskLabel("SAFE")).toBe("safe");
    expect(riskLabel("")).toBe("unknown");
    expect(riskTone("safe")).toBe("good");
    expect(riskTone("caution")).toBe("warn");
    expect(riskTone("destructive")).toBe("bad");
    expect(riskTone("other")).toBe("neutral");
    expect(statusTone("ok")).toBe("good");
    expect(statusTone("dry_run")).toBe("warn");
    expect(statusTone("failed")).toBe("bad");
    expect(statusTone("other")).toBe("neutral");
    expect(statusLabel("dry_run")).toBe("Dry run");
    expect(statusLabel("ok")).toBe("OK");
    expect(statusLabel("")).toBe("Unknown");
    expect(deletionModeLabel("permanent")).toBe("Permanent");
    expect(deletionModeLabel("trash")).toBe("Trash");
    expect(deletionModeDetail("permanent")).toContain("cannot be undone");
    expect(deletionModeDetail("trash")).toContain("recoverable");
  });

  test("plan decisions, deletion mode and risk confirmation", () => {
    expect(planDecisionLabel(planEntry({ decision: "allowed" }))).toBe("Allowed");
    expect(planDecisionLabel(planEntry({ decision: "confirm" }))).toBe("Needs confirmation");
    expect(planDecisionLabel(planEntry({ decision: "blocked" }))).toBe("Blocked");
    expect(planDeletionMode(plan([planEntry({ deletionMode: "permanent" })]))).toBe("permanent");
    expect(planDeletionMode(plan([]))).toBe("trash");

    const selectable = item({ id: "a" });
    const risky = planEntry({
      entryId: "xcode-archives",
      entryName: "Xcode Archives",
      risk: "destructive",
      requiresConfirmation: true,
      allowed: true,
      items: [{ item: selectable, selected: true, blocked: false, forced: false, executable: true }],
    });
    const blocked = planEntry({
      entryId: "ios-backups",
      risk: "destructive",
      requiresConfirmation: true,
      allowed: false,
      blockedReason: "policy disallows destructive entries",
      items: [{ item: selectable, selected: true, blocked: true, forced: false, executable: false }],
    });
    const confirmPlan = plan([risky, blocked]);
    expect(planRiskEntries(confirmPlan).map(entry => entry.entryId)).toEqual(["xcode-archives"]);
    expect(planNeedsRiskConfirmation(confirmPlan)).toBe(true);
    expect(planNeedsRiskConfirmation(plan([planEntry({ risk: "safe" })]))).toBe(false);
  });
});

describe("cleanup view-model helpers", () => {
  test("filters entries by category and search across items", () => {
    const entries = [
      scanEntry({
        entryId: "npm-cache",
        entryName: "npm cache",
        category: "package-managers",
        totalBytes: 800,
        items: [item({ title: "Content cache", target: "~/.npm/_cacache" })],
      }),
      scanEntry({
        entryId: "xcode-derived-data",
        entryName: "Xcode DerivedData",
        category: "xcode",
        status: "skipped",
        totalBytes: 300,
        items: [],
      }),
    ];
    expect(cleanupEntriesOf(null)).toEqual([]);
    expect(cleanupEntriesOf({ scanId: "s", os: "darwin", totalItems: 0, totalBytes: 0, startedAt: "", finishedAt: "", entries }).length).toBe(2);
    expect(cleanupCategories(entries)).toEqual(["package-managers", "xcode"]);
    expect(filterCleanupEntries(entries, "xcode", "").map(e => e.entryId)).toEqual(["xcode-derived-data"]);
    expect(filterCleanupEntries(entries, "all", "cacache").map(e => e.entryId)).toEqual(["npm-cache"]);
    expect(filterCleanupEntries(entries, "all", "missing")).toEqual([]);
    expect(cleanupSelectableEntryIds(entries)).toEqual(["npm-cache"]);
    expect(cleanupSelectionBytes(entries, new Set(["npm-cache"]))).toBe(800);
  });

  test("FDA badges follow registry flags and diagnostics", () => {
    expect(diagnosticIsFdaOrDegraded({ level: "info", code: "", message: "ok" })).toBe(false);
    expect(diagnosticIsFdaOrDegraded({ level: "warning", code: "x", message: "y" })).toBe(true);
    expect(diagnosticIsFdaOrDegraded({ level: "info", code: "fda_required", message: "Full Disk Access needed" })).toBe(true);
    expect(scanEntryNeedsFda(scanEntry({ diagnostics: [{ level: "info", code: "fda", message: "permission" }] }))).toBe(true);
    expect(scanEntryNeedsFda(scanEntry(), registryEntry({ requiresFda: true }))).toBe(true);
    expect(scanEntryNeedsFda(scanEntry(), registryEntry())).toBe(false);
  });
});

describe("upgrades, registry and history view-models", () => {
  test("upgrade groups and version transitions", () => {
    expect(upgradeGroupFor({ id: "brew-formulae" })).toBe("homebrew");
    expect(upgradeGroupFor({ id: "x", tags: ["homebrew"] })).toBe("homebrew");
    expect(upgradeGroupFor({ id: "mas-apps", category: "app-updates" })).toBe("apps");
    expect(upgradeGroupFor({ id: "sparkle", primitiveType: "app.bundle" })).toBe("apps");
    expect(upgradeGroupFor({ id: "bun-cli", category: "toolchains" })).toBe("cli");
    expect(upgradeGroupLabel("cli")).toBe("CLI / Tools");
    expect(upgradeGroupLabel("homebrew")).toBe("Homebrew");
    expect(versionTransition(item({ currentVersion: "2.47.1", latestVersion: "2.48.1" }))).toBe("2.47.1 → 2.48.1");
    expect(versionTransition(item())).toBe("— → —");
  });

  test("registry filters combine kind, category, primitive, risk and search", () => {
    const entries = [
      registryEntry(),
      registryEntry({
        id: "brew-formulae",
        name: "Homebrew formulae",
        kind: "upgrade",
        category: "package-managers",
        risk: "caution",
        tags: ["homebrew"],
        primitive: { type: "cmd", summary: "brew upgrade", spec: {} },
      }),
      registryEntry({
        id: "custom-script",
        name: "Custom script",
        source: "custom",
        risk: "destructive",
        category: "dev-tools",
        primitive: { type: "cmd", summary: "run", spec: {} },
      }),
    ];
    const base = { kind: "all", category: "all", primitive: "all", risk: "all", search: "" } as const;
    expect(filterRegistryEntries(entries, { ...base })).toHaveLength(3);
    expect(filterRegistryEntries(entries, { ...base, kind: "upgrade" }).map(e => e.id)).toEqual(["brew-formulae"]);
    expect(filterRegistryEntries(entries, { ...base, category: "dev-tools" }).map(e => e.id)).toEqual(["custom-script"]);
    expect(filterRegistryEntries(entries, { ...base, primitive: "cmd" }).map(e => e.id)).toEqual(["brew-formulae", "custom-script"]);
    expect(filterRegistryEntries(entries, { ...base, risk: "destructive" }).map(e => e.id)).toEqual(["custom-script"]);
    expect(filterRegistryEntries(entries, { ...base, search: "HOMEbrew" }).map(e => e.id)).toEqual(["brew-formulae"]);
  });

  test("audit history filters by kind, status, dry run and search", () => {
    const records = [
      auditRecord({ id: 1 }),
      auditRecord({ id: 2, kind: "upgrade", action: "upgrade", status: "failed", error: "network timeout", target: "git" }),
      auditRecord({ id: 3, status: "dry_run", dry_run: true }),
      auditRecord({ id: 4, status: "blocked", error: "policy disallows destructive entries" }),
    ];
    const base = { kind: "all", status: "all", search: "" } as const;
    expect(filterAuditRecords(records, { ...base })).toHaveLength(4);
    expect(filterAuditRecords(records, { ...base, kind: "upgrade" }).map(r => r.id)).toEqual([2]);
    expect(filterAuditRecords(records, { ...base, status: "failed" }).map(r => r.id)).toEqual([2]);
    expect(filterAuditRecords(records, { ...base, status: "dry_run" }).map(r => r.id)).toEqual([3]);
    expect(filterAuditRecords(records, { ...base, search: "TIMEOUT" }).map(r => r.id)).toEqual([2]);
    expect(auditRecordMatches(records[0], { ...base, search: "cacache" })).toBe(true);
    expect(auditRecordMatches(records[0], { ...base, search: "absent" })).toBe(false);
  });

  test("latestActivityTimestamp picks the newest valid timestamp", () => {
    const summary: AuditSummary = {
      cleaned_bytes: 0,
      upgraded_count: 0,
      cleaned_runs: 0,
      last_cleanup_at: "0001-01-01T00:00:00Z",
      last_upgrade_at: "0001-01-01T00:00:00Z",
    };
    expect(latestActivityTimestamp(summary)).toBe("");
    expect(latestActivityTimestamp({ ...summary, last_upgrade_at: "2026-01-01T00:00:00Z" })).toBe("2026-01-01T00:00:00Z");
    expect(
      latestActivityTimestamp({
        ...summary,
        last_cleanup_at: "2026-01-02T00:00:00Z",
        last_upgrade_at: "2026-01-01T00:00:00Z",
      }),
    ).toBe("2026-01-02T00:00:00Z");
    expect(
      latestActivityTimestamp({
        ...summary,
        last_cleanup_at: "2026-01-01T00:00:00Z",
        last_upgrade_at: "2026-01-02T00:00:00Z",
      }),
    ).toBe("2026-01-02T00:00:00Z");
  });
});

describe("safety config helpers", () => {
  const safety: SafetyConfigDTO = {
    trashFirst: true,
    extraProtectedPaths: ["~/Projects", "/Volumes/Archive"],
    allowDestructive: false,
    maxConcurrency: 4,
  };

  test("clone and compares safety configs by value", () => {
    const copy = cloneSafety(safety);
    expect(copy).toEqual(safety);
    expect(copy.extraProtectedPaths).not.toBe(safety.extraProtectedPaths);
    expect(configSafetyEquals(safety, copy)).toBe(true);
    expect(configSafetyEquals(safety, { ...copy, trashFirst: false })).toBe(false);
    expect(configSafetyEquals(safety, { ...copy, extraProtectedPaths: ["/Volumes/Archive", "~/Projects"] })).toBe(false);
  });

  test("encodeSafetyConfig renders YAML and TOML", () => {
    const yaml = encodeSafetyConfig(safety, "yaml");
    expect(yaml).toContain("version: 1");
    expect(yaml).toContain("trash_first: true");
    expect(yaml).toContain('    - "~/Projects"');
    expect(yaml).toContain("allow_destructive: false");
    expect(yaml).toContain("max_concurrency: 4");
    const toml = encodeSafetyConfig(safety, "toml");
    expect(toml).toContain("[safety]");
    expect(toml).toContain('extra_protected_paths = ["~/Projects", "/Volumes/Archive"]');
    expect(toml).toContain("trash_first = true");
    expect(encodeSafetyConfig({ ...safety, extraProtectedPaths: [] }, "yaml")).toContain("extra_protected_paths: []");
  });
});
