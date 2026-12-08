import { Button } from "../components/ui/button";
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
import { factLabel, useLinkResolver } from "../attributes/format";
import { NothingRegisteredInside } from "../explorer/StorageExplorer";
import { SortMenu, useValueRowKeys, type SortChoice } from "./RecordShortcuts";
import { ADD_STORAGE_HREF, parseAttributeSort, recordDirectTagFilters, recordHref, recordSort, resourceHref, validRFC3339Instant, withoutFilters, withQuery, type RecordSearch, type RecordSort, type StorageAddress } from "../navigation";
import { PathInspector } from "../paths/PathInspector";
import { copyText } from "../lib/clipboard";
import { useMediaQuery } from "../lib/use-mobile";
import { useOverflowsX, useStickyBar } from "../lib/sticky";
import { compareDisplaySize, RECORD_PAGE, observedStates, querySpan, rowFields, type RecordFilters, type RecordListSort, type RecordQuerySort, type RecordRow, type RefreshState, type RowFields } from "./model";
import { RecordFilterBar, type MachineChoice } from "./RecordFilterBar";
import { recordPage, recordKeys } from "./reads";
import { usePrefetchKeys } from "./useKeys";
import { ColumnsMenu } from "./ColumnsMenu";
import { columnsValue, parseColumns } from "./fields";
import { QueryBar } from "./QueryBar";
import { fieldValues, queryWords, tagField, tokenizeQuery, withFieldValues } from "./query";
import { AllRow, downloadText, rowsCSV } from "./totals";
import { groupedView, grouping, groupTableQuery, measureToken, withGrouping } from "./group";
import { GroupByMenu, MeasureSelect } from "./GroupControls";
import { GroupTable } from "./GroupTable";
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
  files: "files",
  modified: "modified",
  observed: "refreshed",
  path: "path",
  registered: "registered",
  size: "file_size",
} as const satisfies Record<string, RecordQuerySort["field"]>;

/** recordQuerySort is the server's order for a sort of the URL. */
function recordQuerySort(sort: RecordSort): RecordQuerySort {
  const field = sort.replace(/-desc$/, "") as keyof typeof sortFields;
  return { field: sortFields[field], dir: sort.endsWith("-desc") ? "desc" : "asc" };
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

/** listSort is the list order a URL asks: a built-in one, by an attribute, or by path. */
function listSort(sort: RecordSearch["sort"]): RecordListSort {
  return recordSort(sort) ?? (parseAttributeSort(sort) ? sort as RecordListSort : "path");
}

/**
 * attributeSortName names an order by an attribute by its key's last part and an arrow, which
 * suits text and numbers alike; `words` spells the direction for a screen reader.
 */
function attributeSortName(key: string, dir: "asc" | "desc", words = false) {
  return `${factLabel(key)}${words ? `, ${dir === "desc" ? "descending" : "ascending"}` : ` ${dir === "desc" ? "\u2193" : "\u2191"}`}`;
}

/**
 * sortName names a list's order in the Sort menu's words, including one a column header set: the
 * path order is `pathName` (Location across storages, else Path), reversed when descending; an
 * attribute order by its key's last part and an arrow, or the direction in `words`.
 */
function sortName(sort: RecordListSort, pathName: string, words = false) {
  const attribute = parseAttributeSort(sort);
  if (attribute) return attributeSortName(attribute.key, attribute.dir, words);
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
  // Below 768 px the search bar is too narrow for the full placeholder; its accessible name stays complete.
  const shortPlaceholder = useMediaQuery("(max-width: 767px)");
  const queryInput = useRef<HTMLInputElement>(null);
  const queryProblemID = useId();
  const router = useRouter();
  const listHeading = useRef<HTMLHeadingElement>(null);
  const [toolbarElement, setToolbarElement] = useState<HTMLDivElement | null>(null);
  const [toolbarMarker, setToolbarMarker] = useState<HTMLDivElement | null>(null);
  const [grid, setGrid] = useState<HTMLElement | null>(null);
  const bar = useStickyBar(toolbarElement, toolbarMarker);
  const gridScrolls = useOverflowsX(grid);
  const loadMoreController = useRef<AbortController | undefined>(undefined);
  // A query applied by Enter or by a control is asked at once; one typed waits for typing to stop.
  const [entered, setEntered] = useState<string>();
  const headerSort = listSort(search.sort);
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
  const directTagFilters = useMemo(() => recordDirectTagFilters(search), [search]);
  const selectedRefresh = useMemo(() => (search.refresh?.split(",").filter(Boolean) ?? []) as RefreshState[], [search.refresh]);
  const query = search.q ?? "";
  const settledQuery = useSettledValue(query, 250);
  const serverQuery = entered === query ? query : settledQuery;
  // The list highlights the free text of the query it shows.
  const terms = useMemo(() => queryWords(serverQuery), [serverQuery]);
  const machineID = machineChoice?.machineID;
  const chosenFields = useMemo(() => parseColumns(search.cols), [search.cols]);
  const sortKey = parseAttributeSort(headerSort)?.key;
  // A list sorted by an attribute shows it, as a last column when no column names it.
  const fields = useMemo(() => sortKey && !chosenFields.some((field) => field.kind === "attribute" && field.key === sortKey)
    ? [...chosenFields, { kind: "attribute" as const, key: sortKey }] : chosenFields, [chosenFields, sortKey]);
  const attributeKeys = useMemo(() => fields.filter((field) => field.kind === "attribute").map((field) => field.key), [fields]);
  const filters = useMemo<RecordFilters>(() => ({
    machineID,
    pathPrefix: scope?.path,
    storageIDs,
    directTags: directTagFilters,
    // The server reads the query and reads `now` in it once for each request.
    query: serverQuery || undefined,
    observed: selectedRefresh.length ? selectedRefresh.map((state) => observedStates[state]) : undefined,
    // The list asks only for the attributes its columns show.
    itemAttributes: attributeKeys,
  }), [attributeKeys, directTagFilters, machineID, scope?.path, selectedRefresh, serverQuery, storageIDs]);
  // The rows of tag values are chosen from the whole population here, not the filtered one.
  const scopeFilters = useMemo<RecordFilters>(() => ({ machineID, pathPrefix: scope?.path, storageIDs }), [machineID, scope?.path, storageIDs]);
  // A grouped table reads its own total, the summary of its paths, and no list or rows of values.
  const valueRowKeys = useValueRowKeys(scopeFilters, machineReady && !compact && !search.group);
  const links = useLinkResolver();
  const listStorages = storageIDs ?? machineChoice?.storageIDs ?? storageItems.map((item) => item.id);
  const hasFilesystems = listStorages.some((id) => resourceKind(id) === "filesystem");
  const hasBuckets = listStorages.some((id) => resourceKind(id) === "bucket");
  // A grouped list measures size by default where an inventory counts the objects under its paths.
  const group = grouping(search, listStorages.some((id) => storageItems.find((item) => item.id === id)?.inventory_id));
  const sizeSort = headerSort === "size" || headerSort === "size-desc";
  const mixedSize = sizeSort && hasFilesystems && hasBuckets;
  const attributeSort = parseAttributeSort(headerSort);
  const sorted: RecordQuerySort = attributeSort ? { field: `@${attributeSort.key}`, dir: attributeSort.dir } : recordQuerySort(recordSort(headerSort) ?? "path");
  const serverSort: RecordQuerySort = sizeSort && hasFilesystems && !hasBuckets ? { ...sorted, field: "on_disk" } : sorted;
  const baseKey = recordKeys.page(filters, serverSort);
  const queryKey = mixedSize ? [...baseKey.slice(0, -1), listStorages, baseKey.at(-1)] : baseKey;
  const recordRequestKey = JSON.stringify(queryKey);
  const record = useQuery({
    queryKey,
    queryFn: ({ signal }): Promise<RecordPageResult> => mixedSize ? readMixedSizes(filters, listStorages, serverSort.dir, signal) : recordPage(filters, serverSort, signal),
    enabled: machineReady && !group && (!sizeSort || storageIDs !== undefined || storage.isSuccess),
    placeholderData: (previous, previousQuery) => previousQuery && withoutQuery(previousQuery.queryKey) === withoutQuery(queryKey) ? previous : undefined,
  });

  const grouped = useQuery({ ...groupTableQuery(filters, group), enabled: machineReady && Boolean(group) });
  // What the page counts: the table's paths when grouped, else the list's.
  const counted = group ? grouped : record;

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
  const rawRows = [...(record.data?.items.map(rowFields) ?? []), ...appendedItems];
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
  const promoted = promotedTags(rows);
  const columns = rowColumns(display, showsLocation, promoted, hasFilesystems, fields);
  const scopeRow = scope?.selfRegistered ? { attributes: scope.attributes, coverage: scope.coverage, description: scope.description, kind: scope.kind, path: scope.path, registeredAt: scope.registeredAt, exact: scope.exact, observedAt: scope.observedAt, stats: scope.stats, tags: scope.tags } : undefined;
  const serverTotal = paginationIsCurrent ? pagination.total : (record.data?.total ?? 0);
  const total = group ? (grouped.data?.summary?.path_count ?? 0) : serverTotal;
  // A placeholder page's cursor belongs to the previous search and would be rejected.
  const nextCursor = record.isPlaceholderData ? null : paginationIsCurrent ? pagination.nextCursor : (record.data?.next_cursor ?? null);
  const indexComplete = record.isSuccess && nextCursor === null && rows.length === total;
  const partialIndex = record.isSuccess && !indexComplete;
  const inspector = useRowInspector(rows, rowKey);
  const pending = (machineReady && counted.isPending) || storage.isPending;
  const loadError = counted.error || storage.error;
  const hasAnyFilters = Object.keys(directTagFilters).length > 0 || Boolean(machineFilter || query) || selectedRefresh.length > 0;
  // A query the bar cannot split is not asked, and the bar says why. Otherwise the server's word on
  // the query it was sent: its message, and the part at fault, which the server counts in
  // characters of the text it was sent, the bar's with the other filters' terms, and the bar in
  // UTF-16 units of its own text.
  const barProblem = useMemo(() => tokenizeQuery(serverQuery).problem, [serverQuery]);
  const queryFailure = loadError instanceof APIFailure && loadError.body.details?.field === "filter.query" ? loadError : undefined;
  const { start: failedStart, end: failedEnd } = queryFailure?.body.details ?? {};
  const failedSpan = barProblem ? [barProblem.start, barProblem.end] as const
    : typeof failedStart === "number" && typeof failedEnd === "number" && failedStart >= 0 ? querySpan(filters, failedStart, failedEnd) : undefined;
  const emptyRecord = !scope && !pending && !loadError && counted.isSuccess && total === 0 && !hasAnyFilters;
  // The count beside the search is the server's total; it is left out while the rows are still
  // those of the previous search.
  const staleRows = counted.isPlaceholderData || serverQuery !== query;
  const matchCount = !hasAnyFilters || pending || loadError || staleRows || !counted.isSuccess ? undefined : total;

  // A refused query entered in the bar has its fault selected there, as it stands. One refused
  // while it is still typed is only marked: a selection would be typed over.
  useEffect(() => {
    const input = queryInput.current;
    if (failedSpan && input && document.activeElement === input && input.value === serverQuery && entered === serverQuery) input.setSelectionRange(failedSpan[0], failedSpan[1]);
  }, [entered, failedSpan?.[0], failedSpan?.[1], serverQuery]);

  useEffect(() => {
    onPopulationCountChange?.(pending || loadError || !counted.isSuccess ? undefined : total);
  }, [loadError, onPopulationCountChange, pending, counted.isSuccess, total]);

  function focusListHeading() {
    window.requestAnimationFrame(() => {
      const heading = listHeading.current;
      if (!heading) return;
      heading.focus({ preventScroll: true });
      // The list starts below the sticky toolbar, which covers the top of the page.
      heading.style.scrollMarginTop = `${toolbarElement?.offsetHeight ?? 0}px`;
      heading.scrollIntoView?.({ block: "start" });
    });
  }

  function navigate(next: RecordSearch, focusList = false) {
    setEntered(next.q ?? "");
    return router.navigate({ href: recordHref(next, base) }).then(() => {
      if (!focusList) return;
      focusListHeading();
    });
  }

  // Starting a search adds one address and each later keystroke replaces it, so Back returns to
  // the list before the search rather than undoing one letter. Enter asks at once.
  function applyQuery(text: string, typed: boolean) {
    const next = withQuery(search, text);
    if (!typed) setEntered(next.q ?? "");
    void router.navigate({ href: recordHref(next, base), replace: typed && query !== "" });
  }

  /** selectQuery focuses the search bar with part of its text selected, as a chip or the server's message points at it. */
  function selectQuery(start: number, end: number) {
    const input = queryInput.current;
    if (!input) return;
    input.focus();
    input.setSelectionRange(start, end);
  }

  function addTag(key: string, value: string) {
    const values = fieldValues(query, tagField(key));
    if (values.includes(value)) return;
    navigate(withQuery(search, withFieldValues(query, tagField(key), [...values, value])), true);
  }

  // A read that waits for the machine a filter names is asked again once the lists name it.
  function retryRecord() {
    if (machineReady) void (group ? grouped : record).refetch();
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
  ] as const).map(([sort, label]): SortChoice => ({ available: true, label, sort }))
    // Each attribute column sorts descending from here; the order in use is offered as it is, so it shows checked.
    .concat(attributeKeys.map((key) => {
      const dir = headerSort === `a:${key}:asc` ? "asc" : "desc";
      return { available: true, label: attributeSortName(key, dir), sort: `a:${key}:${dir}` as RecordListSort };
    }));

  function clearFilters() {
    void navigate(withoutFilters(search), true);
  }

  function selectHeaderSort(next: RecordListSort) {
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
  if (scope && counted.isSuccess && total === 0 && !hasAnyFilters) {
    return <NothingRegisteredInside action={{ href: `${scope.base}?view=browse`, label: `Browse this ${resourceKind(scope.storageID) === "bucket" ? "bucket" : "folder"}` }} />;
  }

  // The bar selects the part at fault in its own text, so the server's character, counted in the text it was sent, is left out.
  const queryMessage = barProblem?.message ?? queryFailure?.message.replace(/^filter\.query:? /, "").replace(/ \(at character \d+\)$/, "");
  const queryProblem = queryMessage && <p className="query-problem" id={queryProblemID} role="alert">
    {failedSpan ? <button type="button" onClick={() => selectQuery(failedSpan[0], failedSpan[1])}>{queryMessage}</button> : queryMessage}
  </p>;

  // Every loaded row is shown, so the footer says how much of the total that is.
  const qualification = !pending && !loadError && partialIndex;
  const listMessage = (content: ReactNode, alert = false) => <div className="record-message panel" role={alert ? "alert" : undefined}>{content}</div>;
  const unreadable = (queryFailure || barProblem) && listMessage(<>The search cannot be read, so no paths are listed. <Button variant="ghost" onClick={() => void navigate(withQuery(search, ""))}>Clear the search</Button></>);
  // What the list and a grouped table say of a scope or filters that hold no path.
  const empty = listMessage(<><p>{hasAnyFilters ? <>No paths match these filters. <Button onClick={clearFilters} variant="ghost">Clear all</Button></> : scope ? "Nothing is registered under this path." : "No registered paths yet."}</p>{!hasAnyFilters && !scope && storage.data?.length === 0 && <p>Run <code>{FIRST_FILESYSTEM_COMMAND}</code>, ask your agent to register meaningful output, or use the varve-survey skill for an existing full machine.</p>}</>);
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
  const canLoadMore = !pending && !loadError && Boolean(nextCursor);
  const inspected = inspector.row ? storageByID.get(inspector.row.storage_id) : undefined;

  return <div data-testid="record-home" className="record-home min-w-0 w-full" style={{ "--record-toolbar-height": `${bar.height}px` } as CSSProperties}>
    <div aria-hidden className="sticky-marker" ref={setToolbarMarker} />
    {/* Outside the grid, which scrolls sideways, so it stays at the top while the list scrolls; edged once stuck. */}
    <div className="record-toolbar" data-stuck={bar.stuck || undefined} ref={setToolbarElement}>
      <RecordFilterBar
        sortMenu={<>
          <GroupByMenu filters={filters} group={group} onChange={(rows, across) => void navigate(withGrouping(search, rows, across))} />
          {group
            ? <MeasureSelect filters={filters} measure={group.measure} onChange={(next) => void navigate({ ...search, measure: measureToken(next) })} />
            : <SortMenu choices={sortChoices} current={sortName(headerSort, pathName)} currentWords={sortName(headerSort, pathName, true)} onSelect={selectHeaderSort} selected={headerSort} />}
        </>}
        valueRowKeys={group ? [] : valueRowKeys}
        columnsMenu={group ? null : <ColumnsMenu builtins={listColumnChoices(promoted, hasFilesystems)} display={display} fields={chosenFields} filters={filters} onDisplayChange={setDisplay}
          onExport={rows.length ? () => downloadText("registered-paths.csv", rowsCSV(rows, fields)) : undefined}
          onFieldsChange={(next) => void navigate({ ...search, cols: columnsValue(next) })} />}
        filters={filters} machineGroups={machineGroups} onNavigate={navigate} onSelectQuery={selectQuery} previousVisitAt={previousVisitAt} queryProblem={queryProblem} scopeRow={scopeRow} search={search}
        searchField={<>
          <QueryBar describedBy={queryProblem ? queryProblemID : undefined} inputRef={queryInput} invalid={Boolean(queryProblem)} onApply={applyQuery} query={query} short={shortPlaceholder} />
          <span aria-live="polite" className="record-match-count">{matchCount === undefined ? "" : `${matchCount.toLocaleString()} ${matchCount === 1 ? "path" : "paths"}`}</span>
        </>}
      />
    </div>
    {group ? groupedMessage ?? <GroupTable answer={grouped} basis={hasFilesystems && !hasBuckets ? "allocated" : "length"} group={group} loading={view === "loading"} hrefFor={(next) => recordHref(next, base)} search={search} />
      // The column headings stick under the toolbar while the list fits; a list wider than the page scrolls sideways instead.
      : <section aria-labelledby="registered-paths-heading" data-testid="record-grid" className="path-list-grid" data-scrolls={gridScrolls || undefined} ref={setGrid} style={pathListStyle(columns)}>
      <div data-testid="record-list-panel" className="path-subgrid path-list-panel">
        <h2 className="visually-hidden" id="registered-paths-heading" ref={listHeading} tabIndex={-1}>Registered paths</h2>
        <PathListHeader bandProps={{ "data-has-next-page": Boolean(nextCursor), "data-loaded-count": rows.length, "data-testid": "record-header-band", "data-total": total }} columns={columns} kind={hasFilesystems !== hasBuckets ? hasFilesystems ? "filesystem" : "bucket" : undefined} sort={{ disabled: () => false, onSelect: selectHeaderSort, selected: headerSort }} />
        {pending ? <LoadingRows display={display} />
          : unreadable ? unreadable
          : loadError ? failed
            : rows.length === 0 ? empty
              : <><AllRow columns={columns} filters={filters} kind={hasFilesystems !== hasBuckets ? hasFilesystems ? "filesystem" : "bucket" : undefined} total={total} />
                <ul aria-label="Registered path list" className="path-subgrid m-0 p-0">
                  {rows.map((row) => <PathListRow columns={columns} links={links} compact={compact} detailsRef={inspector.detailsRef(row)} display={display} linkSearch={scope ? { inventory: search.inventory, view: "browse" } : undefined} key={rowKey(row)} onOpen={() => inspector.open(row)} onTag={addTag} row={row} selected={inspector.isSelected(row)} terms={terms} visiblePath={scope ? pathInsideScope(row.path, scope) : row.path || row.rootName || row.storageName} />)}
                </ul></>}
      </div>
      {(qualification || canLoadMore || loadMoreError) && <div className="record-qualification">
        {(qualification || canLoadMore) && <p className="record-count">
          {qualification && <span aria-live="polite">{`Showing ${rows.length.toLocaleString()} of ${total.toLocaleString()}`}</span>}
          {qualification && canLoadMore && <span aria-hidden>·</span>}
          {canLoadMore && <Button variant="ghost" size="sm" disabled={loadingMore} onClick={() => void loadMore()}>{loadingMore ? "Loading…" : "Load more"}</Button>}
        </p>}
        {loadMoreError && <p className="notice notice-error" role="alert">More registered paths could not be loaded. Try again.</p>}
      </div>}
    </section>}
    {inspector.row && <RowInspector {...inspector.sheet} capabilities={INSPECTOR_CAPABILITIES} filesystems={machineItems.flatMap((machine) => machineFilesystems(storageItems, machine))} provider={inspected && inspected.kind === "bucket" ? storageResource(inspected, machineItems, own.machine).provider : undefined} row={inspector.row} />}
  </div>;
}
