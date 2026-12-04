import { Search } from "lucide-react";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { useQuery } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { LocationLink } from "../components/LocationLink";
import { type ComponentProps, type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { type Machine, machineListQuery } from "../api/v1/machines";
import type { PathQuery, PathQueryResult } from "../api/v1/query";
import { type Storage, storageListQuery, storageSettings } from "../api/v1/storage";
import { listColumnChoices, LoadingRows, PathListHeader, PathListRow, pathListStyle, promotedTags, resourceKind, rowColumns, useCompactList, useRowInspector } from "../components/PathList";
import { ListColumnsMenu, useListDisplay } from "../components/ListDisplay";
import { NothingRegisteredInside } from "../explorer/StorageExplorer";
import { SortMenu, useValueRowKeys, type SortChoice } from "./RecordShortcuts";
import { ADD_STORAGE_HREF, parseRecordSearch, parseSizeRange, recordDirectTagFilters, recordHref, recordSort, recordTagFilters, resourceHref, withRecordTags, type RecordSearch, type RecordSort, type StorageAddress } from "../navigation";
import { PathInspector } from "../paths/PathInspector";
import { copyText } from "../lib/clipboard";
import { useMediaQuery } from "../lib/use-mobile";
import { compareDisplaySize, RECORD_PAGE, modifiedBounds, observedStates, refreshedBounds, registeredBounds, rowFields, scopeRowMatches, searchTerms, searchTermsProblem, type RecordFilters, type RecordListSort, type RecordQuerySort, type RecordRow, type RefreshState, type RowFields } from "./model";
import { RecordFilterBar, type MachineChoice } from "./RecordFilterBar";
import { recordPage, recordKeys } from "./reads";
import { BUCKETS, machineFilesystems, storageResource, THIS_MACHINE, useRecordMachine } from "../storage/machines";

const LAST_VISIT_KEY = "varve.record.lastVisitAt";
const FIRST_FILESYSTEM_COMMAND = "varve storage add /explicit/path";

/**
 * INSPECTOR_CAPABILITIES are the names a row's details still check before they offer a part. The
 * browser no longer reads what a server can do: every part is offered, and a part the server has
 * not built shows its failure.
 */
const INSPECTOR_CAPABILITIES = ["descriptions.direct", "paths.attributes", "paths.sparse", "tags.direct"];

function rowKey(row: RowFields) {
  return `${row.storage_id}:${row.path}`;
}

const sortFields = {
  files: "file_count",
  modified: "last_modified_at",
  observed: "observed_at",
  path: "path",
  registered: "registered_at",
  size: "size_bytes",
} as const satisfies Record<string, RecordQuerySort["field"]>;

/** recordQuerySort is the server's order for a sort of the URL. */
function recordQuerySort(sort: RecordSort): RecordQuerySort {
  const field = sort.replace(/-desc$/, "") as keyof typeof sortFields;
  return { field: sortFields[field], dir: sort.endsWith("-desc") ? "desc" : "asc" };
}

type SizeStream = { items: PathQueryResult["items"]; cursor: string | null; total: number };
type MixedSizeCursor = { filesystem: SizeStream; bucket: SizeStream };
type RecordCursor = string | MixedSizeCursor;
type RecordPageResult = Omit<PathQueryResult, "next_cursor"> & { next_cursor: RecordCursor | null };

/** readMixedSizes merges two server-ordered streams, keeping unread rows for the next page. */
async function readMixedSizes(filters: RecordFilters, storageIDs: string[], dir: RecordQuerySort["dir"], signal: AbortSignal, cursor?: MixedSizeCursor): Promise<RecordPageResult> {
  const read = async (kind: "filesystem" | "bucket", next?: string) => {
    const page = await recordPage({ ...filters, storageIDs: storageIDs.filter((id) => resourceKind(id) === kind) },
      { field: kind === "filesystem" ? "allocated_bytes" : "size_bytes", dir }, signal, next);
    if (next && next === page.next_cursor) throw new Error("record cursor did not advance");
    return { items: page.items, cursor: page.next_cursor, total: page.total };
  };
  let [filesystem, bucket] = cursor ? [cursor.filesystem, cursor.bucket] : await Promise.all([read("filesystem"), read("bucket")]);
  let fsIndex = 0;
  let bkIndex = 0;
  const items: PathQueryResult["items"] = [];
  while (items.length < RECORD_PAGE) {
    if (fsIndex === filesystem.items.length && filesystem.cursor) {
      const page = await read("filesystem", filesystem.cursor);
      if (page.total !== filesystem.total) throw new Error("record changed while loading the next page");
      filesystem = page;
      fsIndex = 0;
      continue;
    }
    if (bkIndex === bucket.items.length && bucket.cursor) {
      const page = await read("bucket", bucket.cursor);
      if (page.total !== bucket.total) throw new Error("record changed while loading the next page");
      bucket = page;
      bkIndex = 0;
      continue;
    }
    const fs = filesystem.items[fsIndex];
    const bk = bucket.items[bkIndex];
    if (!fs && !bk) break;
    if (fs && (!bk || compareDisplaySize(rowFields(fs), rowFields(bk), dir === "desc") <= 0)) {
      items.push(fs);
      fsIndex++;
    } else {
      items.push(bk);
      bkIndex++;
    }
  }
  const next = {
    filesystem: { ...filesystem, items: filesystem.items.slice(fsIndex) },
    bucket: { ...bucket, items: bucket.items.slice(bkIndex) },
  };
  const more = next.filesystem.cursor || next.bucket.cursor || next.filesystem.items.length || next.bucket.items.length;
  return { items, total: filesystem.total + bucket.total, next_cursor: more ? next : null, groups: {} };
}

/** RecordMachineChoice is one choice of the Machine filter and what it narrows the list to. */
type RecordMachineChoice = MachineChoice & { machineID?: string; otherMachine: boolean; storageIDs: string[] };

/**
 * machineChoices orders this machine's Filesystems, then each other machine's by slug, then
 * Buckets, as the Machine filter offers them. A choice without storage is left out.
 */
function machineChoices(storage: Storage[], machines: Machine[], own: Machine | null | undefined): RecordMachineChoice[] {
  const filesystems = (machine: Machine) => storage.filter((item) => storageSettings(item, "filesystem")?.machine_id === machine.id).map((item) => item.id);
  const others = machines.filter((machine) => machine.id !== own?.id).sort((left, right) => left.slug.localeCompare(right.slug));
  const choices: RecordMachineChoice[] = [
    ...(own ? [{ label: `${own.slug} (this machine)`, machineID: own.id, otherMachine: false, storageIDs: filesystems(own), token: THIS_MACHINE }] : []),
    ...others.map((machine) => ({ label: machine.slug, machineID: machine.id, otherMachine: true, storageIDs: filesystems(machine), token: machine.slug })),
    { label: "Buckets", otherMachine: false, storageIDs: storage.filter((item) => item.kind === "bucket").map((item) => item.id), token: BUCKETS },
  ];

  return choices.filter((choice) => choice.storageIDs.length > 0);
}

/** RowStorage is how a row names its storage: where it is, its name, and the address its links and selector use. */
type RowStorage = Pick<RecordRow, "location" | "selectorRef" | "storageName" | "storageRef">;

/**
 * rowStorage names a row's storage by its slug, and a page reached by its storage's ID keeps
 * linking by ID; a Filesystem's location leads with its machine. A storage the list does not
 * hold is named by its ID.
 */
function rowStorage(storageID: string, storage: Storage | undefined, machines: Machine[], byID: boolean | undefined): RowStorage & { location: string[] } {
  if (!storage) return { location: [storageID], selectorRef: storageID, storageName: storageID, storageRef: storageID };

  const settings = storageSettings(storage, "filesystem");
  const machine = machines.find((item) => item.id === settings?.machine_id);
  const ref = storage.slug ?? storage.id;
  const name = storage.slug ?? (machine && settings ? `${machine.slug}:${settings.path}` : storage.id);
  const storageRef: StorageAddress = byID ? storage.id : ref;
  return { location: machine ? [machine.slug, name] : [name], selectorRef: ref, storageName: name, storageRef };
}

/** withoutTerms is a list query's key less its search terms, so a retyped search keeps the rows up. */
function withoutTerms(key: readonly unknown[]) {
  const query = key.at(-1) as PathQuery | null | undefined;
  return JSON.stringify([...key.slice(0, -1), query ? { ...query, filter: { ...query.filter, terms: undefined } } : null]);
}

/** RecordScope narrows the population to one location and names the route that owns its URL. */
export type RecordScope = {
  /** Direct attributes of the location itself, which a search term can match. */
  attributes?: RowFields["attributes"];
  base: string;
  /** byID is true on a page opened by its storage's ID, whose links keep that ID. */
  byID?: boolean;
  /** Observation coverage of the location itself, for refresh-state filters. */
  coverage?: RowFields["coverage"];
  /** Direct description of the location itself. */
  description?: string | null;
  /** Observed kind of the location itself, for refresh-state filters. */
  kind?: RowFields["kind"];
  path: string;
  /** Registration time of the location itself, when it is registered. */
  registeredAt?: string | null;
  /** Exact facts and last refresh time of the location itself, for size and refresh-time filters. */
  exact?: RowFields["exact"];
  observedAt?: string | null;
  selfRegistered: boolean;
  /** Inclusive observed stats of the location itself, which tag facets sum. */
  stats?: RowFields["stats"];
  storageID: string;
  /** Effective tags of the location itself; rows omit the ones they share with it. */
  tags?: RowFields["tags"];
  /** otherMachine is true for a Filesystem on another machine, whose contents cannot be listed here. */
  otherMachine?: boolean;
};

function pathInsideScope(path: string, scope: RecordScope) {
  if (!scope.path) return path || "/";

  const rest = path.slice(scope.path.length);
  return rest.replace(/^\//, "") || "/";
}

function EmptyRecordGuidance() {
  const [copied, setCopied] = useState(false);

  function copyCommand() {
    copyText(FIRST_FILESYSTEM_COMMAND).then(() => setCopied(true), () => undefined);
  }

  return <section aria-label="Empty record guidance" className="max-w-xl space-y-4 py-4">
    <p className="secondary">The record holds machines, storage, cloud accounts, inventories, and registered paths with what was written about them and what their last refresh found.</p>
    <div className="panel flex items-center gap-4 p-4"><code className="min-w-0 break-all">{FIRST_FILESYSTEM_COMMAND}</code><Button aria-label="Copy command" variant="ghost" onClick={copyCommand}>{copied ? "Copied" : "Copy"}</Button></div>
    <p className="secondary">Or <LocationLink href={ADD_STORAGE_HREF}>add storage</LocationLink> here in the browser.</p>
    <p className="secondary">Or ask an agent to register meaningful output.</p>
    <p className="secondary">Or use the varve-survey skill to map an existing full machine.</p>
  </section>;
}

function readPreviousVisit() {
  try {
    const value = window.localStorage.getItem(LAST_VISIT_KEY);
    return value ? parseRecordSearch({ since: value }).since : undefined;
  } catch {
    return undefined;
  }
}

function storeVisit(now: number) {
  try {
    window.localStorage.setItem(LAST_VISIT_KEY, new Date(now).toISOString());
  } catch {
    // The shareable URL carries an active cutoff; browser storage is best-effort.
  }
}

/** useSettledValue returns value once it has stopped changing for delay milliseconds. */
function useSettledValue<T>(value: T, delay: number) {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const timer = window.setTimeout(() => setSettled(value), delay);
    return () => window.clearTimeout(timer);
  }, [delay, value]);

  return settled;
}

/** RowInspector opens a registered-path row's details, linking to its location when the browser can address it. */
function RowInspector({ provider, row, ...sheet }: Omit<ComponentProps<typeof PathInspector>, "locationHref" | "path" | "row" | "storage"> & { provider?: ComponentProps<typeof PathInspector>["storage"]["provider"]; row: RecordRow }) {
  const kind = resourceKind(row.storage_id);

  return <PathInspector
    {...sheet}
    locationHref={resourceHref(kind, row.storageRef, row.path)}
    path={row.path}
    row={row}
    storage={{ id: row.storage_id, kind, name: row.storageName, provider }}
  />;
}

/** sortNames are each order's words, ascending then descending, beside the path order's own name. */
const sortNames = {
  files: ["Fewest files first", "Most files first"],
  modified: ["Oldest write first", "Newest write first"],
  observed: ["Least recently observed", "Recently observed"],
  registered: ["Earliest registered", "Recently registered"],
  size: ["Smallest first", "Largest first"],
} as const;

/**
 * sortName names a list's order in the Sort menu's words, including one a column header set: the
 * path order is `pathName` (Location across storages, else Path), reversed when descending.
 */
function sortName(sort: RecordListSort, pathName: string) {
  const descending = sort.endsWith("-desc");
  const field = sort.replace(/-desc$/, "") as keyof typeof sortNames | "path";
  if (field === "path") return descending ? `${pathName}, reversed` : pathName;

  return sortNames[field][descending ? 1 : 0];
}

/**
 * RecordMachineScope narrows the whole record to one machine's Filesystems, `storageIDs`, for a
 * machine's page whose route `base` owns the URL; it offers no Machine filter.
 */
export type RecordMachineScope = { base: string; storageIDs: string[] };

/**
 * RecordPage renders one searchable, filterable, sortable registered-path population: the whole
 * record, one location's (`scope`) or one machine's (`machine`).
 */
export function RecordPage({ machine: machineScope, now, onPopulationCountChange, scope, search }: { machine?: RecordMachineScope; now: () => number; onPopulationCountChange?(count: number | undefined): void; scope?: RecordScope; search: RecordSearch }) {
  const compact = useCompactList();
  // Below 768 px the search field is too narrow for the full placeholder; its accessible name stays complete.
  const shortPlaceholder = useMediaQuery("(max-width: 767px)");
  const router = useRouter();
  const listHeading = useRef<HTMLHeadingElement>(null);
  const loadMoreController = useRef<AbortController | undefined>(undefined);
  const [draft, setDraft] = useState(search.q ?? "");
  const [headerSort, setHeaderSort] = useState<RecordListSort>(recordSort(search.sort) ?? "path");
  const [pagination, setPagination] = useState<{
    baseUpdatedAt: number;
    items: RowFields[];
    key: string;
    nextCursor: RecordCursor | null;
    total: number;
  }>({ baseUpdatedAt: 0, items: [], key: "", nextCursor: null, total: 0 });
  const [loadingMore, setLoadingMore] = useState(false);
  const [loadMoreError, setLoadMoreError] = useState(false);
  const [display, setDisplay] = useListDisplay();
  const [previousVisitAt] = useState(readPreviousVisit);
  const [visitAt] = useState(now);
  const storage = useQuery(storageListQuery);
  const machines = useQuery(machineListQuery);
  const own = useRecordMachine();
  const storageItems = useMemo(() => storage.data ?? [], [storage.data]);
  const machineItems = useMemo(() => machines.data ?? [], [machines.data]);
  const groups = useMemo(() => machineChoices(storageItems, machineItems, own.machine), [machineItems, own.machine, storageItems]);
  // A location already names its one storage, and a machine's page its Filesystems, so the
  // machine filter applies only to the whole record.
  const machineFilter = scope || machineScope ? undefined : search.machine;
  const storageListsLoaded = storage.isSuccess && !machines.isPending && !own.pending;
  // An unknown machine matches nothing, never the whole record.
  const machineChoice = machineFilter && storageListsLoaded ? groups.find((group) => group.token === machineFilter) ?? { label: machineFilter, otherMachine: false, storageIDs: [], token: machineFilter } : undefined;
  // The filter is offered while it is active, so a shared link never narrows the list invisibly.
  const machineGroups = !scope && !machineScope && (machineFilter || groups.some((group) => group.otherMachine)) ? groups : undefined;
  const machineStorageIDs = machineChoice && !machineChoice.machineID ? machineChoice.storageIDs : undefined;
  const storageIDs = useMemo(() => scope ? [scope.storageID] : machineScope?.storageIDs ?? machineStorageIDs, [machineScope?.storageIDs, machineStorageIDs, scope]);
  // Until the storage lists load, a machine filter names nothing; record and facet reads wait for them.
  const machineReady = !machineFilter || machineChoice !== undefined;
  const tagFilters = useMemo(() => recordTagFilters(search), [search]);
  const directTagFilters = useMemo(() => recordDirectTagFilters(search), [search]);
  const selectedRefresh = useMemo(() => (search.refresh?.split(",").filter(Boolean) ?? []) as RefreshState[], [search.refresh]);
  const query = search.q?.trim() ?? "";
  const terms = useMemo(() => searchTerms(query), [query]);
  const termsProblem = searchTermsProblem(terms);
  const settledQuery = useSettledValue(query, 250);
  // Terms the server would reject are not sent; the list states why instead.
  const serverQuery = termsProblem ? "" : settledQuery;
  // A relative window resolves when the filter changes, so the query key stays stable while it is shown.
  const registeredAt = useMemo(() => registeredBounds({ registered: search.registered, since: search.since }, Date.now()), [search.registered, search.since]);
  const observedAt = useMemo(() => refreshedBounds({ refreshed: search.refreshed }, Date.now()), [search.refreshed]);
  const modifiedAt = useMemo(() => modifiedBounds({ modified: search.modified }, Date.now()), [search.modified]);
  const sizeRange = useMemo(() => parseSizeRange(search.size) ?? {}, [search.size]);
  const machineID = machineChoice?.machineID;
  const filters = useMemo<RecordFilters>(() => ({
    machineID,
    pathPrefix: scope?.path || undefined,
    registeredAtGTE: registeredAt.gte,
    registeredAtLT: registeredAt.lt,
    observedAtGTE: observedAt.gte,
    observedAtLT: observedAt.lt,
    modifiedAtGTE: modifiedAt.gte,
    modifiedAtLT: modifiedAt.lt,
    sizeGTE: sizeRange.gte,
    sizeLT: sizeRange.lt,
    storageIDs,
    tags: tagFilters,
    directTags: directTagFilters,
    terms: serverQuery ? searchTerms(serverQuery) : undefined,
    observed: selectedRefresh.length ? selectedRefresh.map((state) => observedStates[state]) : undefined,
    tagsMissing: search.missing ? [search.missing] : undefined,
  }), [directTagFilters, machineID, modifiedAt, observedAt, registeredAt, scope?.path, sizeRange, search.missing, selectedRefresh, serverQuery, storageIDs, tagFilters]);
  // The rows of tag values are chosen from the whole population here, not the filtered one.
  const scopeFilters = useMemo<RecordFilters>(() => ({ machineID, pathPrefix: scope?.path || undefined, storageIDs, tags: {} }), [machineID, scope?.path, storageIDs]);
  const valueRowKeys = useValueRowKeys(scopeFilters, machineReady && !compact);
  const listStorages = storageIDs ?? machineChoice?.storageIDs ?? storageItems.map((item) => item.id);
  const hasFilesystems = listStorages.some((id) => resourceKind(id) === "filesystem");
  const hasBuckets = listStorages.some((id) => resourceKind(id) === "bucket");
  const sizeSort = headerSort === "size" || headerSort === "size-desc";
  const mixedSize = sizeSort && hasFilesystems && hasBuckets;
  const serverSort = recordQuerySort(headerSort);
  if (sizeSort && hasFilesystems && !hasBuckets) serverSort.field = "allocated_bytes";
  const baseKey = recordKeys.page(filters, serverSort);
  const queryKey = mixedSize ? [...baseKey.slice(0, -1), listStorages, baseKey.at(-1)] : baseKey;
  const recordRequestKey = JSON.stringify(queryKey);
  const record = useQuery({
    queryKey,
    queryFn: ({ signal }): Promise<RecordPageResult> => mixedSize ? readMixedSizes(filters, listStorages, serverSort.dir, signal) : recordPage(filters, serverSort, signal),
    enabled: machineReady && (!sizeSort || storageIDs !== undefined || storage.isSuccess),
    placeholderData: (previous, previousQuery) => previousQuery && withoutTerms(previousQuery.queryKey) === withoutTerms(queryKey) ? previous : undefined,
  });

  useEffect(() => setDraft(search.q ?? ""), [search.q]);
  useEffect(() => setHeaderSort(recordSort(search.sort) ?? "path"), [search.sort]);
  useEffect(() => storeVisit(visitAt), [visitAt]);
  useEffect(() => {
    loadMoreController.current?.abort();
    setLoadingMore(false);
    setLoadMoreError(false);

    return () => loadMoreController.current?.abort();
  }, [recordRequestKey]);

  const storageByID = new Map(storageItems.map((item) => [item.id, item] as const));
  const paginationIsCurrent = pagination.key === recordRequestKey && pagination.baseUpdatedAt === record.dataUpdatedAt;
  const appendedItems = paginationIsCurrent ? pagination.items : [];
  const rawRows = [...(record.data?.items.map(rowFields) ?? []), ...appendedItems];
  const isScopeRow = (item: RowFields) => scope !== undefined && item.storage_id === scope.storageID && item.path === scope.path;
  // A list across storages leads each path with its location; one limited to one storage, by a
  // filter or because the record holds one, does not.
  const showsLocation = !scope && listStorages.length !== 1;
  const rows: RecordRow[] = rawRows
    .filter((item) => !isScopeRow(item))
    .map((item) => {
      // Links follow the page: one opened by its storage's ID keeps that ID. A copied selector does not.
      const named = rowStorage(item.storage_id, storageByID.get(item.storage_id), machineItems, scope?.byID && item.storage_id === scope.storageID);
      // A storage's root row is named by its location's last part, with or without the rest.
      return { ...item, ...named, location: showsLocation ? named.location : undefined, rootName: named.location.at(-1)! };
    });
  const promoted = promotedTags(rows);
  const columns = rowColumns(display, showsLocation, promoted, hasFilesystems);
  const scopeRow = scope?.selfRegistered ? { attributes: scope.attributes, coverage: scope.coverage, description: scope.description, kind: scope.kind, path: scope.path, registeredAt: scope.registeredAt, exact: scope.exact, observedAt: scope.observedAt, stats: scope.stats, tags: scope.tags } : undefined;
  const scopeRowCount = scopeRow && scopeRowMatches(scopeRow, filters) ? 1 : 0;
  // The server's total includes the location's own row when it matches; pagination compares
  // against that, and the displayed total leaves it out.
  const serverTotal = paginationIsCurrent ? pagination.total : (record.data?.total ?? 0);
  const total = Math.max(0, serverTotal - scopeRowCount);
  // A placeholder page's cursor belongs to the previous search and would be rejected.
  const nextCursor = record.isPlaceholderData ? null : paginationIsCurrent ? pagination.nextCursor : (record.data?.next_cursor ?? null);
  const indexComplete = record.isSuccess && nextCursor === null && rows.length === total;
  const partialIndex = record.isSuccess && !indexComplete;
  const visibleRows = termsProblem ? [] : rows;
  const inspector = useRowInspector(visibleRows, rowKey);
  const pending = (machineReady && record.isPending) || storage.isPending;
  const loadError = record.error || storage.error;
  const hasAnyFilters = Object.keys(tagFilters).length > 0 || Object.keys(directTagFilters).length > 0 || Boolean(machineFilter || search.since || search.registered || search.refreshed || search.modified || search.size || search.missing || query) || selectedRefresh.length > 0;
  const emptyRecord = !scope && !pending && !loadError && record.isSuccess && total === 0 && !hasAnyFilters;
  // The count beside the search is the server's total; it is left out while the rows are still
  // those of the previous search.
  const staleRows = record.isPlaceholderData || (!termsProblem && settledQuery !== query);
  const matchCount = !hasAnyFilters || pending || loadError || termsProblem || staleRows || !record.isSuccess ? undefined : total;

  useEffect(() => {
    onPopulationCountChange?.(pending || loadError || !record.isSuccess ? undefined : total);
  }, [loadError, onPopulationCountChange, pending, record.isSuccess, total]);

  function focusListHeading() {
    window.requestAnimationFrame(() => {
      listHeading.current?.focus({ preventScroll: true });
      listHeading.current?.scrollIntoView?.({ block: "start" });
    });
  }

  function navigate(next: RecordSearch, focusList = false) {
    return router.navigate({ href: recordHref(next, scope?.base ?? machineScope?.base) }).then(() => {
      if (!focusList) return;
      focusListHeading();
    });
  }

  // Starting a search adds one address and each later keystroke replaces it, so Back returns to
  // the list before the search rather than undoing one letter.
  function navigateQuery(value: string) {
    router.navigate({ href: recordHref({ ...search, q: value || undefined }, scope?.base ?? machineScope?.base), replace: draft !== "" });
  }

  function addTag(key: string, value: string) {
    const values = tagFilters[key] ?? [];
    if (values.includes(value)) return;
    navigate(withRecordTags(search, { ...tagFilters, [key]: [...values, value] }), true);
  }

  function retryRecord() {
    void record.refetch();
    if (storage.isError) void storage.refetch();
  }

  // The server's path order is by storage, then path, so across storages it is the location's order.
  const pathName = showsLocation ? "Location" : "Path";
  const sortChoices: SortChoice[] = ([
    ["path", pathName],
    ["size-desc", "Largest first"],
    ["files-desc", "Most files first"],
    ["modified-desc", "Newest write first"],
    ["registered-desc", "Recently registered"],
  ] as const).map(([sort, label]) => ({ available: true, label, sort }));

  function clearFilters() {
    void navigate({ inventory: search.inventory, sort: search.sort, view: search.view }, true);
  }

  function selectHeaderSort(next: RecordListSort) {
    setHeaderSort(next);
    void navigate({ ...search, sort: next });
  }

  async function loadMore() {
    if (!nextCursor || loadingMore) return;

    const cursor = nextCursor;
    const controller = new AbortController();
    loadMoreController.current?.abort();
    loadMoreController.current = controller;
    setLoadingMore(true);
    setLoadMoreError(false);

    try {
      const page = typeof cursor === "string" ? await recordPage(filters, serverSort, controller.signal, cursor)
        : await readMixedSizes(filters, listStorages, serverSort.dir, controller.signal, cursor);
      if (controller.signal.aborted) return;
      if (page.total !== serverTotal || page.next_cursor === cursor) throw new Error("record changed while loading the next page");

      setPagination((current) => ({
        baseUpdatedAt: record.dataUpdatedAt,
        items: [...(current.key === recordRequestKey && current.baseUpdatedAt === record.dataUpdatedAt ? current.items : []), ...page.items.map(rowFields)],
        key: recordRequestKey,
        nextCursor: page.next_cursor,
        total: page.total,
      }));
    } catch {
      if (!controller.signal.aborted) setLoadMoreError(true);
    } finally {
      if (!controller.signal.aborted) setLoadingMore(false);
    }
  }

  if (emptyRecord) return <EmptyRecordGuidance />;
  if (scope && record.isSuccess && total === 0 && !hasAnyFilters) {
    return <NothingRegisteredInside action={{ href: `${scope.base}?view=browse`, label: `Browse this ${resourceKind(scope.storageID) === "bucket" ? "bucket" : "folder"}` }} />;
  }

  // Every loaded row is shown, so the footer says how much of the total that is.
  const qualification = !pending && !loadError && partialIndex;
  const listMessage = (content: ReactNode, alert = false) => <div className="record-message panel" role={alert ? "alert" : undefined}>{content}</div>;
  const canLoadMore = !pending && !loadError && Boolean(nextCursor);
  const inspected = inspector.row ? storageByID.get(inspector.row.storage_id) : undefined;

  return <div data-testid="record-home" className="min-w-0 w-full">
    <section aria-labelledby="registered-paths-heading" data-testid="record-grid" className="path-list-grid" style={pathListStyle(columns)}>
      <div className="record-toolbar">
        <RecordFilterBar
          sortMenu={<SortMenu choices={sortChoices} current={sortName(headerSort, pathName)} onSelect={selectHeaderSort} selected={headerSort} />}
          valueRowKeys={valueRowKeys}
          columnsMenu={<ListColumnsMenu columns={listColumnChoices(promoted, hasFilesystems)} display={display} onChange={setDisplay} />}
          filters={filters} machineGroups={machineGroups} onNavigate={navigate} previousVisitAt={previousVisitAt} scopeRow={scopeRow} search={search}
          searchField={<>
            <div className="record-search"><Search aria-hidden size={16} /><Input aria-label="Search paths, descriptions, direct tag values, and attribute keys or string values" placeholder={shortPlaceholder ? "Search" : "Search paths, descriptions, direct tag values, and attribute keys or string values"} value={draft} onChange={(event) => { const value = event.target.value; setDraft(value); navigateQuery(value); }} /></div>
            <span aria-live="polite" className="record-match-count">{matchCount === undefined ? "" : `${matchCount.toLocaleString()} ${matchCount === 1 ? "path" : "paths"}`}</span>
          </>}
        />
      </div>
      <div data-testid="record-list-panel" className="path-subgrid path-list-panel">
        <h2 className="visually-hidden" id="registered-paths-heading" ref={listHeading} tabIndex={-1}>Registered paths</h2>
        <PathListHeader bandProps={{ "data-has-next-page": Boolean(nextCursor), "data-loaded-count": rows.length, "data-testid": "record-header-band", "data-total": total }} columns={columns} kind={hasFilesystems !== hasBuckets ? hasFilesystems ? "filesystem" : "bucket" : undefined} sort={{ disabled: () => false, onSelect: selectHeaderSort, selected: headerSort }} />
        {pending ? <LoadingRows display={display} />
          : loadError ? listMessage(<>The registered record could not be loaded. <Button variant="ghost" onClick={retryRecord}>Retry</Button></>, true)
            : rows.length === 0 ? listMessage(<><p>{hasAnyFilters ? <>No paths match these filters. <Button onClick={clearFilters} variant="ghost">Clear all</Button></> : scope ? "Nothing is registered under this path." : "No registered paths yet."}</p>{!hasAnyFilters && !scope && storage.data?.length === 0 && <p>Run <code>{FIRST_FILESYSTEM_COMMAND}</code>, ask your agent to register meaningful output, or use the varve-survey skill for an existing full machine.</p>}</>)
              : visibleRows.length === 0 ? listMessage(<p>{termsProblem ?? <>No paths match these filters. <Button onClick={clearFilters} variant="ghost">Clear all</Button></>}</p>)
                : <ul aria-label="Registered path list" className="path-subgrid m-0 p-0">
                  {visibleRows.map((row) => <PathListRow columns={columns} compact={compact} detailsRef={inspector.detailsRef(row)} display={display} linkSearch={scope ? { inventory: search.inventory, view: "browse" } : undefined} key={rowKey(row)} onOpen={() => inspector.open(row)} onTag={addTag} row={row} selected={inspector.isSelected(row)} terms={terms} visiblePath={scope ? pathInsideScope(row.path, scope) : row.path || row.rootName || row.storageName} />)}
                </ul>}
      </div>
      {(qualification || canLoadMore || loadMoreError) && <div className="record-qualification">
        {(qualification || canLoadMore) && <p className="record-count">
          {qualification && <span aria-live="polite">{`Showing ${rows.length.toLocaleString()} of ${total.toLocaleString()}`}</span>}
          {qualification && canLoadMore && <span aria-hidden>·</span>}
          {canLoadMore && <Button variant="ghost" size="sm" disabled={loadingMore} onClick={() => void loadMore()}>{loadingMore ? "Loading…" : "Load more"}</Button>}
        </p>}
        {loadMoreError && <p className="notice notice-error" role="alert">More registered paths could not be loaded. Try again.</p>}
      </div>}
    </section>
    {inspector.row && <RowInspector {...inspector.sheet} capabilities={INSPECTOR_CAPABILITIES} filesystems={machineItems.flatMap((machine) => machineFilesystems(storageItems, machine))} provider={inspected && inspected.kind === "bucket" ? storageResource(inspected, machineItems, own.machine).provider : undefined} row={inspector.row} />}
  </div>;
}
