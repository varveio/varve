import type { QueryClient } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import { type ReactNode, useState } from "react";
import { type Inventory, inventoryQuery } from "../api/v1/inventories";
import { getPath, observationOf } from "../api/v1/paths";
import { APIFailure, type ErrorBody } from "../api/v1/request";
import { LocationLink } from "../components/LocationLink";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { POLL_INTERVAL } from "../inventories/InventoryPanel";
import { filesystemSize, inventoryState, isActive, sizeInLine } from "../inventories/model";
import { ScanProgress, useNow } from "../inventories/ScanProgress";
import { inventoriesHref } from "../navigation";
import { type Exclusions, pathRowFromRegistration } from "../explorer/legacyRows";
import { readGaps } from "../paths/coverage";
import { apparentSizeFact, formatBytes } from "../paths/metrics";
import { ReadGaps } from "../paths/Observation";
import { useFilesystemHref } from "./addresses";

/**
 * A listing run is one Filesystem brought up to date the way first run scans it and a Refresh
 * that lists anew does: a new inventory, followed while it lists, then the Filesystem's root
 * refreshed from it once it completes. This module holds its states, the following and
 * measuring, and the progress strip and rows both pages show.
 */

/**
 * FailedStep is the step a run stopped at: `follow` when reading its listing's inventory failed,
 * `measure` when its listing was not put in use, `read` when reading the root's recorded total
 * afterwards failed.
 */
export type FailedStep = "add" | "list" | "follow" | "listing" | "measure" | "read";

/** Listed is what a listing reported so far: its entries and, when known, their two sizes. */
type Listed = { entries: number | null; listedBytes: number | null; listedAllocated: number | null };

/**
 * NoTotal says why a completed listing gave the record no total: this server does not refresh
 * from an inventory, or the root's observation has no figures.
 */
export type NoTotal = "unmeasured" | "unreported";

/**
 * RunState is one Filesystem's way through a run: added as a Filesystem (first run only),
 * listed into an inventory, then measured from the observation that putting the inventory in use
 * gave its root. A listing knows `since`, when it was requested, in milliseconds since the epoch.
 * A run ends `measured` with the root's two sizes and file count and what its listing could not
 * open (`exclusions`); `listed` when its listing completed but gave no total, for `reason`, with the
 * count of entries the root's observation says it could not open (`unread`); `started`
 * when this server does not
 * let the page follow the listing; or `failed`, with `foreignMarker` the ID when an add was
 * refused because the volume's marker names a Filesystem the record does not have, as another
 * record's does.
 */
export type RunState =
  | { step: "waiting" }
  | { step: "adding" }
  | ({ step: "listing"; id: string; since: number } & Listed)
  | ({ step: "measuring"; id: string } & Listed)
  | ({ step: "measured"; id: string; bytes: number | null; allocated: number | null; count: number; exclusions: Exclusions | null } & Listed)
  | ({ step: "listed"; id: string; reason: NoTotal; unread: number } & Listed)
  | { step: "started"; id: string }
  | { step: "failed"; at: FailedStep; message: string; id?: string };

/** Started is a Filesystem whose listing was requested, and when. */
export type Started = { id: string; inventoryID: string; since: number };

/** listedSoFar is what an inventory's latest progress sample says was listed. */
export function listedSoFar(inventory: Inventory): Listed {
  const progress = inventory.progress;
  return { entries: progress?.entry_count ?? null, listedBytes: progress?.size_bytes ?? null, listedAllocated: progress?.allocated_bytes ?? null };
}

/**
 * followListing reads a started listing every POLL_INTERVAL while it is active, as the
 * inventory strip does, then reads the Filesystem's root once, whose observation putting the
 * listing in use gave it. It never throws, and stops when `alive` says the page has gone. A
 * listing that completed but is not reported in use fails the run without that read.
 */
export async function followListing(queryClient: QueryClient, started: Started, { alive, canFollow, canMeasure, setState }: {
  alive(): boolean;
  /** The server lets the page read the inventory (`inventories.read`). */
  canFollow: boolean;
  /** The server refreshes from an inventory (`inventories.refresh`). */
  canMeasure: boolean;
  setState(state: RunState): void;
}): Promise<void> {
  const { id, inventoryID, since } = started;
  if (!canFollow) return setState({ step: "started", id });

  let inventory: Inventory;
  try {
    for (;;) {
      inventory = await queryClient.fetchQuery({ ...inventoryQuery(inventoryID), staleTime: 0 });
      if (!alive()) return;
      if (!isActive(inventory.status)) break;
      setState({ step: "listing", id, since, ...listedSoFar(inventory) });
      await new Promise((resolve) => setTimeout(resolve, POLL_INTERVAL));
    }
  } catch (error) {
    // A failed read says nothing of the listing; the server's message is never shown.
    return setState({ step: "failed", at: "follow", message: UNREAD_INVENTORY, id });
  }
  if (inventory.status !== "completed") {
    const message = inventory.status === "failed" ? inventoryProblem(inventory) : `The listing ended ${inventory.status}.`;
    return setState({ step: "failed", at: "listing", message, id });
  }
  if (!inventory.in_use) {
    return setState({ step: "failed", at: "measure", message: inventory.use_error ? inventoryProblem(inventory) : "Its listing is not in use.", id });
  }
  const listed = listedSoFar(inventory);
  if (!canMeasure) return setState({ step: "listed", id, reason: "unmeasured", unread: 0, ...listed });

  setState({ step: "measuring", id, ...listed });
  try {
    const root = await getPath(id, "");
    const subtree = observationOf(root)?.subtree ?? null;
    // Only figures the root's observation has are a measurement; what it could not open it says.
    const { exclusions } = pathRowFromRegistration(root);
    if (!subtree || (subtree.size_bytes === null && subtree.allocated_bytes === null)) return setState({ step: "listed", id, reason: "unreported", unread: readGaps(exclusions).unopened, ...listed });
    setState({ step: "measured", id, bytes: subtree.size_bytes, allocated: subtree.allocated_bytes, count: subtree.file_count, exclusions, ...listed });
  } catch (error) {
    setState({ step: "failed", at: "read", message: UNREAD_ROOT, id });
  }
}

/** UNREAD_INVENTORY is what a run says when its listing's inventory could not be read. */
const UNREAD_INVENTORY = "Varve could not read its inventory; the listing may still be running.";

/** UNREAD_ROOT is what a run says when its root's observation could not be read after the listing. */
const UNREAD_ROOT = "Varve could not read the root's observation.";

/**
 * inventoryProblem says why a listing failed or was not put in use in the inventory model's own
 * sentences, by the closed reason of its error, with the code where it has none; the server's
 * message is never shown.
 */
function inventoryProblem(inventory: Inventory) {
  const { detail, shown } = inventoryState(inventory);
  if (!detail) return shown ?? "";

  return /^[A-Z_]+$/.test(detail) ? `${shown} (${detail})` : `${shown} ${detail}`;
}

/**
 * refusalSentence says why a run's add or listing request failed in a fixed sentence by the
 * refusal's code, with the code; the server's message is never shown.
 */
export function refusalSentence(error: unknown) {
  if (!(error instanceof APIFailure)) return "Something went wrong.";

  if (error.code === "SLUG_REQUIRED") {
    const resource = error.body.details.resource;
    if (resource === "machine") return "The machine needs a slug because its name gives none. (SLUG_REQUIRED)";
    if (resource === "bucket") return "The Bucket needs a slug because its name gives none. (SLUG_REQUIRED)";
    if (resource === "cloud_account") return "The cloud account needs a slug because its name gives none. (SLUG_REQUIRED)";
  }

  const sentence = Object.hasOwn(refusals, error.code) ? refusals[error.code] : undefined;
  return `${sentence ?? "The server refused it."} (${error.code})`;
}

/** refusals are the sentences for the codes an add or a listing request can be refused with. */
const refusals: Partial<Record<ErrorBody["code"], string>> = {
  INVALID_REQUEST: "The server found the request invalid.",
  INVENTORY_ACTIVE: "A listing of it is already running.",
  MARKER_CONFLICT: "The marker check failed for this disk.",
  NOT_A_MOUNT: "The folder is no longer a mount.",
  NOT_IMPLEMENTED: "This server cannot list it.",
  SLUG_IN_USE: "Another resource already uses this slug.",
  SLUG_REQUIRED: "A machine, Bucket or cloud account needs a slug when its name gives none.",
  STORAGE_CONFLICT: "The record already has this storage.",
  STORAGE_NOT_FOUND: "The record no longer has it.",
  STORAGE_NOT_LISTABLE: "Varve cannot list it.",
  STORAGE_UNREACHABLE: "Varve could not reach it.",
  UNAVAILABLE: "The server is unavailable.",
};

export function count(value: number, one: string, many = `${one}s`) {
  return `${value.toLocaleString()} ${value === 1 ? one : many}`;
}

/** RunEntry is anything with a run's state, which is all the counts below read. */
type RunEntry = { state?: RunState };

export const hasEnded = (entry: RunEntry) => entry.state !== undefined && !["waiting", "adding", "listing", "measuring"].includes(entry.state.step);
export const hasFailed = (entry: RunEntry) => entry.state?.step === "failed";
const inProgress = (entry: RunEntry) => entry.state !== undefined && ["adding", "listing", "measuring"].includes(entry.state.step);

/** insideCounts says how the runs inside a row went: *1 finished*, *1 failed*, each when above zero. */
export function insideCounts(members: RunEntry[]) {
  const failed = members.filter(hasFailed).length;
  const finished = members.filter((member) => hasEnded(member) && !hasFailed(member)).length;
  return [finished > 0 && `${finished.toLocaleString()} finished`, failed > 0 && `${failed.toLocaleString()} failed`].filter((part): part is string => Boolean(part));
}

/**
 * RunStrip is the progress of every run, rows of runs each: one bar filled by the rows done, a
 * row being done when every run in it has ended, whose band moves while any run is in
 * progress, with how many rows are done beside it and how many runs failed, and the items and
 * both sizes listed so far, summed over every listing, under the `details` disclosure; the space
 * on disk is unknown while any listing that reports a length does not report it. Listings can
 * overlap, so the sum is of what was listed, not of what is stored.
 */
export function RunStrip({ details, label, noun, rows, startedAt }: {
  /** The disclosure's name, such as *Scan details*. */
  details: string;
  /** The section's accessible name. */
  label: string;
  /** What the summed figure counts, such as *items listed across scans*. */
  noun: string;
  /** Each row's runs. */
  rows: RunEntry[][];
  startedAt: number;
}) {
  const done = rows.filter((row) => row.every(hasEnded)).length;
  const all = rows.flat();
  const problems = all.filter(hasFailed).length;
  const running = all.some(inProgress);
  let entries = 0;
  let bytes: number | null = null;
  let allocated: number | null = 0;
  for (const { state } of all) {
    if (!state || !("entries" in state)) continue;
    entries += state.entries ?? 0;
    if (state.listedBytes === null) continue;
    bytes = (bytes ?? 0) + state.listedBytes;
    allocated = allocated === null || state.listedAllocated === null ? null : allocated + state.listedAllocated;
  }
  const line = [`${done.toLocaleString()} of ${count(rows.length, "place")} done`, ...(problems > 0 ? [count(problems, "problem")] : [])].join(" · ");

  return <section aria-label={label} className="setup-strip">
    <ScanProgress details={details} done={done / rows.length} entries={entries} label={line} noun={noun} rateNoun="items" running={running} size={bytes === null ? null : sizeInLine(allocated)} sizeTitle={bytes === null ? undefined : filesystemSize(bytes, allocated).title} phoneFacts={bytes === null ? undefined : apparentSizeFact(formatBytes(bytes))} startedAt={startedAt} />
  </section>;
}

/**
 * Disclosure is a row's chevron: a button named *Details for* the row that shows what folds
 * into the row in place.
 */
export function Disclosure({ name, onToggle, open }: { name: string; onToggle(): void; open: boolean }) {
  return <Button aria-expanded={open} aria-label={`Details for ${name}`} className="setup-chevron" onClick={onToggle} size="icon-sm" variant="ghost">
    <ChevronRight aria-hidden className={open ? "rotate-90" : undefined} />
  </Button>;
}

/**
 * useOpen is a row's disclosure state: closed until a failure inside it arrives, which opens it
 * whatever the person chose before; after that the person's choice holds until the next one.
 */
export function useOpen(failures: number) {
  const [chosen, setChosen] = useState<{ open: boolean; failures: number }>();
  const open = chosen && chosen.failures === failures ? chosen.open : failures > 0;
  return [open, () => setChosen({ open: !open, failures })] as const;
}

/** RunMember is a run folded into a row: its key, its title, its state and the action its state offers. */
export type RunMember = { action?: ReactNode; key: string; title: ReactNode; state?: RunState };

/**
 * RunRow is one row of runs while they go: its own run's state when it has one (`own`), else
 * how many scans are inside it, then how the runs inside it went. A failure inside opens it,
 * and the row keeps counting it when closed. `added` says the run added its Filesystems, which
 * a failure then names; `action` is what the own run's state offers.
 */
export function RunRow({ action, added, members, name, own, state, title }: {
  action?: ReactNode;
  added: boolean;
  members: RunMember[];
  /** The words the row is named by, for its disclosure. */
  name: string;
  own: boolean;
  state?: RunState;
  title: ReactNode;
}) {
  const [open, toggle] = useOpen(members.filter(hasFailed).length);
  const facts = [...(own ? [] : [`${count(members.length, "scan")} inside`]), ...insideCounts(members)];

  return <>
    <div className="setup-row">
      <span aria-hidden className="setup-check" />
      <div className="min-w-0">
        {title}
        <div className="setup-facts">
          {own && state && <RunFacts added={added} here={members.length > 0} state={state} />}
          {own && action}
          {facts.length > 0 && <p>{facts.join(" · ")}</p>}
        </div>
      </div>
      <div className="setup-end">
        {own && state && <RunBadge state={state} />}
        {members.length > 0 && <Disclosure name={name} onToggle={toggle} open={open} />}
      </div>
    </div>
    {open && members.length > 0 && <ul className="setup-list setup-inside">
      {members.map((member) => <li key={member.key}><div className="setup-row">
        <span aria-hidden className="setup-check" />
        <div className="min-w-0">
          {member.title}
          <div className="setup-facts">
            {member.state && <RunFacts added={added} state={member.state} />}
            {member.action}
          </div>
        </div>
        <div className="setup-end">{member.state && <RunBadge state={member.state} />}</div>
      </div></li>)}
    </ul>}
  </>;
}

/**
 * RunFacts is the line under a run's title: the live line of its listing while that runs, then
 * in the result's words its size once done, labelled *here* when runs inside it are shown with
 * it, with what its refresh could not open, why a finished listing has no total, or why it
 * stopped.
 */
function RunFacts({ added, here = false, state }: { added: boolean; here?: boolean; state: RunState }) {
  const filesystemHref = useFilesystemHref();
  if (state.step === "listing") return <ReadingLine state={state} />;
  if (state.step === "measured") {
    return <>
      <p title={filesystemSize(state.bytes, state.allocated).title}>{sizeLine(state, here)}</p>
      <ReadGaps exclusions={state.exclusions} href={filesystemHref(state.id)} />
    </>;
  }
  if (state.step === "listed") return <p>{listedLine(state)}</p>;
  if (state.step === "failed") return <FailureLine added={added} state={state} />;
  return null;
}

/**
 * ReadingLine is a running listing's live line under its row's title: the items and two sizes of
 * its latest progress sample, each once reported, and the time since it was requested, which
 * counts every second between samples.
 */
function ReadingLine({ state }: { state: Extract<RunState, { step: "listing" }> }) {
  const now = useNow();
  const figures: string[] = [];
  if (state.entries !== null) figures.push(count(state.entries, "item"));
  if (state.entries !== null && state.listedBytes !== null) figures.push(`${sizeInLine(state.listedAllocated)} so far`);
  figures.push(formatClock((now - state.since) / 1000));

  return <p title={state.listedBytes === null ? undefined : filesystemSize(state.listedBytes, state.listedAllocated).title}>Reading{figures.map((figure) => ` · ${figure}`).join("")}</p>;
}

/** formatClock writes a duration as a clock does, counting seconds: `0:42`, `12:05`, `1:02:05`. */
function formatClock(seconds: number) {
  const whole = Math.max(0, Math.floor(seconds));
  const pad = (value: number) => String(value).padStart(2, "0");
  const minutes = Math.floor(whole / 60);
  if (minutes < 60) return `${minutes}:${pad(whole % 60)}`;
  return `${Math.floor(minutes / 60)}:${pad(minutes % 60)}:${pad(whole % 60)}`;
}

/** listedLine says a finished listing has no total yet, and how many entries its root's observation could not open. */
export function listedLine(state: Extract<RunState, { step: "listed" }>) {
  const unread = state.unread > 0 ? [`its listing could not read ${count(state.unread, "entry", "entries")}`] : [];
  return ["Listed", "no total yet", ...unread].join(" · ");
}

/**
 * sizeLine is a measurement's file count and space on disk, as the root's observation has them,
 * labelled *here* when runs inside it are shown with it.
 */
export function sizeLine(state: Extract<RunState, { step: "measured" }>, here = false) {
  return `${count(state.count, "file")}${here ? " here" : ""} · ${sizeInLine(state.allocated)}`;
}

/** AddedLink says an entry is a Filesystem, as a link to it. */
export function AddedLink({ id }: { id: string }) {
  return <LocationLink href={useFilesystemHref()(id)}>Added</LocationLink>;
}

/**
 * FailureLine says at which step a run stopped, and why; a run that added its Filesystem says so
 * first.
 */
export function FailureLine({ added = true, state }: { added?: boolean; state: Extract<RunState, { step: "failed" }> }) {
  const addedLink = added && state.id && <><AddedLink id={state.id} />, but </>;
  const step = state.at === "add" ? "Not added: "
    : state.at === "list" ? "its listing did not start: "
    : state.at === "follow" ? "following its listing failed: "
    : state.at === "listing" ? "its listing did not finish: "
    : state.at === "measure" ? "refreshing it from its listing failed: "
    : "reading its recorded total failed: ";
  return <p className="whitespace-pre-wrap">
    {addedLink}{step}{state.message}
    {state.id && state.at !== "add" && <> (<LocationLink href={inventoriesHref(state.id)}>its inventories</LocationLink>)</>}
  </p>;
}

/** RunBadge is a run's state while it goes; a running listing has none, since its live line says it. */
function RunBadge({ state }: { state: RunState }) {
  switch (state.step) {
    case "waiting": return <Badge className="setup-state">Waiting</Badge>;
    case "adding": return <Badge className="setup-state">Adding…</Badge>;
    case "listing": return null;
    case "measuring": return <Badge className="setup-state">Reading total…</Badge>;
    case "measured": return <Badge className="setup-state" variant="success">Done</Badge>;
    case "listed": return <Badge className="setup-state">Listed</Badge>;
    case "started": return <Badge className="setup-state">Listing started</Badge>;
    case "failed": return <Badge className="setup-state" variant="destructive">Failed</Badge>;
  }
}
