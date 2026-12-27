// Live telemetry and Keep Awake state shared by all surfaces.

import { derived, signal } from "meowjsx/signal";
import * as bridgeApi from "./bridge";
import { awakeRemainingLabel, errorMessage } from "./format";
import { keepAwakeDefaults } from "./settings-store";
import type { Snapshot, Status, TelemetryEventDTO } from "./types";

export const GPU_HISTORY_LIMIT = 24;

export const snapshot = signal<Snapshot | null>(null);
export const awake = signal<Status | null>(null);
export const gpuHistory = signal<number[]>([]);
export const monitorError = signal("");
export const awakeError = signal("");
export const awakeBusy = signal(false);
export const awakeDuration = signal<number>(0);
export const awakePreventDisplay = signal<boolean>(false);
export const nowTick = signal<number>(Date.now());
export const lastTelemetryAt = signal<number>(0);

export const hasSnapshot = derived(() => snapshot.value !== null);
export const awakeActive = derived(() => Boolean(awake.value?.active));
export const awakeSupported = derived(() => (awake.value ? awake.value.supported : true));
export const awakeControlsDisabled = derived(
  () => awakeBusy.value || (awake.value !== null && !awake.value.supported),
);
export const awakeRemainingText = derived(() => awakeRemainingLabel(awake.value, nowTick.value));

export function appendGpuSample(value: number): void {
  const next = [...gpuHistory.value, value];
  if (next.length > GPU_HISTORY_LIMIT) next.splice(0, next.length - GPU_HISTORY_LIMIT);
  gpuHistory.value = next;
}

/** Applies a monitor snapshot. Duplicate timestamps (e.g. a telemetry event
 * racing the polling fetch) do not append the same GPU sample twice. */
export function applySnapshot(next: Snapshot): void {
  const current = snapshot.value;
  const duplicate = Boolean(current && current.timestamp === next.timestamp);
  if (!duplicate) {
    if (gpuHistory.value.length === 0) {
      const seed = bridgeApi.initialGpuHistory();
      if (seed.length > 0) gpuHistory.value = seed.slice(-GPU_HISTORY_LIMIT);
    }
    const gpu = next.gpu;
    if (gpu.status !== "unavailable" && gpu.utilization_percent !== null && Number.isFinite(gpu.utilization_percent)) {
      appendGpuSample(gpu.utilization_percent);
    }
  }
  snapshot.value = next;
  monitorError.value = "";
}

export function applyAwake(status: Status): void {
  awake.value = status;
  awakeError.value = "";
}

export function applyTelemetryEvent(payload: TelemetryEventDTO): void {
  lastTelemetryAt.value = Date.now();
  applySnapshot(payload.snapshot);
  applyAwake(payload.awake);
}

export async function refreshTelemetry(): Promise<void> {
  try {
    const [nextSnapshot, status] = await Promise.all([
      bridgeApi.getMonitorSnapshot(),
      bridgeApi.getAwakeStatus(),
    ]);
    lastTelemetryAt.value = Date.now();
    applySnapshot(nextSnapshot);
    applyAwake(status);
  } catch (error) {
    monitorError.value = errorMessage(error, "Telemetry is unavailable");
  }
}

export async function refreshSnapshot(): Promise<void> {
  try {
    applySnapshot(await bridgeApi.getMonitorSnapshot());
    lastTelemetryAt.value = Date.now();
  } catch (error) {
    monitorError.value = errorMessage(error, "Telemetry is unavailable");
  }
}

export async function refreshAwake(): Promise<void> {
  try {
    applyAwake(await bridgeApi.getAwakeStatus());
  } catch (error) {
    awakeError.value = errorMessage(error, "Keep Awake status is unavailable");
  }
}

export function tickClock(now = Date.now()): void {
  nowTick.value = now;
}

/** Sets the duration used by the Overview card and popover quick picker.
 * When Keep Awake is active the running assertion is updated in place. */
export async function setAwakeControlDuration(seconds: number): Promise<void> {
  const safe = Number.isFinite(seconds) && seconds > 0 ? Math.floor(seconds) : 0;
  awakeDuration.value = safe;
  if (awake.value?.active) {
    await applyAwakeOptions(true);
  }
}

export async function setAwakePreventDisplay(preventDisplay: boolean): Promise<void> {
  awakePreventDisplay.value = preventDisplay;
  if (awake.value?.active) {
    await applyAwakeOptions(true);
  }
}

/** Resets the card/popover controls to the persisted Keep Awake defaults. */
export function resetAwakeControlsToDefaults(): void {
  awakeDuration.value = keepAwakeDefaults.value.durationSeconds;
  awakePreventDisplay.value = keepAwakeDefaults.value.preventDisplay;
}

async function applyAwakeOptions(active: boolean): Promise<Status | null> {
  if (awakeBusy.value) return null;
  awakeBusy.value = true;
  try {
    const status = await bridgeApi.setAwake({
      active,
      preventDisplay: awakePreventDisplay.value,
      durationSeconds: awakeDuration.value,
    });
    applyAwake(status);
    return status;
  } catch (error) {
    awakeError.value = errorMessage(error, "Keep Awake failed");
    return null;
  } finally {
    awakeBusy.value = false;
  }
}

/** Starts or stops Keep Awake using the card/popover selected options. */
export async function setKeepAwakeActive(active: boolean): Promise<Status | null> {
  return applyAwakeOptions(active);
}

export async function toggleKeepAwake(): Promise<Status | null> {
  return applyAwakeOptions(!awake.value?.active);
}

/** Header quick switch: flips Keep Awake using the persisted defaults. */
export async function quickToggleAwake(): Promise<Status | null> {
  if (awakeBusy.value) return null;
  awakeBusy.value = true;
  try {
    const defaults = keepAwakeDefaults.value;
    const status = await bridgeApi.toggleAwake({
      preventDisplay: defaults.preventDisplay,
      durationSeconds: defaults.durationSeconds,
    });
    applyAwake(status);
    return status;
  } catch (error) {
    awakeError.value = errorMessage(error, "Keep Awake failed");
    return null;
  } finally {
    awakeBusy.value = false;
  }
}

/** Resets all in-memory telemetry state (used by tests). */
export function resetTelemetryState(): void {
  snapshot.value = null;
  awake.value = null;
  gpuHistory.value = [];
  monitorError.value = "";
  awakeError.value = "";
  awakeBusy.value = false;
  awakeDuration.value = 0;
  awakePreventDisplay.value = false;
  lastTelemetryAt.value = 0;
  nowTick.value = Date.now();
}
