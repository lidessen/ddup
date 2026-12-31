// Shared operation progress and the app-level MyGo event subscription bundle.

import { signal } from "meowjsx/signal";
import * as bridgeApi from "./bridge";
import { errorMessage, formatBytes } from "./format";
import { applyNavigateEvent } from "./navigation";
import { applyRunningAppsSnapshot } from "./running-store";
import { applyAwake, applyTelemetryEvent } from "./telemetry-store";
import type { ProgressEventDTO } from "./types";

export const progress = signal<ProgressEventDTO | null>(null);
export const progressError = signal("");
export const activeOperation = signal<string | null>(null);
export const progressOperation = signal<string | null>(null);

/** Marks the start of a streamed operation; progress events received before
 * the next begin are attributed to it. */
export function beginOperation(operation: string): void {
  activeOperation.value = operation;
  progressOperation.value = operation;
  progress.value = null;
  progressError.value = "";
}

export function endOperation(operation: string): void {
  if (activeOperation.value === operation) activeOperation.value = null;
}

export function resetProgress(): void {
  progress.value = null;
  progressError.value = "";
  progressOperation.value = null;
}

export function progressPercent(event: ProgressEventDTO | null): number {
  if (!event) return 0;
  if (event.total <= 0) return event.completed > 0 ? 100 : 0;
  return Math.min(100, Math.max(0, (event.completed / event.total) * 100));
}

export function progressLabel(event: ProgressEventDTO | null, idleLabel = "Working…"): string {
  if (!event) return idleLabel;
  const parts: string[] = [];
  if (event.phase === "execute") {
    parts.push(event.kind === "upgrade" ? "Upgrading" : "Cleaning");
  } else if (event.phase === "scan") {
    parts.push(event.kind === "upgrade" ? "Scanning upgrades" : event.kind === "cleanup" ? "Scanning cleanup" : "Scanning all");
  } else {
    parts.push(statusWord(event.phase));
  }
  if (event.completed > 0 || event.total > 0) parts.push(`${event.completed}/${event.total}`);
  if (event.entryName) parts.push(event.entryName);
  if (event.bytes > 0) parts.push(formatBytes(event.bytes));
  if (event.cached) parts.push("cached");
  if (event.message) parts.push(event.message);
  if (event.error) parts.push(event.error);
  return parts.join(" · ");
}

function statusWord(phase: string): string {
  if (!phase) return "Working";
  return phase.charAt(0).toUpperCase() + phase.slice(1);
}

/** Subscribes to the five bridge events. Returns a cleanup that detaches
 * every listener. */
export function installEventSubscriptions(): () => void {
  const disposers: (() => void)[] = [
    bridgeApi.onProgress(event => {
      if (activeOperation.value) {
        progressOperation.value = activeOperation.value;
        progress.value = event;
        if (event.error) progressError.value = event.error;
      }
    }),
    bridgeApi.onTelemetry(event => applyTelemetryEvent(event)),
    bridgeApi.onAwake(status => applyAwake(status)),
    bridgeApi.onNavigate(view => applyNavigateEvent(view)),
    bridgeApi.onRunningApps(snapshot => applyRunningAppsSnapshot(snapshot)),
  ];
  return () => {
    for (const dispose of disposers) {
      try {
        dispose();
      } catch (error) {
        progressError.value = errorMessage(error, "Could not detach event listener");
      }
    }
  };
}

/** Resets progress state (used by tests). */
export function resetOperationsState(): void {
  progress.value = null;
  progressError.value = "";
  activeOperation.value = null;
  progressOperation.value = null;
}
