import { costWords } from "../overview/cost";
import { unsizedNote } from "../paths/metrics";
import { utcDate } from "../paths/RelativeTime";
import { type GroupAnswer, groupCostBounded, type Grouping, type ListBasis, measureLabel, type PathGroup, storageMeasure } from "./group";
import type { PathFigures } from "./model";
import { countOf } from "../lib/count";

/**
 * The notes under a grouped table say what its figures leave out, in the words `varve find
 * --group-by` prints under its table: the paths never refreshed, those with no figures yet, and
 * those whose files are counted under the registered path above them; and, under costs, what a
 * lower bound and the paths of no known cost mean. They read the counters of the answer's summary,
 * the table's All row, and give no command, as find gives none.
 */

/** NoteCounts are the counters the notes read: of the summary, the table's All row. */
type NoteCounts = Pick<PathFigures, "unobserved_count" | "without_stored_totals_count" | "totals_in_ancestor_count">;

/**
 * listedNothing says, as find says it, whether every storage of `rows` is a Bucket on the partition
 * rule: a path of such a Bucket that was never refreshed was registered after the inventory in use,
 * which lists nothing there.
 */
export function listedNothing(rows: Pick<PathGroup, "basis" | "storages">) {
  return rows.basis === "partition" && rows.storages.every((storage) => storage.storage_id.startsWith("bk_"));
}

/** FIGURES_SOURCE ends the notes of paths with no figures of their own, as find ends them: where figures come from. */
const FIGURES_SOURCE = "; an inventory analysis stores them (varve inventory analyze --help)";

/**
 * figureNotes are the sentences of the paths that add no figure of their own, in find's order,
 * each naming the column `label` where find names FILES and SIZE: never refreshed, or registered
 * after an inventory that lists nothing there (`listedNothing`); with no stored totals yet; and with no
 * figures of their own, whose files are counted under the path above them.
 */
export function figureNotes(counts: NoteCounts, label: string, listedNothing: boolean) {
  const notes: Array<{ kind: "unobserved" | "uncounted" | "above"; text: string }> = [];
  const { unobserved_count: unobserved, without_stored_totals_count: uncounted, totals_in_ancestor_count: above } = counts;
  const one = (count: number, single: string, plural: string) => count === 1 ? single : plural;
  if (unobserved > 0) {
    notes.push({ kind: "unobserved", text: listedNothing
      ? `${countOf(unobserved, "path")} ${one(unobserved, "was", "were")} registered after the inventory in use, which lists nothing there, and ${one(unobserved, "is", "are")} not in ${label}.`
      : `${countOf(unobserved, "path")} ${one(unobserved, "was", "were")} never refreshed and ${one(unobserved, "is", "are")} not in ${label}.` });
  }
  if (uncounted > 0) notes.push({ kind: "uncounted", text: `${countOf(uncounted, "path")} ${one(uncounted, "has", "have")} no stored totals yet and ${one(uncounted, "is", "are")} not in ${label}${FIGURES_SOURCE}.` });
  if (above > 0) {
    notes.push({ kind: "above", text: above === 1
      ? `1 path has no stored totals of its own yet; its files are in ${label} under the registered path above it${FIGURES_SOURCE}.`
      : `${countOf(above, "path")} have no stored totals of their own yet; their files are in ${label} under the registered paths above them${FIGURES_SOURCE}.` });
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

/**
 * GroupNotes are the notes under a grouped table of a storage measure: one for each kind of path
 * that adds no figure of its own, under sizes the files they leave out (unsizedNote), and under costs,
 * what the amounts are and leave out. It says nothing where the figures are whole.
 */
export function GroupNotes({ answer, basis, group, headerNote }: { answer: GroupAnswer; basis: ListBasis; group: Grouping; headerNote?: string }) {
  if (!storageMeasure(group.measure)) return null;

  const notes = answer.summary ? figureNotes(answer.summary, measureLabel(group.measure, basis), listedNothing(answer.rows)) : [];
  const costs = group.measure.kind === "cost" ? groupCostNotes(answer) : [];
  const found = group.measure.kind === "size" ? unsizedNote(basis, answer.summary) : undefined;
  const unsized = found === headerNote ? undefined : found;
  if (notes.length === 0 && costs.length === 0 && !unsized) return null;

  return <div aria-label="What these figures leave out" className="group-notes" role="note">
    {notes.map((note) => <p className="group-note" key={note.kind}>{note.text}</p>)}
    {unsized && <p className="group-note">{unsized}</p>}
    {costs.length > 0 && <p className="group-note">{costs.join(" ")}</p>}
  </div>;
}
