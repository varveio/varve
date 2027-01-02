import { observationOf, type Path } from "../api/v1/paths";
import type { PathQuery } from "../api/v1/query";
import type { components } from "../api/v1.gen";
import type { PathListRowData } from "../components/PathList";
import { recordStorageIDs, type RecordSearch, type StorageAddress } from "../navigation";
import { idSizeBasis, type SizeBasis } from "../paths/metrics";
import { byKey } from "./keyOrder";
import type { Sort } from "./sort";
import { tagField, tokenizeQuery, withoutField } from "./query";

/** PathFilter is which registered paths a query reads. */
export type PathFilter = NonNullable<PathQuery["filter"]>;

type PathSort = components["schemas"]["PathSort"];

/** PathGroup is one tag key's values among the paths a query matched. */
export type PathGroup = components["schemas"]["PathGroup"];

/** PathGroupValue is one value of a grouped tag key: the paths that have it, and their figures added up. */
export type PathGroupValue = components["schemas"]["PathGroupValue"];

/** PathSummary is the figures of every matching path together, and the storages they are in. */
export type PathSummary = components["schemas"]["PathSummary"];

/** PathFigures are what a value of a group and the summary both add up. */
export type PathFigures = Omit<PathGroupValue, "value" | "columns">;

/**
 * RowFields is a registered path in the shape the shared row and its details still take: its
 * effective tags under `tags`, an inherited one naming the path it is set on in `inherited_from`.
 */
export type RowFields = Pick<PathListRowData, "attributes" | "coverage" | "description" | "exact" | "exclusions" | "kind" | "observation_run" | "observation_source" | "observed_at" | "current_through" | "path" | "registered" | "registered_at" | "registration_method" | "stats" | "storage_id" | "tags" | "unread_entries_only">;

/** RecordRow is a listed path with its storage's identity; rootName names a storage's root row. */
export type RecordRow = PathListRowData & { rootName?: string; selectorRef: StorageAddress };

/**
 * RecordFilters is what the record page filters by, from its URL and its scope. `storageIDs` and
 * `machineID` narrow it to some storage or to one machine's Filesystems; an empty `storageIDs`
 * matches nothing.
 */
export type RecordFilters = {
  machineID?: string;
  /** The location the paths are under; "" for a storage's root, whose own row is left out as a location's is. */
  pathPrefix?: string;
  storageIDs?: string[];
  /** The query, in Varve's search syntax (`PathFilter.query`). */
  query?: string;
  /** The attributes each listed path returns (projection); they never narrow the paths. Absent returns all. */
  itemAttributes?: string[];
  /** Lists the automatic registrations too, which every query leaves out unless it reads them. */
  automatic?: boolean;
};

/** RecordQuerySort is the order the server gives the list: a field as the query names it, `@KEY` for an attribute. */
export type RecordQuerySort = { field: PathSort; dir: "asc" | "desc" };

/** refreshChoices are the words of a `refresh:` term, in the query's order, and their labels. */
export const refreshChoices = [
  { label: "Never refreshed", value: "never" },
  { label: "Absent", value: "absent" },
  { label: "Truncated", value: "truncated" },
  { label: "Full", value: "full" },
];

/**
 * pathFilter is the query's filter for these filters, leaving out one tag key's own conditions
 * from the query text as a grouped count of that key does, so its other values are counted too.
 * It is null when the filters match nothing, as an empty storage list does, or when the text cannot be split, as one ending in a lone
 * `\` cannot, so nothing is asked.
 */
export function pathFilter(filters: RecordFilters, omittedKey?: string): PathFilter | null {
  if (filters.storageIDs?.length === 0 || (filters.query && tokenizeQuery(filters.query).problem)) return null;

  const query = filters.query && omittedKey !== undefined ? withoutField(filters.query, tagField(omittedKey)) : filters.query ?? "";
  const filter: PathFilter = {
    storage_ids: filters.storageIDs,
    under_path: filters.pathPrefix && filters.storageIDs?.length === 1 ? filters.pathPrefix : undefined,
    machine: filters.machineID && !filters.storageIDs ? { id: filters.machineID } : undefined,
    query: query.trim() ? query : undefined,
    include_automatic: filters.automatic || undefined,
  };

  return Object.fromEntries(Object.entries(filter).filter(([, value]) => value !== undefined));
}

/**
 * insideFilter is pathFilter's filter for the paths inside the filters' location alone, never the
 * location's own row, which the list leaves out (`strictly_under`). Its figures would otherwise
 * stand for everything under it, so a summary, a grouping or a key list adds up what the list shows.
 */
export function insideFilter(filters: RecordFilters, omittedKey?: string): PathFilter | null {
  const filter = pathFilter(filters, omittedKey);
  return filter && filters.pathPrefix !== undefined && filters.storageIDs?.length === 1 ? { ...filter, under_path: filters.pathPrefix, strictly_under: true } : filter;
}

/** RECORD_PAGE is how many paths one page of the list asks for. */
export const RECORD_PAGE = 200;

/**
 * recordPathQuery asks one page of the list, or null when the filters match nothing. The list
 * never shows the location's own row, so it asks only for the paths inside it.
 */
export function recordPathQuery(filters: RecordFilters, sort: RecordQuerySort, cursor?: string): PathQuery | null {
  const filter = insideFilter(filters);
  if (!filter) return null;

  const projection = filters.itemAttributes ? { item_attributes: filters.itemAttributes } : {};
  return { filter, sort: sort.field, direction: sort.dir, ...projection, limit: RECORD_PAGE, ...(cursor ? { cursor } : {}) };
}

/**
 * tagGroupQuery asks one tag key's values among the filtered paths inside the location, by path
 * count or by size: the paths the list shows, never the location's own row, so a value's count is
 * what choosing it lists.
 */
export function tagGroupQuery(filters: RecordFilters, key: string, sort: "size" | "count", limit: number): PathQuery | null {
  const filter = insideFilter(filters, key);
  if (!filter) return null;

  return { filter, include: ["groups"], group_by: [key], group_sort: sort === "size" ? "file_size" : "paths", group_limit: limit };
}

/**
 * rowFields is a registered path in the shape the shared row and its details still take: what its
 * last refresh found, flattened, and its effective tags with the path each inherited one is set on.
 */
export function rowFields(path: Path): RowFields {
  const observation = observationOf(path);
  const entry = observation?.entry ?? null;
  const subtree = observation?.subtree ?? null;
  const exclusions = observation?.exclusions ?? null;
  const tags = Object.entries(path.effective_tags).map(([key, tag]) => [key, { value: tag.value, inherited_from: tag.inherited ? tag.inherited_from ?? "" : null }] as const);

  return {
    storage_id: path.storage_id,
    path: path.path,
    registered: true,
    registered_at: path.registered_at,
    registration_method: path.registration_method,
    description: path.description,
    attributes: path.attributes,
    tags: Object.fromEntries(tags),
    kind: observation?.kind ?? null,
    coverage: observation?.coverage ?? null,
    unread_entries_only: observation?.unread_entries_only,
    exact: entry ? { bytes: entry.size_bytes, allocated_bytes: entry.allocated_bytes, modified_at: entry.last_modified_at } : null,
    stats: subtree ? { bytes: subtree.size_bytes, unsized_files: subtree.unsized_files, allocated_bytes: subtree.allocated_bytes, unmeasured_entries: subtree.unmeasured_entries, count: subtree.file_count, modified_at: subtree.last_modified_at } : null,
    observed_at: observation?.observed_at ?? null,
    current_through: observation?.current_through ?? null,
    observation_source: observation?.source ?? null,
    observation_run: null,
    exclusions: exclusions ? { budget: exclusions.over_budget, io_error: exclusions.io_error, nested_mount: exclusions.nested_mount, permission_denied: exclusions.permission_denied, symlink: exclusions.symlink } : null,
  };
}

/**
 * WindowChoice is one relative time window a picker offers: its label and its match in the query, as `>=now-7d` (newer than) or `<now-90d` (older than).
 */
export type WindowChoice = { label: string; match: string };

/**
 * windows names relative time windows in one wording for every time field: `>=now-7d` is
 * `In the last 7 days`, `<now-365d` is `More than 1 year ago`.
 */
function windows(...matches: string[]): WindowChoice[] {
  return matches.map((match) => {
    const [, newer, count, unit] = /^(>=|<)now-(\d+)([hd])$/.exec(match)!;
    const span = unit === "d" && count === "365" ? "1 year" : `${count} ${unit === "h" ? "hours" : "days"}`;
    return { label: newer === ">=" ? `In the last ${span}` : `More than ${span} ago`, match };
  });
}

/** registeredPresetChoices are the relative registration windows. */
export const registeredPresetChoices = windows(">=now-24h", ">=now-7d", ">=now-30d");

/** refreshedPresetChoices are the relative evidence-time windows: recent, then stale. */
export const refreshedPresetChoices = windows(">=now-24h", ">=now-7d", "<now-7d", "<now-30d", "<now-90d");

/** modifiedPresetChoices are the relative newest-modification windows: recent, then stale. */
export const modifiedPresetChoices = windows(">=now-7d", ">=now-30d", "<now-30d", "<now-90d", "<now-180d", "<now-365d");

const kibibyte = 1024n;
const gibibyte = kibibyte ** 3n;

/** SizeRange is an inclusive lower and an exclusive upper byte bound. */
export type SizeRange = { gte?: bigint; lt?: bigint };

/** sizePresetChoices are the common observed-size bounds. */
export const sizePresetChoices: Array<{ label: string; range: SizeRange }> = [
  { label: "At least 1 GiB", range: { gte: gibibyte } },
  { label: "At least 10 GiB", range: { gte: 10n * gibibyte } },
  { label: "At least 100 GiB", range: { gte: 100n * gibibyte } },
  { label: "Under 1 MiB", range: { lt: kibibyte ** 2n } },
];

/** activeRecordFilterCount counts the filters a URL holds: each item of its query, each storage, its path and its machine. */
export function activeRecordFilterCount(search: RecordSearch) {
  return tokenizeQuery(search.q ?? "").tokens.length
    + (recordStorageIDs(search)?.length ?? 0)
    + (search.path ? 1 : 0)
    + (search.machine ? 1 : 0);
}

/** rowTags lists a row's tags, the featured keys first in their order, then the rest by key. */
export function rowTags(row: Pick<RowFields, "tags">, featured: string[] = []) {
  const rank = (key: string) => featured.includes(key) ? featured.indexOf(key) : featured.length;
  return Object.entries(row.tags ?? {})
    .sort(([left], [right]) => rank(left) - rank(right) || byKey(left, right))
    .map(([key, tag]) => ({
      key,
      value: tag.value,
      inherited: tag.inherited_from !== null,
      sourcePath: tag.inherited_from,
    }));
}

/** rowSize is the observed size the server's size sort and filter use, or null without one. */
export function rowSize(row: Partial<Pick<RowFields, "exact" | "kind" | "stats">>) {
  if (row.kind === "directory" || row.kind === "prefix" || row.kind === "object_and_prefix") return row.stats?.bytes ?? null;
  if (row.kind === "file" || row.kind === "object") return row.exact?.bytes ?? null;
  return null;
}

/** rowSizeBasis is the size a row shows: its storage's, where the list that holds the row knows it. */
export function rowSizeBasis(row: Pick<PathListRowData, "sizeBasis" | "storage_id">): SizeBasis {
  return row.sizeBasis ?? idSizeBasis(row.storage_id);
}

/** rowAllocated is a row's observed space on disk, or null without one, as in a Bucket. */
export function rowAllocated(row: Pick<RowFields, "exact" | "kind" | "stats">) {
  if (row.kind === "directory" || row.kind === "prefix" || row.kind === "object_and_prefix") return row.stats?.allocated_bytes ?? null;
  if (row.kind === "file" || row.kind === "object") return row.exact?.allocated_bytes ?? null;
  return null;
}

/** rowDisplaySize is the size shown in Files and Record. */
export function rowDisplaySize(row: Pick<PathListRowData, "sizeBasis" | "storage_id" | "kind" | "exact" | "stats">) {
  return rowSizeBasis(row) === "logical" ? rowSize(row) : rowAllocated(row);
}

/**
 * rowModifiedAt is the modification time the server's modified sort and filter use: the
 * newest covered file or object under a navigable row, a file or object's own time, or
 * null when unknown.
 */
export function rowModifiedAt(row: Partial<Pick<RowFields, "exact" | "kind" | "stats">>) {
  if (row.kind === "directory" || row.kind === "prefix" || row.kind === "object_and_prefix") return row.stats?.modified_at ?? null;
  if (row.kind === "file" || row.kind === "object") return row.exact?.modified_at ?? null;
  return null;
}

/** rowFiles is the inclusive count of files or objects under a navigable row, not counting folders. */
export function rowFiles(row: RowFields) {
  if (row.kind === "directory" || row.kind === "prefix" || row.kind === "object_and_prefix") return row.stats?.count ?? null;
  return null;
}

function asciiFold(value: string) {
  return value.replace(/[A-Z]/g, (letter) => letter.toLowerCase());
}

/** matchRanges returns the merged, ordered ranges where any term occurs in value. */
export function matchRanges(value: string, terms: string[]) {
  const haystack = asciiFold(value);
  const ranges: Array<[number, number]> = [];

  for (const term of terms) {
    const needle = asciiFold(term);
    let start = 0;
    while (needle && start <= haystack.length - needle.length) {
      const index = haystack.indexOf(needle, start);
      if (index === -1) break;
      ranges.push([index, index + needle.length]);
      start = index + needle.length;
    }
  }

  ranges.sort((left, right) => left[0] - right[0]);
  const merged: Array<[number, number]> = [];
  for (const range of ranges) {
    const last = merged[merged.length - 1];
    if (last && range[0] <= last[1]) last[1] = Math.max(last[1], range[1]);
    else merged.push([...range]);
  }

  return merged;
}

function compareNullable(left: number | null, right: number | null, descending: boolean) {
  if (left === null && right === null) return 0;
  if (left === null) return 1;
  if (right === null) return -1;
  return descending ? right - left : left - right;
}

type SizedRow = Parameters<typeof rowDisplaySize>[0];

/** compareDisplaySize orders measured rows first and breaks ties in server path order. */
export function compareDisplaySize(left: SizedRow, right: SizedRow, descending: boolean) {
  const bySize = compareNullable(rowDisplaySize(left), rowDisplaySize(right), descending);
  if (bySize) return bySize;
  return left.storage_id < right.storage_id ? -1 : left.storage_id > right.storage_id ? 1 : 0;
}

/** sortRows orders rows by a built-in field as the server does; any other field orders them by path. */
export function sortRows(rows: RecordRow[], sort: Sort | undefined) {
  const { field, dir } = sort ?? { field: "path", dir: "asc" };
  const descending = dir === "desc";

  return [...rows].sort((left, right) => {
    let compared = 0;
    if (field === "size") compared = compareNullable(rowDisplaySize(left), rowDisplaySize(right), descending);
    if (field === "files") compared = compareNullable(rowFiles(left), rowFiles(right), descending);
    if (field === "refreshed") {
      const leftObserved = left.observed_at ? new Date(left.observed_at).valueOf() : null;
      const rightObserved = right.observed_at ? new Date(right.observed_at).valueOf() : null;
      compared = compareNullable(leftObserved, rightObserved, descending);
    }
    if (field === "modified") {
      const leftModified = rowModifiedAt(left);
      const rightModified = rowModifiedAt(right);
      compared = compareNullable(leftModified ? Date.parse(leftModified) : null, rightModified ? Date.parse(rightModified) : null, descending);
    }
    if (field === "registered") {
      const leftRegistered = left.registered_at ? new Date(left.registered_at).valueOf() : null;
      const rightRegistered = right.registered_at ? new Date(right.registered_at).valueOf() : null;
      compared = compareNullable(leftRegistered, rightRegistered, descending);
    }
    if (field === "path") {
      compared = left.storageName.localeCompare(right.storageName) || left.path.localeCompare(right.path);
      if (descending) compared *= -1;
    }

    return compared || left.path.localeCompare(right.path) || left.storageName.localeCompare(right.storageName);
  });
}
