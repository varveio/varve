import { observationOf, type Path } from "../api/v1/paths";
import type { PathQuery } from "../api/v1/query";
import type { components } from "../api/v1.gen";
import type { PathListRowData } from "../components/PathList";
import { formatBytes } from "../paths/metrics";
import { parseSizeRange, parseTimeWindow, recordDirectTagFilters, recordStorageIDs, recordTagFilters, type modifiedPresets, type RecordSearch, type RecordSort, type refreshedPresets, type registeredPresets, type SizeRange, type StorageAddress } from "../navigation";

type RegisteredPreset = typeof registeredPresets[number];
type RefreshedPreset = typeof refreshedPresets[number];
type ModifiedPreset = typeof modifiedPresets[number];

type PathFilter = NonNullable<PathQuery["filter"]>;

type PathSort = components["schemas"]["PathSort"];

type PathGroup = components["schemas"]["PathGroup"];

/** PathGroupValue is one value of a grouped tag key: the paths that have it, and their figures added up. */
export type PathGroupValue = components["schemas"]["PathGroupValue"];

/**
 * RowFields is a registered path in the shape the shared row and its details still take: its
 * effective tags under `tags`, an inherited one naming the path it is set on in `inherited_from`.
 */
export type RowFields = Pick<PathListRowData, "attributes" | "coverage" | "description" | "exact" | "exclusions" | "kind" | "observation_run" | "observation_source" | "observed_at" | "path" | "registered" | "registered_at" | "stats" | "storage_id" | "tags" | "unread_entries_only">;

/** RecordRow is a listed path with its storage's identity; rootName names a storage's root row. */
export type RecordRow = PathListRowData & { rootName?: string; selectorRef: StorageAddress };
export type RecordListSort = RecordSort;
export type RefreshState = "unrefreshed" | "missing" | "partial" | "full";

/** ScopeRow is the location's own registration, which an `under_path` query includes. */
export type ScopeRow = {
  attributes?: RowFields["attributes"];
  coverage?: RowFields["coverage"];
  description?: string | null;
  kind?: RowFields["kind"];
  path: string;
  registeredAt?: string | null;
  exact?: RowFields["exact"];
  observedAt?: string | null;
  stats?: RowFields["stats"];
  tags?: RowFields["tags"];
};

/**
 * RecordFilters is what the record page filters by, from its URL and its scope. `storageIDs` and
 * `machineID` narrow it to some storage or to one machine's Filesystems; an empty `storageIDs`
 * matches nothing.
 */
export type RecordFilters = {
  /** Refresh states to admit, OR within the list. */
  observed?: Array<"never" | "absent" | "truncated" | "full">;
  machineID?: string;
  pathPrefix?: string;
  registeredAtGTE?: string;
  registeredAtLT?: string;
  observedAtGTE?: string;
  observedAtLT?: string;
  /** Bounds on the newest modification time the last refresh found. */
  modifiedAtGTE?: string;
  modifiedAtLT?: string;
  sizeGTE?: number;
  sizeLT?: number;
  storageIDs?: string[];
  tags: Record<string, string[]>;
  /** Values set directly on each matching registered path. */
  directTags?: Record<string, string[]>;
  /** Tag keys a row must have no effective value for. */
  tagsMissing?: string[];
  /** Literal search terms; every term must be found in one field. */
  terms?: string[];
};

/** RecordQuerySort is the order the server gives the list. */
export type RecordQuerySort = { field: PathSort; dir: "asc" | "desc" };

/** primaryTagKeys rank first in row tags and in the filter picker. */
export const primaryTagKeys = ["project", "kind", "lifecycle"] as const;
export const refreshChoices: Array<{ label: string; value: RefreshState }> = [
  { label: "Not refreshed yet", value: "unrefreshed" },
  { label: "Missing when last refreshed", value: "missing" },
  { label: "Partly refreshed", value: "partial" },
  { label: "Fully refreshed", value: "full" },
];

/** observedStates maps the picker's refresh states to the query's observed filter. */
export const observedStates = { full: "full", missing: "absent", partial: "truncated", unrefreshed: "never" } as const satisfies Record<RefreshState, NonNullable<RecordFilters["observed"]>[number]>;

function timeRange(gte: string | undefined, lt: string | undefined) {
  return gte || lt ? { ...(gte ? { gte } : {}), ...(lt ? { lt } : {}) } : undefined;
}

/** tagFilter keeps the keys with at least one value, leaving out `omittedKey`. */
function tagFilter(tags: Record<string, string[]> | undefined, omittedKey?: string) {
  const kept = Object.entries(tags ?? {}).filter(([key, values]) => key !== omittedKey && values.length > 0);
  return kept.length ? Object.fromEntries(kept) : undefined;
}

/**
 * pathFilter is the query's filter for these filters, leaving out one tag key's own filters as a
 * grouped count of that key does. It is null when the filters match nothing, as an empty storage
 * list does, so nothing is asked.
 */
export function pathFilter(filters: RecordFilters, omittedKey?: string): PathFilter | null {
  if (filters.storageIDs?.length === 0) return null;

  const missing = filters.tagsMissing?.filter((key) => key !== omittedKey) ?? [];
  const filter: PathFilter = {
    storage_ids: filters.storageIDs,
    under_path: filters.pathPrefix && filters.storageIDs?.length === 1 ? filters.pathPrefix : undefined,
    machine: filters.machineID && !filters.storageIDs ? { id: filters.machineID } : undefined,
    terms: filters.terms?.length ? filters.terms : undefined,
    effective_tags: tagFilter(filters.tags, omittedKey),
    tags: tagFilter(filters.directTags),
    missing_tags: missing.length ? missing : undefined,
    observation_status: filters.observed?.length ? filters.observed : undefined,
    registered_at: timeRange(filters.registeredAtGTE, filters.registeredAtLT),
    observed_at: timeRange(filters.observedAtGTE, filters.observedAtLT),
    last_modified_at: timeRange(filters.modifiedAtGTE, filters.modifiedAtLT),
    size_bytes: filters.sizeGTE !== undefined || filters.sizeLT !== undefined ? { gte: filters.sizeGTE, lt: filters.sizeLT } : undefined,
  };

  return Object.fromEntries(Object.entries(filter).filter(([, value]) => value !== undefined));
}

/** RECORD_PAGE is how many paths one page of the list asks for. */
export const RECORD_PAGE = 200;

/** recordPathQuery asks one page of the list, or null when the filters match nothing. */
export function recordPathQuery(filters: RecordFilters, sort: RecordQuerySort, cursor?: string): PathQuery | null {
  const filter = pathFilter(filters);
  if (!filter) return null;

  return { filter, sort: sort.field, direction: sort.dir, limit: RECORD_PAGE, ...(cursor ? { cursor } : {}) };
}

/**
 * TagGroup is one tag key's values among the filtered paths, with the first of those paths in path
 * order from the same answer when `tagGroupQuery` asked it, and null otherwise.
 */
export type TagGroup = PathGroup & { first: Path | null };

/**
 * tagGroupQuery asks one tag key's values among the filtered paths, by path count or by size. When
 * the filters name one storage, as a location's do, it also asks the first of those paths in path
 * order, which is the location's own row when the filters match it.
 */
export function tagGroupQuery(filters: RecordFilters, key: string, sort: "size" | "count", limit: number): PathQuery | null {
  const filter = pathFilter(filters, key);
  if (!filter) return null;

  const group = { group_by: [key], group_sort: sort === "size" ? "size_bytes" as const : "path_count" as const, group_limit: limit };
  if (filter.storage_ids?.length !== 1) return { filter, include: ["groups"], ...group };

  return { filter, include: ["groups", "items"], sort: "path", direction: "asc", limit: 1, ...group };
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
    description: path.description,
    attributes: path.attributes,
    tags: Object.fromEntries(tags),
    kind: observation?.kind ?? null,
    coverage: observation?.coverage ?? null,
    unread_entries_only: observation?.unread_entries_only,
    exact: entry ? { bytes: entry.size_bytes, allocated_bytes: entry.allocated_bytes, modified_at: entry.last_modified_at } : null,
    stats: subtree ? { bytes: subtree.size_bytes, allocated_bytes: subtree.allocated_bytes, count: subtree.file_count, modified_at: subtree.last_modified_at } : null,
    observed_at: observation?.observed_at ?? null,
    observation_source: observation?.source ?? null,
    observation_run: null,
    exclusions: exclusions ? { budget: exclusions.over_budget, io_error: exclusions.io_error, nested_mount: exclusions.nested_mount, permission_denied: exclusions.permission_denied, symlink: exclusions.symlink } : null,
  };
}

const hour = 60 * 60 * 1000;
const day = 24 * hour;

/** WindowChoice is one relative preset: its label, its chip phrase, and its bounds as ages before now. */
export type WindowChoice<Preset extends string> = { label: string; phrase: string; value: Preset; newerThan?: number; olderThan?: number };

/** registeredPresetChoices are the relative registration windows. */
export const registeredPresetChoices: Array<WindowChoice<RegisteredPreset>> = [
  { label: "Last 24 hours", phrase: "Registered in the last 24 hours", value: "24h", newerThan: day },
  { label: "Last 7 days", phrase: "Registered in the last 7 days", value: "7d", newerThan: 7 * day },
  { label: "Last 30 days", phrase: "Registered in the last 30 days", value: "30d", newerThan: 30 * day },
];

/** refreshedPresetChoices are the relative evidence-time windows: recent, then stale. */
export const refreshedPresetChoices: Array<WindowChoice<RefreshedPreset>> = [
  { label: "Within 24 hours", phrase: "Observed in the last 24 hours", value: "within-24h", newerThan: day },
  { label: "Within 7 days", phrase: "Observed in the last 7 days", value: "within-7d", newerThan: 7 * day },
  { label: "More than 7 days ago", phrase: "Observed more than 7 days ago", value: "older-7d", olderThan: 7 * day },
  { label: "More than 30 days ago", phrase: "Observed more than 30 days ago", value: "older-30d", olderThan: 30 * day },
  { label: "More than 90 days ago", phrase: "Observed more than 90 days ago", value: "older-90d", olderThan: 90 * day },
];

/** modifiedPresetChoices are the relative newest-modification windows: recent, then stale. */
export const modifiedPresetChoices: Array<WindowChoice<ModifiedPreset>> = [
  { label: "Within 7 days", phrase: "Modified in the last 7 days", value: "within-7d", newerThan: 7 * day },
  { label: "Within 30 days", phrase: "Modified in the last 30 days", value: "within-30d", newerThan: 30 * day },
  { label: "More than 30 days ago", phrase: "Modified more than 30 days ago", value: "older-30d", olderThan: 30 * day },
  { label: "More than 90 days ago", phrase: "Modified more than 90 days ago", value: "older-90d", olderThan: 90 * day },
  { label: "More than 180 days ago", phrase: "Modified more than 180 days ago", value: "older-180d", olderThan: 180 * day },
  { label: "More than a year ago", phrase: "Modified more than a year ago", value: "older-365d", olderThan: 365 * day },
];

/** localDayStart is the instant a `YYYY-MM-DD` date begins in this browser's time zone, offset by whole days. */
function localDayStart(date: string, offsetDays = 0) {
  const [year, month, dayOfMonth] = date.split("-").map(Number);
  return new Date(year, month - 1, dayOfMonth + offsetDays).toISOString();
}

type Bounds = { gte?: string; lt?: string };

/** windowBounds resolves a window to query bounds at `now`; a range's dates are inclusive local days. */
function windowBounds<Preset extends string>(value: string | undefined, choices: Array<WindowChoice<Preset>>, now: number): Bounds {
  const chosen = parseTimeWindow(value, choices.map((choice) => choice.value));
  if (!chosen) return {};
  if (chosen.kind === "preset") {
    const choice = choices.find((candidate) => candidate.value === chosen.preset)!;
    return {
      gte: choice.newerThan === undefined ? undefined : new Date(now - choice.newerThan).toISOString(),
      lt: choice.olderThan === undefined ? undefined : new Date(now - choice.olderThan).toISOString(),
    };
  }

  return {
    gte: chosen.from ? localDayStart(chosen.from) : undefined,
    lt: chosen.to ? localDayStart(chosen.to, 1) : undefined,
  };
}

/** registeredBounds resolves the URL's registration-time filter; an explicit since cutoff wins. */
export function registeredBounds(search: RecordSearch, now: number): Bounds {
  if (search.since) return { gte: search.since };
  return windowBounds(search.registered, registeredPresetChoices, now);
}

/** refreshedBounds resolves the URL's evidence-time filter. */
export function refreshedBounds(search: RecordSearch, now: number): Bounds {
  return windowBounds(search.refreshed, refreshedPresetChoices, now);
}

/** modifiedBounds resolves the URL's newest-modification filter. */
export function modifiedBounds(search: RecordSearch, now: number): Bounds {
  return windowBounds(search.modified, modifiedPresetChoices, now);
}

function shortDate(date: string) {
  const [year, month, dayOfMonth] = date.split("-").map(Number);
  const value = new Date(year, month - 1, dayOfMonth);
  const sameYear = year === new Date().getFullYear();

  return value.toLocaleDateString("en-GB", { day: "numeric", month: "short", ...(sameYear ? {} : { year: "numeric" }) });
}

/** windowLabel names a window URL value for its chip, such as "Registered since 1 Aug". */
function windowLabel<Preset extends string>(verb: string, value: string | undefined, choices: Array<WindowChoice<Preset>>) {
  const chosen = parseTimeWindow(value, choices.map((choice) => choice.value));
  if (!chosen) return undefined;
  if (chosen.kind === "preset") return choices.find((choice) => choice.value === chosen.preset)!.phrase;
  if (chosen.from && chosen.to) return chosen.from === chosen.to ? `${verb} on ${shortDate(chosen.from)}` : `${verb} ${shortDate(chosen.from)} – ${shortDate(chosen.to)}`;
  if (chosen.from) return `${verb} since ${shortDate(chosen.from)}`;
  return `${verb} until ${shortDate(chosen.to!)}`;
}

/** registeredWindowLabel names a `registered` URL value for its chip. */
export function registeredWindowLabel(value: string | undefined) {
  return windowLabel("Registered", value, registeredPresetChoices);
}

/** refreshedWindowLabel names a `refreshed` URL value for its chip. */
export function refreshedWindowLabel(value: string | undefined) {
  return windowLabel("Observed", value, refreshedPresetChoices);
}

/** modifiedWindowLabel names a `modified` URL value for its chip. */
export function modifiedWindowLabel(value: string | undefined) {
  return windowLabel("Modified", value, modifiedPresetChoices);
}

const kibibyte = 1024;
const gibibyte = kibibyte ** 3;

/** sizePresetChoices are the common observed-size bounds. */
export const sizePresetChoices: Array<{ label: string; range: SizeRange }> = [
  { label: "At least 1 GiB", range: { gte: gibibyte } },
  { label: "At least 10 GiB", range: { gte: 10 * gibibyte } },
  { label: "At least 100 GiB", range: { gte: 100 * gibibyte } },
  { label: "Under 1 MiB", range: { lt: kibibyte ** 2 } },
];

// Size units follow the CLI's --min-size: a bare letter or an IEC suffix is a power of
// 1024, and an SI suffix such as KB is a power of 1000.
const sizeUnits: Record<string, number> = {
  "": 1, b: 1,
  k: kibibyte, kib: kibibyte, kb: 1e3,
  m: kibibyte ** 2, mib: kibibyte ** 2, mb: 1e6,
  g: gibibyte, gib: gibibyte, gb: 1e9,
  t: kibibyte ** 4, tib: kibibyte ** 4, tb: 1e12,
  p: kibibyte ** 5, pib: kibibyte ** 5, pb: 1e15,
};

/** parseSizeInput reads a byte count such as 512, 1.5G, 10GiB, or 100KB, as `varve find --min-size` does. */
export function parseSizeInput(value: string): number | undefined {
  const match = /^([0-9]+(?:\.[0-9]+)?)\s*([A-Za-z]*)$/.exec(value.trim());
  const multiplier = match ? sizeUnits[match[2].toLowerCase()] : undefined;
  if (!match || multiplier === undefined) return undefined;

  const bytes = Math.round(Number(match[1]) * multiplier);
  return Number.isSafeInteger(bytes) ? bytes : undefined;
}

/** formatSizeInput writes bytes in the largest binary unit that keeps them whole, such as 10G. */
export function formatSizeInput(bytes: number) {
  for (const [unit, size] of [["P", kibibyte ** 5], ["T", kibibyte ** 4], ["G", gibibyte], ["M", kibibyte ** 2], ["K", kibibyte]] as const) {
    if (bytes >= size && bytes % size === 0) return `${bytes / size}${unit}`;
  }
  return String(bytes);
}

/** sizeRangeLabel names a `size` URL value for its chip. */
export function sizeRangeLabel(value: string | undefined) {
  const range = parseSizeRange(value);
  if (!range) return undefined;
  if (range.gte !== undefined && range.lt !== undefined) return `Size ${formatBytes(range.gte)} – under ${formatBytes(range.lt)}`;
  if (range.gte !== undefined) return `Size at least ${formatBytes(range.gte)}`;
  return `Size under ${formatBytes(range.lt!)}`;
}

const axisOrder = ["kind", ...primaryTagKeys.filter((key) => key !== "kind")];

export function activeRecordFilterCount(search: RecordSearch) {
  const tags = recordTagFilters(search);
  const directTags = recordDirectTagFilters(search);
  const storageIDs = recordStorageIDs(search) ?? [];
  const refresh = search.refresh?.split(",").filter(Boolean) ?? [];

  return Object.values(tags).reduce((count, values) => count + values.length, 0)
    + Object.values(directTags).reduce((count, values) => count + values.length, 0)
    + storageIDs.length
    + (search.path ? 1 : 0)
    + (search.machine ? 1 : 0)
    + (search.missing ? 1 : 0)
    + refresh.length
    + (search.since || search.registered ? 1 : 0)
    + (search.refreshed ? 1 : 0)
    + (search.modified ? 1 : 0)
    + (search.size ? 1 : 0);
}

function tagRank(key: string) {
  const index = axisOrder.indexOf(key);
  return index < 0 ? axisOrder.length : index;
}

/** rankTagKeys orders filterable keys: primary keys first, then alphabetical. */
export function rankTagKeys(keys: string[]) {
  const primary: readonly string[] = primaryTagKeys;
  const rank = (key: string) => primary.includes(key) ? primary.indexOf(key) : primary.length;

  return [...keys].sort((left, right) => rank(left) - rank(right) || left.localeCompare(right));
}

/**
 * scopeRowMatches reports whether the server counted the location's own row
 * under these filters, optionally ignoring one tag key as a facet request does.
 */
// A bounded time admits only rows that carry one, as the server's null comparisons do.
function withinBounds(value: string | null | undefined, gte: string | undefined, lt: string | undefined) {
  if (!gte && !lt) return true;
  if (!value) return false;
  const time = Date.parse(value);
  return (!gte || time >= Date.parse(gte)) && (!lt || time < Date.parse(lt));
}

export function scopeRowMatches(scope: ScopeRow, filters: RecordFilters, ignoredKey?: string) {
  if (filters.registeredAtGTE || filters.registeredAtLT) {
    const registeredAt = scope.registeredAt ? Date.parse(scope.registeredAt) : undefined;
    if (registeredAt === undefined) return false;
    if (filters.registeredAtGTE && registeredAt < Date.parse(filters.registeredAtGTE)) return false;
    if (filters.registeredAtLT && registeredAt >= Date.parse(filters.registeredAtLT)) return false;
  }
  if (!withinBounds(scope.observedAt, filters.observedAtGTE, filters.observedAtLT)) return false;
  if (!withinBounds(rowModifiedAt(scope), filters.modifiedAtGTE, filters.modifiedAtLT)) return false;
  if (filters.sizeGTE !== undefined || filters.sizeLT !== undefined) {
    const size = rowSize(scope);
    if (size === null) return false;
    if (filters.sizeGTE !== undefined && size < filters.sizeGTE) return false;
    if (filters.sizeLT !== undefined && size >= filters.sizeLT) return false;
  }
  if (filters.terms?.length && !filters.terms.every((term) => scopeRowHasTerm(scope, term))) return false;
  if (filters.observed?.length && !filters.observed.includes(observedState(scope))) return false;
  if (filters.tagsMissing?.some((key) => key !== ignoredKey && scope.tags?.[key] !== undefined)) return false;
  if (Object.entries(filters.directTags ?? {}).some(([key, values]) => {
    const tag = scope.tags?.[key];
    return !tag || tag.inherited_from !== null || !values.includes(tag.value);
  })) return false;

  return Object.entries(filters.tags).every(([key, values]) => (
    key === ignoredKey || (scope.tags?.[key] !== undefined && values.includes(scope.tags[key].value))
  ));
}

function observedState(scope: ScopeRow) {
  if (scope.kind === null || scope.kind === undefined) return "never";
  if (scope.kind === "absent") return "absent";
  return scope.coverage === "truncated" ? "truncated" : "full";
}

// scopeRowHasTerm mirrors the server's term match: path, direct description,
// direct tag values, and attribute keys or string values.
function scopeRowHasTerm(scope: ScopeRow, term: string) {
  const fields = [
    scope.path,
    scope.description ?? "",
    ...Object.values(scope.tags ?? {}).filter((tag) => tag.inherited_from === null).map((tag) => tag.value),
    ...Object.entries(scope.attributes ?? {}).flatMap(([key, value]) => typeof value === "string" ? [key, value] : [key]),
  ];

  return fields.some((field) => asciiFold(field).includes(asciiFold(term)));
}

/**
 * withoutScopeRow removes the location's own row from one tag key's grouped values. The row is the
 * group's first path when that path is `scope`'s: the server matched it under the filters and
 * added it as that same answer found it, which the cached `scope` may no longer be, so `scope`
 * only names the path and `_filters` is not read. Without that row nothing comes off.
 *
 * Under the `subtree` rule a measured row added its figure, as the server's `figureOf` reads it:
 * its exact entry for a file or object and its subtree otherwise. A Bucket object whose key does
 * not end in `/` is no other path's parent, so its entry comes off exactly. Any other measured
 * row stood in for the figures of the paths below it with its value, so what is left of the value
 * is not known and its figures become null. A truncated row and an unobserved row each counted
 * once, and those come off too. Under `partition` the inventory contribution and coverage of
 * this row are unknown. The remaining path count and any fully counted zero size are exact.
 */
export function withoutScopeRow(group: TagGroup, scope: ScopeRow, _filters: RecordFilters, key: string) {
  if (!group.first || group.first.path !== scope.path) return group.values;

  const row = rowFields(group.first);
  const own = row.tags?.[key]?.value ?? null;
  if (group.basis === "partition") {
    return group.values.flatMap((value) => {
      if (value.value !== own) return [value];
      if (value.path_count === 1) return [];

      const fullyCounted = value.unobserved_count === 0 && value.truncated_count === 0;
      return [{
        ...value,
        ...unknownFigures,
        size_bytes: fullyCounted && value.size_bytes === 0 ? 0 : null,
        allocated_bytes: fullyCounted && value.allocated_bytes === 0 ? 0 : null,
        path_count: value.path_count - 1,
        estimated_storage_cost: null,
        truncated_count: 0,
        unobserved_count: 0,
        cost_unknown_count: 0,
        oldest_observed_at: null,
        newest_observed_at: null,
      }];
    });
  }

  const unobserved = row.kind === null;
  const entry = row.kind === "file" || row.kind === "object";
  const measured = !unobserved && (entry ? row.exact : row.stats) !== null;
  const leaf = row.kind === "object" && !row.path.endsWith("/");
  return group.values
    .map((value) => value.value === own ? {
      ...value,
      ...(measured ? (leaf ? withoutEntry(value, row.exact!) : unknownFigures) : {}),
      path_count: value.path_count - 1,
      truncated_count: !unobserved && row.coverage === "truncated" ? Math.max(0, value.truncated_count - 1) : value.truncated_count,
      unobserved_count: unobserved ? Math.max(0, value.unobserved_count - 1) : value.unobserved_count,
    } : value)
    .filter((value) => value.path_count > 0);
}

const unknownFigures = { file_count: null, size_bytes: null, allocated_bytes: null, last_modified_at: null };

// withoutEntry takes one object's entry off a value's figures. A figure the entry may have
// decided, such as the newest time or an allocation the row does not carry, becomes null, and
// all figures do when no other path added one.
function withoutEntry(value: PathGroupValue, exact: NonNullable<RowFields["exact"]>) {
  if (value.file_count === null || value.file_count <= 1) return unknownFigures;

  const files = value.file_count - 1;

  const newest = value.last_modified_at;
  const decidedNewest = exact.modified_at !== null && (typeof newest !== "string" || Date.parse(exact.modified_at) >= Date.parse(newest));
  return {
    file_count: files,
    size_bytes: value.size_bytes === null || exact.bytes === null ? null : value.size_bytes - exact.bytes,
    allocated_bytes: null,
    last_modified_at: decidedNewest ? null : newest,
  };
}

export function rowTags(row: Pick<RowFields, "tags">) {
  return Object.entries(row.tags ?? {})
    .sort(([left], [right]) => tagRank(left) - tagRank(right) || left.localeCompare(right))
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

/** rowDisplaySize is the size shown in Browse and Record. */
export function rowDisplaySize(row: Pick<RowFields, "storage_id" | "kind" | "exact" | "stats">) {
  if (row.storage_id.toLowerCase().startsWith("bk_")) return rowSize(row);
  if (row.kind === "directory" || row.kind === "prefix" || row.kind === "object_and_prefix") return row.stats?.allocated_bytes ?? null;
  if (row.kind === "file" || row.kind === "object") return row.exact?.allocated_bytes ?? null;
  return null;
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

/** searchTerms splits a search box value into the server's literal terms. */
export function searchTerms(query: string) {
  return query.split(/\s+/).filter(Boolean);
}

/** searchTermsProblem names why the server would reject these terms, or returns undefined. */
export function searchTermsProblem(terms: string[]) {
  if (terms.length > 32) return "Search with at most 32 words.";
  if (terms.some((term) => [...term].length > 256)) return "Search words can be at most 256 characters each.";
  return undefined;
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

/** compareDisplaySize orders measured rows first and breaks ties in server path order. */
export function compareDisplaySize(left: RowFields, right: RowFields, descending: boolean) {
  const bySize = compareNullable(rowDisplaySize(left), rowDisplaySize(right), descending);
  if (bySize) return bySize;
  return left.storage_id < right.storage_id ? -1 : left.storage_id > right.storage_id ? 1 : 0;
}

export function sortRows(rows: RecordRow[], sort: RecordListSort | undefined) {
  const selected = sort ?? "path";
  const descending = selected.endsWith("-desc");
  const field = selected.replace(/-desc$/, "");

  return [...rows].sort((left, right) => {
    let compared = 0;
    if (field === "size") compared = compareNullable(rowDisplaySize(left), rowDisplaySize(right), descending);
    if (field === "files") compared = compareNullable(rowFiles(left), rowFiles(right), descending);
    if (field === "observed") {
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
