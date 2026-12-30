import type { components } from "../api/v1.gen";

/** ReportRequest is the report a conversion was asked to read, as createInventory was sent it. */
export type ReportRequest = components["schemas"]["CreateInventoryReportRequest"];

const key = (inventoryID: string) => `varve:started-report:${inventoryID}`;

/**
 * rememberReport keeps, for this browser tab, the report an inventory was started from. The API
 * names an inventory's report only once it completed, so a failed import could otherwise neither
 * say what it read nor be asked for again.
 */
export function rememberReport(inventoryID: string, report: ReportRequest) {
  try { window.sessionStorage.setItem(key(inventoryID), JSON.stringify(report)); } catch { /* The import runs without it. */ }
}

/** startedReport is the report this tab started an inventory from; null when it started none. */
export function startedReport(inventoryID: string): ReportRequest | null {
  try {
    const kept = window.sessionStorage.getItem(key(inventoryID));
    return kept === null ? null : JSON.parse(kept) as ReportRequest;
  } catch {
    return null;
  }
}
