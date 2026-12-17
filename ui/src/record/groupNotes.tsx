import { queryOptions, useQuery } from "@tanstack/react-query";
import { useCanWrite } from "../app/access";
import { getInventory } from "../api/v1/inventories";
import { queryPaths } from "../api/v1/query";
import { getStorage } from "../api/v1/storage";
import { CommandStrip } from "../components/CommandLine";
import { pathSelector } from "../components/PathRowParts";
import { varveCommand } from "../lib/command";
import { costWords } from "../overview/cost";
import { utcDate } from "../paths/RelativeTime";
import { type GroupAnswer, groupCostBounded, type Grouping, measureLabel, type PathGroup, storageMeasure } from "./group";
import { insideFilter, type PathFigures, type PathFilter, type RecordFilters } from "./model";
import { recordKeys } from "./reads";

/**
 * The notes under a grouped table say what its figures leave out, in the words `varve find
 * --group-by` prints under its table: the paths never refreshed, those with no figures yet, and
 * those whose files are counted under the registered path above them, each with the command that
 * gives them figures, found as find finds it; and, under costs, what a lower bound and the paths
 * of no known cost mean. They read the counters of the answer's summary, the table's All row.
 */

/** GroupStep is a command a note suggests, after the words that say what it does: `to measure it`. */
export type GroupStep = { label: string; words: string[] };

/** GroupSteps are the commands of the notes: for the paths never refreshed, and for those with no figures yet. */
export type GroupSteps = {
  unobserved?: GroupStep;
  /** The path the unobserved step looked for is of a Bucket not read live, whose inventory lists nothing there. */
  listedNothing: boolean;
  uncounted: GroupStep[];
};

/** UNFIGURED_CANDIDATES is how many paths never refreshed each Bucket is asked for, as find asks. */
const UNFIGURED_CANDIDATES = 10;

/** StepStorage is what a step reads of a Bucket: its ID, its slug, whether it is read live and its inventory in use. */
type StepStorage = { id: string; slug: string | null; live_listing?: boolean; inventory_id?: string | null };

/** Unfigured is a registered path of a Bucket that a grouped answer counts in `unobserved_count`. */
export type Unfigured = { storage: StepStorage; path: string };

/** InventoryKind is what a Bucket's inventory in use is, as far as the step that gives a path figures depends on it. */
export type InventoryKind = "none" | "managed" | "imported_whole" | "imported_prefix";

/** FiguresStep is the one command that gives a path figures: a refresh of it, a count of its Bucket, or none. */
export type FiguresStep = "refresh" | "count" | null;

/**
 * figuresStep is the one command after which a registered path of a Bucket that has no figure has
 * them, or null where no one command does, or where only a read of the listing could tell which, as
 * `varve find` and `varve show` choose it (`storage.FiguresStepFor`). `uncounted` is a Bucket whose
 * stored figures are not counted; `unlisted` a path the inventory in use may list nothing at:
 * registered after its listing ended and never refreshed, or, with none, never refreshed; with
 * `uncounted`, also one refreshed after the listing ended, whose newer figure a count keeps. A
 * read-only server writes nothing. An uncounted Bucket gets a count of a listing of the whole
 * Bucket where no path may be unlisted. An unlisted path of a counted Bucket, or of one with none,
 * gets a refresh read live that writes where the answer takes it: into a managed inventory, or into
 * its observation. Any other path gets none.
 */
export function figuresStep(kind: InventoryKind, liveListing: boolean, readOnly: boolean, uncounted: boolean, unlisted: boolean): FiguresStep {
  if (readOnly) return null;
  if (uncounted) return !unlisted && (kind === "managed" || kind === "imported_whole") ? "count" : null;
  return unlisted && liveListing && (kind === "managed" || kind === "none") ? "refresh" : null;
}

/** inventoryKind is what the inventory in use of `storage` is, read from the record (`getInventory`). */
async function inventoryKind(storage: StepStorage, signal?: AbortSignal): Promise<InventoryKind> {
  if (!storage.inventory_id) return "none";
  const inventory = await getInventory(storage.inventory_id, signal);
  if (inventory.ownership === "managed") return "managed";
  return inventory.scope_prefix ? "imported_prefix" : "imported_whole";
}

/** storageWord names a storage in a command: its slug, else its ID. */
function storageWord(storage: StepStorage) {
  return storage.slug ?? storage.id;
}

/**
 * stepFor is the step that gives a path of `storage` figures (figuresStep): the refresh of `path`,
 * an unlisted path, where the Bucket's stored figures are counted (`uncounted` false), or, with no
 * path, the count of a Bucket none of whose stored figures are counted and no path of which a count
 * may leave out; null where no one command does. `several` names the path the first of them. It
 * reads the record alone.
 */
export async function stepFor(storage: StepStorage, path: string | null, several: boolean, uncounted: boolean, signal?: AbortSignal): Promise<GroupStep | null> {
  const step = figuresStep(await inventoryKind(storage, signal), Boolean(storage.live_listing), false, uncounted, path !== null);
  const slug = storageWord(storage);
  if (step === "refresh" && path !== null) return { label: several ? "To measure the first" : "To measure it", words: ["refresh", pathSelector("bucket", slug, path, storage.id)] };
  if (step === "count") return { label: `To count the figures of ${slug}`, words: ["inventory", "count", slug] };
  return null;
}

/**
 * unfiguredPath is the first path, in path order, of a Bucket of `buckets` that `filter` matches,
 * never refreshed and, where the Bucket has an inventory in use, registered after its listing ended,
 * that the summary of the paths at or under it counts in `unobserved_count`. The root is passed
 * over: its refresh lists the Bucket anew. It reads the first few of each Bucket, and records alone:
 * no listing.
 */
async function unfiguredPath(filter: PathFilter, buckets: string[], signal?: AbortSignal): Promise<Unfigured | null> {
  for (const id of buckets) {
    if (filter.under_path !== undefined && filter.storage_ids && !filter.storage_ids.includes(id)) continue;
    const storage = await getStorage(id, signal);
    let after = "refresh:never";
    if (storage.inventory_id) {
      const listed = (await getInventory(storage.inventory_id, signal)).result?.listing_finished_at;
      if (!listed) continue;
      after = `registered:>"${listed}" ${after}`;
    }
    const query = filter.query ? `(${filter.query}) ${after}` : after;
    const candidates = await queryPaths({ filter: { ...filter, storage_ids: [id], query }, limit: UNFIGURED_CANDIDATES, sort: "path" }, signal);
    for (const item of candidates.items) {
      if (item.path === "") continue;
      const one = await queryPaths({ filter: { storage_ids: [id], under_path: item.path, include_automatic: filter.include_automatic }, include: ["summary"] }, signal);
      if (one.summary && one.summary.unobserved_count > 0) return { storage, path: item.path };
    }
  }
  return null;
}

/**
 * bucketUncounted says, as find and show read it, whether none of the stored figures of the Bucket
 * `id` are counted for the inventory in use and the paths registered now: the summary of its paths,
 * the automatic registrations among them as `includeAutomatic` says, has no file count and counts
 * some in `uncounted_count`. It reads the record alone.
 */
export async function bucketUncounted(id: string, includeAutomatic: boolean | undefined, signal?: AbortSignal) {
  const { summary } = await queryPaths({ filter: { storage_ids: [id], include_automatic: includeAutomatic }, include: ["summary"] }, signal);
  return Boolean(summary && summary.file_count === null && summary.uncounted_count > 0);
}

/**
 * countLeavesOut says whether a path of `storage` that `filter` matches may have no figure after a
 * count, as find asks: registered after the listing of its inventory in use ended and never
 * refreshed, or refreshed after it, whose newer figure the count keeps. It reads one path of the
 * record.
 */
async function countLeavesOut(filter: PathFilter, storage: StepStorage, signal?: AbortSignal): Promise<boolean> {
  if (!storage.inventory_id) return true;
  const inventory = await getInventory(storage.inventory_id, signal);
  const listed = inventory.result?.listing_finished_at;
  if (!listed) return true;
  if (filter.under_path !== undefined && filter.storage_ids && !filter.storage_ids.includes(storage.id)) return false;
  const after = `(registered:>"${listed}" refresh:never) OR refreshed:>"${listed}"`;
  const query = filter.query ? `(${filter.query}) (${after})` : after;
  const found = await queryPaths({ filter: { ...filter, storage_ids: [storage.id], query }, limit: 1 }, signal);
  return found.items.length > 0;
}

/** NoteCounts are the counters the notes read: of the summary, the table's All row. */
type NoteCounts = Pick<PathFigures, "unobserved_count" | "uncounted_count" | "counted_above_count">;

/**
 * groupStepsQuery reads the steps of a table's notes as find reads them, from the Buckets of the
 * table, from the record alone; it asks nothing on a read-only server (`writes` false), which
 * suggests no step, nor where no note has one.
 */
export function groupStepsQuery(filter: PathFilter | null, rows: PathGroup | undefined, counts: NoteCounts | undefined, writes: boolean) {
  const storages = (rows?.storages ?? []).filter((storage) => storage.storage_id.startsWith("bk_"));
  const buckets = storages.map((storage) => storage.storage_id);
  const partition = storages.filter((storage) => storage.basis === "partition").map((storage) => storage.storage_id);
  const unobserved = counts?.unobserved_count ?? 0;
  const uncounted = (counts?.uncounted_count ?? 0) + (counts?.counted_above_count ?? 0);
  return queryOptions({
    queryKey: [...recordKeys.all, "group-steps", filter, buckets, unobserved, uncounted] as const,
    queryFn: async ({ signal }): Promise<GroupSteps> => {
      const steps: GroupSteps = { listedNothing: false, uncounted: [] };
      if (!filter) return steps;
      if (unobserved > 0) {
        const found = await unfiguredPath(filter, buckets, signal);
        if (found) {
          steps.unobserved = await stepFor(found.storage, found.path, unobserved > 1, false, signal) ?? undefined;
          steps.listedNothing = Boolean(found.storage.inventory_id) && !found.storage.live_listing;
        }
      }
      for (const id of uncounted > 0 ? partition : []) {
        // A Bucket none of whose stored figures are counted gets the count, where no path may be one
        // it leaves with no figure. The step of a path with no stored figures of its own depends on
        // whether the inventory lists anything there, which only a read of the inventory says: the
        // note gives no command for it.
        if (!await bucketUncounted(id, filter.include_automatic, signal)) continue;
        const storage = await getStorage(id, signal);
        if (await countLeavesOut(filter, storage, signal)) continue;
        const step = await stepFor(storage, null, false, true, signal);
        if (step) steps.uncounted.push(step);
      }
      return steps;
    },
    enabled: writes && Boolean(filter) && buckets.length > 0 && unobserved + uncounted > 0,
  });
}

/** paths counts paths in words: "1 path", "2 paths". */
function paths(count: number) {
  return `${count.toLocaleString()} ${count === 1 ? "path" : "paths"}`;
}

/**
 * figureNotes are the sentences of the paths that add no figure of their own, in find's order,
 * each naming the column `label` where find names FILES and SIZE: never refreshed, or registered
 * after an inventory that lists nothing there (`listedNothing`); with no figures yet; and with no
 * figures of their own, whose files are counted under the path above them.
 */
export function figureNotes(counts: NoteCounts, label: string, listedNothing: boolean) {
  const notes: Array<{ kind: "unobserved" | "uncounted" | "above"; text: string }> = [];
  const { unobserved_count: unobserved, uncounted_count: uncounted, counted_above_count: above } = counts;
  const one = (count: number, single: string, plural: string) => count === 1 ? single : plural;
  if (unobserved > 0) {
    notes.push({ kind: "unobserved", text: listedNothing
      ? `${paths(unobserved)} ${one(unobserved, "was", "were")} registered after the inventory in use, which lists nothing there, and ${one(unobserved, "is", "are")} not in ${label}.`
      : `${paths(unobserved)} ${one(unobserved, "was", "were")} never refreshed and ${one(unobserved, "is", "are")} not in ${label}.` });
  }
  if (uncounted > 0) notes.push({ kind: "uncounted", text: `${paths(uncounted)} ${one(uncounted, "has", "have")} no figures yet and ${one(uncounted, "is", "are")} not in ${label}.` });
  if (above > 0) {
    notes.push({ kind: "above", text: above === 1
      ? `1 path has no figures of its own yet; its files are in ${label} under the registered path above it.`
      : `${paths(above)} have no figures of their own yet; their files are in ${label} under the registered paths above them.` });
  }
  return notes;
}

/** BOUND_NOTE says what "≥" before an amount means, as find says it. */
export const BOUND_NOTE = "≥ covers only the priced part at the rates used.";

/** COST_UNKNOWN_NOTE says which paths the amounts leave out, as find says it under COST/MO. */
export const COST_UNKNOWN_NOTE = "Cost / month leaves out the paths that have no known cost: those of a Filesystem, of a Bucket with no inventory in use, and those for which the inventory in use has no figure.";

/**
 * groupCostNotes are the sentences under a table of costs, as find prints them: the estimate and the
 * day of the oldest prices of its storages, that some amounts are at an assumed price, what "≥"
 * means where a shown amount is a lower bound, and the paths of no known cost.
 */
export function groupCostNotes(answer: GroupAnswer) {
  const values = [...answer.rows.values, ...(answer.summary ? [answer.summary] : [])];
  const amounts = values.filter((value) => value.estimated_storage_cost?.monthly_usd != null);
  if (amounts.length === 0) return [];

  const days = answer.rows.storages.flatMap((storage) => storage.pricing ? [storage.pricing.rates_as_of] : []).sort();
  const oldest = days[0];
  return [
    oldest && `${costWords.estimate}${utcDate(oldest) ?? oldest}${costWords.estimateEnd}`,
    amounts.some((value) => value.estimated_storage_cost?.price_basis === "assumed") && "Some amounts are estimated using a fallback price list or an assumed tariff; actual prices may differ.",
    amounts.some(groupCostBounded) && BOUND_NOTE,
    values.some((value) => value.cost_unknown_count > 0) && COST_UNKNOWN_NOTE,
  ].filter((note): note is string => typeof note === "string");
}

/** StepStrip is a note's command, after the words that say what it does, copied as every page copies one. */
export function StepStrip({ step }: { step: GroupStep }) {
  return <div className="group-step"><span>{step.label}:</span><CommandStrip className="record-command group-command" command={varveCommand(step.words)} /></div>;
}

/**
 * GroupNotes are the notes under a grouped table of a storage measure: one for each kind of path
 * that adds no figure of its own, each with its step, but on a read-only server; and under costs,
 * what the amounts are and leave out. It says nothing where the figures are whole.
 */
export function GroupNotes({ answer, filters, group }: { answer: GroupAnswer; filters: RecordFilters; group: Grouping }) {
  const canWrite = useCanWrite();
  const shown = storageMeasure(group.measure);
  const counts = shown ? answer.summary ?? undefined : undefined;
  const steps = useQuery(groupStepsQuery(insideFilter(filters), answer.rows, counts, canWrite));
  if (!shown) return null;

  // On a read-only server no step is looked for, and the note says what find says there.
  const found = canWrite ? steps.data : undefined;
  const notes = counts ? figureNotes(counts, measureLabel(group.measure), found?.listedNothing ?? false) : [];
  const costs = group.measure.kind === "cost" ? groupCostNotes(answer) : [];
  if (notes.length === 0 && costs.length === 0) return null;

  const stepsOf = (kind: "unobserved" | "uncounted" | "above") => !found ? [] : kind === "unobserved" ? found.unobserved ? [found.unobserved] : [] : found.uncounted;
  return <div aria-label="What these figures leave out" className="group-notes" role="note">
    {notes.map((note) => <div className="group-note-item" key={note.kind}>
      <p className="group-note">{note.text}</p>
      {stepsOf(note.kind).map((step, index) => <StepStrip key={index} step={step} />)}
    </div>)}
    {costs.length > 0 && <p className="group-note">{costs.join(" ")}</p>}
  </div>;
}
