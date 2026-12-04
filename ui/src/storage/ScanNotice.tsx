import { useRouter } from "@tanstack/react-router";
import { X } from "lucide-react";
import { useEffect, useState } from "react";
import { Button } from "../components/ui/button";
import { SETUP_HREF } from "../navigation";
import type { KeptScan } from "./MachineSetup";

/**
 * ScanSummary is what a machine's page says once about the scan that ended on it: the result's
 * own sentence of what happened, how many entries failed and markers were not written, and
 * whether the scan was the guided first run, whose notice ends with the next step.
 */
export type ScanSummary = { heading: string; failed: number; markersFailed: number; guided: boolean };


// The scan this page load last finished on the setup page, whether its notice is armed and not
// yet shown, and whether the notice's link asked the setup page to open its result. None of it
// outlives the page load.
let last: { kept: KeptScan; machine: string; summary: ScanSummary } | undefined;
let noticePending = false;
let resultRequested = false;

/** keepScan keeps a finished scan for the notice's link to reopen; its notice waits to be armed. */
export function keepScan(scan: { kept: KeptScan; machine: string; summary: ScanSummary }) {
  last = scan;
  noticePending = false;
  resultRequested = false;
}

/**
 * armNotice makes the kept scan's machine page mention it once: only when the setup page opens
 * that machine from the scan, so another way to the page shows nothing from an abandoned scan.
 */
export function armNotice() {
  noticePending = last !== undefined;
}

/** requestedResult is the kept scan the notice's link asked the setup page to open, if it did. */
export function requestedResult(): KeptScan | undefined {
  return resultRequested ? last?.kept : undefined;
}

/** clearResultRequest makes the next visit to the setup page open the list again. */
export function clearResultRequest() {
  resultRequested = false;
}

/** pendingNotice is the summary a machine's page shows when the last scan ended on it and was not mentioned yet. */
function pendingNotice(machine: string): ScanSummary | undefined {
  return noticePending && last?.machine === machine ? last.summary : undefined;
}

/**
 * ScanNotice is one line at the top of a machine's page, shown once after the setup page opened
 * it from a scan: the result's sentence of what happened, what could not be scanned or marked,
 * and a link to the setup page's result, *See why* when something failed and *Details*
 * otherwise; after the guided first run, one more sentence says what to do next. It is gone
 * once dismissed, and when the page is opened again.
 */
export function ScanNotice({ machine }: { machine: string }) {
  const router = useRouter();
  // The summary belongs to the machine it was kept for; another machine's page has none.
  const [shown, setShown] = useState(() => ({ machine, summary: pendingNotice(machine) }));
  if (shown.machine !== machine) setShown({ machine, summary: pendingNotice(machine) });
  useEffect(() => {
    if (last?.machine === machine) noticePending = false;
  }, [machine]);

  const summary = shown.machine === machine ? shown.summary : undefined;
  if (!summary) return null;

  const problems = [
    ...(summary.failed > 0 ? [`${summary.failed.toLocaleString()} could not be scanned.`] : []),
    ...(summary.markersFailed > 0 ? [`${summary.markersFailed.toLocaleString()} ${summary.markersFailed === 1 ? "marker" : "markers"} could not be written.`] : []),
  ];
  function openResult() {
    resultRequested = true;
    void router.navigate({ to: SETUP_HREF });
  }

  return <div aria-label="Scan finished" className="scan-notice" role="status">
    <div className="scan-notice-text">
      <p>
        {[summary.heading, ...problems].join(" ")}
        {" "}<Button className="header-link" onClick={openResult} variant="link">{problems.length > 0 ? "See why" : "Details"}</Button>
      </p>
      {summary.guided && <p>Open a place below to browse its folders.</p>}
    </div>
    <Button aria-label="Dismiss" onClick={() => setShown({ machine, summary: undefined })} size="icon-sm" variant="ghost"><X /></Button>
  </div>;
}
