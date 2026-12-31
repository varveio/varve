import { vocabulary } from "../api/vocabulary.gen";
import { ACTIVE_STATUSES, type Inventory } from "../api/v1/inventories";
import type { components } from "../api/v1.gen";
import { formatBytes, ON_DISK, onDiskText, sizeFacts } from "../paths/metrics";
import { type ReportRequest, startedReport } from "./startedReports";

/** StorageKind is the kind of resource an inventory lists. */
export type StorageKind = "filesystem" | "bucket";

/**
 * listsFromHere reports whether this server can start a managed listing for the resource.
 * Resources built through `toStorageResource` supply `canCreateInventory` explicitly; minimal
 * fixtures fall back to Bucket `clientOnly` or local Filesystem `machine`.
 */
export function listsFromHere(
  kind: StorageKind,
  resource: { canCreateInventory?: boolean; clientOnly?: boolean; machine?: string | null },
) {
  if (resource.canCreateInventory !== undefined) return resource.canCreateInventory;
  return kind === "bucket" ? !resource.clientOnly : !resource.machine;
}

/** RefreshSource is where a refresh reads its evidence: the inventory in use, or the storage itself. */
export type RefreshSource = "inventory" | "live";

/** RefreshPlan is what measuring one registered path reads, and whether the request names that source. */
export type RefreshPlan = { reads: RefreshSource; named: boolean };

/**
 * refreshPlan decides what measuring one registered path of a Filesystem or a Bucket reads, or
 * returns undefined where there is nothing it can read. `listsHere` is listsFromHere for the
 * resource and path; `inventoryInUse` says the storage has one.
 *
 * Storage this server can list is read live. With an inventory in use the request names that
 * source, whatever the server advertises, so a press never reads a source other than the one the
 * page names. A server that refuses it says so. Storage this server cannot list, such as a
 * Filesystem on another machine or a Bucket only the client reads, reads its inventory and has
 * nothing to read without one.
 *
 * At a storage's root the button takes an inventory instead: it lists the whole storage again and
 * names no source, whatever is planned here.
 */
export function refreshPlan({ inventoryInUse, listsHere }: { inventoryInUse: boolean; listsHere: boolean }): RefreshPlan | undefined {
  if (!listsHere) return inventoryInUse ? { reads: "inventory", named: true } : undefined;

  return { reads: "live", named: inventoryInUse };
}

/**
 * activeStatuses are the statuses of a listing that has not ended. They hold the old client's
 * `requested`, `starting` and `importing` as well, for storage/ListingRun.tsx, which still follows
 * a listing through the old client.
 */
const activeStatuses = new Set<string>([...ACTIVE_STATUSES, "requested", "starting", "importing"]);

/** isActive reports whether an inventory has yet to settle. */
export function isActive(status: string) {
  return activeStatuses.has(status);
}

/**
 * InventoryAction is one action the panel offers; `use` is Use this one or Retry use, and `import`
 * asks again for the report the inventory was started from.
 */
export type InventoryAction = "start" | "stop" | "resume" | "browse" | "use" | "import";

/** InventoryTone is the status badge's variant; it always rides with the status word. */
export type InventoryTone = "neutral" | "success" | "warning" | "destructive";

/** InventoryState is what the panel shows for one inventory, or for none, and what it offers. */
export type InventoryState = {
  /** The short status word in the badge; null when there is no inventory. */
  status: string | null;
  tone: InventoryTone;
  /** What the state means for the person, in a sentence; null when the status says it all. */
  shown: string | null;
  /** A second line: why an inventory was not put in use, or the code of a failure this page has no sentence for. */
  detail: string | null;
  actions: InventoryAction[];
  /** The visible label of `start`, which always lists the storage itself: Start, or List again after any other inventory. */
  startLabel: "Start" | "List again";
  /** The visible label of `use`. */
  useLabel: "Use this one" | "Retry use";
  /** Set when Stop cannot stop the process and only records the wish to stop. */
  stopNote: string | null;
  /** Whether the progress sample belongs in the view. */
  showProgress: boolean;
};

const UNSUPERVISED_STOP = "records your wish to stop; Varve cannot stop this process.";

const UNSUPERVISED_STOPPING = "Your wish to stop is recorded, but no varve process supervises this listing, so it may keep listing.";

/** resumeReasons say what Resume would do with an interrupted inventory, by its `resume_reason`. */
const resumeReasons: Record<components["schemas"]["InventoryResumeReason"], string> = {
  checkpoint_available: `The listing stopped before it finished. ${vocabulary["resume-resumable"].sentence}`,
  not_started: "The listing stopped before it started.",
  restart_required: "The listing stopped and cannot resume from where it stopped.",
  workspace_missing: vocabulary["resume-workspace-missing"].sentence,
};

type ErrorBody = NonNullable<Inventory["error"]>;

type InventoryStage = components["schemas"]["InventoryStage"];

type InventoryPhase = components["schemas"]["InventoryProgress"]["phase"];

/** failureReasons say why a listing failed, by the `reason` of its LISTING_FAILED. */
const failureReasons: Record<string, string> = {
  access_denied: vocabulary["listing-failed-access-denied"].sentence,
  configuration: vocabulary["listing-failed-configuration"].sentence,
  // The API does not say which of the two a failed inventory was reading.
  not_found: `${vocabulary["listing-failed-not-found"].sentence} For a report import, it is the report that was not found.`,
  network: vocabulary["listing-failed-network"].sentence,
  timeout: "The listing took too long and was stopped.",
  disk: "The listing ran out of disk space.",
  memory: "The listing ran out of memory.",
  unknown: vocabulary["listing-failed-unknown"].sentence,
  incomplete: "The listing ended without covering the storage or the requested prefix.",
  not_listable: "Varve does not list this storage.",
  region_redirect: vocabulary["listing-failed-region-redirect"].sentence,
  host_not_found: vocabulary["listing-failed-host-not-found"].sentence,
};

/** coverageCauses say what a listing lacks, by the `cause` of an INVENTORY_NOT_USABLE: no retry puts it in use. */
const coverageCauses = new Map([
  ["incomplete", "Its listing ended without covering the storage."],
  ["unread_entries", "Its listing could not read every entry of the storage."],
]);

/** unusableReasons say why an inventory could not be put in use, by the `reason` of its INVENTORY_NOT_USABLE. */
const unusableReasons: Record<string, string> = {
  other_storage: "Its listing is of other storage.",
  not_completed: "Its listing did not complete.",
  unreadable: vocabulary["inventory-not-usable-unreadable"].sentence,
  scoped: "Its listing is of one prefix or folder, not of the whole storage.",
  outside_prefix: "The path is outside the prefix or folder its listing covers.",
  empty_listing: "It lists no files of your own, and the inventory in use has some. Use it only if the storage is now empty.",
  volume_changed: vocabulary["inventory-not-usable-volume-changed"].sentence,
  index_too_large: vocabulary["inventory-not-usable-index-too-large"].sentence,
};

/** refusedReasons say why a listing that a client committed was not taken, by the `reason` of its INVALID_INVENTORY. */
const refusedReasons: Record<string, string> = {
  location_unreadable: "The server could not read the listing at that address.",
  not_a_listing: "No listing that Varve can read is there.",
  not_a_regular_file: "One of its files is a link or a special file.",
  digest_mismatch: "Its manifest is not the one expected.",
  versions_unsupported: "It lists the versions of objects, not the current objects alone.",
  too_large: "It is larger than Varve takes.",
  other_storage: unusableReasons.other_storage,
  scoped: "It covers only a part of the storage that Varve does not take alone.",
  report_time_missing: "It was made from a report, and does not say when the report was.",
  ends_in_future: "It gives a time later than now.",
  part_missing: "One of its files is missing.",
  part_mismatch: "One of its files is not the one its manifest names.",
  index_too_large: unusableReasons.index_too_large,
};

/**
 * reasonOf is the sentence this page has for an error body of `code` by its `reason`, or else the
 * code itself. The message is never shown: it is fixed text, and the code and reason say the same.
 */
function reasonOf(body: ErrorBody, code: ErrorBody["code"], reasons: Record<string, string>) {
  const reason = body.details.reason;
  const sentence = body.code === code && typeof reason === "string" ? reasons[reason] : undefined;

  return { sentence: sentence ?? null, code: body.code };
}

/**
 * failedState says why a listing failed, or that it did, with the code this page has no sentence
 * for. A refusal of a listing made without credentials says so, since no credentials were sent;
 * a host that was not found is named, as the contract takes it from the Bucket's own settings.
 */
function failedState(error: ErrorBody | null, anonymous: boolean): Pick<InventoryState, "shown" | "detail"> {
  if (!error) return { shown: "The listing failed.", detail: null };

  const reason = error.code === "LISTING_FAILED" ? error.details.reason : undefined;
  if (reason === "access_denied" && anonymous) {
    return { shown: "Access was refused to a listing without credentials: the storage may not be public.", detail: null };
  }
  const region = error.details.region;
  if (reason === "region_redirect" && typeof region === "string" && region) {
    return { shown: `The bucket is in another region (${region}).`, detail: null };
  }
  const host = error.details.host;
  if (reason === "host_not_found" && typeof host === "string") {
    return { shown: `The host ${host} was not found, so the listing did not start.`, detail: null };
  }

  const setting = error.details.setting;
  if (reason === "configuration" && typeof setting === "string") {
    return { shown: `${setting} is not set for the Varve server, or does not give the listing what it needs.`, detail: null };
  }

  const { sentence, code } = reasonOf(error, "LISTING_FAILED", failureReasons);
  return sentence ? { shown: sentence, detail: null } : { shown: "The listing failed.", detail: code };
}

/** reportReasons say why a report import failed where the reason is about the report it read. */
const reportReasons: Record<string, string> = {
  access_denied: "The report could not be read: access was refused, or no credentials were found on the server.",
  not_found: "The report was not found.",
  incomplete: "The import ended without covering the storage.",
  network: "The import failed with a network error.",
  timeout: "The import took too long and was stopped.",
  disk: "The import ran out of disk space.",
  memory: "The import ran out of memory.",
  configuration: "The import is not configured correctly.",
  unknown: "The report could not be converted. The lister's log on the server's machine may say why.",
};

/**
 * importState is a report import that ended without a result: it names the report, says why the
 * import failed or was interrupted, and offers the same import again, never a listing of the storage in its place.
 */
function importState(state: InventoryState, inventory: Inventory, report: ReportRequest): InventoryState {
  const again = { ...state, actions: ["import" as const] };
  if (inventory.status !== "failed") {
    return { ...again, shown: `The import of the report at ${report.location} stopped before it finished.`, detail: state.detail };
  }

  const reason = inventory.error?.code === "LISTING_FAILED" ? inventory.error.details.reason : undefined;
  const why = typeof reason === "string" ? reportReasons[reason] : undefined;
  const listing = failedState(inventory.error, false);
  return { ...again, shown: `Varve could not import the report at ${report.location}.`, detail: why ?? listing.detail ?? listing.shown };
}

// The fields most states share; each state overrides what it shows and offers.
const settled: Omit<InventoryState, "status" | "tone" | "shown" | "actions"> = {
  detail: null,
  startLabel: "List again",
  useLabel: "Use this one",
  stopNote: null,
  showProgress: false,
};

/**
 * inventoryState maps one inventory to the panel's states and actions table. A pending inventory
 * says where it is by its `stage`, and a running one that publishes its result says so by its
 * progress `phase`; whether a varve process supervises it changes only what Stop can do. One this
 * browser tab started from a report, and that ended without a result, is a failed import.
 */
export function inventoryState(inventory: Inventory | null): InventoryState {
  if (!inventory) return { ...settled, status: null, tone: "neutral", shown: null, actions: ["start"], startLabel: "Start" };

  const state = committedState(statusState(inventory), inventory);
  const report = state.actions.includes("start") && inventory.status !== "completed" ? startedReport(inventory.id) : null;
  if (report) return importState(state, inventory, report);

  return (inventory.supervised ?? null) === false ? unsupervisedState(state, inventory) : state;
}

/** statusState is an inventory's state by its status, its pending `stage` and its running `phase`. */
function statusState(inventory: Inventory): InventoryState {
  switch (inventory.status) {
    case "pending":
      return pendingState(inventory.stage ?? null);
    case "running":
      return runningState(runningPhase(inventory));
    case "canceling":
      return { ...settled, status: "Stopping", tone: "neutral", shown: "Stopping.", actions: [] };
    case "interrupted":
      return interruptedState(inventory);
    case "failed":
      return { ...settled, status: "Failed", tone: "destructive", ...failedState(inventory.error, inventory.anonymous === true), actions: ["start"] };
    case "canceled":
      return { ...settled, status: "Stopped", tone: "neutral", shown: null, actions: ["start"] };
    case "completed":
      return completedState(inventory);
  }
}

/**
 * committedState is the state of an inventory that a client committed, sent or imported: the server
 * reads a listing made elsewhere, which cannot be resumed.
 */
function committedState(state: InventoryState, inventory: Inventory): InventoryState {
  if (!isCommitted(inventory)) return state;
  switch (inventory.status) {
    case "running":
      return { ...state, status: runningActivity(inventory), shown: "Varve is reading the listing." };
    case "failed":
      return { ...state, shown: "Varve could not take the listing.", detail: refusedDetail(inventory.error) };
    case "interrupted":
      return { ...state, shown: "Varve stopped before it had read the listing. Import it or send it again." };
    default:
      return state;
  }
}

/** isCommitted reports whether a client committed the inventory, sent or imported, rather than the server listing it. */
export function isCommitted({ origin }: Inventory): boolean {
  return origin === "client" || origin === "imported";
}

/** refusedDetail says why a committed listing was not taken. */
function refusedDetail(error: ErrorBody | null): string | null {
  if (!error) return null;
  if (error.code === "UNAVAILABLE") return "The server could not copy or read it then. The same import can succeed later.";
  if (error.code === "LISTING_FAILED") return failureReasons.unknown;

  const { sentence, code } = reasonOf(error, "INVALID_INVENTORY", refusedReasons);
  return sentence ?? code;
}

/**
 * unsupervisedState is an active state when no varve process supervises the listing: Stop then
 * only records the wish, and a recorded wish is not a stop, so a stopping listing still shows as
 * listing. A settled inventory is unchanged.
 */
function unsupervisedState(state: InventoryState, inventory: Inventory): InventoryState {
  const { status } = inventory;
  if (status === "canceling") return { ...state, status: runningActivity(inventory), tone: "warning", shown: UNSUPERVISED_STOPPING, showProgress: true };
  if (status !== "pending" && status !== "running") return state;

  const shown = status === "running" ? unsupervisedActivity(runningPhase(inventory)) ?? state.shown : state.shown;
  return { ...state, tone: "warning", shown, stopNote: state.actions.includes("stop") ? UNSUPERVISED_STOP : null };
}

/** runningPhase is what a running inventory's lister reports doing; null when it does not say. */
function runningPhase(inventory: Inventory): InventoryPhase | null {
  return inventory.progress?.phase ?? null;
}

/**
 * runningActivity is the word for what an active inventory's lister reports doing. The badge and
 * the live progress line both lead with it, so the two never disagree.
 */
export function runningActivity(inventory: Inventory): string {
  return isCommitted(inventory) ? "Reading" : phaseActivity(runningPhase(inventory));
}

function phaseActivity(phase: InventoryPhase | null): string {
  switch (phase) {
    case "draining":
      return "Writing";
    case "publishing":
      return vocabulary["publishing"].term;
    case "finished":
      return "Listed";
    default:
      return "Listing";
  }
}

/**
 * runningState is a running inventory by its lister's phase: listing the storage, writing what it
 * listed to its files, publishing the result, or finished.
 */
function runningState(phase: InventoryPhase | null): InventoryState {
  const running = { ...settled, tone: "neutral" as const, actions: ["stop" as const], showProgress: true, status: phaseActivity(phase) };
  switch (phase) {
    case "draining":
      return { ...running, shown: vocabulary["draining"].sentence };
    case "publishing":
      return { ...running, shown: "Checking and publishing." };
    case "finished":
      return { ...running, shown: vocabulary["finished"].sentence };
    default:
      return { ...running, shown: null };
  }
}

/**
 * unsupervisedActivity is what a running listing that no varve process supervises is doing, by its
 * lister's phase; null where the supervised words already hold.
 */
function unsupervisedActivity(phase: InventoryPhase | null): string | null {
  switch (phase) {
    case "draining":
      return "Still writing what was listed to the lister's files; no varve process supervises it.";
    case "publishing":
      return null;
    case "finished":
      return "The listing finished; no varve process supervises it to publish the result.";
    default:
      return "Still listing; no varve process supervises it.";
  }
}

/** pendingState is a pending inventory by its stage: requested, its lister starting, or a listing being read in. */
function pendingState(stage: InventoryStage | null): InventoryState {
  switch (stage) {
    case "starting":
      return { ...settled, status: vocabulary["starting"].term, tone: "neutral", shown: "Checking access and starting.", actions: ["stop"] };
    case "importing":
      return { ...settled, status: "Publishing", tone: "neutral", shown: "Checking and publishing.", actions: [] };
    default:
      return { ...settled, status: vocabulary["requested"].term, tone: "neutral", shown: vocabulary["requested"].sentence, actions: ["stop"] };
  }
}

/** interruptionReasons say why a listing was interrupted; a reason that says nothing more has no words. */
const interruptionReasons: Partial<Record<string, string>> = {
  stopped: "It was stopped.",
  folder_in_use: "Another listing held its folder.",
  network: "It could not reach the storage over the network.",
  timeout: "It timed out.",
  disk: "The disk ran out of space.",
  configuration: "Its configuration did not work.",
  process_lost: "The process that made it ended.",
};

/**
 * interruptedState says what Resume would do with an interrupted inventory, by its `resume_reason`
 * where the server sets one, and offers Resume only while the inventory is `resumable`.
 */
function interruptedState(inventory: Inventory): InventoryState {
  const reason = inventory.resume_reason ?? null;
  const interrupted = { ...settled, status: "Interrupted", tone: "warning" as const, detail: interruptionReasons[inventory.interruption_reason ?? "unknown"] ?? null };
  if (reason) return { ...interrupted, shown: resumeReasons[reason], actions: inventory.resumable ? ["resume", "start"] : ["start"] };

  return inventory.resumable
    ? { ...interrupted, shown: "The listing stopped before it finished. Resume carries on where it stopped when it can.", actions: ["resume", "start"] }
    : { ...interrupted, shown: "The listing stopped before it finished, and its folder is gone, so it cannot resume.", actions: ["start"] };
}

// Completion and use are separate: a completed inventory is in use, refused, or not chosen.
// Whichever it is, the resource can be listed again; the new inventory replaces the one in use
// once it completes and is put in use.
function completedState(inventory: Inventory): InventoryState {
  const completed = { ...settled, startLabel: "List again" as const };
  if (inventory.in_use) {
    return { ...completed, status: "In use", tone: "success", shown: "Files and Overview read this inventory.", actions: ["browse", "start"] };
  }

  // Only imported listings of one prefix can be put in use.
  const usable = (inventory.scope_prefix ?? null) === null || inventory.origin === "imported";
  const refusal = inventory.use_error;
  if (refusal) {
    const lacks = refusal.details.reason === "unreadable" ? coverageCauses.get(String(refusal.details.cause)) : undefined;
    const { sentence, code } = lacks ? { sentence: lacks, code: refusal.code } : reasonOf(refusal, "INVENTORY_NOT_USABLE", unusableReasons);
    const retried = usable && !lacks && refusal.details.reason !== "other_storage" && refusal.details.reason !== "scoped";
    return { ...completed, status: "Not in use", tone: "warning", shown: "Varve could not put this inventory in use.", detail: sentence ?? code, actions: retried ? ["use", "start"] : ["start"], useLabel: "Retry use" };
  }

  return { ...completed, status: "Complete", tone: "neutral", shown: null, actions: usable ? ["use", "start"] : ["start"] };
}

/** defaultInventoryID picks what the panel shows without a URL choice: the live inventory, else the newest. */
export function defaultInventoryID(active: Inventory[] | undefined, newest: Inventory[] | undefined) {
  return active?.[0]?.id ?? newest?.[0]?.id;
}

/**
 * FilesystemSize is a Filesystem's one size as setup and the inventory pages show it: its space on
 * disk under its name, null where the listing has no figure, and its hover, which also gives the
 * apparent size of its files.
 */
export type FilesystemSize = { label: string; bytes: number | null; title: string };

/** filesystemSize is a Filesystem's space on disk, with both of its sizes in the hover. */
export function filesystemSize(lengths: number | null, onDisk: number | null): FilesystemSize {
  return { label: ON_DISK, bytes: onDisk, title: sizeFacts("filesystem", formatBytes(lengths), formatBytes(onDisk)) };
}

/** sizeInLine writes a Filesystem's size in a line, its space on disk: `6.0 MiB on disk`. */
export function sizeInLine(onDisk: number | null) {
  return onDiskText(formatBytes(onDisk));
}
