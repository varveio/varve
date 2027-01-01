import { infiniteQueryOptions, type QueryKey, queryOptions } from "@tanstack/react-query";
import { listEntries, type Entry, type EntryPage, type EntryRequest } from "../api/v1/contents";
import { getPath, listPathsPage, observationOf, type Attributes as PathAttributes, type Path } from "../api/v1/paths";
import { APIFailure } from "../api/v1/request";
import type { Cost } from "../overview/cost";

/*
 * The explorer, the path inspector and the path lists render rows in the shapes below, which the
 * record page shares. This file reads api/v1 and turns each answer into those shapes until the
 * components take the api/v1 ones. A member the contract does not give is null.
 *
 * The queries are keyed under the path and contents keys below, so every write that invalidates
 * a storage's path reads refetches them (invalidatePathReads).
 */

/** Tag is one effective tag of a row: its value, and the path it is inherited from, or null for the row's own. */
export type Tag = { value: string; inherited_from: string | null };

/** Tags are a row's effective tags by key. */
export type Tags = Record<string, Tag>;

/** Attributes are a path's typed attributes by key. */
export type Attributes = PathAttributes;

/**
 * Exact is what a refresh, or a listing, found of one file or object: its size, its space on disk
 * (null on a Bucket and where unknown) and its modification time.
 */
export type Exact = { bytes: number | null; allocated_bytes?: number | null; modified_at: string | null };

/**
 * Stats are a subtree's figures: its file count, its size and the files of no recorded length it
 * leaves out, its space on disk where the refresh recorded one and the entries of no recorded space
 * it leaves out, and its newest modification time.
 */
export type Stats = { count: number; bytes: number | null; unsized_files?: number; allocated_bytes?: number | null; unmeasured_entries?: number; modified_at: string | null };

/** ListingStats are a listed folder's figures; `bytes` is null where one entry has no size. */
export type ListingStats = { count: number; bytes: number | null; allocated_bytes?: number | null; modified_at: string | null };

/** Exclusions are an observation's counts of what its refresh could not cover, by reason. */
export type Exclusions = { permission_denied: number; nested_mount: number; symlink: number; budget: number; io_error: number };

/** ObservedKind is what a refresh found at a path. */
export type ObservedKind = "absent" | "file" | "directory" | "symlink" | "other" | "object" | "prefix" | "object_and_prefix";

/** PathRow is one path as the components render it: its registration, its metadata and its last observation. */
export type PathRow = {
  storage_id: string;
  path: string;
  registered: boolean;
  registered_at: string | null;
  /** How the path came to be registered (`Path.registration_method`); absent where it is not registered. */
  registration_method?: string;
  description: string | null;
  attributes: Attributes;
  tags?: Tags;
  kind: ObservedKind | null;
  exact: Exact | null;
  coverage: "full" | "truncated" | null;
  /** The entries the read counted and could not read, when they are the only known reason `coverage` is `truncated` (`UnreadEntriesOnly`). */
  unread_entries_only?: number;
  stats: Stats | null;
  observed_at: string | null;
  /** The time the observation is current through (`Observation.current_through`): what decides which of two is newer. */
  current_through: string | null;
  observation_source: "live" | "inventory" | null;
  /** The inventory the observation is in (`Observation.inventory_id`); absent or null for none. */
  observation_inventory_id?: string | null;
  observation_run: string | null;
  exclusions: Exclusions | null;
};

/** Child is one row of a level: a path, with what the listing found of the entry when the level was listed. */
export type Child = PathRow & {
  tags: Tags;
  type: "file" | "directory" | "object" | "prefix" | "symlink" | "other" | null;
  /** Null for a registered path no listing read. */
  navigable: boolean | null;
  listing_exact: Exact | null;
  listing_stats: ListingStats | null;
  issue?: "nested_mount" | "permission_denied" | "changed_during_listing" | "io_error" | "entry_error";
  /** Only on an entry whose name is not UTF-8: its key's bytes, in standard base64. */
  key_base64?: string;
  /** What keeping a listed object, or the objects under a listed row, stored costs a month; absent where the listing does not price it. */
  estimated_storage_cost?: Cost | null;
  /** Set on a key prefix whose totals the listing left out, as summing it would read too much for one page (`not_summed`). */
  not_summed?: boolean;
};

/**
 * rowKeys are the query keys of the rows below; each starts with a prefix that
 * invalidatePathReads marks stale for the whole storage.
 */
export const rowKeys = {
  pathsForStorage: (storageID: string) => ["prefix", storageID] as const,
  path: (storageID: string, path: string) => ["prefix", storageID, path] as const,
  levelsForStorage: (storageID: string) => ["children", storageID] as const,
  level: (storageID: string, path: string) => ["children", storageID, path] as const,
};

/**
 * registeredAutomatically says whether an inventory analysis registered the row on its own, for its
 * stored totals: any method but manual, one this release does not know included.
 */
export function registeredAutomatically(row: Pick<PathRow, "registered" | "registration_method">) {
  return row.registered && row.registration_method !== undefined && row.registration_method !== "manual";
}

/** pathRowFromRegistration is a registered path in the legacy PathRow shape. */
export function pathRowFromRegistration(path: Path): PathRow {
  const observation = observationOf(path);
  const entry = observation?.entry ?? null;
  const subtree = observation?.subtree ?? null;
  const exclusions = observation?.exclusions ?? null;

  return {
    storage_id: path.storage_id,
    path: path.path,
    registered: true,
    registered_at: path.registered_at,
    registration_method: path.registration_method,
    description: path.description,
    attributes: path.attributes,
    tags: legacyTags(path.effective_tags),
    kind: observation?.kind ?? null,
    exact: entry ? { bytes: entry.size_bytes, allocated_bytes: entry.allocated_bytes, modified_at: entry.last_modified_at } : null,
    coverage: observation?.coverage ?? null,
    unread_entries_only: observation?.unread_entries_only,
    stats: subtree ? { count: subtree.file_count, bytes: subtree.size_bytes, unsized_files: subtree.unsized_files, allocated_bytes: subtree.allocated_bytes, modified_at: subtree.last_modified_at } : null,
    observed_at: observation?.observed_at ?? null,
    current_through: observation?.current_through ?? null,
    observation_source: observation?.source ?? null,
    observation_inventory_id: observation?.inventory_id ?? null,
    observation_run: null,
    exclusions: exclusions ? { permission_denied: exclusions.permission_denied, nested_mount: exclusions.nested_mount, symlink: exclusions.symlink, budget: exclusions.over_budget, io_error: exclusions.io_error } : null,
  };
}

/** legacyTags are effective tags as a row's tags: a tag set at the address itself is inherited from nothing. */
function legacyTags(effective: Path["effective_tags"]): Tags {
  return Object.fromEntries(Object.entries(effective).map(([key, tag]) => [key, { value: tag.value, inherited_from: tag.inherited ? tag.inherited_from ?? "" : null }]));
}

/** unregisteredPathRow is a listed address the record holds nothing for. */
function unregisteredPathRow(storageID: string, path: string): PathRow {
  return {
    storage_id: storageID,
    path,
    registered: false,
    registered_at: null,
    description: null,
    attributes: {},
    tags: {},
    kind: null,
    exact: null,
    coverage: null,
    stats: null,
    observed_at: null,
    current_through: null,
    observation_source: null,
    observation_run: null,
    exclusions: null,
  };
}

/** registeredChild is a registered path as a row of the record's own level, with no listing evidence. */
export function registeredChild(path: Path): Child {
  const row = pathRowFromRegistration(path);
  return { ...row, tags: row.tags ?? {}, type: null, navigable: null, listing_exact: null, listing_stats: null };
}

/** folderKinds are the listed kinds that hold a level of their own. */
const folderKinds = new Set<Entry["kind"]>(["directory", "prefix", "object_and_prefix"]);

/**
 * legacyChild is a listed entry as a contents row. A key that is an object and a prefix is a
 * folder, with its subtree's figures. An entry whose name is not UTF-8 has no path: its name is
 * its display text and its bytes mark it as inert.
 */
export function legacyChild(storageID: string, entry: Entry): Child {
  const registration = entry.registration;
  const row = registration ? pathRowFromRegistration(registration) : unregisteredPathRow(storageID, entry.path ?? entry.display_name);
  const folder = folderKinds.has(entry.kind);
  const facts = folder ? null : entry.entry;
  const subtree = entry.subtree;
  const issue = entry.issue;

  return {
    ...row,
    // An address the record holds nothing for has the tags it inherits, where the listing gives them.
    tags: registration ? row.tags ?? {} : legacyTags(entry.effective_tags ?? {}),
    type: entry.kind === "object_and_prefix" ? "prefix" : entry.kind,
    navigable: folder && issue === null && entry.path !== null,
    listing_exact: facts ? { bytes: facts.size_bytes, allocated_bytes: facts.allocated_bytes, modified_at: facts.last_modified_at } : null,
    listing_stats: subtree ? { count: subtree.file_count, bytes: subtree.size_bytes, allocated_bytes: subtree.allocated_bytes, modified_at: subtree.last_modified_at } : null,
    estimated_storage_cost: entry.estimated_storage_cost ?? null,
    ...(issue ? { issue } : {}),
    ...(entry.path === null ? { key_base64: entry.raw_key ?? "" } : {}),
  };
}

/** ContentsPage is one page of a listed level, its entries as contents rows. */
export type ContentsPage = Omit<EntryPage, "items"> & { items: Child[] };

/**
 * pathRecordQuery reads one path of the record (`getPath`): null when nothing is registered there,
 * so the page offers to register it.
 */
export const pathRecordQuery = (storageID: string, path: string) => queryOptions({
  queryKey: rowKeys.path(storageID, path),
  queryFn: async ({ signal }): Promise<PathRow | null> => {
    try {
      return pathRowFromRegistration(await getPath(storageID, path, signal));
    } catch (error) {
      if (error instanceof APIFailure && error.code === "PATH_NOT_REGISTERED") return null;
      throw error;
    }
  },
});

/** REGISTERED_LAYER_LIMIT is the most registered paths one read of a level's registered layer takes: one page of the list. */
export const REGISTERED_LAYER_LIMIT = 1000;

/**
 * registeredLayerQuery reads the nearest registered paths under a path (`listPaths` with
 * `under_path` and `nearest_descendants`, the automatic registrations included, which a row
 * marks as automatic), which leaves the path itself out; the root's is the
 * empty path. It is one page, so a folder's page never reads a whole record: `partial` says more
 * registered paths lie under the path than the page holds.
 */
export const registeredLayerQuery = (storageID: string, path: string) => queryOptions({
  queryKey: [...rowKeys.level(storageID, path), "registered"] as const,
  queryFn: async ({ signal }) => {
    const page = await listPathsPage(storageID, { under_path: path, nearest_descendants: true, include_automatic: true }, { limit: REGISTERED_LAYER_LIMIT }, signal);
    return { items: page.items.map(registeredChild), partial: page.next_cursor !== null };
  },
});

/** CONTENTS_PAGE is how many entries a page of a listed level shows before Load more. */
const CONTENTS_PAGE = 50;

/** ContentsOrder is how a listed level is ordered; absent members are the contract's defaults, name ascending. */
export type ContentsOrder = Pick<EntryRequest, "sort" | "direction">;

/** readContentsPage reads one level in the requested order and source. */
export async function readContentsPage(storageID: string, path: string, order: ContentsOrder, source: "inventory" | "live", cursor?: string, signal?: AbortSignal): Promise<ContentsPage> {
  const page = await listEntries(storageID, { path: path || undefined, source, ...order, limit: CONTENTS_PAGE, cursor, include_automatic: true }, signal);
  // The page's warning counts its key prefixes with no subtree: on a page that has it, those are the ones left unsized.
  const unsized = page.listing.source === "inventory" && page.warnings.some((warning) => warning.code === "not_summed");
  return { ...page, items: page.items.map((entry) => {
    const child = legacyChild(storageID, entry);
    if (page.listing.source === "live") return { ...child, listing_stats: null };
    return unsized && folderKinds.has(entry.kind) && entry.subtree === null ? { ...child, not_summed: true } : child;
  }) };
}

/**
 * contentsPagesQuery pages through one level in server order, from the inventory in use or live.
 * A live level is read only while a live listing is open: Files drops it when the listing closes,
 * so the next press reads storage again, and it is never retried or refetched on its own.
 */
export const contentsPagesQuery = (storageID: string, path: string, order: ContentsOrder, source: "inventory" | "live" = "inventory") => infiniteQueryOptions({
  queryKey: [...rowKeys.level(storageID, path), "contents", order.sort, order.direction, source] as const,
  queryFn: ({ pageParam, signal }) => readContentsPage(storageID, path, order, source, pageParam ?? undefined, signal),
  initialPageParam: null as string | null,
  getNextPageParam: (page) => page.next_cursor ?? undefined,
  staleTime: Infinity,
  ...(source === "live" ? { gcTime: 0, retry: false, networkMode: "always" as const } : {}),
});

/** isLiveContents tells a live level's query by its key, so a write's invalidation can leave it unread. */
export const isLiveContents = (queryKey: QueryKey) => queryKey[0] === "children" && queryKey[3] === "contents" && queryKey[6] === "live";
