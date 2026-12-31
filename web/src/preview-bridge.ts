// Stateful development preview of the DDUP bridge. Whenever window.mygo is
// unavailable (plain browser, `bun run dev`, unit tests) the UI calls this
// module instead, exercising the same Scan -> Plan -> Execute flow with
// realistic macOS data and honest degraded capabilities.

import type {
  AuditRecord,
  AuditSummary,
  BluetoothStats,
  ConfigViewDTO,
  CPUStats,
  DiagnosticDTO,
  DiskStats,
  ExecuteEntryDTO,
  ExecuteReportDTO,
  ExecuteRequestDTO,
  GPUStats,
  HealthScore,
  HistoryQueryDTO,
  HistoryResponseDTO,
  HostInfo,
  ItemDTO,
  ItemResultDTO,
  MaintenanceStats,
  MediaStatus,
  MemoryStats,
  NetworkStats,
  PlanDTO,
  PlanEntryDTO,
  PlanItemDTO,
  PlanRequestDTO,
  PlanSummaryDTO,
  ProcessInfo,
  ProgressEventDTO,
  LockCurrentAppsRequestDTO,
  RegistryCountsDTO,
  RegistryEntryDTO,
  RegistryViewDTO,
  RunningAppDTO,
  RunningAppsSnapshotDTO,
  RunningAppsSummaryDTO,
  AppLockDTO,
  SafetyConfigDTO,
  SaveConfigRequestDTO,
  SaveConfigResultDTO,
  ScanEntryDTO,
  ScanReportDTO,
  ScanRequestDTO,
  SetAppLockRequestDTO,
  SetAwakeRequestDTO,
  Snapshot,
  Status,
  SweepAppsRequestDTO,
  SweepReportDTO,
  SweepResultDTO,
  SweepSkippedDTO,
  TelemetryEventDTO,
  ThermalStats,
  ToggleAwakeRequestDTO,
} from "./types";
import {
  DEFAULT_CONFIG_YAML,
  DEFAULT_SAFETY,
  encodePreviewConfig,
  parsePreviewConfig,
  validateExtraProtectedPath,
  type PreviewConfigFormat,
  type PreviewOverride,
} from "./preview-config";

const GIB = 1024 ** 3;
const MIB = 1024 ** 2;
const PREVIEW_HOME = "/Users/preview";
const CONFIG_YAML_PATH = `${PREVIEW_HOME}/.config/ddup/config.yaml`;
const CONFIG_TOML_PATH = `${PREVIEW_HOME}/.config/ddup/config.toml`;
const ZERO_TIME = "0001-01-01T00:00:00Z";

const DAY_MS = 24 * 60 * 60 * 1000;

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

function round1(value: number): number {
  return Math.round(value * 10) / 10;
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value));
}

function nowIso(): string {
  return new Date().toISOString();
}

function isOkStatus(status: string): boolean {
  switch (status.toLowerCase()) {
    case "ok":
    case "success":
    case "succeeded":
    case "completed":
      return true;
    default:
      return false;
  }
}

// ---- Preview event bus -----------------------------------------------------

type Listener<T> = (payload: T) => void;

const progressListeners = new Set<Listener<ProgressEventDTO>>();
const telemetryListeners = new Set<Listener<TelemetryEventDTO>>();
const awakeListeners = new Set<Listener<Status>>();
const navigateListeners = new Set<Listener<string>>();
const runningAppsListeners = new Set<Listener<RunningAppsSnapshotDTO>>();

function emitProgress(event: ProgressEventDTO): void {
  for (const listener of [...progressListeners]) listener(clone(event));
}

function emitTelemetry(event: TelemetryEventDTO): void {
  for (const listener of [...telemetryListeners]) listener(clone(event));
}

function emitAwake(status: Status): void {
  for (const listener of [...awakeListeners]) listener(clone(status));
}

function emitNavigate(view: string): void {
  for (const listener of [...navigateListeners]) listener(view);
}

function emitRunningApps(snapshot: RunningAppsSnapshotDTO): void {
  for (const listener of [...runningAppsListeners]) listener(clone(snapshot));
}

export function onProgress(listener: Listener<ProgressEventDTO>): () => void {
  progressListeners.add(listener);
  return () => {
    progressListeners.delete(listener);
  };
}

export function onTelemetry(listener: Listener<TelemetryEventDTO>): () => void {
  telemetryListeners.add(listener);
  return () => {
    telemetryListeners.delete(listener);
  };
}

export function onAwake(listener: Listener<Status>): () => void {
  awakeListeners.add(listener);
  return () => {
    awakeListeners.delete(listener);
  };
}

export function onNavigate(listener: Listener<string>): () => void {
  navigateListeners.add(listener);
  return () => {
    navigateListeners.delete(listener);
  };
}

export function onRunningApps(listener: Listener<RunningAppsSnapshotDTO>): () => void {
  runningAppsListeners.add(listener);
  return () => {
    runningAppsListeners.delete(listener);
  };
}

// ---- Registry data ---------------------------------------------------------

function makeEntry(input: {
  id: string;
  name: string;
  description: string;
  kind: "cleanup" | "upgrade";
  category: string;
  risk: "safe" | "caution" | "destructive";
  tags: string[];
  notes: string;
  primitive: RegistryEntryDTO["primitive"];
  requiresFda?: boolean;
  platforms?: string[];
  enabledByDefault?: boolean;
  detect?: Partial<RegistryEntryDTO["detect"]>;
}): RegistryEntryDTO {
  return {
    id: input.id,
    name: input.name,
    description: input.description,
    kind: input.kind,
    category: input.category,
    risk: input.risk,
    enabled: input.enabledByDefault ?? true,
    enabledByDefault: input.enabledByDefault ?? true,
    platforms: input.platforms ?? ["darwin"],
    tags: [...input.tags],
    requiresFda: input.requiresFda ?? false,
    notes: input.notes,
    detect: {
      binaries: [...(input.detect?.binaries ?? [])],
      paths: [...(input.detect?.paths ?? [])],
      bundles: [...(input.detect?.bundles ?? [])],
      env: [...(input.detect?.env ?? [])],
    },
    primitive: {
      type: input.primitive.type,
      summary: input.primitive.summary,
      spec: clone(input.primitive.spec),
    },
    source: "builtin",
    overridden: false,
  };
}

function createBaseRegistry(): RegistryEntryDTO[] {
  const entries: RegistryEntryDTO[] = [
    makeEntry({
      id: "homebrew-cache",
      name: "Homebrew Cache",
      description: "Trash downloaded Homebrew bottles and formula caches.",
      kind: "cleanup",
      category: "package-managers",
      risk: "safe",
      tags: ["brew", "cache"],
      notes: "Downloaded bottles are re-fetched on demand.",
      detect: { binaries: ["brew"] },
      primitive: {
        type: "fs",
        summary: "Trash ~/Library/Caches/Homebrew",
        spec: { paths: ["~/Library/Caches/Homebrew"], action: "trash" },
      },
    }),
    makeEntry({
      id: "xcode-derived-data",
      name: "Xcode Derived Data",
      description: "Trash Xcode build products and indexes in DerivedData.",
      kind: "cleanup",
      category: "xcode",
      risk: "safe",
      tags: ["xcode", "build", "cache"],
      notes: "Xcode recreates DerivedData on the next build.",
      detect: { binaries: ["xcodebuild"], paths: ["~/Library/Developer/Xcode/DerivedData"] },
      primitive: {
        type: "fs",
        summary: "Trash ~/Library/Developer/Xcode/DerivedData",
        spec: { paths: ["~/Library/Developer/Xcode/DerivedData"], action: "trash" },
      },
    }),
    makeEntry({
      id: "npm-cache",
      name: "npm Cache",
      description: "Trash npm's content-addressable cache.",
      kind: "cleanup",
      category: "package-managers",
      risk: "safe",
      tags: ["npm", "cache"],
      notes: "Packages are re-downloaded on demand.",
      detect: { binaries: ["npm"] },
      primitive: {
        type: "fs",
        summary: "Trash ~/.npm/_cacache",
        spec: { paths: ["~/.npm/_cacache"], action: "trash" },
      },
    }),
    makeEntry({
      id: "bun-cache",
      name: "Bun Package Cache",
      description: "Trash Bun's global package install cache.",
      kind: "cleanup",
      category: "package-managers",
      risk: "safe",
      tags: ["bun", "cache"],
      notes: "Cached packages are re-fetched on demand.",
      detect: { binaries: ["bun"] },
      primitive: {
        type: "fs",
        summary: "Trash ~/.bun/install/cache",
        spec: { paths: ["~/.bun/install/cache"], action: "trash" },
      },
    }),
    makeEntry({
      id: "go-build-cache",
      name: "Go Build Cache",
      description: "Trash the Go compiler and test build cache.",
      kind: "cleanup",
      category: "dev-caches",
      risk: "safe",
      tags: ["go", "cache", "build"],
      notes: "The Go toolchain rebuilds cache entries on demand.",
      detect: { binaries: ["go"] },
      primitive: {
        type: "fs",
        summary: "Trash ~/Library/Caches/go-build",
        spec: { paths: ["~/Library/Caches/go-build"], action: "trash" },
      },
    }),
    makeEntry({
      id: "go-mod-cache",
      name: "Go Module Download Cache",
      description: "Trash downloaded Go module archives in the module cache.",
      kind: "cleanup",
      category: "dev-caches",
      risk: "safe",
      tags: ["go", "modules", "cache"],
      notes: "Modules are re-downloaded when next needed.",
      detect: { binaries: ["go"] },
      primitive: {
        type: "fs",
        summary: "Trash ~/go/pkg/mod/cache",
        spec: { paths: ["~/go/pkg/mod/cache"], action: "trash" },
      },
    }),
    makeEntry({
      id: "stale-git-worktrees",
      name: "Stale Git Worktrees",
      description: "Remove stale Git worktrees older than fourteen days and prune metadata.",
      kind: "cleanup",
      category: "dev-tools",
      risk: "caution",
      tags: ["git", "worktree", "dev"],
      notes: "Force is disabled; worktrees with uncommitted changes stay blocked.",
      detect: { binaries: ["git"] },
      primitive: {
        type: "git.worktree",
        summary: "Remove stale worktrees under ~/workspaces and prune metadata",
        spec: {
          paths: ["~/workspaces", "~/code"],
          command: "remove-and-prune",
          olderThanDays: 14,
          force: false,
        },
      },
    }),
    makeEntry({
      id: "macos-system-crash-reports",
      name: "macOS System Crash Reports",
      description: "Trash system-wide crash reports older than fourteen days in /Library/Logs/DiagnosticReports.",
      kind: "cleanup",
      category: "logs",
      risk: "caution",
      tags: ["macos", "logs", "crash-reports", "system"],
      requiresFda: true,
      notes: "Reading /Library/Logs/DiagnosticReports requires Full Disk Access.",
      detect: { paths: ["/Library/Logs/DiagnosticReports"] },
      primitive: {
        type: "fs",
        summary: "Trash /Library/Logs/DiagnosticReports older than 14 days",
        spec: { paths: ["/Library/Logs/DiagnosticReports"], action: "trash", minAgeDays: 14 },
      },
    }),
    makeEntry({
      id: "xcode-archives",
      name: "Xcode Archives",
      description: "Permanently remove archived Xcode builds when disk space is tight.",
      kind: "cleanup",
      category: "ios-devices",
      risk: "destructive",
      tags: ["xcode", "archives", "ios"],
      notes: "Archives hold dSYMs and release builds that App Store Connect no longer needs locally.",
      detect: { binaries: ["xcodebuild"], paths: ["~/Library/Developer/Xcode/Archives"] },
      primitive: {
        type: "fs",
        summary: "Trash ~/Library/Developer/Xcode/Archives",
        spec: { paths: ["~/Library/Developer/Xcode/Archives"], action: "trash" },
      },
    }),
    makeEntry({
      id: "ios-mobilesync-backups",
      name: "iOS Device Backups",
      description: "Permanently remove local iPhone and iPad backups stored by Finder.",
      kind: "cleanup",
      category: "ios-devices",
      risk: "destructive",
      tags: ["ios", "backup", "devices"],
      requiresFda: true,
      notes: "Local device backups cannot be recovered after permanent removal.",
      detect: { paths: ["~/Library/Application Support/MobileSync/Backup"] },
      primitive: {
        type: "fs",
        summary: "Trash ~/Library/Application Support/MobileSync/Backup",
        spec: { paths: ["~/Library/Application Support/MobileSync/Backup"], action: "trash" },
      },
    }),
    makeEntry({
      id: "brew-formulae",
      name: "Homebrew Formulae",
      description: "Upgrade outdated Homebrew formulae.",
      kind: "upgrade",
      category: "package-managers",
      risk: "caution",
      tags: ["brew", "formulae", "homebrew", "upgrade"],
      platforms: ["darwin", "linux"],
      notes: "Uses brew outdated for read-only discovery and upgrades one formula at a time.",
      detect: { binaries: ["brew"] },
      primitive: {
        type: "cmd",
        summary: "brew outdated --formula → brew upgrade --formula <name>",
        spec: {
          probe: {
            command: "brew",
            args: ["outdated", "--formula", "--json=v2"],
            timeoutSeconds: 120,
            parser: "json",
            jsonPath: "formulas",
            nameField: "name",
            currentField: "installed_versions",
            latestField: "current_version",
          },
          run: { command: "brew", args: ["upgrade", "--formula", "{{name}}"], timeoutSeconds: 3600, perItem: true },
        },
      },
    }),
    makeEntry({
      id: "brew-casks",
      name: "Homebrew Casks",
      description: "Upgrade outdated Homebrew casks.",
      kind: "upgrade",
      category: "package-managers",
      risk: "caution",
      tags: ["brew", "casks", "homebrew", "upgrade"],
      notes: "Uses brew outdated --cask for read-only discovery and upgrades one cask at a time.",
      detect: { binaries: ["brew"] },
      primitive: {
        type: "cmd",
        summary: "brew outdated --cask → brew upgrade --cask <name>",
        spec: {
          probe: {
            command: "brew",
            args: ["outdated", "--cask", "--json=v2"],
            timeoutSeconds: 120,
            parser: "json",
            jsonPath: "casks",
            nameField: "name",
            currentField: "installed_versions",
            latestField: "current_version",
          },
          run: { command: "brew", args: ["upgrade", "--cask", "{{name}}"], timeoutSeconds: 3600, perItem: true },
        },
      },
    }),
    makeEntry({
      id: "mas-apps",
      name: "Mac App Store Apps",
      description: "Upgrade outdated Mac App Store applications.",
      kind: "upgrade",
      category: "app-updates",
      risk: "caution",
      tags: ["mas", "app-store", "apps", "upgrade"],
      notes: 'Requires the mas CLI; parses "mas outdated" output with a regular expression.',
      detect: { binaries: ["mas"] },
      primitive: {
        type: "cmd",
        summary: "mas outdated → mas upgrade <name>",
        spec: {
          probe: { command: "mas", args: ["outdated"], timeoutSeconds: 120, parser: "regex" },
          run: { command: "mas", args: ["upgrade", "{{name}}"], timeoutSeconds: 1800, perItem: true },
        },
      },
    }),
    makeEntry({
      id: "macos-sparkle-apps",
      name: "macOS Sparkle Apps",
      description: "Check Sparkle appcasts and upgrade installed macOS apps in place.",
      kind: "upgrade",
      category: "app-updates",
      risk: "caution",
      tags: ["apps", "sparkle", "app-bundle", "upgrade"],
      notes: "Reads each app's Info.plist feed URL and launches the in-app updater.",
      detect: { bundles: ["/Applications/Obsidian.app", "/Applications/Rectangle.app"] },
      primitive: {
        type: "app.bundle",
        summary: "Check Sparkle appcasts for /Applications apps",
        spec: {
          scanPaths: ["/Applications"],
          bundleIds: ["md.obsidian", "com.knollsoft.Rectangle"],
          caches: [],
        },
      },
    }),
    makeEntry({
      id: "bun-cli",
      name: "Bun CLI",
      description: "Upgrade the Bun JavaScript runtime and package manager.",
      kind: "upgrade",
      category: "toolchains",
      risk: "caution",
      tags: ["bun", "cli", "toolchains", "tools"],
      notes: "Runs bun upgrade and reports the installed version.",
      detect: { binaries: ["bun"] },
      primitive: {
        type: "cmd",
        summary: "bun upgrade",
        spec: {
          probe: { command: "bun", args: ["--version"], timeoutSeconds: 30, parser: "version" },
          run: { command: "bun", args: ["upgrade"], timeoutSeconds: 600 },
        },
      },
    }),
    makeEntry({
      id: "npm-global",
      name: "npm Global Packages",
      description: "Upgrade globally installed npm packages.",
      kind: "upgrade",
      category: "package-managers",
      risk: "caution",
      tags: ["npm", "node", "cli", "tools", "upgrade"],
      notes: "Uses npm outdated -g for read-only discovery and installs one package at a time.",
      detect: { binaries: ["npm"] },
      primitive: {
        type: "cmd",
        summary: "npm outdated -g → npm install -g <name>@latest",
        spec: {
          probe: { command: "npm", args: ["outdated", "-g", "--json"], timeoutSeconds: 120, parser: "json" },
          run: { command: "npm", args: ["install", "-g", "{{name}}@latest"], timeoutSeconds: 1800, perItem: true },
        },
      },
    }),
    makeEntry({
      id: "claude-cli",
      name: "Claude Code CLI",
      description: "Upgrade the Claude Code command line tool.",
      kind: "upgrade",
      category: "toolchains",
      risk: "caution",
      tags: ["claude", "cli", "tools", "upgrade"],
      notes: "Runs claude update and verifies the reported version.",
      detect: { binaries: ["claude"] },
      primitive: {
        type: "cmd",
        summary: "claude update",
        spec: {
          probe: { command: "claude", args: ["--version"], timeoutSeconds: 30, parser: "version" },
          run: { command: "claude", args: ["update"], timeoutSeconds: 600 },
        },
      },
    }),
    makeEntry({
      id: "rustup-toolchain",
      name: "Rustup Toolchains",
      description: "Update installed Rust toolchains via rustup.",
      kind: "upgrade",
      category: "toolchains",
      risk: "caution",
      tags: ["rust", "toolchains", "cli", "upgrade"],
      notes: "Runs rustup update for all installed toolchains.",
      detect: { binaries: ["rustup"] },
      primitive: {
        type: "cmd",
        summary: "rustup check → rustup update",
        spec: {
          probe: { command: "rustup", args: ["check-update"], timeoutSeconds: 120, parser: "regex" },
          run: { command: "rustup", args: ["update"], timeoutSeconds: 1800 },
        },
      },
    }),
    makeEntry({
      id: "mise-tools",
      name: "mise Tools",
      description: "Upgrade outdated language runtimes managed by mise.",
      kind: "upgrade",
      category: "toolchains",
      risk: "caution",
      tags: ["mise", "tools", "toolchains", "upgrade"],
      notes: "Uses mise outdated for discovery and upgrades one tool at a time.",
      detect: { binaries: ["mise"] },
      primitive: {
        type: "cmd",
        summary: "mise outdated → mise upgrade <name>",
        spec: {
          probe: { command: "mise", args: ["outdated", "--json"], timeoutSeconds: 120, parser: "json" },
          run: { command: "mise", args: ["upgrade", "{{name}}"], timeoutSeconds: 1800, perItem: true },
        },
      },
    }),
  ];
  return entries.sort((a, b) => a.id.localeCompare(b.id));
}

const BASE_REGISTRY: RegistryEntryDTO[] = createBaseRegistry();
const BUILTIN_RISKS: Record<string, string> = Object.fromEntries(BASE_REGISTRY.map(entry => [entry.id, entry.risk]));

// ---- Preview state ---------------------------------------------------------

interface PreviewConfigState {
  exists: boolean;
  path: string;
  format: PreviewConfigFormat;
  raw: string;
  safety: SafetyConfigDTO;
  version: number;
  overrides: Record<string, PreviewOverride>;
  customEntries: number;
  error: string;
  conflict: boolean;
}

interface PreviewAwakeState {
  active: boolean;
  preventDisplay: boolean;
  startedAt: number | null;
  expiresAt: number | null;
}

interface PreviewState {
  seq: { scan: number; plan: number; audit: number; run: number };
  scans: Map<string, ScanReportDTO>;
  latestScanId: string;
  plans: Map<string, { plan: PlanDTO; scanId: string }>;
  latestPlanId: string;
  cleanedItems: Set<string>;
  upgradedItems: Set<string>;
  config: PreviewConfigState;
  auditRecords: AuditRecord[];
  awake: PreviewAwakeState;
  monitorTick: number;
  bootTime: number;
  lastOpenedView: string | null;
  runningApps: RunningAppDTO[];
  runningLocks: Map<string, AppLockDTO>;
}

function initialConfigState(): PreviewConfigState {
  return {
    exists: false,
    path: CONFIG_YAML_PATH,
    format: "yaml",
    raw: DEFAULT_CONFIG_YAML,
    safety: clone(DEFAULT_SAFETY),
    version: 1,
    overrides: {},
    customEntries: 0,
    error: "",
    conflict: false,
  };
}

function seedAuditRecords(nowMs: number): AuditRecord[] {
  const at = (daysAgo: number, minutesAgo = 0) => new Date(nowMs - daysAgo * DAY_MS - minutesAgo * 60_000).toISOString();
  const record = (
    id: number,
    entryId: string,
    kind: string,
    action: string,
    risk: string,
    target: string,
    bytes: number,
    status: string,
    dryRun: boolean,
    error: string,
    metadata: Record<string, unknown>,
    createdAt: string,
  ): AuditRecord => ({
    id,
    entry_id: entryId,
    kind,
    action,
    risk,
    target,
    bytes_reclaimed: bytes,
    status,
    dry_run: dryRun,
    error,
    metadata_json: JSON.stringify(metadata),
    created_at: createdAt,
  });
  const run2 = "preview-run-seed-2";
  const rows: AuditRecord[] = [
    record(1, "ios-mobilesync-backups", "cleanup", "", "destructive", "~/Library/Application Support/MobileSync/Backup", 0, "blocked", false,
      "policy disallows destructive entries (safety.allow_destructive is false)", { run_id: "preview-run-seed-1" }, at(9)),
    record(2, "npm-cache", "cleanup", "trash", "safe", "~/.npm/_cacache", 0, "dry_run", true, "",
      { run_id: "preview-run-seed-dry", item_id: "npm-cache:_cacache" }, at(6)),
    record(3, "claude-cli", "upgrade", "upgrade", "caution", "Claude Code", 0, "failed", false,
      "network timeout while downloading 2.1.3", { run_id: "preview-run-seed-up" }, at(4)),
    record(4, "brew-formulae", "upgrade", "upgrade", "caution", "git", 0, "ok", false, "",
      { run_id: "preview-run-seed-up", item_id: "brew-formulae:git", output: "==> Upgrading git\n==> Pouring git-2.48.1.arm64_sequoia.bottle.tar.gz" }, at(2)),
    record(5, "homebrew-cache", "cleanup", "trash", "safe", "~/Library/Caches/Homebrew/downloads", 1_020_000_000, "ok", false, "",
      { run_id: run2, item_id: "homebrew-cache:downloads", trash_path: "~/.Trash/homebrew-cache-Downloaded-bottles-fedc" }, at(0.4, 1)),
    record(6, "xcode-derived-data", "cleanup", "trash", "safe", "~/Library/Developer/Xcode/DerivedData/DDUP-abc123", 1_600_000_000, "ok", false, "",
      { run_id: run2, item_id: "xcode-derived-data:DDUP", trash_path: "~/.Trash/xcode-derived-data-DDUP-abc123-fedc" }, at(0.4)),
  ];
  return rows;
}

function previewRunningApp(
  pid: number,
  name: string,
  bundleId: string,
  lockKey: string,
  rssBytes: number,
  extra: Partial<RunningAppDTO> = {},
): RunningAppDTO {
  return {
    pid,
    name,
    bundleId,
    bundlePath: `/Applications/${name}.app`,
    execPath: `/Applications/${name}.app/Contents/MacOS/${name}`,
    type: "foreground",
    hidden: false,
    inFront: false,
    cpuPercent: 0,
    rssBytes,
    lockKey,
    locked: false,
    protected: false,
    ...extra,
  };
}

function initialRunningApps(): RunningAppDTO[] {
  return [
    previewRunningApp(500, "Finder", "com.apple.finder", "bundle:com.apple.finder", 180 * MIB, {
      bundlePath: "/System/Library/CoreServices/Finder.app",
      execPath: "/System/Library/CoreServices/Finder.app/Contents/MacOS/Finder",
      protected: true,
      protectReason: "system app",
    }),
    previewRunningApp(900, "Terminal", "com.apple.Terminal", "bundle:com.apple.Terminal", 220 * MIB, {
      bundlePath: "/System/Applications/Utilities/Terminal.app",
      execPath: "/System/Applications/Utilities/Terminal.app/Contents/MacOS/Terminal",
      protected: true,
      protectReason: "hosts the current terminal session",
    }),
    previewRunningApp(700, "Safari", "com.apple.Safari", "bundle:com.apple.Safari", 1320 * MIB, {
      bundlePath: "/Applications/Safari.app",
      execPath: "/Applications/Safari.app/Contents/MacOS/Safari",
      inFront: true,
    }),
    previewRunningApp(701, "Preview Notes", "com.preview.notes", "bundle:com.preview.notes", 320 * MIB, {
      bundlePath: "/Applications/Preview Notes.app",
      execPath: "/Applications/Preview Notes.app/Contents/MacOS/Preview Notes",
    }),
    previewRunningApp(702, "Music", "com.apple.Music", "bundle:com.apple.Music", 480 * MIB, {
      bundlePath: "/System/Applications/Music.app",
      execPath: "/System/Applications/Music.app/Contents/MacOS/Music",
      hidden: true,
    }),
    previewRunningApp(703, "Preview Helper", "com.preview.helper", "bundle:com.preview.helper", 60 * MIB, {
      bundlePath: "/Applications/Preview Helper.app",
      execPath: "/Applications/Preview Helper.app/Contents/MacOS/Preview Helper",
      hidden: true,
    }),
    previewRunningApp(704, "Preview Helper", "com.preview.helper", "bundle:com.preview.helper", 90 * MIB, {
      bundlePath: "/Applications/Preview Helper.app",
      execPath: "/Applications/Preview Helper.app/Contents/MacOS/Preview Helper",
    }),
    previewRunningApp(705, "Stuck Utility", "com.preview.stuck", "bundle:com.preview.stuck", 120 * MIB, {
      bundlePath: "/Applications/Stuck Utility.app",
      execPath: "/Applications/Stuck Utility.app/Contents/MacOS/Stuck Utility",
    }),
    previewRunningApp(706, "Kept Notes", "com.preview.kept", "bundle:com.preview.kept", 200 * MIB, {
      bundlePath: "/Applications/Kept Notes.app",
      execPath: "/Applications/Kept Notes.app/Contents/MacOS/Kept Notes",
    }),
  ];
}

function initialRunningLocks(nowMs: number): Map<string, AppLockDTO> {
  const createdAt = new Date(nowMs - 2 * 3600 * 1000).toISOString();
  return new Map<string, AppLockDTO>([
    [
      "bundle:com.preview.kept",
      {
        lockKey: "bundle:com.preview.kept",
        bundleId: "com.preview.kept",
        appName: "Kept Notes",
        bundlePath: "/Applications/Kept Notes.app",
        createdAt,
      },
    ],
    [
      "bundle:com.preview.legacy",
      {
        lockKey: "bundle:com.preview.legacy",
        bundleId: "com.preview.legacy",
        appName: "Legacy Editor",
        bundlePath: "/Applications/Legacy Editor.app",
        createdAt,
      },
    ],
  ]);
}

function createInitialState(): PreviewState {
  const now = Date.now();
  return {
    seq: { scan: 0, plan: 0, audit: 6, run: 0 },
    scans: new Map(),
    latestScanId: "",
    plans: new Map(),
    latestPlanId: "",
    cleanedItems: new Set(),
    upgradedItems: new Set(),
    config: initialConfigState(),
    auditRecords: seedAuditRecords(now),
    awake: { active: false, preventDisplay: false, startedAt: null, expiresAt: null },
    monitorTick: 0,
    bootTime: now - (3 * 24 * 3600 + 5 * 3600 + 42 * 60 + 17) * 1000,
    lastOpenedView: null,
    runningApps: initialRunningApps(),
    runningLocks: initialRunningLocks(now),
  };
}

let state: PreviewState = createInitialState();

export function resetPreviewBridgeState(): void {
  state = createInitialState();
  progressListeners.clear();
  telemetryListeners.clear();
  awakeListeners.clear();
  navigateListeners.clear();
  runningAppsListeners.clear();
}

/** Test helper: simulate (or clear) a single-file config conflict. */
export function previewSimulateConfigConflict(conflict: boolean, message?: string): void {
  state.config.conflict = conflict;
  if (conflict) {
    state.config.error =
      message ||
      `config: multiple config files found in the same directory: [${JSON.stringify(CONFIG_YAML_PATH)} ${JSON.stringify(CONFIG_TOML_PATH)}]`;
  } else {
    state.config.error = "";
  }
}

export function previewLastOpenedView(): string | null {
  return state.lastOpenedView;
}

const GPU_HISTORY_SEED: number[] = [
  18, 21, 26, 30, 29, 33, 38, 41, 37, 32, 28, 25, 23, 26, 31, 36, 40, 44, 39, 33, 29, 26, 24, 27,
];

export function getPreviewGpuHistorySeed(): number[] {
  return [...GPU_HISTORY_SEED];
}

// ---- Effective registry ----------------------------------------------------

function effectiveRegistry(): RegistryEntryDTO[] {
  return BASE_REGISTRY.map(base => {
    const entry = clone(base);
    const override = state.config.overrides[entry.id];
    if (!override) return entry;
    entry.overridden = true;
    if (override.enabled !== undefined) {
      entry.enabled = override.enabled;
      entry.enabledByDefault = override.enabled;
    }
    if (override.risk !== undefined) entry.risk = override.risk as RegistryEntryDTO["risk"];
    if (override.name !== undefined) entry.name = override.name;
    if (override.description !== undefined) entry.description = override.description;
    if (override.category !== undefined) entry.category = override.category;
    if (override.tags !== undefined) entry.tags = [...override.tags];
    if (override.notes !== undefined) entry.notes = override.notes;
    return entry;
  });
}

function registryCounts(entries: RegistryEntryDTO[]): RegistryCountsDTO {
  const counts: RegistryCountsDTO = {
    total: 0,
    enabled: 0,
    disabled: 0,
    cleanup: 0,
    upgrade: 0,
    safe: 0,
    caution: 0,
    destructive: 0,
    builtin: 0,
    custom: 0,
    requiresFda: 0,
  };
  for (const entry of entries) {
    counts.total += 1;
    if (entry.enabledByDefault) counts.enabled += 1;
    else counts.disabled += 1;
    if (entry.kind === "cleanup") counts.cleanup += 1;
    if (entry.kind === "upgrade") counts.upgrade += 1;
    if (entry.risk === "safe") counts.safe += 1;
    if (entry.risk === "caution") counts.caution += 1;
    if (entry.risk === "destructive") counts.destructive += 1;
    if (entry.source === "builtin") counts.builtin += 1;
    else counts.custom += 1;
    if (entry.requiresFda) counts.requiresFda += 1;
  }
  return counts;
}

function registryView(): RegistryViewDTO {
  const entries = effectiveRegistry();
  const categories = [...new Set(entries.map(entry => entry.category).filter(Boolean))].sort((a, b) => a.localeCompare(b));
  return { entries, categories, counts: registryCounts(entries) };
}

// ---- Scan data -------------------------------------------------------------

function cleanupItem(
  id: string,
  title: string,
  target: string,
  bytes: number,
  daysAgo: number,
  reason: string,
  extras: Partial<ItemDTO> = {},
): ItemDTO {
  return {
    id,
    title,
    target,
    kind: "cleanup",
    bytes,
    modTime: new Date(Date.now() - daysAgo * DAY_MS).toISOString(),
    reason,
    blocked: false,
    ...extras,
  };
}

function upgradeItem(
  id: string,
  title: string,
  target: string,
  currentVersion: string,
  latestVersion: string,
  reason: string,
): ItemDTO {
  return {
    id,
    title,
    target,
    kind: "upgrade",
    bytes: 0,
    currentVersion,
    latestVersion,
    modTime: new Date(Date.now() - 2 * DAY_MS).toISOString(),
    reason,
    blocked: false,
  };
}

function cleanupSpec(entryId: string): { items: ItemDTO[]; diagnostics: DiagnosticDTO[] } {
  switch (entryId) {
    case "homebrew-cache":
      return {
        diagnostics: [],
        items: [
          cleanupItem("homebrew-cache:downloads", "Downloaded bottles", "~/Library/Caches/Homebrew/downloads", 1_106_000_000, 2, "Cached bottle no longer needed"),
          cleanupItem("homebrew-cache:api", "API cache", "~/Library/Caches/Homebrew/api", 184_000_000, 0.2, "Formula metadata cache"),
        ],
      };
    case "xcode-derived-data":
      return {
        diagnostics: [],
        items: [
          cleanupItem("xcode-derived-data:DDUP", "DDUP-abc123", "~/Library/Developer/Xcode/DerivedData/DDUP-abc123", 3_800_000_000, 3, "Stale build products"),
          cleanupItem("xcode-derived-data:MyGo", "MyGo-def456", "~/Library/Developer/Xcode/DerivedData/MyGo-def456", 2_600_000_000, 8, "Stale build products"),
          cleanupItem("xcode-derived-data:Index", "Index.noindex", "~/Library/Developer/Xcode/DerivedData/Index.noindex", 640_000_000, 5, "Rebuilt automatically by Xcode"),
        ],
      };
    case "npm-cache":
      return {
        diagnostics: [],
        items: [
          cleanupItem("npm-cache:_cacache", "Content-addressable cache", "~/.npm/_cacache", 720_000_000, 1.5, "Re-downloaded on demand"),
          cleanupItem("npm-cache:logs", "Debug logs", "~/.npm/_logs", 4_200_000, 0.5, "Old npm debug logs"),
        ],
      };
    case "bun-cache":
      return {
        diagnostics: [],
        items: [cleanupItem("bun-cache:packages", "Install cache", "~/.bun/install/cache", 360_000_000, 1, "Re-downloaded on demand")],
      };
    case "go-build-cache":
      return {
        diagnostics: [],
        items: [cleanupItem("go-build-cache:objects", "Build cache objects", "~/Library/Caches/go-build", 1_900_000_000, 2, "Rebuilt by the Go toolchain")],
      };
    case "go-mod-cache":
      return {
        diagnostics: [],
        items: [cleanupItem("go-mod-cache:download", "Module download cache", "~/go/pkg/mod/cache", 640_000_000, 6, "Modules are re-downloaded when needed")],
      };
    case "stale-git-worktrees":
      return {
        diagnostics: [],
        items: [
          cleanupItem("stale-git-worktrees:ddup-fix", "ddup-fix", "~/workspaces/ddup/.worktrees/fix-2266", 2_400_000_000, 12, "Worktree directory no longer exists", {
            metadata: { branch: "fix/2266" },
          }),
          cleanupItem("stale-git-worktrees:old-demo", "old-demo", "~/workspaces/crabbro/.worktrees/old-demo", 860_000_000, 30, "Worktree older than 14 days", {
            metadata: { branch: "demo/old" },
          }),
          cleanupItem("stale-git-worktrees:dirty", "dirty-experiment", "~/workspaces/notes/.worktrees/experiment", 120_000_000, 4, "Worktree target", {
            blocked: true,
            blockReason: "worktree has uncommitted changes",
            metadata: { branch: "experiment" },
          }),
        ],
      };
    case "macos-system-crash-reports":
      return {
        diagnostics: [
          {
            level: "warning",
            code: "fda_required",
            message: "Full Disk Access is required to read /Library/Logs/DiagnosticReports.",
            target: "/Library/Logs/DiagnosticReports",
          },
        ],
        items: [],
      };
    case "xcode-archives":
      return {
        diagnostics: [],
        items: [
          cleanupItem("xcode-archives:DDUP-1.0", "DDUP 1.0 (2026-11-02)", "~/Library/Developer/Xcode/Archives/2026-11-02/DDUP 1.0.xcarchive", 8_400_000_000, 55, "Archived build"),
          cleanupItem("xcode-archives:DDUP-1.1", "DDUP 1.1 (2026-11-28)", "~/Library/Developer/Xcode/Archives/2026-11-28/DDUP 1.1.xcarchive", 7_600_000_000, 29, "Archived build"),
        ],
      };
    case "ios-mobilesync-backups":
      return {
        diagnostics: [],
        items: [
          cleanupItem("ios-mobilesync-backups:iphone", "iPhone 16 Pro", "~/Library/Application Support/MobileSync/Backup/00008130-001A2B3C4D5E6F70", 42_000_000_000, 45, "Device backup older than 30 days"),
        ],
      };
    default:
      return { items: [], diagnostics: [] };
  }
}

function upgradeSpec(entryId: string): { items: ItemDTO[]; diagnostics: DiagnosticDTO[] } {
  switch (entryId) {
    case "brew-formulae":
      return {
        diagnostics: [],
        items: [
          upgradeItem("brew-formulae:git", "git", "git", "2.47.1", "2.48.1", "Outdated formula"),
          upgradeItem("brew-formulae:jq", "jq", "jq", "1.7.1", "1.8.0", "Outdated formula"),
          upgradeItem("brew-formulae:ripgrep", "ripgrep", "ripgrep", "14.1.0", "14.1.1", "Outdated formula"),
        ],
      };
    case "brew-casks":
      return {
        diagnostics: [],
        items: [
          upgradeItem("brew-casks:raycast", "Raycast", "raycast", "1.94.0", "1.95.2", "Outdated cask"),
          upgradeItem("brew-casks:zed", "Zed", "zed", "0.168.2", "0.169.3", "Outdated cask"),
        ],
      };
    case "mas-apps":
      return {
        diagnostics: [],
        items: [
          upgradeItem("mas-apps:things3", "Things 3", "Things 3", "3.20.1", "3.20.2", "App Store update"),
          upgradeItem("mas-apps:keynote", "Keynote", "Keynote", "14.3", "14.4", "App Store update"),
        ],
      };
    case "macos-sparkle-apps":
      return {
        diagnostics: [],
        items: [
          upgradeItem("macos-sparkle-apps:obsidian", "Obsidian", "/Applications/Obsidian.app", "1.7.7", "1.8.4", "Sparkle update"),
          upgradeItem("macos-sparkle-apps:rectangle", "Rectangle", "/Applications/Rectangle.app", "0.82", "0.83", "Sparkle update"),
        ],
      };
    case "bun-cli":
      return { diagnostics: [], items: [upgradeItem("bun-cli:bun", "bun", "bun", "1.4.4", "1.5.0", "CLI release")] };
    case "npm-global":
      return {
        diagnostics: [],
        items: [
          upgradeItem("npm-global:typescript", "typescript", "typescript", "5.6.3", "5.7.2", "Global npm package"),
          upgradeItem("npm-global:eslint", "eslint", "eslint", "9.15.0", "9.17.0", "Global npm package"),
        ],
      };
    case "claude-cli":
      return { diagnostics: [], items: [upgradeItem("claude-cli:claude", "Claude Code", "claude", "2.0.14", "2.1.3", "CLI release")] };
    case "rustup-toolchain":
      return { diagnostics: [], items: [upgradeItem("rustup-toolchain:stable", "rust stable", "rustup", "1.83.0", "1.84.0", "Toolchain update")] };
    case "mise-tools":
      return { diagnostics: [], items: [upgradeItem("mise-tools:node", "node", "node", "22.11.0", "22.12.0", "mise tool update")] };
    default:
      return { items: [], diagnostics: [] };
  }
}

function selectPreviewEntries(req: ScanRequestDTO): RegistryEntryDTO[] {
  const all = effectiveRegistry();
  if (req.kind && req.kind !== "cleanup" && req.kind !== "upgrade") {
    throw new Error(`engine: invalid filter: kind ${JSON.stringify(req.kind)} must be cleanup or upgrade`);
  }
  let wanted: Set<string> | null = null;
  if (req.entryIds && req.entryIds.length > 0) {
    const known = new Set(all.map(entry => entry.id));
    wanted = new Set();
    for (const id of req.entryIds) {
      if (!known.has(id)) throw new Error(`engine: unknown entry: ${JSON.stringify(id)}`);
      if (wanted.has(id)) throw new Error(`engine: invalid filter: duplicate entry id ${JSON.stringify(id)}`);
      wanted.add(id);
    }
  }
  const categories = req.categories && req.categories.length > 0 ? new Set(req.categories) : null;
  const tags = req.tags && req.tags.length > 0 ? new Set(req.tags) : null;
  const selected: RegistryEntryDTO[] = [];
  for (const entry of all) {
    if (wanted) {
      if (!wanted.has(entry.id)) continue;
    }
    if (!entry.enabledByDefault && !req.includeDisabled) {
      if (wanted) throw new Error(`engine: entry disabled: ${JSON.stringify(entry.id)} (set IncludeDisabled to scan it)`);
      continue;
    }
    if (req.kind && entry.kind !== req.kind) continue;
    if (categories && !categories.has(entry.category)) continue;
    if (tags && !entry.tags.some(tag => tags.has(tag))) continue;
    selected.push(entry);
  }
  return selected;
}

function buildScanReport(req: ScanRequestDTO): ScanReportDTO {
  const entries = selectPreviewEntries(req);
  const startedAt = nowIso();
  const cached = Boolean(req.useCache && !req.bypassCache);
  emitProgress({
    phase: "scan",
    kind: req.kind || "",
    completed: 0,
    total: entries.length,
    bytes: 0,
    cached: false,
    message: entries.length > 0 ? `Scanning ${entries.length} ${entries.length === 1 ? "entry" : "entries"}…` : "Nothing to scan",
    timestamp: startedAt,
  });
  const reportEntries: ScanEntryDTO[] = [];
  entries.forEach((entry, index) => {
    const spec = entry.kind === "cleanup" ? cleanupSpec(entry.id) : upgradeSpec(entry.id);
    const items = spec.items.filter(
      item => !state.cleanedItems.has(`${entry.id}:${item.id}`) && !state.upgradedItems.has(`${entry.id}:${item.id}`),
    );
    const totalBytes = items.reduce((sum, item) => sum + item.bytes, 0);
    const scanEntry: ScanEntryDTO = {
      entryId: entry.id,
      entryName: entry.name,
      kind: entry.kind,
      category: entry.category,
      risk: entry.risk,
      status: "scanned",
      cached,
      totalBytes,
      items: clone(items),
      diagnostics: clone(spec.diagnostics),
    };
    reportEntries.push(scanEntry);
    emitProgress({
      phase: "scan",
      kind: entry.kind,
      entryId: entry.id,
      entryName: entry.name,
      completed: index + 1,
      total: entries.length,
      bytes: totalBytes,
      cached,
      timestamp: nowIso(),
    });
  });
  const totalItems = reportEntries.reduce((sum, entry) => sum + entry.items.length, 0);
  const totalBytes = reportEntries.reduce((sum, entry) => sum + entry.totalBytes, 0);
  const report: ScanReportDTO = {
    scanId: `scan-${++state.seq.scan}`,
    os: "darwin",
    totalItems,
    totalBytes,
    startedAt,
    finishedAt: nowIso(),
    entries: reportEntries,
  };
  state.scans.set(report.scanId, report);
  state.latestScanId = report.scanId;
  return clone(report);
}

export async function scan(req: ScanRequestDTO): Promise<ScanReportDTO> {
  return buildScanReport(req ?? {});
}

// ---- Plan ------------------------------------------------------------------

interface Confirmation {
  destructive: boolean;
  caution: boolean;
  entryIDs: Set<string>;
  requireCaution: boolean;
}

function confirmationFrom(req: {
  confirmDestructive?: boolean;
  confirmCaution?: boolean;
  confirmedEntryIds?: string[];
  requireCautionConfirmation?: boolean;
}): Confirmation {
  return {
    destructive: Boolean(req.confirmDestructive),
    caution: Boolean(req.confirmCaution),
    entryIDs: new Set(req.confirmedEntryIds ?? []),
    requireCaution: Boolean(req.requireCautionConfirmation),
  };
}

function isConfirmed(confirm: Confirmation, entryId: string, risk: string): boolean {
  if (confirm.entryIDs.has(entryId)) return true;
  if (risk === "destructive") return confirm.destructive;
  if (risk === "caution") return confirm.caution;
  return true;
}

function gateEntry(
  entryId: string,
  risk: string,
  allowDestructive: boolean,
  confirm: Confirmation,
): { allowed: boolean; requiresConfirmation: boolean; confirmed: boolean; reason: string } {
  const requiresConfirmation = risk !== "safe";
  const policyAllowed = risk !== "destructive" || allowDestructive;
  if (!policyAllowed) {
    return {
      allowed: false,
      requiresConfirmation,
      confirmed: false,
      reason: "policy disallows destructive entries (safety.allow_destructive is false)",
    };
  }
  const confirmed = isConfirmed(confirm, entryId, risk);
  if (risk === "safe") return { allowed: true, requiresConfirmation: false, confirmed: true, reason: "" };
  if (risk === "caution") {
    if (confirm.requireCaution && !confirmed) {
      return {
        allowed: false,
        requiresConfirmation: true,
        confirmed: false,
        reason: "caution entry requires explicit confirmation",
      };
    }
    return { allowed: true, requiresConfirmation: true, confirmed, reason: "" };
  }
  if (risk === "destructive") {
    if (!confirmed) {
      return {
        allowed: false,
        requiresConfirmation: true,
        confirmed: false,
        reason: "destructive entry requires explicit confirmation",
      };
    }
    return { allowed: true, requiresConfirmation: true, confirmed: true, reason: "" };
  }
  return {
    allowed: false,
    requiresConfirmation,
    confirmed: false,
    reason: `unknown risk tier ${JSON.stringify(risk)}`,
  };
}

function buildPlan(scan: ScanReportDTO, scanId: string, req: PlanRequestDTO): PlanDTO {
  const confirm = confirmationFrom(req);
  const allowDestructive = state.config.safety.allowDestructive;
  const deletionMode = state.config.safety.trashFirst ? "trash" : "permanent";
  const scanEntries = new Map(scan.entries.map(entry => [entry.entryId, entry]));

  let wanted: Set<string> | null = null;
  if (req.entryIds && req.entryIds.length > 0) {
    wanted = new Set<string>();
    for (const id of req.entryIds) {
      if (!scanEntries.has(id)) {
        throw new Error(`engine: unknown entry: ${JSON.stringify(id)} is not part of the scan report`);
      }
      wanted.add(id);
    }
  }
  const itemIDs = req.itemIds ?? {};
  for (const id of Object.keys(itemIDs).sort()) {
    if (!scanEntries.has(id)) {
      throw new Error(`engine: unknown entry: ${JSON.stringify(id)} is not part of the scan report`);
    }
  }

  const ordered = [...scan.entries].sort((a, b) => a.entryId.localeCompare(b.entryId));
  const planEntries: PlanEntryDTO[] = [];
  for (const entry of ordered) {
    if (wanted && !wanted.has(entry.entryId)) continue;
    if (entry.status !== "scanned" || entry.items.length === 0) continue;
    const gate = gateEntry(entry.entryId, entry.risk, allowDestructive, confirm);
    const hasSelection = Object.prototype.hasOwnProperty.call(itemIDs, entry.entryId);
    const selection = itemIDs[entry.entryId] ?? [];
    if (hasSelection) {
      const known = new Set(entry.items.map(item => item.id));
      for (const itemId of selection) {
        if (!known.has(itemId)) {
          throw new Error(`engine: unknown item: entry ${JSON.stringify(entry.entryId)} has no item ${JSON.stringify(itemId)}`);
        }
      }
    }
    const plannedItems: PlanItemDTO[] = [];
    let estimatedBytes = 0;
    for (const item of entry.items) {
      const selected = hasSelection ? selection.includes(item.id) : true;
      const pi: PlanItemDTO = {
        item: clone(item),
        selected,
        blocked: false,
        forced: false,
        executable: false,
      };
      if (!gate.allowed) {
        pi.blocked = true;
        pi.blockReason = gate.reason;
      } else if (item.blocked && req.force) {
        pi.forced = true;
        pi.blockReason = item.blockReason ?? "";
      } else if (item.blocked) {
        if (!req.includeBlocked) continue;
        pi.blocked = true;
        pi.blockReason = item.blockReason || "item was blocked during scan";
      }
      pi.executable = pi.selected && !pi.blocked;
      if (pi.executable) estimatedBytes += item.bytes;
      plannedItems.push(pi);
    }
    const decision = !gate.allowed ? "blocked" : gate.requiresConfirmation && !gate.confirmed ? "confirm" : "allowed";
    planEntries.push({
      entryId: entry.entryId,
      entryName: entry.entryName,
      kind: entry.kind,
      category: entry.category,
      risk: entry.risk,
      decision,
      allowed: gate.allowed,
      ...(gate.reason ? { blockedReason: gate.reason } : {}),
      requiresConfirmation: gate.requiresConfirmation,
      confirmed: gate.confirmed,
      deletionMode,
      estimatedBytes,
      cached: entry.cached,
      items: plannedItems,
      diagnostics: clone(entry.diagnostics),
    });
  }

  const summary = summarizePlan(planEntries);
  const plan: PlanDTO = {
    planId: `plan-${++state.seq.plan}`,
    scanId,
    dryRun: Boolean(req.dryRun),
    os: scan.os,
    summary,
    entries: planEntries,
    generatedAt: nowIso(),
  };
  state.plans.set(plan.planId, { plan, scanId });
  state.latestPlanId = plan.planId;
  return plan;
}

function summarizePlan(entries: PlanEntryDTO[]): PlanSummaryDTO {
  const summary: PlanSummaryDTO = {
    totalEntries: entries.length,
    executableEntries: 0,
    blockedEntries: 0,
    totalItems: 0,
    executableItems: 0,
    blockedItems: 0,
    estimatedBytes: 0,
  };
  for (const entry of entries) {
    if (!entry.allowed) summary.blockedEntries += 1;
    let executable = 0;
    for (const item of entry.items) {
      if (!item.selected) continue;
      summary.totalItems += 1;
      if (item.blocked) {
        summary.blockedItems += 1;
        continue;
      }
      executable += 1;
      summary.executableItems += 1;
      if (item.item.bytes > 0) summary.estimatedBytes += item.item.bytes;
    }
    if (entry.allowed && executable > 0) summary.executableEntries += 1;
  }
  return summary;
}

function resolveScanForRequest(scanId: string | undefined, fallback: ScanRequestDTO): { scan: ScanReportDTO; scanId: string } {
  if (scanId) {
    const stored = state.scans.get(scanId);
    if (!stored) throw new Error(`ddup-app: unknown scan id ${JSON.stringify(scanId)}`);
    return { scan: stored, scanId };
  }
  const latest = state.latestScanId ? state.scans.get(state.latestScanId) : undefined;
  if (latest) return { scan: latest, scanId: state.latestScanId };
  const report = buildScanReport(fallback);
  return { scan: report, scanId: report.scanId };
}

export async function plan(req: PlanRequestDTO): Promise<PlanDTO> {
  const request = req ?? {};
  if (request.kind && request.kind !== "cleanup" && request.kind !== "upgrade") {
    throw new Error(`engine: invalid filter: kind ${JSON.stringify(request.kind)} must be cleanup or upgrade`);
  }
  const { scan: report, scanId } = resolveScanForRequest(request.scanId, {
    entryIds: request.entryIds,
    kind: request.kind,
  });
  return clone(buildPlan(report, scanId, request));
}

// ---- Execute ---------------------------------------------------------------

function executeKindLabel(kind: "cleanup" | "upgrade"): string {
  return kind === "cleanup" ? "ExecuteCleanup" : "ExecuteUpgrade";
}

function intendedAction(entry: RegistryEntryDTO, item: ItemDTO, mode: string): string {
  if (entry.kind === "upgrade") return "upgrade";
  if (entry.primitive.type === "git.worktree") return "worktree_remove";
  if (entry.primitive.type === "cmd") return "run";
  return mode === "permanent" ? "remove" : "trash";
}

function slug(text: string): string {
  return text.replace(/[^A-Za-z0-9._-]+/g, "-").replace(/^-+|-+$/g, "") || "item";
}

function trashPathFor(entryId: string, item: ItemDTO): string {
  return `~/.Trash/${entryId}-${slug(item.title)}`;
}

function dryRunOutput(entry: RegistryEntryDTO, item: ItemDTO, mode: string): string {
  if (entry.kind === "upgrade") {
    const current = item.currentVersion || "current";
    const latest = item.latestVersion || "latest";
    return `Dry run: would upgrade ${item.title} from ${current} to ${latest}`;
  }
  if (entry.primitive.type === "git.worktree") {
    return `Dry run: would remove worktree ${item.target}`;
  }
  if (mode === "permanent") {
    return `Dry run: would permanently delete ${item.target}`;
  }
  return `Dry run: would move ${item.target} to Trash`;
}

function upgradeOutput(entry: RegistryEntryDTO, item: ItemDTO): string {
  const latest = item.latestVersion || "latest";
  switch (entry.id) {
    case "brew-formulae":
      return `==> Upgrading ${item.title}\n==> Fetching ${item.title}\n==> Pouring ${item.title}-${latest}.arm64_sequoia.bottle.tar.gz\n🍺  /opt/homebrew/Cellar/${item.title}/${latest}: installed`;
    case "brew-casks":
      return `==> Upgrading ${item.title} ${item.currentVersion} -> ${latest}\n==> Upgrading ${item.title}\n==> Purging files for version ${item.currentVersion} of Cask ${item.title}`;
    case "mas-apps":
      return `Upgrading ${item.title}\n==> ${item.title} (${item.currentVersion}) -> ${latest}\nUpgraded ${item.title}`;
    case "macos-sparkle-apps":
      return `Sparkle: ${item.title} ${item.currentVersion} -> ${latest}\nUpdate installed to ${item.target}`;
    case "bun-cli":
      return `bun upgrade\nResolved ${item.currentVersion} -> ${latest}\nInstalled bun ${latest}`;
    case "npm-global":
      return `npm install -g ${item.title}@${latest}\nchanged 1 package in 2.4s\n${item.title}@${latest}`;
    case "claude-cli":
      return `Claude Code update\n${item.currentVersion} -> ${latest}\nUpdated successfully`;
    case "rustup-toolchain":
      return `info: syncing channel updates for 'stable'\ninfo: updating ${item.title} ${item.currentVersion} -> ${latest}\nstable updated - ${latest}`;
    case "mise-tools":
      return `mise ${item.title}@${latest}\ninstalled ${item.title} ${latest}`;
    default:
      return `${entry.id}: upgraded ${item.title} ${item.currentVersion ?? ""} -> ${latest}`.trim();
  }
}

function selectPreviewScanForExecute(scanId: string | undefined, fallback: ScanRequestDTO): { scan: ScanReportDTO; scanId: string } {
  return resolveScanForRequest(scanId, fallback);
}

function planForKind(
  scan: ScanReportDTO,
  scanId: string,
  req: ExecuteRequestDTO,
  kind: "cleanup" | "upgrade",
): { plan: PlanDTO; scanId: string } {
  let planScan = scan;
  const byId = new Map(scan.entries.map(entry => [entry.entryId, entry]));
  if (req.entryIds && req.entryIds.length > 0) {
    for (const id of req.entryIds) {
      const entry = byId.get(id);
      if (!entry) {
        throw new Error(`engine: unknown entry: ${JSON.stringify(id)} is not part of scan ${JSON.stringify(scanId)}`);
      }
      if (entry.kind !== kind) {
        throw new Error(
          `ddup-app: entry ${JSON.stringify(id)} is a ${entry.kind} entry; ${executeKindLabel(kind)} only executes ${kind} entries`,
        );
      }
    }
  } else {
    const mixed = scan.entries.some(entry => entry.kind !== kind);
    if (mixed) {
      planScan = {
        ...scan,
        entries: scan.entries.filter(entry => entry.kind === kind),
      };
    }
  }
  const built = buildPlan(planScan, scanId, {
    scanId,
    entryIds: req.entryIds,
    itemIds: req.itemIds,
    force: req.force,
    confirmDestructive: req.confirmDestructive,
    confirmCaution: req.confirmCaution,
    confirmedEntryIds: req.confirmedEntryIds,
    requireCautionConfirmation: req.requireCautionConfirmation,
    dryRun: req.dryRun,
  });
  return { plan: built, scanId };
}

function appendAudit(
  entry: RegistryEntryDTO,
  item: ItemDTO,
  action: string,
  status: string,
  bytes: number,
  error: string,
  trashPath: string,
  output: string,
  dryRun: boolean,
  runKey: string,
  createdAt: string,
): void {
  const metadata: Record<string, unknown> = { run_id: runKey, item_id: item.id };
  if (trashPath) metadata.trash_path = trashPath;
  if (output) metadata.output = output;
  state.auditRecords.push({
    id: ++state.seq.audit,
    entry_id: entry.id,
    kind: entry.kind,
    action,
    risk: entry.risk,
    target: item.target,
    bytes_reclaimed: bytes,
    status,
    dry_run: dryRun,
    error,
    metadata_json: JSON.stringify(metadata),
    created_at: createdAt,
  });
}

function executeWithKind(req: ExecuteRequestDTO, kind: "cleanup" | "upgrade"): ExecuteReportDTO {
  const request = req ?? {};
  const startedAt = nowIso();
  let planRecord: { plan: PlanDTO; scanId: string };
  if (request.planId) {
    const stored = state.plans.get(request.planId);
    if (!stored) throw new Error(`ddup-app: unknown plan id ${JSON.stringify(request.planId)}`);
    for (const entry of stored.plan.entries) {
      if (entry.kind !== kind) {
        throw new Error(
          `ddup-app: plan ${JSON.stringify(request.planId)} contains ${entry.kind} entry ${JSON.stringify(entry.entryId)}; ${executeKindLabel(kind)} only executes ${kind} entries`,
        );
      }
    }
    planRecord = stored;
  } else {
    const resolved = selectPreviewScanForExecute(request.scanId, { entryIds: request.entryIds, kind });
    planRecord = planForKind(resolved.scan, resolved.scanId, request, kind);
  }
  const targetPlan = planRecord.plan;
  const planId = request.planId || targetPlan.planId;
  const scanId = planRecord.scanId;
  const dryRun = Boolean(request.dryRun || targetPlan.dryRun);
  const confirm = confirmationFrom(request);
  const allowDestructive = state.config.safety.allowDestructive;
  const mode = state.config.safety.trashFirst ? "trash" : "permanent";
  const runKey = `preview-run-${++state.seq.run}`;
  const registryByID = new Map(effectiveRegistry().map(entry => [entry.id, entry]));
  const total = targetPlan.entries.length;
  const auditStart = state.auditRecords.length;

  emitProgress({
    phase: "execute",
    kind,
    completed: 0,
    total,
    bytes: 0,
    cached: false,
    message: dryRun ? `Dry-running ${total} ${total === 1 ? "entry" : "entries"}…` : `Executing ${total} ${total === 1 ? "entry" : "entries"}…`,
    timestamp: startedAt,
  });

  const reportEntries: ExecuteEntryDTO[] = [];
  targetPlan.entries.forEach((planned, index) => {
    const entry = registryByID.get(planned.entryId) ?? {
      id: planned.entryId,
      name: planned.entryName,
      description: "",
      kind: planned.kind as "cleanup" | "upgrade",
      category: planned.category,
      risk: planned.risk as RegistryEntryDTO["risk"],
      enabled: true,
      enabledByDefault: true,
      platforms: ["darwin"],
      tags: [],
      requiresFda: false,
      notes: "",
      detect: { binaries: [], paths: [], bundles: [], env: [] },
      primitive: { type: "fs", summary: "", spec: {} },
      source: "builtin",
      overridden: false,
    };
    const selectedPlanned = planned.items.filter(item => item.selected);
    const out: ExecuteEntryDTO = {
      entryId: planned.entryId,
      entryName: planned.entryName,
      kind: planned.kind,
      risk: planned.risk,
      status: "skipped",
      results: [],
      bytesReclaimed: 0,
      estimatedBytes: 0,
      diagnostics: clone(planned.diagnostics),
    };
    const createdAt = nowIso();

    if (selectedPlanned.length === 0) {
      out.status = "skipped";
      out.reason = "no selected items";
      reportEntries.push(out);
      emitProgress({
        phase: "execute",
        kind,
        entryId: planned.entryId,
        entryName: planned.entryName,
        completed: index + 1,
        total,
        bytes: 0,
        cached: false,
        message: out.reason,
        timestamp: createdAt,
      });
      return;
    }

    const executable: PlanItemDTO[] = [];
    const blockedItems: PlanItemDTO[] = [];
    for (const pi of selectedPlanned) {
      if (pi.item.blocked && !request.force) {
        blockedItems.push(pi);
        continue;
      }
      executable.push(pi);
      if (pi.item.bytes > 0) out.estimatedBytes += pi.item.bytes;
    }

    const gate = gateEntry(planned.entryId, planned.risk, allowDestructive, confirm);
    if (!gate.allowed) {
      out.status = "blocked";
      out.reason = gate.reason;
      for (const pi of selectedPlanned) {
        appendAudit(entry, pi.item, "", "blocked", 0, gate.reason, "", "", dryRun, runKey, createdAt);
      }
      reportEntries.push(out);
      emitProgress({
        phase: "execute",
        kind,
        entryId: planned.entryId,
        entryName: planned.entryName,
        completed: index + 1,
        total,
        bytes: 0,
        cached: false,
        message: gate.reason,
        timestamp: createdAt,
      });
      return;
    }

    for (const pi of blockedItems) {
      const reason = pi.blockReason || pi.item.blockReason || "item was blocked during scan";
      appendAudit(entry, pi.item, "", "blocked", 0, reason, "", "", dryRun, runKey, createdAt);
    }

    if (executable.length === 0) {
      out.status = "skipped";
      out.reason = "all selected items are blocked";
      reportEntries.push(out);
      emitProgress({
        phase: "execute",
        kind,
        entryId: planned.entryId,
        entryName: planned.entryName,
        completed: index + 1,
        total,
        bytes: 0,
        cached: false,
        message: out.reason,
        timestamp: createdAt,
      });
      return;
    }

    const results: ItemResultDTO[] = [];
    for (const pi of executable) {
      const item = pi.item;
      const action = intendedAction(entry, item, mode);
      const key = `${entry.id}:${item.id}`;
      if (dryRun) {
        const output = dryRunOutput(entry, item, mode);
        const result: ItemResultDTO = {
          item: clone(item),
          action,
          status: "dry_run",
          bytesReclaimed: 0,
          output,
        };
        results.push(result);
        appendAudit(entry, item, action, "dry_run", 0, "", "", output, true, runKey, createdAt);
        continue;
      }
      if (entry.kind === "cleanup") {
        if (entry.primitive.type === "git.worktree") {
          const output = `Removed worktree ${item.target}${item.metadata?.branch ? ` (${item.metadata.branch})` : ""}`;
          const result: ItemResultDTO = {
            item: clone(item),
            action,
            status: "ok",
            bytesReclaimed: item.bytes,
            output,
          };
          results.push(result);
          state.cleanedItems.add(key);
          appendAudit(entry, item, action, "ok", item.bytes, "", "", output, false, runKey, createdAt);
          continue;
        }
        const permanent = mode === "permanent";
        const trashPath = permanent ? "" : trashPathFor(entry.id, item);
        const output = permanent ? `Removed permanently: ${item.target}` : `Moved to Trash: ${trashPath}`;
        const result: ItemResultDTO = {
          item: clone(item),
          action,
          status: "ok",
          bytesReclaimed: item.bytes,
          ...(trashPath ? { trashPath } : {}),
          output,
        };
        results.push(result);
        state.cleanedItems.add(key);
        appendAudit(entry, item, action, "ok", item.bytes, "", trashPath, output, false, runKey, createdAt);
      } else {
        const output = upgradeOutput(entry, item);
        const result: ItemResultDTO = {
          item: clone(item),
          action,
          status: "ok",
          bytesReclaimed: 0,
          output,
        };
        results.push(result);
        state.upgradedItems.add(key);
        appendAudit(entry, item, action, "ok", 0, "", "", output, false, runKey, createdAt);
      }
    }

    out.results = results;
    out.bytesReclaimed = results.reduce((sum, result) => sum + result.bytesReclaimed, 0);
    out.status = dryRun ? "dry_run" : "executed";
    reportEntries.push(out);
    emitProgress({
      phase: "execute",
      kind,
      entryId: planned.entryId,
      entryName: planned.entryName,
      completed: index + 1,
      total,
      bytes: dryRun ? out.estimatedBytes : out.bytesReclaimed,
      cached: false,
      message: dryRun ? "dry run" : "",
      timestamp: createdAt,
    });
  });

  const diagnostics: DiagnosticDTO[] = [];
  for (const entry of reportEntries) {
    for (const diagnostic of entry.diagnostics) diagnostics.push(clone(diagnostic));
  }

  const report: ExecuteReportDTO = {
    planId,
    scanId,
    kind,
    dryRun,
    bytesReclaimed: reportEntries.reduce((sum, entry) => sum + entry.bytesReclaimed, 0),
    auditRecords: state.auditRecords.length - auditStart,
    entries: reportEntries,
    problems: [],
    diagnostics,
    startedAt,
    finishedAt: nowIso(),
  };
  return clone(report);
}

export async function executeCleanup(req: ExecuteRequestDTO): Promise<ExecuteReportDTO> {
  return executeWithKind(req, "cleanup");
}

export async function executeUpgrade(req: ExecuteRequestDTO): Promise<ExecuteReportDTO> {
  return executeWithKind(req, "upgrade");
}

// ---- Registry / config -----------------------------------------------------

export async function getRegistry(): Promise<RegistryViewDTO> {
  return clone(registryView());
}

function configViewFrom(candidate: PreviewConfigState): ConfigViewDTO {
  const view: ConfigViewDTO = {
    exists: candidate.exists,
    path: candidate.path,
    format: candidate.format,
    raw: candidate.raw,
    safety: clone(candidate.safety),
    version: candidate.version,
    overrideCount: Object.keys(candidate.overrides).length,
    customEntries: candidate.customEntries,
    defaultPath: CONFIG_YAML_PATH,
    defaultContent: DEFAULT_CONFIG_YAML,
  };
  if (candidate.error) view.error = candidate.error;
  if (candidate.conflict) view.conflict = true;
  return view;
}

export async function getConfig(): Promise<ConfigViewDTO> {
  return configViewFrom(state.config);
}

function resolveConfigTarget(format: PreviewConfigFormat | undefined): { path: string; format: PreviewConfigFormat } | { error: string } {
  const current = state.config;
  if (format === undefined) {
    if (current.exists) return { path: current.path, format: current.format };
    return { path: CONFIG_YAML_PATH, format: "yaml" };
  }
  if (current.exists) {
    if (current.format !== format) {
      return {
        error: `config: multiple config files found in the same directory: existing ${current.path} is ${current.format}; cannot save ${format} content`,
      };
    }
    return { path: current.path, format };
  }
  return format === "toml" ? { path: CONFIG_TOML_PATH, format } : { path: CONFIG_YAML_PATH, format };
}

function parseRequestFormat(raw: string | undefined): { format?: PreviewConfigFormat; error?: string } {
  const value = (raw ?? "").trim().toLowerCase();
  if (value === "") return {};
  if (value === "yaml" || value === "yml") return { format: "yaml" };
  if (value === "toml") return { format: "toml" };
  return { error: `config: unsupported config format: ${JSON.stringify(raw)} (want yaml or toml)` };
}

export async function validateAndSaveConfig(req: SaveConfigRequestDTO): Promise<SaveConfigResultDTO> {
  const request = req ?? {};
  const currentView = configViewFrom(state.config);
  const fail = (path: string, format: string, ...errors: string[]): SaveConfigResultDTO => ({
    valid: false,
    saved: false,
    path,
    format,
    errors,
    config: currentView,
  });

  if (state.config.conflict) {
    return fail(
      state.config.path,
      state.config.format,
      state.config.error || "config: multiple config files found in the same directory",
    );
  }
  const parsedFormat = parseRequestFormat(request.format);
  if (parsedFormat.error) return fail(state.config.path, state.config.format, parsedFormat.error);
  const target = resolveConfigTarget(parsedFormat.format);
  if ("error" in target) return fail(state.config.path, state.config.format, target.error);

  const hasRaw = typeof request.rawContent === "string" && request.rawContent !== "";
  if (hasRaw && request.safety) {
    return fail(target.path, target.format, "provide either rawContent or safety, not both");
  }
  if (!hasRaw && !request.safety) {
    return fail(target.path, target.format, "rawContent or safety is required");
  }

  let data: string;
  let safetyForEncode: SafetyConfigDTO;
  let overridesForEncode: Record<string, PreviewOverride>;
  if (hasRaw) {
    data = request.rawContent as string;
    safetyForEncode = clone(state.config.safety);
    overridesForEncode = clone(state.config.overrides);
  } else {
    const patch = request.safety as SafetyConfigDTO;
    safetyForEncode = {
      trashFirst: Boolean(patch.trashFirst),
      allowDestructive: Boolean(patch.allowDestructive),
      maxConcurrency: Number.isInteger(patch.maxConcurrency) ? patch.maxConcurrency : 0,
      extraProtectedPaths: Array.isArray(patch.extraProtectedPaths) ? [...patch.extraProtectedPaths] : [],
    };
    const mergedSafety: SafetyConfigDTO = { ...safetyForEncode };
    const pathErrors: string[] = [];
    for (const rawPath of mergedSafety.extraProtectedPaths) {
      const pathError = validateExtraProtectedPath(rawPath);
      if (pathError) pathErrors.push(`config: invalid config: safety.extra_protected_paths: ${pathError}`);
    }
    if (mergedSafety.maxConcurrency < 1) {
      pathErrors.push(`config: invalid config: safety.max_concurrency must be >= 1, got ${mergedSafety.maxConcurrency}`);
    }
    if (pathErrors.length > 0) return fail(target.path, target.format, ...pathErrors);
    overridesForEncode = clone(state.config.overrides);
    data = encodePreviewConfig(mergedSafety, overridesForEncode, target.format);
    safetyForEncode = mergedSafety;
  }

  const parsed = parsePreviewConfig(data, target.format, BUILTIN_RISKS);
  if (!parsed.config) {
    return fail(target.path, target.format, ...parsed.errors);
  }

  const candidate: PreviewConfigState = {
    exists: state.config.exists,
    path: target.path,
    format: target.format,
    raw: data,
    safety: clone(parsed.config.safety),
    version: parsed.config.version,
    overrides: clone(parsed.config.overrides),
    customEntries: parsed.config.customEntries.length,
    error: "",
    conflict: false,
  };
  if (request.validateOnly) {
    return {
      valid: true,
      saved: false,
      path: target.path,
      format: target.format,
      errors: [],
      config: configViewFrom(candidate),
    };
  }

  candidate.exists = true;
  state.config = candidate;
  // Saving config reloads the engine in the real bridge, invalidating stored
  // scans and plans built against the previous registry/policy.
  state.scans.clear();
  state.plans.clear();
  state.latestScanId = "";
  state.latestPlanId = "";
  return {
    valid: true,
    saved: true,
    path: target.path,
    format: target.format,
    errors: [],
    config: configViewFrom(state.config),
  };
}

// ---- History ---------------------------------------------------------------

function extractRunId(metadataJSON: string): string {
  try {
    const parsed = JSON.parse(metadataJSON) as { run_id?: unknown };
    if (typeof parsed?.run_id === "string") return parsed.run_id;
    if (typeof parsed?.run_id === "number") return String(parsed.run_id);
  } catch {
    // Ignore malformed metadata.
  }
  return "";
}

function computeAuditSummary(records: AuditRecord[]): AuditSummary {
  const summary: AuditSummary = {
    cleaned_bytes: 0,
    upgraded_count: 0,
    cleaned_runs: 0,
    last_cleanup_at: ZERO_TIME,
    last_upgrade_at: ZERO_TIME,
  };
  const cleanupRuns = new Set<string>();
  let lastCleanup = "";
  let lastUpgrade = "";
  for (const record of records) {
    if (record.dry_run || !isOkStatus(record.status)) continue;
    if (record.kind === "cleanup") {
      summary.cleaned_bytes += record.bytes_reclaimed;
      const runId = extractRunId(record.metadata_json);
      cleanupRuns.add(runId || `session-${record.created_at.slice(0, 16)}`);
      if (record.created_at > lastCleanup) lastCleanup = record.created_at;
    } else if (record.kind === "upgrade") {
      summary.upgraded_count += 1;
      if (record.created_at > lastUpgrade) lastUpgrade = record.created_at;
    }
  }
  summary.cleaned_runs = cleanupRuns.size;
  summary.last_cleanup_at = lastCleanup || ZERO_TIME;
  summary.last_upgrade_at = lastUpgrade || ZERO_TIME;
  return summary;
}

export async function getHistory(req: HistoryQueryDTO): Promise<HistoryResponseDTO> {
  const request = req ?? {};
  let records = [...state.auditRecords].sort((a, b) => {
    if (a.created_at !== b.created_at) return a.created_at < b.created_at ? 1 : -1;
    return b.id - a.id;
  });
  if (request.entryId) records = records.filter(record => record.entry_id === request.entryId);
  if (request.kind) records = records.filter(record => record.kind === request.kind);
  if (request.status) records = records.filter(record => record.status === request.status);
  if (request.since) {
    const since = new Date(request.since).getTime();
    if (!Number.isNaN(since)) records = records.filter(record => new Date(record.created_at).getTime() >= since);
  }
  const limit = request.limit && request.limit > 0 ? request.limit : 100;
  const limited = records.slice(0, limit);
  return {
    records: clone(limited),
    summary: clone(computeAuditSummary(state.auditRecords)),
    total: limited.length,
    limit,
  };
}

// ---- Monitor snapshot ------------------------------------------------------

function previewHealth(breakdown: { cpu: number; memory: number; disk: number; thermal: number; gpu: number }, reasons: string[]): HealthScore {
  const total = breakdown.cpu + breakdown.memory + breakdown.disk + breakdown.thermal + breakdown.gpu;
  const score = clamp(100 - total, 0, 100);
  const tier = score >= 90 ? "Excellent" : score >= 70 ? "Good" : score >= 50 ? "Fair" : "Pressure";
  return {
    score,
    tier,
    reasons,
    degraded_inputs: [],
    breakdown: { ...breakdown, total },
  };
}

function buildHostSnapshot(nowMs: number): HostInfo {
  return {
    hostname: "studio.local",
    chip_model: "Apple M3 Max",
    os_version: "macOS 15.3",
    os_build: "24D60",
    platform: "darwin",
    arch: "arm64",
    total_memory_bytes: 64 * GIB,
    logical_cpus: 12,
    physical_cpus: 12,
    performance_cpus: 8,
    efficiency_cpus: 4,
    uptime: Math.max(0, (nowMs - state.bootTime)) * 1_000_000,
    status: "available",
    diagnostic: "",
  };
}

function buildCPU(tick: number): CPUStats {
  const usage = round1(34 + 8 * Math.sin(tick / 3));
  const user = round1(usage * 0.64);
  const system = round1(usage - user);
  const idle = round1(100 - usage);
  const perCore = Array.from({ length: 12 }, (_, index) => ({
    index,
    usage_percent: round1(clamp(18 + (index % 4) * 10 + 14 * Math.sin(tick / 2.5 + index * 0.7), 4, 96)),
  }));
  const load1 = 12.6 + 0.2 * Math.sin(tick / 5);
  return {
    usage_percent: usage,
    usage_available: true,
    user_percent: user,
    system_percent: system,
    idle_percent: idle,
    load_avg: [round1(load1), 11.2, 10.8],
    per_core: perCore,
    per_core_status: "available",
    split_status: "available",
    temp_celsius: round1(52.6 + 2.4 * Math.sin(tick / 4)),
    temp_status: "available",
    status: "available",
    diagnostic: "",
  };
}

function buildGPU(tick: number): GPUStats {
  const util = round1(27 + 5 * Math.sin(tick / 2.2));
  return {
    name: "Apple M3 Max GPU (40-core)",
    utilization_percent: util,
    renderer_percent: round1(util * 0.78),
    tiler_percent: round1(11 + 3 * Math.sin(tick / 2.9)),
    power_watts: round1(7.4 + 1.8 * Math.sin(tick / 2.6)),
    temp_celsius: round1(48.2 + 1.6 * Math.sin(tick / 4)),
    in_use_memory_bytes: Math.round(3.2 * GIB),
    status: "available",
    diagnostic: "",
  };
}

function buildMemory(): MemoryStats {
  const total = 64 * GIB;
  const app = 27 * GIB + 205 * MIB;
  const wired = 4 * GIB + 614 * MIB;
  const compressed = 7 * GIB + 414 * MIB;
  const used = app + wired + compressed;
  return {
    total_bytes: total,
    used_bytes: used,
    available_bytes: total - used,
    app_bytes: app,
    wired_bytes: wired,
    compressed_bytes: compressed,
    cached_bytes: 18 * GIB + 200 * MIB,
    used_percent: round1((used / total) * 100),
    pressure_level: "Normal",
    status: "available",
    diagnostic: "",
  };
}

function buildDisk(): DiskStats {
  const total = 1024 * GIB;
  const available = 212 * GIB;
  const used = total - available;
  return {
    mount_point: "/",
    total_bytes: total,
    used_bytes: used,
    available_bytes: available,
    used_percent: round1((used / total) * 100),
    status: "available",
    diagnostic: "",
  };
}

function buildNetwork(tick: number): NetworkStats {
  return {
    active_interface: "en0",
    interface_type: "Wi-Fi",
    connected: true,
    rx_bytes_per_sec: Math.round(Math.max(0, 1_480_000 + 620_000 * Math.sin(tick / 1.8))),
    tx_bytes_per_sec: Math.round(Math.max(0, 210_000 + 80_000 * Math.sin(tick / 2.1 + 1))),
    total_rx_bytes: 184_000_000_000 + tick * 1_480_000,
    total_tx_bytes: 24_000_000_000 + tick * 210_000,
    latency_ms: round1(18.4 + 2.1 * Math.sin(tick / 3.2)),
    status: "available",
    diagnostic: "",
  };
}

function buildThermal(tick: number): ThermalStats {
  return {
    thermal_level: "Fair",
    cpu_speed_limit_percent: 100,
    temp_celsius: round1(60.4 + 2.2 * Math.sin(tick / 5)),
    fan_rpm: 1640 + Math.round(40 * Math.sin(tick / 6)),
    status: "available",
    diagnostic: "",
  };
}

function buildBluetooth(nowMs: number): BluetoothStats {
  return {
    devices: [
      {
        name: "AirPods Pro",
        address: "A4:83:E7:12:9C:0B",
        kind: "AirPods",
        connected: true,
        battery_percent: null,
        left_battery_percent: 78,
        right_battery_percent: 74,
        case_battery_percent: 65,
      },
      {
        name: "MX Master 3S",
        address: "D8:3A:DD:6E:41:92",
        kind: "Mouse",
        connected: true,
        battery_percent: 82,
        left_battery_percent: null,
        right_battery_percent: null,
        case_battery_percent: null,
      },
    ],
    updated_at: new Date(nowMs).toISOString(),
    status: "available",
    diagnostic: "",
  };
}

function buildTopProcesses(): ProcessInfo[] {
  const byMemory: ProcessInfo[] = [
    { pid: 4210, name: "Xcode", memory_bytes: 4_600_000_000, cpu_percent: 18.4 },
    { pid: 1832, name: "Safari", memory_bytes: 2_900_000_000, cpu_percent: 6.2 },
    { pid: 241, name: "WindowServer", memory_bytes: 1_800_000_000, cpu_percent: 9.8 },
    { pid: 5120, name: "Slack", memory_bytes: 1_400_000_000, cpu_percent: 4.1 },
    { pid: 6102, name: "Terminal", memory_bytes: 620_000_000, cpu_percent: 2.4 },
    { pid: 2044, name: "com.apple.WebKit.WebContent", memory_bytes: 540_000_000, cpu_percent: 3.0 },
    { pid: 7301, name: "Cursor", memory_bytes: 480_000_000, cpu_percent: 5.6 },
    { pid: 3810, name: "Spotify", memory_bytes: 420_000_000, cpu_percent: 1.2 },
  ];
  return byMemory;
}

function buildMedia(): MediaStatus {
  return {
    camera_in_use: false,
    mic_in_use: true,
    camera_clients: [],
    mic_clients: ["Zoom"],
    status: "available",
    diagnostic: "",
  };
}

function buildMaintenance(): MaintenanceStats {
  const summary = computeAuditSummary(state.auditRecords);
  return {
    cleaned_bytes: summary.cleaned_bytes,
    upgraded_count: summary.upgraded_count,
    cleaned_runs: summary.cleaned_runs,
    last_cleanup_at: summary.last_cleanup_at,
    last_upgrade_at: summary.last_upgrade_at,
    status: "available",
    diagnostic: "",
  };
}

function buildSnapshot(): Snapshot {
  const nowMs = Date.now();
  const tick = state.monitorTick;
  state.monitorTick += 1;
  const host = buildHostSnapshot(nowMs);
  const cpu = buildCPU(tick);
  const gpu = buildGPU(tick);
  const memory = buildMemory();
  const disk = buildDisk();
  const network = buildNetwork(tick);
  const thermal = buildThermal(tick);

  // Deterministic score mirroring the Go deduction table: load average deduces
  // 4 (12.6 / 12 = 1.05x logical CPUs) and Thermal level Fair deduces 8.
  const breakdown = { cpu: 0, memory: 0, disk: 0, thermal: 0, gpu: 0 };
  const reasons: string[] = [];
  if (host.logical_cpus > 0 && cpu.load_avg[0] > 0) {
    const perCPU = cpu.load_avg[0] / host.logical_cpus;
    if (perCPU > 1.0) {
      breakdown.cpu += 4;
      reasons.push(`Load average ${cpu.load_avg[0].toFixed(2)} is ${perCPU.toFixed(2)}x logical CPUs`);
    }
  }
  if (thermal.thermal_level === "Fair") {
    breakdown.thermal = 8;
    reasons.push("Thermal level is Fair");
  }
  const health = previewHealth(breakdown, reasons);

  return {
    timestamp: new Date(nowMs).toISOString(),
    host,
    health,
    cpu,
    gpu,
    memory,
    disk,
    network,
    thermal,
    bluetooth: buildBluetooth(nowMs),
    top_processes: {
      by_cpu: [...buildTopProcesses()].sort((a, b) => b.cpu_percent - a.cpu_percent),
      by_memory: buildTopProcesses(),
      limit: 8,
      status: "available",
      diagnostic: "",
    },
    media: buildMedia(),
    maintenance: buildMaintenance(),
  };
}

export async function getMonitorSnapshot(): Promise<Snapshot> {
  const snapshot = buildSnapshot();
  const awake = currentAwakeStatus();
  emitTelemetry({ snapshot: clone(snapshot), awake });
  return clone(snapshot);
}

// ---- Keep Awake ------------------------------------------------------------

function expireAwakeIfNeeded(): void {
  const aw = state.awake;
  if (aw.active && aw.expiresAt !== null && Date.now() >= aw.expiresAt) {
    state.awake = { active: false, preventDisplay: false, startedAt: null, expiresAt: null };
    emitAwake(currentAwakeStatus());
  }
}

function buildAwakeStatus(): Status {
  const aw = state.awake;
  const now = Date.now();
  const status: Status = {
    active: aw.active,
    prevent_display: aw.active ? aw.preventDisplay : false,
    remaining: aw.active && aw.expiresAt !== null ? Math.max(0, aw.expiresAt - now) * 1_000_000 : 0,
    platform: "darwin",
    supported: true,
    backend: "caffeinate",
  };
  if (aw.active && aw.startedAt !== null) status.started_at = new Date(aw.startedAt).toISOString();
  if (aw.active && aw.expiresAt !== null) status.expires_at = new Date(aw.expiresAt).toISOString();
  return status;
}

function currentAwakeStatus(): Status {
  expireAwakeIfNeeded();
  return buildAwakeStatus();
}

export async function getAwakeStatus(): Promise<Status> {
  return clone(currentAwakeStatus());
}

export async function setAwake(req: SetAwakeRequestDTO): Promise<Status> {
  const request = req ?? { active: false };
  if (request.active) {
    const duration = typeof request.durationSeconds === "number" && request.durationSeconds > 0 ? request.durationSeconds : 0;
    const now = Date.now();
    state.awake = {
      active: true,
      preventDisplay: Boolean(request.preventDisplay),
      startedAt: now,
      expiresAt: duration > 0 ? now + duration * 1000 : null,
    };
  } else {
    state.awake = { active: false, preventDisplay: false, startedAt: null, expiresAt: null };
  }
  const status = buildAwakeStatus();
  emitAwake(clone(status));
  return status;
}

export async function toggleAwake(req: ToggleAwakeRequestDTO): Promise<Status> {
  const request = req ?? {};
  return setAwake({
    active: !state.awake.active,
    preventDisplay: request.preventDisplay,
    durationSeconds: request.durationSeconds,
  });
}

// ---- Main window -----------------------------------------------------------

export async function openMainWindow(view: string): Promise<void> {
  const target = view || "overview";
  state.lastOpenedView = target;
  emitNavigate(target);
}


// ---- Running Apps preview --------------------------------------------------

function previewRunningSnapshot(): RunningAppsSnapshotDTO {
  const locks = [...state.runningLocks.values()]
    .map(lock => clone(lock))
    .sort((a, b) => a.appName.localeCompare(b.appName));
  const lockedKeys = new Set(locks.map(lock => lock.lockKey));
  const apps = state.runningApps
    .filter(app => app.type === "foreground")
    .map(app => ({ ...clone(app), locked: lockedKeys.has(app.lockKey) }));
  const groups = new Map<string, { locked: boolean; protected: boolean; bytes: number }>();
  for (const app of apps) {
    const key = app.lockKey || `pid:${app.pid}`;
    let group = groups.get(key);
    if (!group) {
      group = { locked: false, protected: false, bytes: 0 };
      groups.set(key, group);
    }
    group.locked = group.locked || app.locked;
    group.protected = group.protected || app.protected;
    group.bytes += app.rssBytes;
  }
  const summary: RunningAppsSummaryDTO = {
    total: groups.size,
    locked: 0,
    protected: 0,
    unlocked: 0,
    reclaimableBytes: 0,
  };
  for (const group of groups.values()) {
    if (group.locked) summary.locked++;
    if (group.protected) summary.protected++;
    if (!group.locked && !group.protected) {
      summary.unlocked++;
      summary.reclaimableBytes += group.bytes;
    }
  }
  return {
    apps,
    locks,
    summary,
    supported: true,
    platform: "darwin",
    scannedAt: nowIso(),
  };
}

function previewRunningKey(req: SetAppLockRequestDTO): string {
  if (req.lockKey) return req.lockKey;
  if (req.pid) {
    const match = state.runningApps.find(app => app.pid === req.pid);
    if (match) return match.lockKey;
  }
  return "";
}

export async function getRunningApps(): Promise<RunningAppsSnapshotDTO> {
  return previewRunningSnapshot();
}

export async function setAppLock(req: SetAppLockRequestDTO): Promise<RunningAppsSnapshotDTO> {
  const key = previewRunningKey(req);
  if (req.locked) {
    const app = state.runningApps.find(candidate => candidate.lockKey === key && candidate.type === "foreground");
    if (!app) throw new Error(`running app not found: ${key || req.pid || "unknown"}`);
    if (!state.runningLocks.has(key)) {
      state.runningLocks.set(key, {
        lockKey: key,
        bundleId: app.bundleId,
        appName: app.name,
        bundlePath: app.bundlePath,
        createdAt: nowIso(),
      });
    }
  } else {
    if (!key) throw new Error("lock key is required");
    state.runningLocks.delete(key);
  }
  const snapshot = previewRunningSnapshot();
  emitRunningApps(snapshot);
  return snapshot;
}

export async function lockCurrentApps(req: LockCurrentAppsRequestDTO): Promise<RunningAppsSnapshotDTO> {
  const excluded = new Set(req.excludeKeys ?? []);
  const now = nowIso();
  for (const app of state.runningApps) {
    if (app.type !== "foreground" || app.protected || excluded.has(app.lockKey) || state.runningLocks.has(app.lockKey)) {
      continue;
    }
    state.runningLocks.set(app.lockKey, {
      lockKey: app.lockKey,
      bundleId: app.bundleId,
      appName: app.name,
      bundlePath: app.bundlePath,
      createdAt: now,
    });
  }
  const snapshot = previewRunningSnapshot();
  emitRunningApps(snapshot);
  return snapshot;
}

export async function sweepApps(req: SweepAppsRequestDTO): Promise<SweepReportDTO> {
  const dryRun = Boolean(req.dryRun);
  const force = Boolean(req.force);
  const only = new Set(req.onlyKeys ?? []);
  const excluded = new Set(req.excludeKeys ?? []);
  const locks = previewRunningSnapshot();
  const lockedKeys = new Set(locks.locks.map(lock => lock.lockKey));
  const targets: RunningAppDTO[] = [];
  const skipped: SweepSkippedDTO[] = [];
  for (const app of state.runningApps) {
    if (app.type !== "foreground") {
      skipped.push({ app: clone(app), reason: "not_foreground" });
    } else if (app.protected) {
      skipped.push({ app: clone(app), reason: "protected", detail: app.protectReason });
    } else if (lockedKeys.has(app.lockKey)) {
      skipped.push({ app: clone(app), reason: "locked", detail: app.lockKey });
    } else if (excluded.has(app.lockKey)) {
      skipped.push({ app: clone(app), reason: "excluded", detail: app.lockKey });
    } else if (only.size > 0 && !only.has(app.lockKey)) {
      skipped.push({ app: clone(app), reason: "not_selected", detail: app.lockKey });
    } else {
      targets.push({ ...clone(app), locked: false });
    }
  }
  const timeoutMs = req.timeoutMs && req.timeoutMs > 0 ? req.timeoutMs : force ? 1500 : 3000;
  const report: SweepReportDTO = {
    dryRun,
    supported: true,
    force,
    timeoutMs,
    targets,
    skipped,
    results: [],
    needsAttention: [],
    terminated: 0,
    forceQuit: 0,
    alreadyExited: 0,
    failed: 0,
  };
  if (dryRun) return report;

  const removed = new Set<number>();
  const results: SweepResultDTO[] = [];
  for (const target of targets) {
    if (!force && target.lockKey === "bundle:com.preview.stuck") {
      const result: SweepResultDTO = {
        pid: target.pid,
        lockKey: target.lockKey,
        status: "needs_attention",
        detail: "still running after graceful quit",
      };
      results.push(result);
      report.needsAttention.push(result);
      continue;
    }
    const status = force ? "force_quit" : "terminated";
    results.push({ pid: target.pid, lockKey: target.lockKey, status });
    removed.add(target.pid);
    if (force) report.forceQuit++;
    else report.terminated++;
  }
  report.results = results;
  if (removed.size > 0) {
    state.runningApps = state.runningApps.filter(app => !removed.has(app.pid));
  }
  emitRunningApps(previewRunningSnapshot());
  return report;
}
