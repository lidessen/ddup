// Overview "Scan All" state. Maintenance totals themselves come from the
// telemetry snapshot.

import { signal } from "meowjsx/signal";
import * as bridgeApi from "./bridge";
import { errorMessage } from "./format";
import { beginOperation, endOperation } from "./operations-store";
import { refreshTelemetry } from "./telemetry-store";
import type { ScanReportDTO } from "./types";

export const scanAllRunning = signal(false);
export const scanAllReport = signal<ScanReportDTO | null>(null);
export const scanAllError = signal("");

export async function runScanAll(): Promise<ScanReportDTO | null> {
  if (scanAllRunning.value) return null;
  scanAllRunning.value = true;
  scanAllError.value = "";
  beginOperation("scan-all");
  try {
    const report = await bridgeApi.scan({});
    scanAllReport.value = report;
    await refreshTelemetry();
    return report;
  } catch (error) {
    scanAllError.value = errorMessage(error, "Scan failed");
    return null;
  } finally {
    endOperation("scan-all");
    scanAllRunning.value = false;
  }
}

export function resetMaintenanceState(): void {
  scanAllRunning.value = false;
  scanAllReport.value = null;
  scanAllError.value = "";
}
