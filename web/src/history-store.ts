// Audit history state with client-side kind/status/search filtering.

import { derived, signal } from "meowjsx/signal";
import * as bridgeApi from "./bridge";
import {
  EMPTY_HISTORY_FILTERS,
  errorMessage,
  filterAuditRecords,
  type HistoryFilterState,
} from "./format";
import type { AuditRecord, HistoryResponseDTO } from "./types";

export const historyResponse = signal<HistoryResponseDTO | null>(null);
export const historyLoading = signal(false);
export const historyError = signal("");
export const historyFilters = signal<HistoryFilterState>({ ...EMPTY_HISTORY_FILTERS });

export const filteredHistoryRecords = derived<AuditRecord[]>(() =>
  filterAuditRecords(historyResponse.value?.records ?? [], historyFilters.value),
);

export async function loadHistory(): Promise<HistoryResponseDTO | null> {
  if (historyLoading.value) return null;
  historyLoading.value = true;
  historyError.value = "";
  try {
    const response = await bridgeApi.getHistory({ limit: 100 });
    historyResponse.value = response;
    return response;
  } catch (error) {
    historyError.value = errorMessage(error, "Could not load history");
    return null;
  } finally {
    historyLoading.value = false;
  }
}

export function setHistoryFilter(patch: Partial<HistoryFilterState>): void {
  historyFilters.value = { ...historyFilters.value, ...patch };
}

export function resetHistoryFilters(): void {
  historyFilters.value = { ...EMPTY_HISTORY_FILTERS };
}

/** Resets all history state (used by tests). */
export function resetHistoryState(): void {
  historyResponse.value = null;
  historyLoading.value = false;
  historyError.value = "";
  historyFilters.value = { ...EMPTY_HISTORY_FILTERS };
}
