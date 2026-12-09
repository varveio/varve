import { Button, buttonVariants } from "../components/ui/button";
import { useQuery } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { LocationLink } from "../components/LocationLink";
import { type ComponentProps, type CSSProperties, type ReactNode, useEffect, useId, useMemo, useRef, useState } from "react";
import { type Machine, machineListQuery } from "../api/v1/machines";
import type { PathQuery, PathQueryResult } from "../api/v1/query";
import { APIFailure } from "../api/v1/request";
import { type Storage, storageListQuery, storageSettings } from "../api/v1/storage";
import { listColumnChoices, LoadingRows, PathListHeader, PathListRow, pathListStyle, promotedTags, resourceKind, rowColumns, useCompactList, useRowInspector } from "../components/PathList";
import { useListDisplay } from "../components/ListDisplay";
import { useLinkResolver } from "../attributes/format";
import { NothingRegisteredInside } from "../explorer/StorageExplorer";
import { useFeatureKey, useRowKey } from "./RecordShortcuts";
import { FeaturedKeys } from "./keyOrder";
import { useStorageDisplay } from "../views/model";
import { SortMenu } from "./SortMenu";
import { parseSort, PATH_SORT, sortKey, sortOn, sortParam, type Sort } from "./sort";
import { ADD_STORAGE_HREF, recordHref, resourceHref, validRFC3339Instant, withoutFilters, withQuery, type RecordSearch, type StorageAddress } from "../navigation";
import { PathInspector } from "../paths/PathInspector";
import { copyText } from "../lib/clipboard";
import { useMediaQuery } from "../lib/use-mobile";
import { useOverflowsX, useStickyBar } from "../lib/sticky";
import { compareDisplaySize, RECORD_PAGE, rowFields, type RecordFilters, type RecordQuerySort, type RecordRow, type RowFields } from "./model";
import { MachineSelect, RecordFilterBar, type MachineChoice } from "./RecordFilterBar";
import { recordPage, recordKeys, scopeCountQuery } from "./reads";
import { registeredCount, ScopeStrip, type ScopeWhere } from "../location/ScopeStrip";
import { usePrefetchKeys } from "./useKeys";
import { ColumnsMenu } from "./ColumnsMenu";
import { columnsValue, parseColumns } from "./fields";
import { QueryBar, type QueryBarHandle, queryFault } from "./QueryBar";
import { fieldValues, queryWords, tagField, tokenizeQuery, withFieldValues } from "./query";
import { AllRow, downloadText, rowsCSV } from "./totals";
import { groupedView, grouping, groupTableQuery, measureToken, withGrouping } from "./group";
import { GroupByMenu, MeasureSelect } from "./GroupControls";
import { GroupTable } from "./GroupTable";
import { NEST_SHOWN, nestBlock, pathInside, useHeldColumns, useNestedList } from "./nest";
import { NestControl, NestedRow, NestLine } from "./Nested";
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

/**
 * recordQuerySort is the server's order for a sort of the URL: a tag by its field in the query, an
 * attribute as `@KEY`, and size as the space on disk where only Filesystems are listed.
 */
function recordQuerySort({ field, dir }: Sort, onDisk: boolean): RecordQuerySort {
  const on = sortOn(field);
  if (on === "tag") return { field: tagField(sortKey(field)), dir };
  return { field: on === "builtin" && field === "size" ? onDisk ? "on_disk" : "file_size" : field, dir };
}

/** SizeStream is one kind of storage's rows read so far. */
type SizeStream = { items: PathQueryResult["items"]; cursor: string | null; total: number };
type MixedSizeCursor = { filesystem: SizeStream; bucket: SizeStream };
type RecordCursor = string | MixedSizeCursor;
type RecordPageResult = Omit<PathQueryResult, "next_cursor"> & { next_cursor: RecordCursor | null };

/** readMixedSizes merges two server-ordered streams, keeping unread rows for the next page. */
async function readMixedSizes(filters: RecordFilters, storageIDs: string[], dir: RecordQuerySort["dir"], signal: AbortSignal, cursor?: MixedSizeCursor): Promise<RecordPageResult> {
  const read = async (kind: "filesystem" | "bucket", next?: string) => {
    const page = await recordPage({ ...filters, storageIDs: storageIDs.filter((id) => resourceKind(id) === kind) },
      { field: kind === "filesystem" ? "on_disk" : "file_size", dir }, signal, next);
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

/** withoutQuery is a list query's key less its query text, so a retyped search keeps the rows up. */
function withoutQuery(key: readonly unknown[]) {
  const query = key.at(-1) as PathQuery | null | undefined;
  return JSON.stringify([...key.slice(0, -1), query ? { ...query, filter: { ...query.filter, query: undefined } } : null]);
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
    return validRFC3339Instant(value);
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

/**
 * NoMatch is the list when its filters match nothing: it says so with the query, and offers to clear
 * the filters or, on a location's page, to search all storage with the same query.
 */
function NoMatch({ onClear, query, searchAll }: { onClear(): void; query: string; searchAll?: string }) {
  return <div className="record-empty">
    <p className="record-empty-title">No registered paths match</p>
    {query && <p className="record-empty-query" title={query}>{query}</p>}
    <div className="record-empty-actions">
      <Button onClick={onClear} variant="ghost">Clear filters</Button>
      {searchAll && <LocationLink className={buttonVariants({ variant: "ghost" })} data-slot="button" href={searchAll}>Search all storage</LocationLink>}
    </div>
  </div>;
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

/**
 * RecordMachineScope narrows the whole record to one machine's Filesystems, `storageIDs`, for a
 * machine's page whose route `base` owns the URL; it offers no Machine filter.
 */
export type RecordMachineScope = { base: string; storageIDs: string[] };

/**
 * RecordPage renders one searchable, filterable, sortable registered-path population: the whole
 * record, one location's (`scope`) or one machine's (`machine`).
 */
export function RecordPage({ machine: machineScope, now, scope, search, views, where }: {
  machine?: RecordMachineScope;
  now: () => number;
  scope?: RecordScope;
  search: RecordSearch;
  /** The storage's pinned views, between the scope strip and the toolbar. */
  views?: ReactNode;
  /** Where the list looks, which its scope strip names; the whole record's by default. */
  where?: ScopeWhere;
}) {
  const compact = useCompactList();
  // Below 768 px the search bar is too narrow for the full placeholder; its accessible name stays complete.
  const shortPlaceholder = useMediaQuery("(max-width: 767px)");
  const queryBar = useRef<QueryBarHandle>(null);
  const queryProblemID = useId();
  const router = useRouter();
  const listHeading = useRef<HTMLHeadingElement>(null);
  const [toolbarElement, setToolbarElement] = useState<HTMLDivElement | null>(null);
  const [toolbarMarker, setToolbarMarker] = useState<HTMLDivElement | null>(null);
  const [grid, setGrid] = useState<HTMLElement | null>(null);
  const bar = useStickyBar(toolbarElement, toolbarMarker);
  const gridScrolls = useOverflowsX(grid);
  const loadMoreController = useRef<AbortController | undefined>(undefined);
  const sort = useMemo(() => parseSort(search.sort), [search.sort]);
  const headerSort = sort ?? PATH_SORT;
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
  // Every address the page writes keeps its route.
  const base = scope?.base ?? machineScope?.base;
  const storageListsLoaded = storage.isSuccess && !machines.isPending && !own.pending;
  // An unknown machine matches nothing, never the whole record.
  const machineChoice = machineFilter && storageListsLoaded ? groups.find((group) => group.token === machineFilter) ?? { label: machineFilter, otherMachine: false, storageIDs: [], token: machineFilter } : undefined;
  // The filter is offered while it is active, so a shared link never narrows the list invisibly.
  const machineGroups = !scope && !machineScope && (machineFilter || groups.some((group) => group.otherMachine)) ? groups : undefined;
  const machineStorageIDs = machineChoice && !machineChoice.machineID ? machineChoice.storageIDs : undefined;
  const storageIDs = useMemo(() => scope ? [scope.storageID] : machineScope?.storageIDs ?? machineStorageIDs, [machineScope?.storageIDs, machineStorageIDs, scope]);
  // Until the storage lists load, a machine filter names nothing; record and facet reads wait for them.
  const machineReady = !machineFilter || machineChoice !== undefined;
  const query = search.q ?? "";
  // The list highlights the free text of the query it shows.
  const terms = useMemo(() => queryWords(query), [query]);
  const machineID = machineChoice?.machineID;
  const chosenFields = useMemo(() => parseColumns(search.cols), [search.cols]);
  const sortOnKey = sortOn(headerSort.field);
  const sortedKey = sortOnKey === "builtin" ? undefined : { kind: sortOnKey, key: sortKey(headerSort.field) };
  // A list sorted by a key shows it, as a last column when no column names it.
  const fields = useMemo(() => sortedKey && !chosenFields.some((field) => field.kind === sortedKey.kind && field.key === sortedKey.key)
    ? [...chosenFields, sortedKey] : chosenFields, [chosenFields, sortedKey?.kind, sortedKey?.key]);
  const attributeKeys = useMemo(() => fields.filter((field) => field.kind === "attribute").map((field) => field.key), [fields]);
  const filters = useMemo<RecordFilters>(() => ({
    machineID,
    pathPrefix: scope?.path,
    storageIDs,
    // The server reads the query and reads `now` in it once for each request.
    query: query || undefined,
    // The list asks only for the attributes its columns show.
    itemAttributes: attributeKeys,
  }), [attributeKeys, machineID, scope?.path, query, storageIDs]);
  // The rows of tag values are chosen from the whole population here, not the filtered one.
  const scopeFilters = useMemo<RecordFilters>(() => ({ machineID, pathPrefix: scope?.path, storageIDs }), [machineID, scope?.path, storageIDs]);
  // A grouped table reads its own total, the summary of its paths, and no list or rows of values.
  // On a storage's pages its featured keys lead every list of keys.
  const storageDisplay = useStorageDisplay(scope?.storageID);
  const featured = storageDisplay.featuredTags;
  const valueRowKey = useRowKey(scopeFilters, search.row, featured, machineReady && !compact && !search.group);
  const featureKey = useFeatureKey(scope?.storageID ?? "", featured);
  const scopeCount = useQuery({ ...scopeCountQuery(scopeFilters), enabled: machineReady });
  // A location's page lists its nearest paths level by level where nest=1 asks it and nothing keeps it from it.
  const nestBlocked = nestBlock(search);
  const nested = Boolean(scope && search.nest && !nestBlocked);
  const nestedList = useNestedList(scope?.storageID ?? "", scope?.path ?? "", nested);
  const links = useLinkResolver();
  const listStorages = storageIDs ?? machineChoice?.storageIDs ?? storageItems.map((item) => item.id);
  const hasFilesystems = listStorages.some((id) => resourceKind(id) === "filesystem");
  const hasBuckets = listStorages.some((id) => resourceKind(id) === "bucket");
  // A grouped list measures size by default where an inventory counts the objects under its paths.
  const group = grouping(search, listStorages.some((id) => storageItems.find((item) => item.id === id)?.inventory_id));
  const sizeSort = headerSort.field === "size";
  const mixedSize = sizeSort && hasFilesystems && hasBuckets;
  const serverSort = recordQuerySort(headerSort, hasFilesystems && !hasBuckets);
  const baseKey = recordKeys.page(filters, serverSort);
  const queryKey = mixedSize ? [...baseKey.slice(0, -1), listStorages, baseKey.at(-1)] : baseKey;
  const recordRequestKey = JSON.stringify(queryKey);
  const record = useQuery({
    queryKey,
    queryFn: ({ signal }): Promise<RecordPageResult> => mixedSize ? readMixedSizes(filters, listStorages, serverSort.dir, signal) : recordPage(filters, serverSort, signal),
    enabled: machineReady && !group && !nested && (!sizeSort || storageIDs !== undefined || storage.isSuccess),
    placeholderData: (previous, previousQuery) => previousQuery && withoutQuery(previousQuery.queryKey) === withoutQuery(queryKey) ? previous : undefined,
  });

  const grouped = useQuery({ ...groupTableQuery(filters, group), enabled: machineReady && Boolean(group) });
  // What the page counts: the table's paths when grouped, the location's when nested, else the list's.
  const counted = group ? grouped : nested ? scopeCount : record;

  // The toolbar's key pickers open on keys already read, asked once the page has its figures.
  usePrefetchKeys(scopeFilters, machineReady && counted.isSuccess);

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
  const rawRows = nested ? nestedList.rows : [...(record.data?.items.map(rowFields) ?? []), ...appendedItems];
  // A list across storages leads each path with its location; one limited to one storage, by a
  // filter or because the record holds one, does not.
  const showsLocation = !scope && listStorages.length !== 1;
  const rows: RecordRow[] = rawRows
    .map((item) => {
      // Links follow the page: one opened by its storage's ID keeps that ID. A copied selector does not.
      const named = rowStorage(item.storage_id, storageByID.get(item.storage_id), machineItems, scope?.byID && item.storage_id === scope.storageID);
      // A storage's root row is named by its location's last part, with or without the rest.
      return { ...item, ...named, location: showsLocation ? named.location : undefined, rootName: named.location.at(-1)! };
    });
  const promoted = useHeldColumns(promotedTags(rows), nested ? `${scope?.storageID}\u0000${scope?.path}` : undefined);
  const columns = rowColumns(display, showsLocation, promoted, hasFilesystems, fields);
  const serverTotal = paginationIsCurrent ? pagination.total : (record.data?.total ?? 0);
  const total = group ? (grouped.data?.summary?.path_count ?? 0) : nested ? (scopeCount.data ?? 0) : serverTotal;
  // A placeholder page's cursor belongs to the previous search and would be rejected; the list's
  // read kept while nested is not shown.
  const nextCursor = nested || record.isPlaceholderData ? null : paginationIsCurrent ? pagination.nextCursor : (record.data?.next_cursor ?? null);
  const indexComplete = record.isSuccess && nextCursor === null && rows.length === total;
  const partialIndex = !nested && record.isSuccess && !indexComplete;
  const inspector = useRowInspector(rows, rowKey);
  const pending = (machineReady && counted.isPending) || storage.isPending || nestedList.pending;
  const loadError = counted.error || storage.error || nestedList.error;
  const hasAnyFilters = Boolean(machineFilter || query);
  // A query the bar cannot split is not asked, and the bar says why. Otherwise the server's word on
  // the query it was sent: its message, and the part at fault, which the server counts in
  // characters of the text it was sent and the bar in UTF-16 units.
  const barProblem = useMemo(() => tokenizeQuery(query).problem, [query]);
  const queryFailure = loadError instanceof APIFailure && loadError.body.details?.field === "filter.query" ? loadError : undefined;
  const fault = useMemo(() => queryFault(query, barProblem, queryFailure), [barProblem, query, queryFailure]);
  const emptyRecord = !scope && !pending && !loadError && counted.isSuccess && total === 0 && !hasAnyFilters;
  // The rows are still those of the previous search while the new one is asked.
  const staleRows = counted.isPlaceholderData;

  function focusListHeading() {
    window.requestAnimationFrame(() => {
      const heading = listHeading.current;
      if (!heading) return;
      heading.focus({ preventScroll: true });
      // The page stays still unless the list's top has scrolled under the sticky toolbar.
      const toolbarHeight = toolbarElement?.offsetHeight ?? 0;
      if (heading.getBoundingClientRect().top >= toolbarHeight) return;
      heading.style.scrollMarginTop = `${toolbarHeight}px`;
      heading.scrollIntoView?.({ block: "start" });
    });
  }

  function navigate(next: RecordSearch, focusList = false, replace = false) {
    return router.navigate({ href: recordHref(next, base), replace }).then(() => {
      if (!focusList) return;
      focusListHeading();
    });
  }

  function addTag(key: string, value: string) {
    const values = fieldValues(query, tagField(key));
    if (values.includes(value)) return;
    navigate(withQuery(search, withFieldValues(query, tagField(key), [...values, value])), true);
  }

  // A read that waits for the machine a filter names is asked again once the lists name it.
  function retryRecord() {
    if (nested) nestedList.retry();
    else if (machineReady) void (group ? grouped : record).refetch();
    if (storage.isError) void storage.refetch();
  }

  // The server's path order is by storage, then path, so across storages it is the location's order.
  const pathName = showsLocation ? "Location" : "Path";

  function clearFilters() {
    void navigate(withoutFilters(search), true);
  }

  function selectSort(next: Sort | undefined) {
    void navigate({ ...search, sort: sortParam(next) });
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

  // A refused query keeps the last rows a good one showed, dimmed; the page opened on one has none.
  const [lastGood, setLastGood] = useState<{ key: string; rows: RecordRow[]; total: number }>();
  const goodKey = `${recordRequestKey}\u0000${record.dataUpdatedAt}\u0000${rows.length}`;
  if (!fault && !group && !nested && record.isSuccess && !record.isPlaceholderData && lastGood?.key !== goodKey) setLastGood({ key: goodKey, rows, total });
  const kept = fault ? lastGood : undefined;
  const listed = kept?.rows ?? rows;
  const listedTotal = kept?.total ?? total;

  if (emptyRecord) return <EmptyRecordGuidance />;
  if (scope && counted.isSuccess && total === 0 && !hasAnyFilters) {
    return <NothingRegisteredInside action={{ href: `${scope.base}?view=files`, label: "Open Files" }} />;
  }

  const rowByKey = new Map(rows.map((row) => [rowKey(row), row]));
  const pathRow = (row: RecordRow, visiblePath: string, nest?: ComponentProps<typeof PathListRow>["nest"]) => <PathListRow columns={columns} links={links} compact={compact} detailsRef={inspector.detailsRef(row)} display={display} linkSearch={scope ? { inventory: search.inventory } : undefined} key={rowKey(row)} nest={nest} onOpen={() => inspector.open(row)} onTag={addTag} row={row} selected={inspector.isSelected(row)} terms={terms} visiblePath={visiblePath} />;

  // A click on the refusal selects the part at fault in the bar.
  const queryProblem = fault && <p className="query-problem" id={queryProblemID} onClick={() => queryBar.current?.select(fault.start, fault.end)} role="alert">{fault.message}</p>;

  // Every loaded row is shown, so the footer says how much of the total that is.
  const qualification = !pending && !loadError && !fault && partialIndex;
  const listMessage = (content: ReactNode, alert = false) => <div className="record-message panel" role={alert ? "alert" : undefined}>{content}</div>;
  const unreadable = fault && listMessage(<>The search cannot be read. <Button variant="ghost" onClick={() => void navigate(withQuery(search, ""))}>Clear the search</Button></>);
  const canLoadMore = !pending && !loadError && !fault && Boolean(nextCursor);
  // What the list and a grouped table say of a scope or filters that hold no path.
  const empty = hasAnyFilters
    ? <NoMatch onClear={clearFilters} query={query} searchAll={scope && recordHref({ q: query }, "/")} />
    : listMessage(<><p>{scope ? "Nothing is registered under this path." : "No registered paths yet."}</p>{!scope && storage.data?.length === 0 && <p>Run <code>{FIRST_FILESYSTEM_COMMAND}</code>, ask your agent to register meaningful output, or use the varve-survey skill for an existing full machine.</p>}</>);
  const failed = listMessage(<>The registered record could not be loaded. <Button variant="ghost" onClick={retryRecord}>Retry</Button></>, true);
  // A grouped page shows one of these in the table's place, or the table, with placeholder rows while it is read.
  const view = groupedView({
    unreadable: Boolean(unreadable),
    listsFailed: storage.isError,
    failed: grouped.isError,
    reading: grouped.isPending || grouped.isFetching || grouped.isPlaceholderData,
    hasGroups: Boolean(grouped.data?.rows.values.length),
  });
  const groupedMessage = view === "unreadable" ? unreadable : view === "error" ? failed : view === "empty" ? empty : undefined;
  const inspected = inspector.row ? storageByID.get(inspector.row.storage_id) : undefined;

  // The strip counts the whole population here and, under a query, how many of it match.
  const shown = fault ? "Showing the last results" : scopeCount.data === undefined || (query && !counted.isSuccess && !loadError) ? undefined : registeredCount(total, scopeCount.data, Boolean(query) && counted.isSuccess);
  const strip = <ScopeStrip
    source="from the record, each as last refreshed"
    stale={staleRows}
    what={shown}
    where={where ?? { text: "In all storage", control: machineGroups && <MachineSelect groups={machineGroups} onNavigate={navigate} search={search} /> }}
  />;

  return <FeaturedKeys value={featured}><div data-testid="record-home" className="record-home min-w-0 w-full" style={{ "--record-toolbar-height": `${bar.height}px` } as CSSProperties}>
    {strip}
    {views}
    <div aria-hidden className="sticky-marker" ref={setToolbarMarker} />
    {/* Outside the grid, which scrolls sideways, so it stays at the top while the list scrolls; edged once stuck. */}
    <div className="record-toolbar" data-stuck={bar.stuck || undefined} ref={setToolbarElement}>
      <RecordFilterBar
        viewControls={<>
          <GroupByMenu filters={filters} group={group} onChange={(rows, across) => void navigate(withGrouping(search, rows, across))} />
          {group
            ? <MeasureSelect filters={filters} measure={group.measure} onChange={(next) => void navigate({ ...search, measure: measureToken(next) })} />
            : <SortMenu fields={fields} filters={filters} onSort={selectSort} pathName={pathName} sort={sort} />}
        </>}
        rowKey={group ? undefined : valueRowKey}
        featureRowKey={scope && storageDisplay.registered && valueRowKey.key !== featured[0] ? featureKey : undefined}
        columnsMenu={group ? null : <ColumnsMenu builtins={listColumnChoices(promoted, hasFilesystems)} display={display} fields={chosenFields} filters={filters} onDisplayChange={setDisplay}
          onExport={rows.length ? () => downloadText("registered-paths.csv", rowsCSV(rows, fields)) : undefined}
          onFieldsChange={(next) => void navigate({ ...search, cols: columnsValue(next) })} />}
        layout={scope && <NestControl blocked={nestBlocked} nested={Boolean(search.nest)} onChange={(nest) => void navigate({ ...search, nest: nest ? 1 : undefined })} />}
        // Nested asked and kept from showing says how the list is shown instead, until what keeps it is cleared.
        layoutNote={search.nest && nestBlocked && <>{NEST_SHOWN[nestBlocked]}{nestBlocked === "sort" && <>
          <span aria-hidden>·</span><Button onClick={() => void navigate({ ...search, sort: undefined })} size="xs" variant="ghost">Sort by path</Button>
        </>}</>}
        filters={filters} onNavigate={navigate} previousVisitAt={previousVisitAt} queryProblem={queryProblem} search={search}
        searchField={(edit) => <QueryBar {...edit} describedBy={fault ? queryProblemID : undefined} fault={fault} onApply={(text, { replace }) => void navigate(withQuery(search, text), false, replace)} previousVisitAt={previousVisitAt} query={query} ref={queryBar} short={shortPlaceholder} />}
      />
    </div>
    {group ? groupedMessage ?? <GroupTable answer={grouped} basis={hasFilesystems && !hasBuckets ? "allocated" : "length"} group={group} loading={view === "loading"} hrefFor={(next) => recordHref(next, base)} search={search} />
      // The column headings stick under the toolbar while the list fits; a list wider than the page scrolls sideways instead.
      : <section aria-labelledby="registered-paths-heading" data-testid="record-grid" className="path-list-grid" data-scrolls={gridScrolls || undefined} ref={setGrid} style={pathListStyle(columns)}>
      <div aria-busy={kept || staleRows ? true : undefined} data-testid="record-list-panel" className="path-subgrid path-list-panel" data-stale={kept || staleRows ? "" : undefined}>
        <h2 className="visually-hidden" id="registered-paths-heading" ref={listHeading} tabIndex={-1}>Registered paths</h2>
        <PathListHeader bandProps={{ "data-has-next-page": Boolean(nextCursor), "data-loaded-count": rows.length, "data-testid": "record-header-band", "data-total": total }} columns={columns} kind={hasFilesystems !== hasBuckets ? hasFilesystems ? "filesystem" : "bucket" : undefined} sort={{ onSelect: selectSort, selected: sort }} />
        {unreadable && !kept ? unreadable
          : pending && !kept ? <LoadingRows display={display} />
          : loadError && !kept ? failed
            : listed.length === 0 ? empty
              : <><AllRow columns={columns} filters={filters} kind={hasFilesystems !== hasBuckets ? hasFilesystems ? "filesystem" : "bucket" : undefined} total={listedTotal} />
                <ul aria-label="Registered path list" className="path-subgrid m-0 p-0">
                  {nested ? nestedList.items.map((item) => {
                    if (item.kind !== "row") return <NestLine item={item} key={`${item.kind}:${item.path}`} location={scope?.path ?? ""} onMore={() => nestedList.loadMore(item.path)} onRetry={() => nestedList.retry(item.path)} />;
                    const row = rowByKey.get(rowKey(item.row))!;
                    // A nested row shows its path from its parent row's, the folders skipped between them dim.
                    return <NestedRow item={item} key={rowKey(row)} location={scope?.path ?? ""} onToggle={(open) => nestedList.toggle(row.path, open)}>{(nest) => pathRow(row, pathInside(row.path, item.parent), nest)}</NestedRow>;
                  }) : listed.map((row) => pathRow(row, scope ? pathInside(row.path, scope.path) : row.path || row.rootName || row.storageName))}
                </ul></>}
      </div>
      {(qualification || canLoadMore || loadMoreError) && <div className="record-qualification">
        {(qualification || canLoadMore) && <p className="record-count">
          {qualification && <span aria-live="polite">{`Showing ${rows.length.toLocaleString()} of ${total.toLocaleString()}`}</span>}
          {qualification && canLoadMore && <span aria-hidden>·</span>}
          {canLoadMore && <Button variant="ghost" size="sm" disabled={loadingMore} focusableWhenDisabled onClick={() => void loadMore()}>{loadingMore ? "Loading…" : "Load more"}</Button>}
        </p>}
        {loadMoreError && <p className="notice notice-error" role="alert">More registered paths could not be loaded. Try again.</p>}
      </div>}
    </section>}
    {inspector.row && <RowInspector {...inspector.sheet} capabilities={INSPECTOR_CAPABILITIES} filesystems={machineItems.flatMap((machine) => machineFilesystems(storageItems, machine))} provider={inspected && inspected.kind === "bucket" ? storageResource(inspected, machineItems, own.machine).provider : undefined} row={inspector.row} />}
  </div></FeaturedKeys>;
}
