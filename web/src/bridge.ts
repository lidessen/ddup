// Typed access to the 17 MyGo Bridge methods and 5 DDUP events. When the
// MyGo runtime is unavailable (plain browser, dev preview, unit tests) every
// call and subscription transparently falls back to preview-bridge.ts.

import * as preview from "./preview-bridge";
import type {
  ConfigViewDTO,
  ExecuteReportDTO,
  ExecuteRequestDTO,
  HistoryQueryDTO,
  HistoryResponseDTO,
  LockCurrentAppsRequestDTO,
  PlanDTO,
  PlanRequestDTO,
  ProgressEventDTO,
  RegistryViewDTO,
  RunningAppsSnapshotDTO,
  SaveConfigRequestDTO,
  SaveConfigResultDTO,
  ScanReportDTO,
  ScanRequestDTO,
  SetAppLockRequestDTO,
  SetAwakeRequestDTO,
  Snapshot,
  Status,
  SweepAppsRequestDTO,
  SweepReportDTO,
  TelemetryEventDTO,
  ToggleAwakeRequestDTO,
} from "./types";

export type BridgeMode = "live" | "preview";

/** True when the page is hosted by a MyGo window with the page runtime. */
export function hasLiveRuntime(): boolean {
  return typeof window !== "undefined" && Boolean(window.mygo && typeof window.mygo.call === "function");
}

/** Dev preview switches: ?preview or ?reference. */
export function isPreviewSearch(search = typeof location !== "undefined" ? location.search : ""): boolean {
  const params = new URLSearchParams(search);
  return params.has("preview") || params.has("reference");
}

function isDev(): boolean {
  try {
    return Boolean(import.meta.env?.DEV);
  } catch {
    return false;
  }
}

/** Preview mode is used whenever window.mygo is unavailable, or in dev when
 * ?preview / ?reference is present. */
export function isPreviewMode(): boolean {
  if (isDev() && isPreviewSearch()) return true;
  return !hasLiveRuntime();
}

export function bridgeMode(): BridgeMode {
  return isPreviewMode() ? "preview" : "live";
}

async function callLive<T>(method: string, ...args: unknown[]): Promise<T> {
  const mygo = typeof window !== "undefined" ? window.mygo : undefined;
  if (!mygo || typeof mygo.call !== "function") {
    throw new Error("MyGo runtime unavailable");
  }
  return mygo.call<T>(method, ...args);
}

export interface DdupBridge {
  scan(req: ScanRequestDTO): Promise<ScanReportDTO>;
  plan(req: PlanRequestDTO): Promise<PlanDTO>;
  executeCleanup(req: ExecuteRequestDTO): Promise<ExecuteReportDTO>;
  executeUpgrade(req: ExecuteRequestDTO): Promise<ExecuteReportDTO>;
  getRegistry(): Promise<RegistryViewDTO>;
  getConfig(): Promise<ConfigViewDTO>;
  validateAndSaveConfig(req: SaveConfigRequestDTO): Promise<SaveConfigResultDTO>;
  getHistory(req: HistoryQueryDTO): Promise<HistoryResponseDTO>;
  getMonitorSnapshot(): Promise<Snapshot>;
  getAwakeStatus(): Promise<Status>;
  setAwake(req: SetAwakeRequestDTO): Promise<Status>;
  toggleAwake(req: ToggleAwakeRequestDTO): Promise<Status>;
  openMainWindow(view: string): Promise<void>;
  getRunningApps(): Promise<RunningAppsSnapshotDTO>;
  setAppLock(req: SetAppLockRequestDTO): Promise<RunningAppsSnapshotDTO>;
  lockCurrentApps(req: LockCurrentAppsRequestDTO): Promise<RunningAppsSnapshotDTO>;
  sweepApps(req: SweepAppsRequestDTO): Promise<SweepReportDTO>;
}

export const bridge: DdupBridge = {
  scan: req => (isPreviewMode() ? preview.scan(req) : callLive<ScanReportDTO>("Bridge.Scan", req)),
  plan: req => (isPreviewMode() ? preview.plan(req) : callLive<PlanDTO>("Bridge.Plan", req)),
  executeCleanup: req =>
    isPreviewMode() ? preview.executeCleanup(req) : callLive<ExecuteReportDTO>("Bridge.ExecuteCleanup", req),
  executeUpgrade: req =>
    isPreviewMode() ? preview.executeUpgrade(req) : callLive<ExecuteReportDTO>("Bridge.ExecuteUpgrade", req),
  getRegistry: () => (isPreviewMode() ? preview.getRegistry() : callLive<RegistryViewDTO>("Bridge.GetRegistry")),
  getConfig: () => (isPreviewMode() ? preview.getConfig() : callLive<ConfigViewDTO>("Bridge.GetConfig")),
  validateAndSaveConfig: req =>
    isPreviewMode()
      ? preview.validateAndSaveConfig(req)
      : callLive<SaveConfigResultDTO>("Bridge.ValidateAndSaveConfig", req),
  getHistory: req => (isPreviewMode() ? preview.getHistory(req) : callLive<HistoryResponseDTO>("Bridge.GetHistory", req)),
  getMonitorSnapshot: () =>
    isPreviewMode() ? preview.getMonitorSnapshot() : callLive<Snapshot>("Bridge.GetMonitorSnapshot"),
  getAwakeStatus: () => (isPreviewMode() ? preview.getAwakeStatus() : callLive<Status>("Bridge.GetAwakeStatus")),
  setAwake: req => (isPreviewMode() ? preview.setAwake(req) : callLive<Status>("Bridge.SetAwake", req)),
  toggleAwake: req => (isPreviewMode() ? preview.toggleAwake(req) : callLive<Status>("Bridge.ToggleAwake", req)),
  openMainWindow: view =>
    isPreviewMode() ? preview.openMainWindow(view) : callLive<void>("Bridge.OpenMainWindow", view),
  getRunningApps: () =>
    isPreviewMode() ? preview.getRunningApps() : callLive<RunningAppsSnapshotDTO>("Bridge.GetRunningApps"),
  setAppLock: req =>
    isPreviewMode() ? preview.setAppLock(req) : callLive<RunningAppsSnapshotDTO>("Bridge.SetAppLock", req),
  lockCurrentApps: req =>
    isPreviewMode()
      ? preview.lockCurrentApps(req)
      : callLive<RunningAppsSnapshotDTO>("Bridge.LockCurrentApps", req),
  sweepApps: req =>
    isPreviewMode() ? preview.sweepApps(req) : callLive<SweepReportDTO>("Bridge.SweepApps", req),
};

export const scan = (req: ScanRequestDTO): Promise<ScanReportDTO> => bridge.scan(req);
export const plan = (req: PlanRequestDTO): Promise<PlanDTO> => bridge.plan(req);
export const executeCleanup = (req: ExecuteRequestDTO): Promise<ExecuteReportDTO> => bridge.executeCleanup(req);
export const executeUpgrade = (req: ExecuteRequestDTO): Promise<ExecuteReportDTO> => bridge.executeUpgrade(req);
export const getRegistry = (): Promise<RegistryViewDTO> => bridge.getRegistry();
export const getConfig = (): Promise<ConfigViewDTO> => bridge.getConfig();
export const validateAndSaveConfig = (req: SaveConfigRequestDTO): Promise<SaveConfigResultDTO> =>
  bridge.validateAndSaveConfig(req);
export const getHistory = (req: HistoryQueryDTO): Promise<HistoryResponseDTO> => bridge.getHistory(req);
export const getMonitorSnapshot = (): Promise<Snapshot> => bridge.getMonitorSnapshot();
export const getAwakeStatus = (): Promise<Status> => bridge.getAwakeStatus();
export const setAwake = (req: SetAwakeRequestDTO): Promise<Status> => bridge.setAwake(req);
export const toggleAwake = (req: ToggleAwakeRequestDTO): Promise<Status> => bridge.toggleAwake(req);
export const openMainWindow = (view: string): Promise<void> => bridge.openMainWindow(view);
export const getRunningApps = (): Promise<RunningAppsSnapshotDTO> => bridge.getRunningApps();
export const setAppLock = (req: SetAppLockRequestDTO): Promise<RunningAppsSnapshotDTO> => bridge.setAppLock(req);
export const lockCurrentApps = (req: LockCurrentAppsRequestDTO): Promise<RunningAppsSnapshotDTO> =>
  bridge.lockCurrentApps(req);
export const sweepApps = (req: SweepAppsRequestDTO): Promise<SweepReportDTO> => bridge.sweepApps(req);

function subscribeLive<T>(eventName: string, listener: (payload: T) => void): () => void {
  const mygo = typeof window !== "undefined" ? window.mygo : undefined;
  if (!mygo || typeof mygo.on !== "function") return () => {};
  return mygo.on<T>(eventName, listener);
}

export function onProgress(listener: (payload: ProgressEventDTO) => void): () => void {
  return isPreviewMode() ? preview.onProgress(listener) : subscribeLive("ddup:progress", listener);
}

export function onTelemetry(listener: (payload: TelemetryEventDTO) => void): () => void {
  return isPreviewMode() ? preview.onTelemetry(listener) : subscribeLive("ddup:telemetry", listener);
}

export function onAwake(listener: (payload: Status) => void): () => void {
  return isPreviewMode() ? preview.onAwake(listener) : subscribeLive("ddup:awake", listener);
}

export function onNavigate(listener: (payload: string) => void): () => void {
  return isPreviewMode() ? preview.onNavigate(listener) : subscribeLive("ddup:navigate", listener);
}

export function onRunningApps(listener: (payload: RunningAppsSnapshotDTO) => void): () => void {
  return isPreviewMode() ? preview.onRunningApps(listener) : subscribeLive("ddup:running-apps", listener);
}

export const events = { onProgress, onTelemetry, onAwake, onNavigate, onRunningApps } as const;

/** Seed GPU utilization history for the preview sparkline; live mode starts
 * from genuinely observed samples only. */
export function initialGpuHistory(): number[] {
  return isPreviewMode() ? preview.getPreviewGpuHistorySeed() : [];
}
