import { type QueryClient, queryOptions, useQueries, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import { listPathsPage } from "../api/v1/paths";
import type { PromotedTags } from "../components/PathList";
import { rowKeys } from "../explorer/legacyRows";
import type { RecordSearch } from "../navigation";
import { rowFields, type RowFields } from "./model";
import { scopeCountQuery } from "./reads";

/**
 * NestBlock is why a location's Registered paths cannot show Nested now: a tree of matches would
 * need each match's folders above it, which the API does not give, and the levels come in path
 * order only.
 */
export type NestBlock = "query" | "group" | "sort";

/**
 * nestBlock says what keeps Nested from a location's Registered paths, or undefined where it can
 * show: it needs no query, no grouping and the path order, ascending.
 */
export function nestBlock(search: RecordSearch): NestBlock | undefined {
  if (search.q?.trim()) return "query";
  if (search.group) return "group";
  if (search.sort && search.sort !== "path") return "sort";
  return undefined;
}

/** NEST_BLOCKED is the disabled control's tooltip for each reason. */
export const NEST_BLOCKED: Record<NestBlock, string> = {
  query: "Nested shows every registered path in place; clear the search to use it",
  group: "Nested shows every registered path in place; stop grouping to use it",
  sort: "Nested shows every registered path in place; sort by path to use it",
};

/**
 * NEST_SHOWN is the line under the controls row, for each reason, while the address asks for
 * Nested and the list is shown otherwise: a tap shows no tooltip, and a header's sort leaves Nested.
 */
export const NEST_SHOWN: Record<NestBlock, string> = {
  query: "Showing matches as a list",
  group: "Showing groups, not nested",
  sort: "Showing as a list in this order",
};

/** NEST_PAGE is how many paths one level lists before its Load more. */
const NEST_PAGE = 1000;

/** NearestPage is one page of a level: its paths, how many the level holds, and the next page's cursor. */
type NearestPage = { items: RowFields[]; total: number; next_cursor: string | null };

/**
 * nearestPageQuery reads one page of the nearest registered paths under `path`, the location's
 * own row left out (`listPaths` with `under_path` and `nearest_descendants`), the automatic
 * registrations included, which a nested row shows as the folders they are: the first with no
 * cursor, each after it from where the page before it ended. A page is keyed by that cursor, so
 * when a write moves where the page before ends, the next is read again from there. A level is
 * kept until a write marks it stale, so one closed and opened again is not read again.
 */
function nearestPageQuery(storageID: string, path: string, cursor: string | null) {
  return queryOptions({
    queryKey: [...rowKeys.level(storageID, path), "nearest", cursor] as const,
    queryFn: async ({ signal }): Promise<NearestPage> => {
      const answer = await listPathsPage(storageID, { under_path: path, nearest_descendants: true, include_automatic: true }, { limit: NEST_PAGE, cursor: cursor ?? undefined }, signal);
      return { ...answer, items: answer.items.map(rowFields) };
    },
    staleTime: Infinity,
  });
}

/** COUNTS_AT_ONCE is how many rows' counts are read at once; the rest wait their turn. */
export const COUNTS_AT_ONCE = 4;
let counting = 0;
const waiting: (() => void)[] = [];

/** oneAtATurn runs `read` once fewer than COUNTS_AT_ONCE counts are being read, in the order asked. */
async function oneAtATurn<T>(read: () => Promise<T>) {
  if (counting < COUNTS_AT_ONCE) counting++;
  else await new Promise<void>((resolve) => waiting.push(resolve));
  try {
    return await read();
  } finally {
    // A finished read hands its turn straight to the next, so none starts out of order.
    const next = waiting.shift();
    if (next) next();
    else counting--;
  }
}

/**
 * belowCountQuery counts the registered paths strictly under one row, as Files counts a
 * registered folder's, under the same key, COUNTS_AT_ONCE at a time: the manual ones, and with
 * `automatic` the automatic ones too, as the list shows them. It is kept as a level is.
 */
export function belowCountQuery(storageID: string, path: string, automatic = false) {
  const count = scopeCountQuery({ pathPrefix: path, storageIDs: [storageID], automatic });
  return queryOptions({ ...count, queryFn: (context) => oneAtATurn(async () => count.queryFn!(context)), staleTime: Infinity });
}

/**
 * canHold says whether a registered path can have others under it: on a Bucket a key that ends in
 * `/`, on a Filesystem anything not found as a file (spec/api/wire-rules.md, "Above and under").
 */
export function canHold(kind: "filesystem" | "bucket", row: Pick<RowFields, "kind" | "path">) {
  return kind === "bucket" ? row.path.endsWith("/") : row.kind !== "file";
}

/** pathInside is a path as its parent shows it: the rest after the parent, or the whole path under the root. */
export function pathInside(path: string, parent: string) {
  if (!parent) return path || "/";
  return path.slice(parent.length).replace(/^\//, "") || "/";
}

/**
 * NestItem is one line of the nested list, in the order shown: a registered path at its depth,
 * with its parent's path and whether it is open; or, after a level's rows, that level still being
 * read, failed, or holding more than it shows.
 */
export type NestItem =
  | { kind: "row"; row: RowFields; depth: number; parent: string; open: boolean }
  | { kind: "pending"; depth: number; path: string }
  | { kind: "failed"; depth: number; path: string }
  | { kind: "more"; depth: number; path: string; shown: number; total: number; loading: boolean };

/** NestState is what one location's nested list holds: the rows open, and how many pages each level shows. */
type NestState = { open: ReadonlySet<string>; pages: Readonly<Record<string, number>> };
const UNTOUCHED: NestState = { open: new Set(), pages: {} };

/** NestStore is every location's NestState for one cache, and who listens for a change. */
type NestStore = { states: Map<string, NestState>; listeners: Set<() => void> };

/**
 * nestStores keep each location's NestState beside the cache that holds its levels, past the
 * page: a card's Open or a path's link leaves it, and Back finds the same rows open, their levels
 * read from the cache again.
 */
const nestStores = new WeakMap<QueryClient, NestStore>();

/** nestStore is the cache's NestStore, made the first time it is asked for. */
function nestStore(client: QueryClient) {
  let store = nestStores.get(client);
  if (!store) nestStores.set(client, store = { states: new Map(), listeners: new Set() });
  return store;
}

/**
 * useNestedList lists a location's nearest registered paths and, under each row opened, that
 * row's own, level by level: each level is one read of up to NEST_PAGE paths, made when the row
 * is first opened and kept. Which rows are open, and how many pages each level shows, is the
 * list's own state, never the address; each storage and location keeps its own, so another starts
 * with nothing open, and Back, even from another page, finds what was open there.
 */
export function useNestedList(storageID: string, root: string, enabled: boolean) {
  const client = useQueryClient();
  const location = `${storageID}\u0000${root}`;
  const store = nestStore(client);
  const subscribe = useCallback((listener: () => void) => {
    store.listeners.add(listener);
    return () => void store.listeners.delete(listener);
  }, [store]);
  const { open, pages } = useSyncExternalStore(subscribe, () => store.states.get(location) ?? UNTOUCHED);
  const change = (next: (state: NestState) => NestState) => {
    store.states.set(location, next(store.states.get(location) ?? UNTOUCHED));
    for (const listener of store.listeners) listener();
  };
  const pageCount = (path: string) => pages[path] ?? 1;

  // The pages shown: the root's, and each open row's under a page already read, each page after
  // the first read from the cursor the one before it ended with.
  const pageKey = (path: string, cursor: string | null) => `${path}\u0000${cursor ?? ""}`;
  const levels: { path: string; cursor: string | null }[] = [];
  const walk = (path: string) => {
    let cursor: string | null = null;
    for (let page = 0; page < pageCount(path); page++) {
      levels.push({ path, cursor });
      const data: NearestPage | undefined = client.getQueryData(nearestPageQuery(storageID, path, cursor).queryKey);
      for (const row of data?.items ?? []) if (open.has(row.path)) walk(row.path);
      cursor = data?.next_cursor ?? null;
      if (!cursor) return;
    }
  };
  if (enabled) walk(root);
  const read = useQueries({ queries: levels.map(({ path, cursor }) => nearestPageQuery(storageID, path, cursor)) });
  const answers = new Map(levels.map(({ path, cursor }, index) => [pageKey(path, cursor), read[index]] as const));

  const items: NestItem[] = [];
  const list = (path: string, depth: number) => {
    let cursor: string | null = null;
    let shown = 0;
    let last: NearestPage | undefined;
    for (let page = 0; page < pageCount(path); page++) {
      const answer = answers.get(pageKey(path, cursor));
      // A page asked and not yet read, or failed.
      if (!answer?.data) {
        if (answer?.isError) items.push({ kind: "failed", depth, path });
        else if (!last) items.push({ kind: "pending", depth, path });
        else items.push({ kind: "more", depth, path, shown, total: last.total, loading: true });
        return;
      }
      last = answer.data;
      shown += last.items.length;
      for (const row of last.items) {
        items.push({ kind: "row", row, depth, parent: path, open: open.has(row.path) });
        if (open.has(row.path)) list(row.path, depth + 1);
      }
      cursor = last.next_cursor;
      if (!cursor) return;
    }
    if (last) items.push({ kind: "more", depth, path, shown, total: last.total, loading: false });
  };
  if (enabled) list(root, 0);

  const rootAnswer = answers.get(pageKey(root, null));
  return {
    items,
    rows: items.flatMap((item) => item.kind === "row" ? [item.row] : []),
    /** The location's own level: still read, failed, or read. */
    pending: enabled && !rootAnswer?.data && !rootAnswer?.isError,
    error: rootAnswer?.data ? null : rootAnswer?.error ?? null,
    /** retry reads again the pages of a level that failed, and only those. */
    retry: (path = root) => void client.refetchQueries({ queryKey: [...rowKeys.level(storageID, path), "nearest"], predicate: (query) => query.state.status === "error" }),
    toggle: (path: string, next = !open.has(path)) => change((state) => {
      const changed = new Set(state.open);
      if (next) changed.add(path);
      else changed.delete(path);
      return { ...state, open: changed };
    }),
    loadMore: (path: string) => change((state) => ({ ...state, pages: { ...state.pages, [path]: (state.pages[path] ?? 1) + 1 } })),
  };
}

/**
 * useHeldColumns keeps the Kind or Project column at a location's nested list once any level
 * opened there has shown it, so opening and closing a level does not add and drop a column under
 * the reader. With no location, as for the list, the columns are the rows' own.
 */
export function useHeldColumns(promoted: PromotedTags, location: string | undefined): PromotedTags {
  const [held, setHeld] = useState<PromotedTags & { location?: string }>({ kind: false, project: false });
  const before = held.location === location ? held : { kind: false, project: false };
  const kind = before.kind || promoted.kind;
  const project = before.project || promoted.project;
  // What is shown now is kept for the next render, once this one is committed.
  useEffect(() => {
    if (location !== undefined && (held.location !== location || held.kind !== kind || held.project !== project)) setHeld({ location, kind, project });
  }, [held, kind, location, project]);
  return location === undefined ? promoted : { kind, project };
}
