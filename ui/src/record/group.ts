import { keepPreviousData, queryOptions } from "@tanstack/react-query";
import { queryPaths, type PathQuery } from "../api/v1/query";
import type { components } from "../api/v1.gen";
import { formatAttribute, TOTAL_OP_WORDS, type TotalOp } from "../attributes/format";
import { micros, sizeLabel, usdCell } from "../overview/cost";
import { withQuery, type RecordSearch } from "../navigation";
import { APPARENT_SIZE, type SizeBasis, sizeHeading } from "../paths/metrics";
import { KEY, keyLeaf } from "./fields";
import { insideFilter, type PathFigures, type PathSummary, type RecordFilters } from "./model";
import { tagField, withFieldValues, withMissing } from "./query";
import { recordKeys } from "./reads";

/**
 * The Group lens totals the paths the list shows by the values of one tag key, and optionally of a
 * second across the columns (`group_columns`). Its measures belong to two populations, which the
 * table names and never mixes: the objects under the paths, each counted once, and the registered
 * paths themselves with their attributes.
 */

export type PathGroup = components["schemas"]["PathGroup"];

/** Measure is what a grouped table shows and orders by. */
export type Measure = { kind: "size" | "files" | "cost" | "paths" } | { kind: "attribute"; key: string; op: TotalOp };

/** Grouping is the table the URL asks for: the key of the rows, of the columns, and the measure. */
export type Grouping = { rows: string; columns?: string; measure: Measure };

/** GROUP_ROWS is the most values of the row key one table shows. */
const GROUP_ROWS = 1000;

/** GROUP_COLUMNS is how many values of the column key, the leading ones by the measure, get a column. */
export const GROUP_COLUMNS = 12;

/** COLUMN_VALUES_MAX is the most values of the column key the server reads for each row (`group_columns`). */
export const COLUMN_VALUES_MAX = 50;

const ATTRIBUTE_MEASURE = new RegExp(`^a:(${KEY}):(sum|avg|max|min)$`);

/** parseMeasure reads the URL's `measure`; anything else is undefined. */
export function parseMeasure(value: string | undefined): Measure | undefined {
  if (value === "size" || value === "files" || value === "cost" || value === "paths") return { kind: value };
  const match = value ? ATTRIBUTE_MEASURE.exec(value) : null;
  return match ? { kind: "attribute", key: match[1], op: match[2] as TotalOp } : undefined;
}

/** measureToken spells a measure for the URL. */
export function measureToken(measure: Measure) {
  return measure.kind === "attribute" ? `a:${measure.key}:${measure.op}` : measure.kind;
}

/** storageMeasure says whether a measure counts objects in storage, which needs the inventory. */
export function storageMeasure(measure: Measure) {
  return measure.kind === "size" || measure.kind === "files" || measure.kind === "cost";
}

/** defaultMeasure is what a grouping with no measure shows: size where storage figures can be had, `storageFigures`, and paths otherwise. */
export function defaultMeasure(storageFigures: boolean): "size" | "paths" {
  return storageFigures ? "size" : "paths";
}

/** grouping reads the URL's Group state; without a measure it shows the default one (defaultMeasure). */
export function grouping(search: RecordSearch, storageFigures: boolean): Grouping | undefined {
  const rows = search.group?.slice(2);
  if (!rows) return undefined;
  const columns = search.across?.slice(2);
  return {
    rows,
    columns: columns && columns !== rows ? columns : undefined,
    measure: parseMeasure(search.measure) ?? { kind: defaultMeasure(storageFigures) },
  };
}

/** withGrouping sets the URL's Group state; no rows lists the paths again. */
export function withGrouping(search: RecordSearch, rows: string | undefined, columns?: string): RecordSearch {
  return { ...search, group: rows ? `t:${rows}` : undefined, across: rows && columns ? `t:${columns}` : undefined };
}

/** groupingLabel names the keys of a table as its control reads: `pipeline × area`. */
export function groupingLabel(group: Pick<Grouping, "rows" | "columns">) {
  return [group.rows, group.columns].filter(Boolean).map((key) => keyLeaf(key!)).join(" × ");
}

/** ListBasis is the one size a list's storages show, undefined where they show both. */
export type ListBasis = SizeBasis | undefined;

/**
 * measureLabel names a measure in the Measure menu and a header. A size is named for the figure the
 * table adds up (groupBasis): a machine's Filesystem's space on disk, the size of a Bucket or of a
 * Filesystem that records no space on disk, and the apparent size over both, where the list's own "Size" is each path's own of the two.
 */
export function measureLabel(measure: Measure, listBasis: ListBasis) {
  if (measure.kind === "attribute") return `${TOTAL_OP_WORDS[measure.op]} of ${measure.key}`;
  return { size: listBasis === undefined ? APPARENT_SIZE : sizeHeading(listBasis), files: "Files", cost: "Cost / month", paths: "Paths" }[measure.kind];
}

/**
 * groupQuery is the one read of a table: the rows' values, each with its columns, the columns'
 * totals and the summary of every matching path. A record measure reads the record alone, which
 * answers in well under a second; a storage measure reads the inventory, seconds when cold. Over
 * storages of both sizes the values are ordered by the length, which is what the table shows of them.
 */
export function groupQuery(filters: RecordFilters, group: Grouping, listBasis: ListBasis): PathQuery | null {
  const filter = insideFilter(filters);
  if (!filter) return null;

  const { measure } = group;
  return {
    filter,
    include: ["groups", "summary"],
    group_by: group.columns ? [group.rows, group.columns] : [group.rows],
    ...(group.columns ? { group_columns: group.columns } : {}),
    group_figures: storageMeasure(measure) ? "all" : "record",
    group_sort: measure.kind === "size" ? listBasis === undefined ? "file_size" : "size" : measure.kind === "files" ? "files" : "paths",
    group_limit: GROUP_ROWS,
    ...(measure.kind === "attribute" ? { group_attributes: [measure.key] } : {}),
  };
}

/** GroupAnswer is what a table shows: the rows' group, the columns' totals and the whole. */
export type GroupAnswer = {
  rows: PathGroup; columns?: PathGroup; summary: PathSummary | null;
  /** The automatic registrations the table counts as no path, their objects counted under the path above them. */
  omittedAutomatic?: number;
};

/**
 * groupTableQuery reads a table, keeping the previous one up while another is read. Without a
 * table it asks nothing.
 */
export function groupTableQuery(filters: RecordFilters, group: Grouping | undefined, listBasis: ListBasis) {
  const query = group ? groupQuery(filters, group, listBasis) : null;
  return queryOptions({
    queryKey: [...recordKeys.all, "group-table", query] as const,
    queryFn: async ({ signal }): Promise<GroupAnswer | null> => {
      if (!query || !group) return null;
      const answer = await queryPaths(query, signal);
      const rows = answer.groups?.[group.rows];
      if (!rows) return null;
      return { rows, columns: group.columns ? answer.groups?.[group.columns] : undefined, summary: answer.summary ?? null, omittedAutomatic: answer.omitted_automatic_count };
    },
    enabled: Boolean(group),
    placeholderData: keepPreviousData,
  });
}

/**
 * GroupedView is the one thing a grouped page shows under its toolbar: the placeholder rows while
 * something it waits for is being read, the refusal of a search that cannot be read, the failure
 * of a read with Retry, what the list says of paths that match nothing, or the table.
 */
export type GroupedView = "loading" | "unreadable" | "error" | "empty" | "table";

/**
 * GroupedState is what a grouped page's view follows from: `unreadable`, the search cannot be
 * split or the server refused it; `listsFailed`, the storage list the scope is read from failed;
 * `failed`, the table's read failed; `reading`, the table's read, or a list it waits for, is in
 * flight, which a read not yet asked is; `hasGroups`, the answer held, the last one while another
 * is read, has a value.
 */
export type GroupedState = { unreadable: boolean; listsFailed: boolean; failed: boolean; reading: boolean; hasGroups: boolean };

/**
 * groupedView chooses the view. A refusal and a failure are said whatever else is held; an answer
 * with values shows as the table, marked stale while another is read; with none, the page waits
 * while a read is in flight and says nothing matches only once it has settled.
 */
export function groupedView({ unreadable, listsFailed, failed, reading, hasGroups }: GroupedState): GroupedView {
  if (unreadable) return "unreadable";
  if (listsFailed || failed) return "error";
  if (hasGroups) return "table";
  return reading ? "loading" : "empty";
}

/** Basis is the size a table shows: space on disk, or the length of the files. */
export type Basis = "allocated" | "length";

/** groupBasis is the size a table of a list adds up: space on disk where every storage shows it, else the length, the one size every storage has. */
export function groupBasis(listBasis: ListBasis): Basis {
  return listBasis === "allocated" ? "allocated" : "length";
}

/** measureValue is a value's figure in a measure, for bars and order; null where it is not known (never 0). */
export function measureValue(value: PathFigures | undefined, measure: Measure, basis: Basis): number | null {
  if (!value) return null;
  switch (measure.kind) {
    case "paths": return value.path_count;
    case "files": return value.file_count;
    case "size": return basis === "allocated" ? value.allocated_bytes : value.size_bytes;
    case "cost": {
      const amount = micros(value.estimated_storage_cost);
      return amount === undefined ? null : Number(amount) / 1e6;
    }
  }
  const figures = value.attributes?.[measure.key];
  if (!figures || figures.count === 0 || figures.sum === null) return null;
  return measure.op === "avg" ? figures.sum / figures.count : figures[measure.op];
}

/**
 * groupCostBounded says a value's amount is a lower bound, as find marks it: some of its paths have
 * no known cost or were partly counted, or some of its files have no price.
 */
export function groupCostBounded(value: PathFigures) {
  return value.cost_unknown_count > 0 || value.truncated_count > 0 || (value.estimated_storage_cost?.unpriced_objects ?? 0) > 0;
}

/** measureText is a value's figure as a cell shows it: "≥" before a lower bound, "—" where it is not known. */
export function measureText(value: PathFigures | undefined, measure: Measure, basis: Basis): string {
  const figure = measureValue(value, measure, basis);
  if (!value) return "";
  const bound = value.truncated_count > 0 ? "≥" : "";
  switch (measure.kind) {
    case "paths": return value.path_count.toLocaleString();
    case "size": return sizeLabel(figure, value.truncated_count > 0);
    case "files": return figure === null ? "—" : `${bound}${figure.toLocaleString()}`;
    case "cost": return figure === null ? "—" : usdCell(value.estimated_storage_cost!, groupCostBounded(value));
    case "attribute": return figure === null ? "—" : formatAttribute(measure.key, figure).text;
  }
}

/**
 * withoutFigures counts a value's paths that add no figure of their own: never refreshed, or with
 * no stored totals yet, whose files are left out or counted under the path above them.
 */
export function withoutFigures(value: Pick<PathFigures, "unobserved_count" | "without_stored_totals_count" | "totals_in_ancestor_count">) {
  return value.unobserved_count + value.without_stored_totals_count + value.totals_in_ancestor_count;
}

/** measureTitle is a cell's hover: its paths, and for an attribute how many carry a number. */
export function measureTitle(value: PathFigures | undefined, measure: Measure) {
  if (!value) return undefined;
  const paths = `${value.path_count.toLocaleString()} ${value.path_count === 1 ? "path" : "paths"}`;
  if (measure.kind === "attribute") {
    const figures = value.attributes?.[measure.key];
    return `${paths}; ${(figures?.count ?? 0).toLocaleString()} with a number for ${measure.key}${figures?.other_count ? `, ${figures.other_count.toLocaleString()} with text` : ""}`;
  }
  return [
    paths,
    withoutFigures(value) > 0 ? `${withoutFigures(value).toLocaleString()} without stored totals of their own` : undefined,
    value.truncated_count > 0 ? `${value.truncated_count.toLocaleString()} partly counted` : undefined,
  ].filter(Boolean).join(" · ");
}

/** valueKey names a group value for React and lookups; the null value is its own. */
export function valueKey(value: string | null) {
  return value === null ? "\u0000none" : `=${value}`;
}

/**
 * drilled is the list of the paths behind one row or cell: the URL without its grouping, its query
 * filtered to each key's value, `KEY:VALUE`, or to paths without the key, `-KEY:*`, for the null value.
 */
export function drilled(search: RecordSearch, values: Array<[key: string, value: string | null]>): RecordSearch {
  let query = search.q ?? "";
  for (const [key, value] of values) {
    const field = tagField(key);
    query = withMissing(withFieldValues(query, field, value === null ? [] : [value]), field, value === null);
  }
  return { ...withQuery(search, query), group: undefined, across: undefined };
}

/** OTHER names the column that adds up the values of the column key a pivot leaves out. */
export const OTHER = "Other";

/** additive says whether a measure's figures add up across paths, so a pivot can show an Other column. */
export function additive(measure: Measure, overlaps: boolean) {
  if (measure.kind === "attribute") return measure.op === "sum";
  return measure.kind === "paths" || !overlaps;
}

/**
 * otherText is what the Other column shows for `whole`, a row or the All row: its figure less the
 * columns shown, `shown`, where a shown cell is undefined when the row has no paths with that
 * value. A figure partly counted is a lower bound, so the rest is too. It is "…" when a shown
 * cell was not read (`unread`), "—" when a figure is not known, and empty at zero.
 */
export function otherText(whole: PathFigures | undefined, shown: Array<PathFigures | undefined>, measure: Measure, basis: Basis, unread: boolean): string {
  if (!whole) return "";
  if (unread) return "…";
  // An attribute figure is null where no path holds a number, which adds nothing.
  const known = (value: PathFigures) => measureValue(value, measure, basis) ?? (measure.kind === "attribute" ? 0 : null);
  const total = known(whole);
  const cells = shown.flatMap((value) => value ? [known(value)] : []);
  if (total === null || cells.includes(null)) return "—";
  const raw = total - cells.reduce<number>((sum, figure) => sum + (figure ?? 0), 0);
  // Adding fractions leaves a residue that is no figure.
  const figure = Math.abs(raw) < 1e-9 * Math.max(1, Math.abs(total)) ? 0 : raw;
  if (figure === 0) return "";
  const bound = [whole, ...shown].some((value) => (value?.truncated_count ?? 0) > 0) || (measure.kind === "cost" && whole.cost_unknown_count > 0);
  switch (measure.kind) {
    case "paths": return figure.toLocaleString();
    case "size": return sizeLabel(figure, bound);
    case "files": return `${bound ? "≥" : ""}${figure.toLocaleString()}`;
    case "cost": return `${bound ? "≥" : ""}$${Math.round(figure).toLocaleString()}`;
    case "attribute": return formatAttribute(measure.key, figure).text;
  }
}
