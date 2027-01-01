import { LocationLink } from "../components/LocationLink";
import { vocabulary } from "../api/vocabulary.gen";
import { Bookmark, PanelRight, RefreshCw } from "lucide-react";
import { Button } from "../components/ui/button";
import { Badge } from "../components/ui/badge";
import { LoadingRegion, Notice } from "../components/ui/region";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../components/ui/table";
import { type MouseEvent, type ReactNode, type Ref, useEffect, useMemo, useRef, useState } from "react";
import { type InfiniteData, type UseInfiniteQueryResult, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useRouter, useRouterState } from "@tanstack/react-router";
import type { BucketProvider, Filesystem } from "../storage/machines";
import { createInventory, inventoryKeys, inventoryQuery } from "../api/v1/inventories";
import { type PathUsage, subtreeQuery, usageQuery } from "../api/v1/usage";
import { pageQuery } from "../overview/analysis";
import { Skeleton } from "../components/ui/skeleton";
import { registerPath, refreshPath, registrationOf } from "../api/v1/paths";
import type { EntryPage } from "../api/v1/contents";
import { APIFailure, ownError } from "../api/v1/request";
import { AppError } from "../app/App";
import { useCanEdit, useCanWrite } from "../app/access";
import { absoluteAddress } from "../basePath";
import { tagField, valuesTerm } from "../record/query";
import { absolutePath, ADD_STORAGE_HREF, filesState, inventoriesHref, machineAddressPath, machineHref, pathComponents, recordHref, resourceHref, type MountedAt, type RecordSearch } from "../navigation";
import type { LocationSegment, LocationSegmentPart } from "../paths/LocationBreadcrumb";
import { APPARENT_SIZE, apparentSizeFact, formatBytes, shareLabel, lengthLabel, ON_DISK, onDiskText, type SizeBasis, sizeBasisFor, sizeFacts, sizeHeading, unsizedNote } from "../paths/metrics";
import { kindLabels } from "../paths/kindLabels";
import { linkAddress, resolveMachinePath, rowAddress } from "../storage/addresses";
import { locatorComponents } from "../storage/placement";
import { FolderTagsNotApplied } from "../storage/NestedFilesystems";
import { type FilesystemStart, filesystemStarts, type PinnedVolume, pinnedVolumes, useVolumeRoot, VolumesInside, volumesOf, type Volumes, type VolumeSize } from "../storage/volumes";
import { locatorPath, storageLabel, storageName, storageRef, bucketNoun } from "../storage/storageLabels";
import { CloudAccountName } from "../storage/CloudAccountName";
import { invalidateAfterUse, POLL_INTERVAL, useReadThrough } from "../inventories/InventoryPanel";
import { isActive, listsFromHere, refreshPlan, type RefreshSource } from "../inventories/model";
import { refreshedExclusions } from "../paths/coverage";
import { type Counted, HeaderLine, ReadGaps, type AttachedRun, type ListingToggle, type RefreshPress } from "../paths/Observation";
import { OutsideInventory, outsideInventoryScope, scopeAddress, useAncestorScope } from "../inventories/scope";
import { locationWhere, ScopeStrip, type ScopeWhere } from "../location/ScopeStrip";
import { bounded, costFact, costWords, filesLabel, sizeLabel, UsdText, bytesOf } from "../overview/cost";
import { PathInspector } from "../paths/PathInspector";
import type { PathStorage } from "../paths/PathRecord";
import { RelativeTime, relativeTime, utcDate, utcTime } from "../paths/RelativeTime";
import { applyPathWrite, invalidatePathReads } from "../paths/pathMetadataCache";
import { type ListColumn, ListColumnsMenu, useListDisplay } from "../components/ListDisplay";
import { CopySelector, locationName, pathSelector, PathText, SizeText } from "../components/PathRowParts";
import { PathKindIcon } from "../components/Icons";
import { Hint } from "../components/ui/hint";
import { type Boundary, BoundaryNote, FolderRow, listColumnChoices, otherDiskNote, type VolumeFacts, ROW_CONTROLS, PathListHeader, PathListRow, pathListStyle, promotedTags, rowColumns, ariaSort, SortHeading, useCompactList, useRowInspector } from "../components/PathList";
import { sortRows } from "../record/model";
import { parseSort, PATH_SORT, sameSort, sortOn, sortParam, type Sort } from "../record/sort";
import { type Attributes, type Child, type ContentsOrder, type ContentsPage, contentsPagesQuery, pathRecordQuery, type PathRow, REGISTERED_LAYER_LIMIT, registeredAutomatically, registeredLayerQuery } from "./legacyRows";
import { finalComponent, measuredAfter, newerInside, newerInsideNote } from "./measuredAfter";
import { printablePath } from "../lib/printable";

/** StorageInventorySource explains who can create an inventory for a storage. */
export type StorageInventorySource = "server" | "client" | "import_only" | "other_machine";

/**
 * StorageResource is one configured storage. A Filesystem's slug is null when it has none, and
 * its machine and locator then name it. machine is the name of the machine it is on when that is
 * another, and mountedAt says where it is on its own machine. filesystems are the loaded
 * Filesystems a machine address is checked against. An Azure container names its storage account.
 * live_listing is false where Varve may not list the storage live. clientOnly marks a storage this
 * server leaves to the client that runs a command. canCreateInventory and inventorySource carry the
 * server's derived inventory-creation capability, and sizeBasis says whether sizes lead with
 * allocated space ("allocated") or file length ("logical"). byID marks a page reached by the
 * storage's ID, whose links keep that ID.
 */
export type StorageResource = { attributes?: Attributes; aws_profile?: string | null; byID?: boolean; canCreateInventory?: boolean; clientOnly?: boolean; cloud_account_id?: string | null; filesystems?: Filesystem[]; id: string; inventory_retention?: string; inventorySource?: StorageInventorySource; live_listing?: boolean; liveSupported?: boolean; inventory_id?: string | null; locator?: string; machine?: string | null; mountedAt?: MountedAt; protocol?: string | null; provider?: BucketProvider; region?: string; sizeBasis?: SizeBasis; slug: string | null; storage_account?: string | null };

/** locationSegments renders the one breadcrumb of a location page; `search` is the current view's state, kept while walking up. */
export function locationSegments(kind: "filesystem" | "bucket", resource: StorageResource, relativePath: string, search: RecordSearch = {}): LocationSegment[] {
  const parts = relativePath.split("/");
  const segments: LocationSegment[] = [{ href: "/", label: "Record" }, ...storageSegments(kind, resource, relativePath ? resourceHref(kind, linkAddress(resource, ""), "", search) : undefined, search)];
  let current = "";
  parts.forEach((part, index) => {
    if (index === parts.length - 1 && part === "") return;
    current += index === 0 ? part : `/${part}`;
    const target = kind === "bucket" && (index < parts.length - 1 || relativePath.endsWith("/")) ? `${current}/` : current;
    segments.push({ href: index === parts.length - 1 ? undefined : resourceHref(kind, linkAddress(resource, target), target, search), label: part || "/" });
  });
  return segments;
}

/**
 * storageSegments are a trail's storage, linked to its root by `rootHref`. A Filesystem with a
 * machine starts with that machine, a link to its page: its own segment before an alias, or
 * before its ID where it has no alias and its path is not UTF-8; otherwise the start of
 * `machine › /path`, where each folder above the Filesystem links to that folder on the machine
 * when a Filesystem of the machine holds it, so walking up crosses into it.
 */
export function storageSegments(kind: "filesystem" | "bucket", resource: StorageResource, rootHref: string | undefined, search: RecordSearch = {}): LocationSegment[] {
  const place = kind === "filesystem" ? resource.mountedAt : undefined;
  if (!place) return [{ href: rootHref, label: storageName(resource) }];

  const machine = { href: machineHref(place.machine), label: place.machine };
  if (resource.slug !== null) return [machine, { href: rootHref, label: resource.slug }];
  if (resource.locator !== undefined && !utf8Locator(resource.locator)) return [machine, { href: rootHref, label: resource.id }];

  return [{ label: storageName(resource), parts: [machine, { label: " › " }, ...folderParts(place, resource, rootHref, search)] }];
}

/** utf8Locator says whether every component of a `file://` locator is UTF-8, so its path has an address. */
function utf8Locator(locator: string) {
  return locatorComponents(locator).every((component) => !component.startsWith("\u0000"));
}

/**
 * folderParts spell a Filesystem's absolute path, which is UTF-8, and link each folder above it
 * where a Filesystem of its machine holds that folder. The links are made only when the locator
 * of every Filesystem a link opens is UTF-8; otherwise every folder above it is plain text.
 */
function folderParts(place: MountedAt, resource: StorageResource, rootHref: string | undefined, search: RecordSearch): LocationSegmentPart[] {
  const components = pathComponents(place.path);
  if (components.length === 0) return [{ href: rootHref, label: "/" }];

  const holders = components.map((_, depth) => resolveMachinePath(resource.filesystems ?? [], place.machine, `/${components.slice(0, depth).join("/")}`));
  const linked = resource.locator !== undefined && holders.every((holder) => !holder || utf8Locator(holder.filesystem.locator));
  const folder = (depth: number) => linked && holders[depth] ? resourceHref("filesystem", { machine: place.machine, path: `/${components.slice(0, depth).join("/")}` }, "", search) : undefined;

  return [
    { href: folder(0), label: "/" },
    ...components.flatMap((component, index) => {
      const last = index === components.length - 1;
      const part = { href: last ? rootHref : folder(index + 1), label: component };
      return index === 0 ? [part] : [{ label: "/" }, part];
    }),
  ];
}

/** storageReadNote is the one sentence every surface uses for what a live listing does. */
function storageReadNote(kind: "bucket" | "filesystem") {
  return kind === "bucket" ? "Reads one level of this prefix and saves nothing. Provider requests may be charged." : "Reads one level of this folder and saves nothing.";
}

/**
 * refreshNote is the Refresh button's tooltip: what pressing it reads, and how the storage
 * itself is read again. A press that reads the inventory promises no result, since the server
 * may refuse to refresh from that inventory.
 */
function refreshNote(kind: "filesystem" | "bucket", reads: RefreshSource, relativePath: string, resource: Pick<StorageResource, "clientOnly" | "machine" | "provider">) {
  const storage = storageNoun(kind, resource);
  if (relativePath === "") return `${rootRefreshNote(kind, resource)} It never runs on page load.`;
  if (reads === "live") return `Reads storage live at ${printablePath(relativePath)} and refreshes the observation of that path and the registered paths under it. It never runs on page load.`;

  return `Reads the inventory in use, not the ${storage}, for this path and the registered paths under it. ${readAgainNote(kind, resource)}`;
}

/** rootRefreshNote leads a root's Refresh tooltip: it lists the whole storage again. */
function rootRefreshNote(kind: "filesystem" | "bucket", resource: Pick<StorageResource, "provider">) {
  const again = `Lists the whole ${storageNoun(kind, resource)} again.`;

  return kind === "bucket" ? `${again} Provider requests may be charged.` : again;
}

/** readAgainNote says how the storage itself is read again: listed from its inventories, by a command, or by varve run on its machine. */
function readAgainNote(kind: "filesystem" | "bucket", { clientOnly, machine, provider }: Pick<StorageResource, "clientOnly" | "machine" | "provider">) {
  if (kind === "filesystem" && machine) return `This Filesystem is on ${machine}, so it cannot be read from here. Run varve refresh or varve inventory create on that machine to read it there.`;
  if (kind === "bucket" && clientOnly) return `This ${storageNoun(kind, { provider })} is read by the client that runs a command, so it cannot be read from here. Run varve refresh or varve inventory create to read it.`;

  return `To read the ${storageNoun(kind, { provider })} again, list it again from its inventories.`;
}

/** storageNoun is what the page calls a storage as a whole: a disk, a bucket or a container. */
function storageNoun(kind: "filesystem" | "bucket", { provider }: Pick<StorageResource, "provider">) {
  return kind === "filesystem" ? "disk" : bucketNoun(provider);
}

function pathBelowParent(path: string, parent: string) {
  if (!parent) return path || "/";

  const parentPath = parent.endsWith("/") ? parent : `${parent}/`;
  return path.startsWith(parentPath) ? path.slice(parentPath.length) || "/" : path || "/";
}

type BrowseFolder = { count: number; name: string; path: string };

/**
 * browseLayer splits the nearest registered layer into rows that are one path component
 * below the parent and navigation-only folders for unregistered intermediate components.
 * A folder carries only the number of nearest registered paths beneath it: it has no
 * registration, description, or observation of its own. `starts` are the paths in this
 * Filesystem where another Filesystem starts below the parent; each is placed as a registered
 * path there would be, so the folders on the way to it are rows. A registered row one level
 * below stands for its place, so no second row is made there.
 */
function browseLayer(kind: "filesystem" | "bucket", parent: string, items: Child[], starts: string[] = []) {
  const parentPrefix = parent === "" || parent.endsWith("/") ? parent : `${parent}/`;
  const direct: Child[] = [];
  const folders = new Map<string, BrowseFolder>();

  for (const child of items) {
    const relative = child.path.startsWith(parentPrefix) ? child.path.slice(parentPrefix.length) : child.path;
    const separator = relative.indexOf("/");
    // A leading empty component is a real Bucket level (`/a` sits under the folder `/`).
    if (separator < 0 || separator === relative.length - 1 || (separator === 0 && kind !== "bucket")) {
      direct.push(child);
      continue;
    }

    const name = relative.slice(0, separator);
    const path = kind === "bucket" ? `${parentPrefix}${name}/` : `${parentPrefix}${name}`;
    const folder = folders.get(name) ?? { count: 0, name, path };
    folder.count += 1;
    folders.set(name, folder);
  }
  for (const start of starts) {
    const relative = start.slice(parentPrefix.length);
    const separator = relative.indexOf("/");
    const name = separator < 0 ? relative : relative.slice(0, separator);
    const path = `${parentPrefix}${name}`;
    // One row per place: a registered row there already stands for it.
    if (direct.some((child) => child.path === path)) continue;

    folders.set(name, folders.get(name) ?? { count: 0, name, path });
  }

  const rows: Array<{ child: Child } | { folder: BrowseFolder }> = [
    ...direct.map((child) => ({ child })),
    ...[...folders.values()].map((folder) => ({ folder })),
  ];
  return rows.sort((left, right) => browseName(left, parentPrefix).localeCompare(browseName(right, parentPrefix)));
}

function browseName(row: { child: Child } | { folder: BrowseFolder }, parentPrefix: string) {
  return "folder" in row ? row.folder.name : row.child.path.slice(parentPrefix.length);
}

/**
 * ContentsFact is one listed cell’s value and source, with labeled measurements for size cells.
 */
type ContentsFact = { source: string; text: string; detail?: string };

/**
 * subtreeBound says that a listed row's figures are a lower bound, as `ls -c` marks them: they are
 * its subtree's, not its own entry's, and the listing is short of more than unread entries
 * (`lowerBounds`). A file's own size is exact under any listing.
 */
function subtreeBound(child: Child, lowerBounds: boolean) {
  return lowerBounds && !child.listing_exact && child.listing_stats !== null;
}

/** LISTED says where a row's figures are from, a file's own and a folder's alike: the listing shown, an inventory or a live one. */
/** AUTOMATIC_MARK names the mark of a folder an inventory analysis registered to keep its totals, which is not a registration a person made. */
const AUTOMATIC_MARK = "Registered automatically, to keep its totals";

const LISTED = "From the listing";

function contentsSize(child: Child, lowerBounds: boolean): ContentsFact | null {
  if (child.listing_exact) return { source: LISTED, text: formatBytes(child.listing_exact.bytes) };
  if (typeof child.listing_stats?.bytes === "number") return { source: LISTED, text: sizeLabel(child.listing_stats.bytes, subtreeBound(child, lowerBounds)) };
  return null;
}

/** contentsSizeCell shows the listing's allocated bytes or logical size according to sizeBasis. */
function contentsSizeCell(child: Child, sizeBasis: SizeBasis, lowerBounds: boolean): ContentsFact | null {
  const measured = child.listing_exact ?? child.listing_stats;
  if (!measured) return null;

  const bound = subtreeBound(child, lowerBounds);
  const size = sizeLabel(measured.bytes, bound);
  const onDisk = sizeLabel(measured.allocated_bytes ?? null, bound);
  const source = LISTED;
  return { source, text: sizeBasis === "allocated" ? onDisk : size, detail: sizeFacts(sizeBasis, size, onDisk) };
}

function contentsItems(child: Child, lowerBounds: boolean): ContentsFact | null {
  if (child.listing_stats?.count == null) return null;

  return { source: LISTED, text: `${subtreeBound(child, lowerBounds) ? "≥" : ""}${child.listing_stats.count.toLocaleString()}` };
}

function contentsModified(child: Child): ContentsFact | null {
  const modified = child.listing_exact ? child.listing_exact.modified_at : child.listing_stats?.modified_at;
  if (!modified) return null;

  const source = LISTED;
  return { source: `${source} · ${utcTime(modified) ?? modified}`, text: relativeTime(modified) };
}

/** ContentsValue renders a listing fact or a dash for an unknown value. */
function ContentsValue({ fact, size = false, suffix = "" }: { fact: ContentsFact | null; size?: boolean; suffix?: string }) {
  if (!fact) return <span className="secondary">—</span>;

  const value = size ? <SizeText value={fact.text} /> : fact.text;
  return <span title={fact.detail ? `${fact.source} · ${fact.detail}` : fact.source}>{value}{suffix}</span>;
}

/** ListingRefused explains a file or object identified by the listing or the last refresh. */
function ListingRefused({ byName, error, kind, relativePath, storageID }: { byName: string; error: Error; kind: "filesystem" | "bucket"; relativePath: string; storageID: string }) {
  const refused = error instanceof APIFailure && error.code === "INVALID_PATH";
  const reason = refused ? error.body.details.reason : undefined;
  const record = useQuery({ ...pathRecordQuery(storageID, relativePath), enabled: refused && reason === undefined });
  if (sortRefused(error)) {
    const sortReason = error instanceof APIFailure ? error.body.details?.reason : undefined;
    return <p className="secondary p-3">{sortReason === "entries" ? "This level has too many entries to sort by anything but name." : sortReason === "files" ? "This level holds too many files to sum its entries for a sort." : "This level is too large to sort by anything but name."} <LocationLink href={byName}>List it by name</LocationLink></p>;
  }
  const noun = kind === "bucket" ? "an object" : "a file";
  if (reason === "not_a_folder") return <p className="secondary p-3">This is {noun}, so it has no contents to list.</p>;

  const found = record.data?.kind;
  if (!refused || reason !== undefined || (found !== "file" && found !== "object")) return <AppError error={error} />;

  return <p className="secondary p-3">The last refresh found {noun} here, so it has no contents to list.</p>;
}

/**
 * listsNothingHere says a listing's refusal is the inventory's answer that it has nothing at the path
 * (`INVALID_PATH`, reason `not_in_inventory`): no folder and no file there, which a level shows as
 * empty, as a live listing of a Bucket answers an empty level. Every other refusal is a failure.
 */
function listsNothingHere(error: Error | null) {
  return error instanceof APIFailure && error.code === "INVALID_PATH" && error.body.details?.reason === "not_in_inventory";
}

/** sortRefused says a listing refused its order: a Bucket level too large to sum whole is listed by name alone (SORT_READ_LIMIT). */
function sortRefused(error: Error | null) {
  return error instanceof APIFailure && error.code === "SORT_READ_LIMIT";
}

/**
 * NotSummed stands where a key prefix's size would be when the listing left it out, as summing it
 * would read too much for one page (`not_summed`): never a 0 or a guess. Its button sums that one
 * prefix (`getUsage`), which reads every object under it, and shows the sum only when it is of the
 * inventory the page was listed from (`inventoryID`), marked as a lower bound where the page's or
 * the sum's figures are. A row whose name is not valid text (`inert`) has no path to sum.
 */
function NotSummed({ bound, inert, inventoryID, path, sizeBasis, storageID }: { bound: boolean; inert: boolean; inventoryID: string | null; path: string; sizeBasis: SizeBasis; storageID: string }) {
  const [asked, setAsked] = useState(false);
  const usage = useQuery({ ...subtreeQuery(storageID, path), enabled: asked });
  if (!asked) {
    return <span className="secondary" title="Too large to sum for this listing">not summed{!inert && <>{" "}
      <Button aria-label={`Sum ${finalComponent(path)}`} className="header-link" onClick={() => setAsked(true)} title="Sum the objects under this prefix; that reads every one of them" variant="link">Sum</Button></>}</span>;
  }
  if (usage.isPending) return <span className="secondary">summing…</span>;
  // A refusal that gives its reason, such as a prefix too large to sum here, says so; any other failure is a failure.
  if (usage.isError) {
    const tooLarge = usage.error instanceof APIFailure && usage.error.status === 422 && typeof usage.error.body.details.reason === "string";
    return <span className="secondary" title={usage.error.message}>{tooLarge ? "too large to sum here" : "could not sum"}</span>;
  }
  if (inventoryID !== null && usage.data.inventory_id !== inventoryID) {
    return <span className="secondary" title="The inventory in use changed since this list was read. Reload the list to sum it.">inventory changed</span>;
  }

  const subtree = usage.data.subtree;
  return <SizeText value={sizeLabel(bytesOf(subtree, sizeBasis), bound || usage.data.coverage === "truncated")} />;
}

/** UNREAD_ISSUES are the row issues that say the listing could not read the entry itself. */
const UNREAD_ISSUES = new Set<Child["issue"]>(["entry_error", "io_error", "permission_denied"]);

/** Unreadable is the one quiet word a row the listing could not read shows in place of its figures. */
function Unreadable() {
  return <span className="secondary" title="The listing could not read this entry, so it has no figures">unreadable</span>;
}

/** SIZE_SORT is the largest first. */
const SIZE_SORT: Sort = { field: "size", dir: "desc" };

/**
 * filesSort is the order a listing takes from the URL: by path, size or modified time. One rule
 * for an address that names none: where the listing's sizes come from an inventory in use
 * (`sized`), the largest first, as `varve du` prints them; otherwise by name. The name ascending
 * is then written `sort=path`, which the address keeps (parseRecordSearch).
 */
function filesSort(sort: Sort | undefined, sized: boolean): Sort {
  // `name` is the column's word, and a listing has no tag of that name to sort by: it reads as the path.
  if (sort?.field === "name") return { field: "path", dir: sort.dir };
  return sort && ["path", "size", "modified"].includes(sort.field) ? sort : sized ? SIZE_SORT : PATH_SORT;
}

/** filesSortParam spells a listing's order for the URL: none for the one an address with no order has, and the name ascending by its word where that is not it. */
function filesSortParam(sort: Sort | undefined, sized: boolean) {
  const order = sort ?? PATH_SORT;
  if (sameSort(order, filesSort(undefined, sized))) return undefined;
  return sortParam(order) ?? "path";
}

/**
 * isPlaceholder says a listed entry is an empty-folder placeholder: one object of 0 bytes whose
 * key ends in a slash, with nothing under it. The listing says so itself: its kind is `object`.
 */
function isPlaceholder(child: Child) {
  return child.type === "object" && child.path.endsWith("/") && (child.listing_exact?.bytes ?? null) === 0 && child.listing_stats === null;
}

/**
 * contentsOrder maps a listing's order to the listing read's; name ascending is its default. size
 * is the figure an entry is shown by: space on disk in a Filesystem, length in a Bucket.
 */
function contentsOrder({ field, dir: direction }: Sort): ContentsOrder {
  if (field === "path") return direction === "asc" ? {} : { direction, sort: "name" };
  return { direction, sort: field === "size" ? "size" : "modified" };
}

/** entriesCount says a number of entries, "1 entry" or "76 entries". */
function entriesCount(count: number) {
  return `${count.toLocaleString()} ${count === 1 ? "entry" : "entries"}`;
}

/**
 * loadedCount says how much of a level is on screen, in words: "20 entries" when that is all
 * of it, "50 of 31,601 entries" with a known total, "First 50 entries" while more remain.
 */
function loadedCount(loaded: number, total: number | null | undefined, more: boolean) {
  const noun = (count: number) => count === 1 ? "entry" : "entries";
  if (typeof total === "number" && total > loaded) return `${loaded.toLocaleString()} of ${total.toLocaleString()} entries`;
  return more ? `First ${loaded.toLocaleString()} ${noun(loaded)}` : `${loaded.toLocaleString()} ${noun(loaded)}`;
}

function useRegistration(resource: StorageResource) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: (path: string) => registerPath(resource.id, path),
    onSuccess: (result) => applyPathWrite(queryClient, resource.id, result),
  });
}

type LocationProps = {
  /** On a registered path's page, the ID of its record's Refresh details, which a refresh's result opens. */
  about?: { detailsID: string };
  /** Content shown directly under the title row. */
  below?: ReactNode;
  /** end closes a registered path's figures line: at a storage's root, how many paths are registered in it. */
  end?: ReactNode;
  /** absent says the inventory in use lists nothing at the path, which is not registered: Register is then not offered. */
  absent?: boolean;
  /** cost is the path's estimated monthly cost, said in the figures line after its size and files. */
  cost?: ReactNode;
  /** costNote says, under the figures line, why a registered path's cost is not known, where it is not. */
  costNote?: ReactNode;
  kind: "filesystem" | "bucket";
  relativePath: string;
  resource: StorageResource;
  /** The storage's attached Swath run, when it has one. */
  run?: AttachedRun;
  /** What the inventory in use counts here, where the path's own figures are another measurement's (countedInUse). */
  counted?: Counted | "pending";
  /** At a root whose inventory is read, the words naming it open its details. */
  listing?: ListingToggle;
  /** stableHref is the same place by its storage's ID, which the title's copy button and About give where the page is addressed otherwise. */
  stableHref?: string;
  /** At a root whose inventories are read, its inventories page. */
  inventoriesHref?: string;
};

/** pathStorage names a storage for its paths' records, and addresses its paths as the page's links do. */
export function pathStorage(kind: "filesystem" | "bucket", resource: StorageResource): PathStorage {
  return { id: resource.id, kind, machine: resource.machine ?? undefined, name: storageName(resource), provider: resource.provider, sizeBasis: resource.sizeBasis, href: (path, search) => resourceHref(kind, linkAddress(resource, path), path, search) };
}

/**
 * LocationDetails is the addressed path's header, on the canvas without a panel: its name, kind
 * and Refresh, then one line of figures and what a refresh says. A root also names its
 * inventory. An unregistered path offers Register; the page's Registered card says it is not registered. The breadcrumb carries the parents, so the title is the final component; its
 * accessible name stays the whole path.
 */
export function LocationDetails(props: LocationProps) {
  return <LocationDetailsForPath key={JSON.stringify([props.resource.id, props.relativePath])} {...props} />;
}

// Each address owns its draft, pending callbacks and focus targets for its whole lifetime.
function LocationDetailsForPath(props: LocationProps) {
  const { kind, relativePath, resource } = props;
  const current = useQuery(pathRecordQuery(resource.id, relativePath));
  const storageKind = kind === "bucket" ? "Bucket" : "Filesystem";

  return <section aria-label={`Current ${storageKind} path`} className="location-header">
    {/* What the caller puts under the title row, the inventory and the stable link do not depend on this path's own read. */}
    {!current.isSuccess && (props.below || props.listing || props.inventoriesHref || props.stableHref) && <>
      <div className="location-title-row"><LocationName {...props} /></div>
      {props.below}
      <RootInventoryLine inventoriesHref={props.inventoriesHref} listing={props.listing} run={props.run} />
    </>}
    {current.isPending && <LoadingRegion label="Loading path…" />}
    {current.error && <AppError error={current.error} />}
    {!current.isPending && !current.error && (current.data?.registered
      ? <RegisteredLocation {...props} current={current.data} />
      : <UnregisteredLocation {...props} />)}
  </section>;
}

/**
 * locationBadge names what the breadcrumb and sidebar icon do not: the observed kind, or at a
 * Bucket's root its provider. A Filesystem's root has none.
 */
function locationBadge(kind: "filesystem" | "bucket", resource: StorageResource, relativePath: string, current?: PathRow | null, absent = false) {
  // A path that is neither registered nor listed is not known to be anything.
  if (absent) return undefined;
  if (!relativePath) return kind === "bucket" && resource.provider ? storageLabel(kind, resource.provider) : undefined;
  // A Bucket prefix that is not registered has no observed kind; its address still says it is a folder.
  return current?.kind ? kindLabels[current.kind] : kind === "bucket" && relativePath.endsWith("/") ? "folder" : undefined;
}

/** KIND_HINTS say, in a badge's hover, what an observed kind is where its label alone does not. */
const KIND_HINTS: Partial<Record<NonNullable<PathRow["kind"]>, string>> = {
  object_and_prefix: "A key prefix, and an object whose key is the prefix itself",
  prefix: "A key prefix: the objects whose keys start with it",
  absent: "Not found when last refreshed",
};

/**
 * LocationName is the title with, where the page has one, the copy button for its stable link,
 * at most one badge, and at a Bucket's root an Azure container's storage account and, where the
 * server writes, and so lets the browser read its cloud accounts, the one it belongs to.
 */
function LocationName({ absent, current, kind, relativePath, resource, stableHref }: LocationProps & { current?: PathRow | null }) {
  const canWrite = useCanWrite();
  const badge = locationBadge(kind, resource, relativePath, current, absent);
  const badgeTitle = relativePath && current?.kind ? KIND_HINTS[current.kind] : undefined;
  const cloudAccountID = kind === "bucket" && !relativePath && canWrite ? resource.cloud_account_id : null;
  const storageAccount = kind === "bucket" && !relativePath ? resource.storage_account : null;

  return <div className="location-name" data-reveal>
    <h1 aria-label={relativePath || storageName(resource)} className="page-title">{locationName(relativePath, storageName(resource))}</h1>
    {badge && <Badge title={badgeTitle}>{badge}</Badge>}
    {/* A Bucket's root says where it is, as the record holds it: its address, quiet beside its name. */}
    {kind === "bucket" && !relativePath && resource.locator && <span className="location-source font-mono">{resource.locator}{resource.region && ` (${resource.region})`}</span>}
    <CopySelector label="Copy path" value={pathSelector(kind, rowAddress(resource, relativePath), relativePath, resource.id)} />
    {stableHref && <CopySelector label="Copy stable link" value={absoluteAddress(stableHref)} />}
    {storageAccount && <span className="account-name secondary text-sm" title="Storage account">{storageAccount}</span>}
    {cloudAccountID && <CloudAccountName awsProfile={resource.aws_profile ?? null} cloudAccountID={cloudAccountID} />}
  </div>;
}

/**
 * UnregisteredLocation is the header of a path that is not registered, which the page's Registered
 * card says: its name, Register where the server allows it, and what the caller puts under them.
 */
function UnregisteredLocation(props: LocationProps) {
  const { relativePath, resource } = props;
  // A path the inventory does not list is not offered for registration from its page.
  const canRegister = useCanEdit() && !props.absent;
  const register = useRegistration(resource);

  return <>
    <div className="location-title-row">
      <LocationName {...props} />
      {canRegister && <div className="location-actions"><Button aria-label="Register this path" disabled={register.isPending} onClick={() => register.mutate(relativePath)} variant="outline">{register.isPending ? "Registering…" : "Register"}</Button></div>}
    </div>
    {props.below}
    {ownError(register.error) && <Notice kind="error">Registration failed: {register.error!.message}</Notice>}
    {register.data && <Notice kind="success">{printablePath(registrationOf(register.data)?.path || "Root")} was {register.data.created ? "registered" : "already registered"}.</Notice>}
  </>;
}

/**
 * RootInventoryLine keeps a root's attached inventory and its inventories page reachable when the
 * root's own read, which the header line needs, fails or is not offered.
 */
function RootInventoryLine({ inventoriesHref, listing, run }: Pick<LocationProps, "inventoriesHref" | "listing" | "run">) {
  if (!inventoriesHref && !(listing && run)) return null;

  return <p className="header-line">
    {listing && run && <Button aria-controls={listing.controls} aria-expanded={listing.expanded} className="header-link" onClick={listing.onToggle} variant="link">Inventory as of <RelativeTime value={run.publishedAt} /></Button>}
    {listing && run && inventoriesHref && " · "}
    {inventoriesHref && <LocationLink href={inventoriesHref}>All inventories</LocationLink>}
  </p>;
}

/**
 * RefreshTarget is the registered location a Refresh reads, with the storage's attached run, and
 * where its result's count of what it could not open leads: the path's Refresh details (`onGaps`) or
 * another page (`gapsHref`).
 */
type RefreshTarget = Pick<LocationProps, "kind" | "relativePath" | "resource" | "run"> & { current: PathRow | undefined; gapsHref?: string; onGaps?(): void };

/** useRefresh refreshes a registered path, or at the root starts a whole-storage inventory. */
export function useRefresh({ current, gapsHref, kind, onGaps, relativePath, resource, run }: RefreshTarget) {
  const root = relativePath === "";
  const refreshes = useCanWrite() && (relativePath !== "" || listsFromHere(kind, resource));
  // Below the root a path is read live only where the storage allows it and this server reads it
  // live: a read-only server reports the storage's setting, but lists no `live.` feature.
  const listsHere = listsFromHere(kind, resource) && (relativePath === "" || (resource.live_listing !== false && resource.liveSupported !== false));
  const plan = refreshes ? refreshPlan({ inventoryInUse: Boolean(run || resource.inventory_id), listsHere }) : undefined;
  // At the root the button lists the whole storage again, whatever the plan reads below it.
  const press: RefreshPress | undefined = plan && (root ? { lists: storageNoun(kind, resource) } : { reads: plan.reads });
  // A path never refreshed on storage with an inventory in use is the page's next step.
  const awaitsRefresh = !root && Boolean(run) && current !== undefined && !current.observed_at && current.kind === null;

  const queryClient = useQueryClient();
  const refresh = useMutation({
    // A whole storage is read by listing it.
    mutationFn: async () => root
      ? { listing: (await createInventory(resource.id, false)).inventory }
      : { read: await refreshPath(resource.id, relativePath, plan?.named ? plan.reads : undefined) },
    onSuccess: async ({ listing }) => {
      if (listing) {
        queryClient.setQueryData(inventoryKeys.one(listing.id), listing);
        await queryClient.invalidateQueries({ queryKey: inventoryKeys.forStorage(resource.id) });
      } else {
        await invalidatePathReads(queryClient, resource.id);
      }
    },
  });
  const started = refresh.data?.listing;
  const read = refresh.data?.read;
  const inventory = useQuery({
    ...inventoryQuery(started?.id ?? ""),
    enabled: Boolean(started),
    staleTime: POLL_INTERVAL,
    refetchInterval: (query) => query.state.data && isActive(query.state.data.status) ? POLL_INTERVAL : false,
  });
  const settled = inventory.data && !isActive(inventory.data.status);
  const inUse = inventory.data?.status === "completed" && inventory.data.in_use;
  const startedID = started?.id;
  useEffect(() => {
    if (startedID && inUse) void invalidateAfterUse(queryClient, resource.id);
  }, [inUse, queryClient, resource.id, startedID]);

  const taking = Boolean(started && !settled && !inventory.error);

  return {
    button: plan && press && (current || root) && <Button disabled={refresh.isPending || taking} onClick={() => refresh.mutate()} title={refreshNote(kind, plan.reads, relativePath, resource)} variant={awaitsRefresh ? "default" : "outline"}><RefreshCw />{vocabulary["refresh"].term}</Button>,
    failure: refresh.error && <AppError action="Refresh failed" error={refresh.error} />,
    press,
    result: started ? <>
      {taking && <Notice kind="info">Inventory started. Inventory figures update when it is put in use.</Notice>}
      {settled && <Notice kind={inUse ? "success" : "info"}>{inUse
        ? "Refreshed from a new inventory. Contents and Overview totals now use this inventory, and eligible registered paths were refreshed from it."
        : "This inventory is not currently in use."}</Notice>}
      {inventory.error && <AppError action="Could not check inventory progress" error={inventory.error} />}
    </> : read && <>
      <Notice kind="success">
        {read.source === "live" ? "Refreshed live" : "Refreshed from inventory"} · <RelativeTime value={read.observed_at} />.
        {" "}Registered paths: {read.updated_count.toLocaleString()} updated, {read.unchanged_count.toLocaleString()} unchanged.
        {" "}Overview reads the inventory in use. Contents reads it by default and can read storage live when live listing is available.
      </Notice>
      <ReadGaps exclusions={refreshedExclusions(read, relativePath)} href={gapsHref} onOpen={onGaps} />
    </>,
  };
}

function RegisteredLocation(props: LocationProps & { current: PathRow }) {
  const { about, current, kind, relativePath, resource } = props;
  // A refresh result's count of what it could not open opens About's Refresh details.
  const refresh = useRefresh({ ...props, onGaps: about && (() => openDetails(about.detailsID)) });
  const root = relativePath === "";
  const listed = root && Boolean(props.run) && current.kind === null;
  const overviewHref = listed ? resourceHref(kind, linkAddress(resource, ""), "", { view: "overview" }) : undefined;

  return <>
    <div className="location-title-row">
      <LocationName {...props} />
      <div className="location-actions">
        {refresh.button}
      </div>
    </div>
    {refresh.failure}
    {props.below}
    {/* One line of the path's totals, those the views below show; a root's also names its inventory. */}
    <HeaderLine
        counted={props.counted}
        listing={props.listing}
        // A breadcrumb that names the machine says it once; the line then does not.
        machine={!root || resource.mountedAt ? undefined : resource.machine ?? undefined}
        cost={props.cost}
        end={props.end}
        overviewHref={overviewHref}
        row={current}
        refresh={refresh.press}
        run={props.run}
        sizeBasis={resource.sizeBasis}
      />
    {props.costNote}
    {refresh.result}
    {kind === "filesystem" && root && <FolderTagsNotApplied filesystems={resource.filesystems} root={current.tags ?? {}} storageID={resource.id} />}
  </>;
}

/** openDetails opens a disclosure and brings it into view. */
function openDetails(id: string) {
  const details = document.getElementById(id);
  if (!(details instanceof HTMLDetailsElement)) return;
  details.open = true;
  details.scrollIntoView({ block: "nearest" });
  details.querySelector("summary")?.focus();
}

/** startsBelow lists the placed paths strictly below `relativePath`, once each, for Files showing the record alone. */
function startsBelow(starts: FilesystemStart[], relativePath: string): string[] {
  const below = relativePath === "" ? "" : `${relativePath}/`;
  return [...new Set(starts.map((start) => start.path))].filter((path) => path !== relativePath && path.startsWith(below));
}

/**
 * volumeFact is a boundary row's Size, Apparent size or Files, the other Filesystem's own, naming
 * where it came from; its size cell shows allocated bytes.
 */
function volumeFact(size: VolumeSize | undefined, field: "size" | "apparent" | "files"): ContentsFact | null {
  if (!size) return null;
  if (field === "files") return { source: size.source, text: `${size.bound ? "≥" : ""}${size.files.toLocaleString()}` };
  if (field === "apparent") return { source: size.source, text: sizeLabel(size.bytes, size.bound) };

  return { source: size.source, text: sizeLabel(size.allocated, size.bound), detail: sizeFacts("filesystem", sizeLabel(size.bytes, size.bound), sizeLabel(size.allocated, size.bound)) };
}

/** NothingRegisteredInside is a location's empty population, with the one next step that would show more. */
export function NothingRegisteredInside({ action }: { action?: { href: string; label: string; note?: string } }) {
  return <div aria-label="No registered paths at this level" role="group" className="panel empty-region"><h2>Nothing is registered under this path</h2>{action && <><Button nativeButton={false} render={<LocationLink href={action.href} />}>{action.label}</Button>{action.note && <p className="meta">{action.note}</p>}</>}</div>;
}

/** StorageNotFound explains a stale resource link without inventing storage contents. */
export function StorageNotFound({ slug }: { slug: string }) {
  const canAdd = useCanWrite();
  return <div aria-label={`No filesystem or bucket named ${slug}`} role="group" className="panel empty-region"><h2>There's no filesystem or bucket named <code>{slug}</code></h2><Button nativeButton={false} render={<Link to="/" />}>Open the record</Button><p className="meta">It may have been renamed or removed.{canAdd && <> <LocationLink href={ADD_STORAGE_HREF}>Add storage</LocationLink> adds one.</>}</p></div>;
}

/**
 * sortBrowseLayer orders one Files layer as the registered-path list orders its rows. A
 * path sort interleaves folders by name; any measured sort puts folders, which have no
 * facts, after the registered paths.
 */
function sortBrowseLayer(layer: ReturnType<typeof browseLayer>, parentPrefix: string, sort: Sort, resource: StorageResource) {
  const folders = layer.flatMap((row) => "folder" in row ? [row] : []);
  if (sort.field === "path") {
    const ordered = [...layer].sort((left, right) => browseName(left, parentPrefix).localeCompare(browseName(right, parentPrefix)));
    return sort.dir === "asc" ? ordered : ordered.reverse();
  }

  const children = sortRows(layer.flatMap((row) => "child" in row ? [{ ...row.child, selectorRef: rowAddress(resource, row.child.path), sizeBasis: resource.sizeBasis, storageName: storageName(resource), storageRef: linkAddress(resource, row.child.path) }] : []), sort);
  return [...children.map((child) => ({ child })), ...folders];
}

/**
 * FilesList renders one location's next level with the registered-path list's rows:
 * registered paths and navigation-only folders. A row shows only the tags set on it, and a tag
 * opens the location's registered paths filtered to it.
 */
function FilesList({ here, items, kind, lead, pinned, relativePath, resource, sort = PATH_SORT, starts, state, volumes }: {
  /** This level's own address with the given search: where its sort leads. */
  here(next: RecordSearch): string;
  items: Child[];
  kind: "filesystem" | "bucket";
  /** What the list shows and its source controls, on the line the Columns menu ends. */
  lead: ReactNode;
  /** The rows where another Filesystem starts in this folder, shown first under every sort. */
  pinned: PinnedVolume[];
  relativePath: string;
  resource: StorageResource;
  sort?: Sort;
  /** Paths below this folder where another Filesystem starts. */
  starts: string[];
  /** Files' URL state, kept on every link that walks to another level. */
  state: RecordSearch;
  volumes: Volumes;
}) {
  const router = useRouter();
  const compact = useCompactList();
  const [display, setDisplay] = useListDisplay();
  const parentPrefix = relativePath === "" || relativePath.endsWith("/") ? relativePath : `${relativePath}/`;
  const rowPath = (row: { child: { path: string } } | { folder: BrowseFolder }) => "folder" in row ? row.folder.path : row.child.path;
  // A pinned row is the one row for its place, so a registered row or folder there is not repeated.
  const pinnedPaths = new Set(pinned.map((volume) => volume.path));
  const rows = sortBrowseLayer(browseLayer(kind, relativePath, items, starts), parentPrefix, sort, resource).filter((row) => !pinnedPaths.has(rowPath(row)));
  const promoted = promotedTags(rows.flatMap((row) => "child" in row ? [row.child] : []));
  const basis = sizeBasisFor(kind, resource);
  const columns = rowColumns(display, false, promoted, basis === "allocated");
  const linkSearch: RecordSearch = { ...state, sort: sortParam(sort) };
  const inspector = useRowInspector(rows.flatMap((row) => "child" in row ? [row.child] : []), (child) => child.path);
  const inspected = inspector.row;

  function navigate(search: RecordSearch) {
    void router.navigate({ href: here(search) });
  }

  return <div><div className="browse-source">{lead}<span className="contents-columns"><ListColumnsMenu columns={listColumnChoices(promoted, basis === "allocated")} display={display} onChange={setDisplay} /></span></div>
    <section aria-label="Registered paths" className="path-list-grid" style={pathListStyle(columns)}><div className="path-subgrid path-list-panel">
      <PathListHeader basis={basis} columns={columns} sort={{ onSelect: (next) => navigate({ ...state, sort: sortParam(next) }), selected: sort }} />
      <ul aria-label="Files list" className="path-subgrid m-0 p-0">
          {pinned.map((volume) => <VolumeStartRow
            boundary={volume.boundary}
            canRead={volumes.canRead}
            columns={columns}
            key={`boundary:${volume.key}`}
            name={`${volume.name}/`}
            path={volume.path}
          />)}
          {rows.map((row) => {
            const inside = volumes.inside(rowPath(row));
            const note = (className: string) => inside.length > 0 ? <VolumesInside canRead={volumes.canRead} className={className} filesystems={inside} /> : undefined;
            return "folder" in row
              ? <FolderRow
                count={row.folder.count}
                href={resourceHref(kind, linkAddress(resource, row.folder.path), row.folder.path, linkSearch)}
                key={`folder:${row.folder.path}`}
                name={`${row.folder.name}/`}
                note={note("")}
                path={row.folder.path}
              />
              : <PathListRow
                columns={columns}
                kindIcon
                compact={compact}
                detailsRef={inspector.detailsRef(row.child)}
                display={display}
                key={row.child.path}
                linkSearch={linkSearch}
                note={note("path-description")}
                onOpen={(event) => inspector.open(row.child, event)}
                onTag={(key, value) => navigate({ inventory: state.inventory, q: valuesTerm(tagField(key), [value]), view: "paths" })}
                row={{ ...row.child, selectorRef: rowAddress(resource, row.child.path), sizeBasis: resource.sizeBasis, storageName: storageName(resource), storageRef: linkAddress(resource, row.child.path) }}
                selected={inspector.isSelected(row.child)}
                terms={[]}
                visiblePath={pathBelowParent(row.child.path, relativePath)}
              />;
          })}
      </ul>
    </div></section>
    {inspected && <PathInspector
      {...inspector.sheet}
      locationHref={resourceHref(kind, linkAddress(resource, inspected.path), inspected.path, linkSearch)}
      path={inspected.path}
      row={inspected}
      filesystems={resource.filesystems}
      storage={pathStorage(kind, resource)}
    />}
  </div>;
}

/**
 * VolumeStartRow is a row of the record's own level where another Filesystem starts: a folder like
 * its neighbors, with that Filesystem's own size and files, read from its root once the row is on
 * screen, and the one mark that it is a separate volume. It opens that Filesystem.
 */
function VolumeStartRow({ boundary, canRead, columns, name, path }: { boundary: Boundary; canRead: boolean; columns: VolumeFacts["columns"]; name: string; path: string }) {
  const [ref, size] = useVolumeRoot<HTMLLIElement>(boundary.filesystem, canRead);
  const files = volumeFact(size, "files");
  const onDisk = volumeFact(size, "size");

  return <FolderRow
    boundary={boundary}
    count={0}
    facts={{
      apparentSize: <ContentsValue fact={volumeFact(size, "apparent")} size />,
      columns,
      files: <ContentsValue fact={files} />,
      filesLine: files && <ContentsValue fact={files} suffix=" files" />,
      size: <ContentsValue fact={onDisk} size />,
    }}
    name={name}
    note={otherDiskNote(size?.nestedMounts ?? 0)}
    path={path}
    rowRef={ref}
  />;
}

/**
 * markedPath names a row in its bookmark: its absolute path on a machine, in the spelling its
 * address uses where it has one, else its path in the storage.
 */
function markedPath(kind: "filesystem" | "bucket", resource: StorageResource, path: string) {
  if (kind !== "filesystem" || !resource.mountedAt) return path;

  const address = rowAddress({ ...resource, slug: null }, path);
  if (typeof address !== "string") return machineAddressPath(address, path);
  return absolutePath(resource.locator ? locatorPath(resource.locator) : resource.mountedAt.path, path);
}

/** BelowLink is a folder's count of registered paths below it, which opens them. */
function BelowLink({ count, href }: { count: number; href?: string }) {
  const text = `${count.toLocaleString()} registered`;
  return href ? <LocationLink className="contents-below" href={href}>{text}</LocationLink> : <span className="contents-below">{text}</span>;
}

/** Priced is how a listing that prices its rows prices them: under a truncated listing each amount is a lower bound. */
type Priced = { truncated: boolean };

/**
 * joinedListing is what the loaded pages say together of the level, as `ls -c --all` joins them:
 * the last page's listing, truncated when any page's was.
 */
function joinedListing(pages: ContentsPage[]): EntryPage["listing"] | undefined {
  const last = pages.at(-1)?.listing;
  if (!last || !pages.some((page) => page.listing.coverage === "truncated")) return last;

  return { ...last, coverage: "truncated" };
}

/** isFolder says whether a listed entry is a folder: its path ends in `/`, or the listing names it a directory. */
function isFolder(child: Child) {
  return child.path.endsWith("/") || child.type === "directory";
}

/** listedWhat is what a level's strip counts: its entries, as `shown` words them, and how many rows of the record's `layer` are registered there. */
function listedWhat(shown: string, layer: ReturnType<typeof browseLayer>) {
  return `${shown}, ${layer.filter((row) => "child" in row).length.toLocaleString()} registered`;
}

/** lowerBounds says that a listing's subtree figures are lower bounds, as `ls -c` marks them: it is truncated by more than unread entries. */
function lowerBounds(listing: EntryPage["listing"] | undefined) {
  return listing?.coverage === "truncated" && listing.unread_entries_only == null;
}

/**
 * ContentsRow is one listed entry on one line: its icon, name, About, Size, Files and Modified.
 * About says what Varve holds of it: a registered entry's bookmark, which opens its details, and
 * description; an unregistered one's Register, on hover; and how many registered paths a folder
 * leads to. An entry the listing could not read says so in place of its figures.
 */
function ContentsRow({ apparent, below = 0, bound, canRegister, child, cols = ALL_COLUMNS, detailsRef, kind, listedInventory, newer, onOpen, priced, recordOnly = false, register, resource, selected, share, sizeBasis, state, volumes }: {
  cols?: ShownColumns;
  /** The inventory the row was listed from, which a sum asked for on the row must be of. */
  listedInventory?: string | null;
  /** Set where a Filesystem's listing shows the optional Apparent size column. */
  apparent: boolean;
  /** How many registered paths lie below this entry. */
  below?: number;
  /** Set where the listing's subtree figures are lower bounds (`lowerBounds`). */
  bound: boolean;
  canRegister: boolean;
  child: Child;
  /** The row's own control that the inspector returns focus to when it closes. */
  detailsRef?: Ref<HTMLButtonElement>;
  /** Opens the row in the inspector; a click on a link or button in the row keeps its own action. */
  onOpen?(event: MouseEvent): void;
  newer?: ReactNode;
  selected?: boolean;
  kind: "filesystem" | "bucket";
  /** Set where the listing prices its rows, which adds the Cost / month column. */
  priced?: Priced;
  /** A registered path the listing did not return; it says nothing about storage. */
  recordOnly?: boolean;
  register: ReturnType<typeof useRegistration>;
  resource: StorageResource;
  /**
   * On Inside, what the row's bar is drawn with: the largest row's size on the page (`max`), which
   * is a full bar, the level's whole size (`total`), which the bar's words give the row's share
   * of, and the level's name; a size is null where it is not known.
   */
  share?: { max: number | null; name: string; total: number | null };
  sizeBasis: SizeBasis;
  state: RecordSearch;
  volumes: Volumes;
}) {
  // A Filesystem inventory row whose name is not valid UTF-8 carries its key bytes and is
  // inert: its path is display text, so it opens nothing and cannot be registered.
  const inert = child.key_base64 !== undefined;
  const page = inert ? undefined : resourceHref(kind, linkAddress(resource, child.path), child.path, state);
  // A folder and a registered file or object open their own page, still in Files; an
  // unregistered file has nothing more to open than this row, so it is not a link.
  const href = child.navigable || child.registered || recordOnly ? page : undefined;
  const name = finalComponent(child.path);
  // A folder reads as one, as in Files; the accessible name stays the bare name.
  const shownName = isFolder(child) ? `${name}/` : name;
  const unavailable = child.issue === "nested_mount" ? "on another disk" : UNREAD_ISSUES.has(child.issue) ? <Unreadable /> : null;
  const size = contentsSizeCell(child, sizeBasis, bound);
  const notSummed = child.not_summed ? <NotSummed bound={bound} inert={inert} inventoryID={listedInventory ?? null} path={child.path} sizeBasis={sizeBasis} storageID={resource.id} /> : null;
  const length = apparent ? contentsSize(child, bound) : null;
  const items = contentsItems(child, bound);
  const modified = contentsModified(child);
  const costBound = priced ? bounded(child.estimated_storage_cost, priced.truncated) : false;
  // Below 600 px a priced row's amount folds under the name, as "$312.40 / month".
  const perMonth = priced ? costFact(child.estimated_storage_cost, costBound) : undefined;
  const inside = inert ? [] : volumes.inside(child.path);
  const description = child.registered ? child.description : null;
  const folder = isFolder(child);
  // On Inside an empty-folder placeholder is shown for what it is, and a folder of 0 B counts objects, not files.
  const placeholder = Boolean(share) && isPlaceholder(child);
  const noData = Boolean(share) && kind === "bucket" && folder && !placeholder && rowBytes(sizeBasis, child) === 0 && child.listing_stats !== null;
  const objects = noData && items ? { ...items, detail: undefined, source: `${items.text} ${items.text === "1" ? "object" : "objects"} of 0 B: the listing does not say whether they are empty-folder placeholders or empty files` } : items;
  // A folder an inventory analysis registered on its own takes the outline of the mark.
  const automatic = registeredAutomatically(child);
  const mark = <Bookmark aria-hidden fill={automatic ? "none" : "currentColor"} />;

  function openFromRow(event: MouseEvent<HTMLTableRowElement>) {
    const target = event.target as Element;
    // Portaled popups bubble through the row in React; a drag that selected text is not a press.
    if (!event.currentTarget.contains(target) || target.closest(ROW_CONTROLS) || !(window.getSelection()?.isCollapsed ?? true)) return;
    onOpen?.(event);
  }

  return <TableRow className="contents-row" data-inspectable={onOpen ? true : undefined} data-placeholder={placeholder || undefined} data-selected={selected || undefined} onClick={onOpen ? openFromRow : undefined}>
    <TableCell className="contents-icon"><PathKindIcon kind={folder ? "directory" : "file"} /></TableCell>
    <TableCell className="contents-name">{href ? <LocationLink aria-label={`Open path ${name}`} href={href} className="path-link" title={printablePath(shownName)}><PathText value={shownName} /></LocationLink> : <span className="path-link" title={printablePath(shownName)}><PathText value={shownName} /></span>}
      {placeholder && <span className="contents-placeholder" title="A 0-byte object whose key ends in /: a placeholder a store writes so that an empty folder shows. Nothing is under it.">empty folder</span>}
      {share && child.registered && <span aria-hidden className="contents-mobile-mark">{mark}</span>}
      {recordOnly && <>{" "}<Badge title="Registered, and not in this listing. That alone does not say it is gone from storage.">Record only</Badge></>}
      {inert && <span className="visually-hidden">Name is not valid text; Varve cannot record it</span>}
      {unavailable
        ? <div className="contents-mobile-facts">{unavailable}</div>
        : (size || notSummed || items || perMonth || modified) && <div className="contents-mobile-facts">{notSummed}{size && <ContentsValue fact={size} size />}{length && <ContentsValue fact={{ ...length, text: apparentSizeFact(length.text) }} />}{items && <ContentsValue fact={objects} suffix={noData ? items.text === "1" ? " object" : " objects" : items.text === "1" ? " file" : " files"} />}{perMonth && !placeholder && <span>{perMonth}</span>}{modified && <ContentsValue fact={modified} />}</div>}
      {share && description && <p className="contents-mobile-description">{description}</p>}
    </TableCell>
    {cols.about && <TableCell className="wide-only contents-about">
      {/* First, so it floats right on the cell's one line beside a description cut short. */}
      {below > 0 && <BelowLink count={below} href={resourceHref(kind, linkAddress(resource, child.path), child.path, { ...state, view: "paths" })} />}
      {child.registered
        ? onOpen ? <Button aria-label={`${automatic ? AUTOMATIC_MARK : "Registered"}: ${shownName}`} className="row-mark" data-automatic={automatic || undefined} title={`${automatic ? AUTOMATIC_MARK : "Registered"}. Show what the record says of it`} onClick={onOpen} size="icon-xs" variant="ghost">{mark}</Button> : <span aria-label={automatic ? AUTOMATIC_MARK : "Registered"} className="row-mark" data-automatic={automatic || undefined} role="img">{mark}</span>
        : canRegister && page && <Button aria-label={`Register ${markedPath(kind, resource, child.path)}`} className="contents-register" disabled={register.isPending} onClick={() => register.mutate(child.path)} size="sm" variant="ghost">Register</Button>}
      {description && <span className="contents-description" title={description}>{description}</span>}
      {inside.length > 0 && <VolumesInside canRead={volumes.canRead} className="contents-note" filesystems={inside} />}
      {newer && <span className="contents-note">{newer}</span>}
    </TableCell>}
    {share && <TableCell className="wide-only contents-share">{!unavailable && <ShareBar max={share.max} name={share.name} part={rowBytes(sizeBasis, child)} whole={share.total} />}</TableCell>}
    {unavailable
      ? <TableCell className="wide-only contents-unreadable" colSpan={1 + (apparent ? 1 : 0) + (cols.files ? 1 : 0) + (priced ? 1 : 0) + (cols.when ? 1 : 0)}>{unavailable}</TableCell>
      : <>
        <TableCell className="wide-only contents-number">{notSummed ?? <ContentsValue fact={size} size />}</TableCell>
        {apparent && <TableCell className="wide-only contents-number"><ContentsValue fact={length} size /></TableCell>}
        {cols.files && <TableCell className="wide-only contents-number contents-files" data-objects={noData || undefined}><ContentsValue fact={objects} /></TableCell>}
        {priced && <TableCell className="wide-only contents-number">{placeholder ? <span className="secondary">—</span> : <UsdText bounded={costBound} cents={Boolean(share)} cost={child.estimated_storage_cost} />}</TableCell>}
        {cols.when && <TableCell className="wide-only contents-number contents-when secondary"><ContentsValue fact={modified} /></TableCell>}
      </>}
    <TableCell className="contents-actions">{onOpen && <Button aria-label={`Details for ${name}`} className="contents-details" onClick={onOpen} ref={detailsRef} size="icon-sm" variant="ghost"><PanelRight /></Button>}</TableCell>
  </TableRow>;
}

/** warningText explains a listing warning. */
/** rowBytes is the size a listed row is shown by: a folder's subtree, a file's own; null where unknown. */
function rowBytes(sizeBasis: SizeBasis, child: Child) {
  const measured = child.listing_exact ?? child.listing_stats;
  return (sizeBasis === "allocated" ? measured?.allocated_bytes : measured?.bytes) ?? null;
}

/**
 * ShareBar compares one row with the largest on the page, which is a full bar, so sizes read
 * against each other where every row is a sliver of the folder. Its words stay the honest share:
 * how much of the level's whole size the row holds, "5% of sigma/". A row of 0 B is an empty track.
 */
function ShareBar({ max, name, part, whole }: { max: number | null; name: string; part: number | null; whole: number | null }) {
  if (part === null || !whole) return null;
  const words = `${shareLabel(Math.min(part, whole), whole)} of ${printablePath(name)}`;
  const width = Math.min(100, part / (max || whole) * 100);
  return <span aria-label={words} className="share-bar" role="img" title={words}>{part > 0 && <span style={{ width: `${width}%` }} />}</span>;
}

/** ShownColumns are the optional columns a level's table draws: Inside's Columns menu switches each; every other table shows all. */
type ShownColumns = { about: boolean; files: boolean; when: boolean };
const ALL_COLUMNS: ShownColumns = { about: true, files: true, when: true };

/** ContentsSkeleton holds Inside's list while its first page is read. */
function ContentsSkeleton() {
  return <div aria-label="Loading files" className="contents-skeleton" role="status">
    {[56, 72, 48, 64, 40].map((width) => <Skeleton className="contents-skeleton-row" key={width} style={{ width: `${width}%` }} />)}
  </div>;
}

function warningText(warning: EntryPage["warnings"][number]) {
  if (warning.code === "multi_name_limit") {
    return vocabulary["multi-name-limit"].sentence;
  }
  if (warning.code === "unknown_lengths") {
    return vocabulary["unknown-lengths"].sentence;
  }
  if (warning.code === "not_summed") {
    return `${warning.count === 1 ? "1 key prefix here is" : `${warning.count.toLocaleString()} key prefixes here are`} not summed: too large to sum for this listing. Sum one to see its totals.`;
  }
  return `Listing warning: ${warning.code} (${warning.count}).`;
}

/**
 * unreadNote qualifies a run's source line with the entries the run could not read. The
 * count is the whole run's and the run does not record where they were, so it belongs to
 * the run, said once, rather than to the folder on screen as a warning.
 */
function unreadNote(count: number) {
  const entries = count === 1 ? "1 entry" : `${count.toLocaleString()} entries`;
  return {
    text: `${entries} could not be read in this inventory.`,
    title: `The inventory could not read ${entries} somewhere in this Filesystem, so ${count === 1 ? "it is" : "they are"} missing, with anything under them, from every listing and total of this run. The run does not record where.`,
  };
}

/** ListedFacts are a listed entry's own facts, each naming its source, for the inspector; `bound` as for its row. */
function ListedFacts({ bound, child, sizeBasis }: { bound: boolean; child: Child; sizeBasis: SizeBasis }) {
  const measured = child.listing_exact ?? child.listing_stats;
  const onDisk = sizeBasis === "allocated" && measured ? {
    source: LISTED,
    text: measured.allocated_bytes == null ? "unavailable" : sizeLabel(measured.allocated_bytes, subtreeBound(child, bound)),
  } : null;
  const facts: Array<[string, ContentsFact | null, boolean]> = [[ON_DISK, onDisk, true], [lengthLabel(sizeBasis), contentsSize(child, bound), true], ["Files", contentsItems(child, bound), false], ["Modified", contentsModified(child), false]];
  const shown = facts.filter(([, fact]) => fact);
  if (shown.length === 0) return null;

  return <dl aria-label="Listed facts" className="facts-grid">
    {shown.map(([label, fact, size]) => <div className="facts-row" key={label}>
      <dt>{label}</dt>
      <dd><ContentsValue fact={fact} size={size} /> <span className="meta">{fact!.source}</span></dd>
    </div>)}
  </dl>;
}

/** RecordOnlyFolder is a folder the listing did not return that leads to registered paths. */
function RecordOnlyFolder({ apparent, cols = ALL_COLUMNS, folder, kind, priced, resource, share = false, state, volumes }: { apparent: boolean; cols?: ShownColumns; folder: BrowseFolder; kind: "filesystem" | "bucket"; priced?: Priced; resource: StorageResource; share?: boolean; state: RecordSearch; volumes: Volumes }) {
  const href = resourceHref(kind, linkAddress(resource, folder.path), folder.path, state);
  const name = `${folder.name}/`;
  const inside = volumes.inside(folder.path);

  return <TableRow className="contents-row">
    <TableCell className="contents-icon"><PathKindIcon kind="directory" /></TableCell>
    <TableCell className="contents-name">{href ? <LocationLink aria-label={`Open path ${folder.name}`} href={href} className="path-link"><PathText value={name} /></LocationLink> : <span className="path-link"><PathText value={name} /></span>}
      {" "}<Badge title="Leads to registered paths, and not in this listing. That alone does not say it is gone from storage.">Record only</Badge>
    </TableCell>
    {cols.about && <TableCell className="wide-only contents-about">
      {inside.length > 0 && <VolumesInside canRead={volumes.canRead} className="contents-note" filesystems={inside} />}
      <BelowLink count={folder.count} href={resourceHref(kind, linkAddress(resource, folder.path), folder.path, { ...state, view: "paths" })} />
    </TableCell>}
    {share && <TableCell className="wide-only contents-share" />}
    <TableCell className="wide-only contents-number"><span className="secondary">—</span></TableCell>
    {apparent && <TableCell className="wide-only contents-number"><span className="secondary">—</span></TableCell>}
    {cols.files && <TableCell className="wide-only contents-number contents-files"><span className="secondary">—</span></TableCell>}
    {priced && <TableCell className="wide-only contents-number"><span className="secondary">—</span></TableCell>}
    {cols.when && <TableCell className="wide-only contents-number contents-when"><span className="secondary">—</span></TableCell>}
    <TableCell className="contents-actions" />
  </TableRow>;
}

/** VolumeContentsRow links to a separate Filesystem that begins here. */
function VolumeContentsRow({ apparent, canRead, cols = ALL_COLUMNS, priced, share = false, volume }: { apparent: boolean; canRead: boolean; cols?: ShownColumns; priced?: Priced; share?: boolean; volume: PinnedVolume }) {
  const [ref, size] = useVolumeRoot<HTMLTableRowElement>(volume.boundary.filesystem, canRead);
  const onDisk = volumeFact(size, "size");

  return <TableRow className="contents-row" ref={ref}>
    <TableCell className="contents-icon"><PathKindIcon kind="directory" /></TableCell>
    <TableCell className="contents-name">
      <LocationLink aria-label={`Open filesystem ${volume.boundary.name}`} href={volume.boundary.href} className="path-link"><PathText value={`${volume.name}/`} /></LocationLink>
      <div className="contents-mobile-facts"><ContentsValue fact={onDisk} size />{size && <span>{apparentSizeFact(sizeLabel(size.bytes, size.bound))}</span>}</div>
    </TableCell>
    {cols.about && <TableCell className="wide-only contents-about"><BoundaryNote boundary={volume.boundary} /></TableCell>}
    {share && <TableCell className="wide-only contents-share" />}
    <TableCell className="wide-only contents-number"><ContentsValue fact={onDisk} size /></TableCell>
    {apparent && <TableCell className="wide-only contents-number"><ContentsValue fact={volumeFact(size, "apparent")} size /></TableCell>}
    {cols.files && <TableCell className="wide-only contents-number contents-files"><ContentsValue fact={volumeFact(size, "files")} /></TableCell>}
    {priced && <TableCell className="wide-only contents-number"><ContentsValue fact={null} /></TableCell>}
    {cols.when && <TableCell className="wide-only contents-number contents-when"><ContentsValue fact={null} /></TableCell>}
    <TableCell className="contents-actions" />
  </TableRow>;
}

/**
 * ContentsList renders one listed level a page at a time: the rows where another Filesystem
 * starts here first, then the first page as soon as it arrives, in the server's order for the
 * selected sort, and later pages on request. Once the whole level is loaded, registered paths and
 * connecting folders the listing did not return follow it as Record only rows, so the record is
 * never hidden by a listing.
 */
function ContentsList({ canRegister, controls, headerNote, here, inside = false, kind, lead, live, noInventory, pinned, relativePath, registered, recordLayer, register, resource, sort: asSorted, sortTo, state, volumes, where }: {
  /** inside draws the level as Inside does: one list with a share bar on each row, a choice of columns, and no scope strip. */
  inside?: boolean;
  /** What the page's header already says its size leaves out: Inside says it only of another count. */
  headerNote?: string;
  /** lead is one line over the list, beside its choice of columns. */
  lead?: ReactNode;
  /** The open live listing's pages; undefined while the inventory, or the record, is shown. */
  live?: UseInfiniteQueryResult<InfiniteData<ContentsPage>>;
  registered: Child[];
  noInventory: ReactNode;
  canRegister: boolean;
  /** Files' source controls, on the listing's source line. */
  controls: ReactNode;
  /** This level's own address with the given search: where its sort leads. */
  here(next: RecordSearch): string;
  kind: "filesystem" | "bucket";
  /** The rows where another Filesystem starts in this folder, shown first under every sort. */
  pinned: PinnedVolume[];
  relativePath: string;
  /** Opens a sort of this level, keeping a live listing open. */
  sortTo(href: string): void;
  /** The registered level from the record, or undefined while it loads or when it failed. */
  /** The record's level here: undefined while it is read, null when the read failed. */
  recordLayer?: ReturnType<typeof browseLayer> | null;
  register: ReturnType<typeof useRegistration>;
  resource: StorageResource;
  sort: Sort;
  state: RecordSearch;
  volumes: Volumes;
  where: ScopeWhere;
}) {
  const [display, setDisplay] = useListDisplay();
  const sizeBasis = sizeBasisFor(kind, resource);
  // A local Filesystem's listing can add its entries' lengths beside their space on disk; a logical storage's one size is its length.
  const apparent = sizeBasis === "allocated" && display.apparentSize;
  // A Bucket level too large to sum whole refuses every order but the name's (SORT_READ_LIMIT). An
  // address that names no order, whose own is by size, then lists the level by name instead.
  // Once refused, the order is not asked for again while this level is shown.
  const [byName, setByName] = useState(false);
  const asked = useInfiniteQuery({ ...contentsPagesQuery(resource.id, relativePath, contentsOrder(asSorted)), enabled: !live && !byName });
  const fallback = !live && state.sort === undefined && sortRefused(asked.error);
  useEffect(() => {
    if (fallback) setByName(true);
  }, [fallback]);
  const sort = byName || fallback ? PATH_SORT : asSorted;
  const inventory = useInfiniteQuery({ ...contentsPagesQuery(resource.id, relativePath, contentsOrder(sort)), enabled: !live });
  // The pages are kept until an inventory put in use rereads them, so the inventory they were
  // listed through is remembered for the next page that reads which one is in use.
  useReadThrough(resource.id, inventory.data?.pages[0]?.listing.inventory_id ?? undefined);
  const contents = live ?? inventory;
  const pages = contents.data?.pages ?? [];
  const pending = contents.isPending;
  // An inventory that lists nothing at the path answers so, and the level is then empty, not failed.
  const error = !live && listsNothingHere(contents.error) ? null : contents.error;
  const hasNextPage = contents.hasNextPage;
  // A cursor continues one version of the inventory, and a refresh of a folder or prefix written
  // into it since refuses the next page (INVALID_CURSOR). The pages shown are then read again from
  // the start of the level, once, and the next page is asked for by the cursor that read gives.
  const fetchNextPage = async () => {
    const next = await contents.fetchNextPage();
    if (live || !(next.error instanceof APIFailure) || next.error.code !== "INVALID_CURSOR") return;
    const reread = await inventory.refetch();
    if (!reread.isError) await inventory.fetchNextPage();
  };
  // A raw key's Base64 can spell an ordinary name, so the two are kept apart: this one identity
  // shows each entry once and is its row's key.
  const identity = (child: Child) => child.key_base64 === undefined ? `path:${child.path}` : `raw:${child.key_base64}`;
  // Each live page reads the level anew, so an entry that moved in the sort between two reads can
  // come again on a later page: it is shown once, where it came first.
  const seen = new Set<string>();
  const listedItems = pages.flatMap((page) => page.items).filter((child) => {
    const key = identity(child);
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
  const listing = joinedListing(pages);
  const bound = lowerBounds(listing);

  // Inside draws each folder's share of the whole size here, which the path's usage read gives.
  const usage = useQuery({ ...pageQuery(resource.id, relativePath), enabled: inside && !live });
  const measured = usage.data?.subtree ? usage.data : undefined;
  const whole = measured ? bytesOf(measured.subtree, sizeBasis) : null;
  // One scale for the page: the largest row loaded or the largest folder the usage read names, so
  // folders and files compare, and loading more rows by size never rescales the bars.
  const size = (measure: { allocated_bytes?: number | null; size_bytes?: number | null }) => bytesOf(measure, sizeBasis) ?? 0;
  const largest = Math.max(0, ...(measured?.children ?? []).map((child) => size(child.subtree)), ...listedItems.map((child) => rowBytes(sizeBasis, child) ?? 0));
  const share = inside ? { max: live ? null : largest || null, name: relativePath ? `${finalComponent(relativePath)}/` : storageName(resource), total: live ? null : whole } : undefined;

  const listingID = !live && listing?.source === "inventory" && listing.coverage === "truncated"
    ? listing.inventory_id
    : null;
  const ancestorScope = useAncestorScope(resource.id, listingID, relativePath);
  const ancestorOverview = useQuery({ ...usageQuery(resource.id, relativePath), enabled: ancestorScope !== null });
  const ancestorTotal = ancestorOverview.isSuccess && ancestorOverview.data.inventory_id === listingID
    ? ancestorOverview.data.subtree
    : undefined;
  const outsideScope = live ? null : outsideInventoryScope(error, resource.id);

  // A Bucket's listing at known list prices prices its rows, and names the prices on every page.
  // Inside's Cost is a column the person may switch off; a listing with no price line has none to offer.
  const hasPrices = pages.some((page) => (page.pricing ?? null) !== null);
  const priced: Priced | undefined = hasPrices && (!inside || display.cost) ? { truncated: bound } : undefined;
  // Inside's optional columns, kept per browser like every path list's; Name and Size always show.
  const insideColumns: ListColumn[] = ["descriptions", "files", ...(hasPrices ? ["cost" as const] : []), "listedModified", ...(sizeBasis === "allocated" ? ["apparentSize" as const] : [])];
  const cols: ShownColumns = inside ? { about: display.descriptions, files: display.files, when: display.listedModified } : ALL_COLUMNS;
  // A pinned row is the one row for its place, so a listed or registered entry there is not repeated.
  const shownPinned = ancestorScope ? [] : pinned;
  const pinnedPaths = new Set(shownPinned.map((volume) => volume.path));
  const unpinned = (path: string) => !pinnedPaths.has(path);
  const items = listedItems.filter((child) => child.key_base64 !== undefined || unpinned(child.path));
  const recordRows = (ancestorScope ? [] : recordLayer ?? []).filter((row) => unpinned("folder" in row ? row.folder.path : row.child.path));
  const inspector = useRowInspector([...items, ...recordRows.flatMap((row) => "child" in row ? [row.child] : [])].filter((child) => child.key_base64 === undefined), (child) => child.path);
  const measurementTrigger = useRef<HTMLButtonElement | null>(null);
  const listedInventory = pages[0]?.listing.inventory_id ?? null;
  // The rows and the usage are two reads: just after another inventory is put in use they can be of two, and the count is then not of these sizes.
  const unsized = inside && !live && measured?.inventory_id === listedInventory ? unsizedNote(sizeBasis, measured?.subtree) : undefined;
  const measurements = [...registered, ...items].filter((child) => child.registered && child.key_base64 === undefined);
  /** newerMeasurement links to a registered path measured after a listing current through listedThrough: the row itself first, when given, and otherwise one under path. */
  function newerMeasurement(path: string, listedThrough: string, row?: Child) {
    const own = row?.registered && measuredAfter(row, listedThrough, listedInventory);
    const newer = own ? row : newerInside(measurements, path, listedThrough, listedInventory);
    if (!newer) return null;

    return <Button className="header-link" variant="link" onClick={(event) => {
      measurementTrigger.current = event.currentTarget;
      inspector.open(newer, event);
    }}>{own ? "Newer refresh of this path" : newerInsideNote(newer.path)}</Button>;
  }

  // The column says what its amounts are, as the Overview's note does: an estimate at list prices.
  const rates = pages.find((page) => page.pricing)?.pricing;
  const pricingNote = rates ? `${costWords.estimate}${utcDate(rates.rates_as_of) ?? rates.rates_as_of}${costWords.estimateEnd} ${costWords.exclusions}` : undefined;
  // Where the level is listed by name in place of its size order, an order by size is asked for by name in the address.
  const headingSort = { onSelect: (next: Sort | undefined) => sortTo(here({ ...state, sort: filesSortParam(next, !live && !byName && !fallback) })), selected: sort };
  const contentsHeader = (field: "path" | "size" | "modified", label: string) => <TableHead className={field === "path" ? undefined : `wide-only contents-${field} text-right`} scope="col" aria-sort={ariaSort(sort, field)}><SortHeading field={field} label={label} sort={headingSort} /></TableHead>;

  const header = <TableHeader><TableRow>
    <TableHead className="contents-icon" scope="col" />
    {contentsHeader("path", "Name")}
    {cols.about && <TableHead className="wide-only contents-about" scope="col"><span className="contents-about-label">Description</span></TableHead>}
    {inside && <TableHead className="wide-only contents-share" scope="col"><span className="visually-hidden">Share of the size here</span></TableHead>}
    {contentsHeader("size", sizeHeading(sizeBasis))}
    {apparent && <TableHead className="wide-only contents-size text-right" scope="col">{APPARENT_SIZE}</TableHead>}
    {cols.files && <TableHead className="wide-only contents-items text-right" scope="col">Files</TableHead>}
    {priced && <TableHead className="wide-only contents-cost text-right" scope="col"><span title={pricingNote && inside ? `Per month. ${pricingNote}` : pricingNote}>{inside ? "Cost" : "Cost / month"}{inside && <span className="visually-hidden"> per month</span>}</span></TableHead>}
    {cols.when && contentsHeader("modified", "Modified")}
    <TableHead className="contents-actions" scope="col"><span className="visually-hidden">Details</span></TableHead>
  </TableRow></TableHeader>;
  const pinnedRows = shownPinned.map((volume) => <VolumeContentsRow apparent={apparent} canRead={volumes.canRead} cols={cols} key={`boundary:${volume.key}`} priced={priced} share={inside} volume={volume} />);

  if (pending && inside) return <ContentsSkeleton />;
  if (pending) return <><ScopeStrip source={undefined} what={undefined} where={where} /><div className="browse-source"><p /><div className="contents-source-end">{controls}</div></div><LoadingRegion label="Loading files">Loading files…</LoadingRegion></>;
  if (!live && error instanceof APIFailure && error.code === "INVENTORY_REQUIRED") return noInventory;
  if (outsideScope) return <>{!inside && <ScopeStrip source={null} what={null} where={where} />}<div className="contents-source-end">{controls}</div><OutsideInventory kind={kind} resource={resource} scope={outsideScope} /></>;
  if (error && pages.length === 0) {
    // The pinned rows come from the Filesystem list, so a listing that fails leaves them shown.
    return <>
      {!inside && <ScopeStrip source={null} what={null} where={where} />}
      <div className="browse-source"><p>The listing could not be read.</p><div className="contents-source-end">{controls}</div></div>
      <ListingRefused byName={here({ ...state, sort: filesSortParam(PATH_SORT, !live) })} error={error} kind={kind} relativePath={relativePath} storageID={resource.id} />
      {pinned.length > 0 && <div className="contents-region"><Table aria-label="Files" className="contents-table" data-testid="files-table">{header}<TableBody>{pinnedRows}</TableBody></Table></div>}
    </>;
  }

  const first = pages[0];
  const entries = listedItems.length;
  const warnings = new Map<string, EntryPage["warnings"][number]>();
  for (const warning of pages.flatMap((page) => page.warnings)) {
    const current = warnings.get(warning.code);
    // Each page counts its own entries, but unread_entries, which every page counts alike.
    if (!current) warnings.set(warning.code, warning);
    else warnings.set(warning.code, { ...warning, count: warning.code === "unread_entries" ? Math.max(current.count, warning.count) : current.count + warning.count });
  }
  const readNote = first?.listing.source === "inventory" ? "Reads the inventory in use; nothing is refreshed or saved." : storageReadNote(kind);
  // A live page counts the level as its own read found it, so the latest page's total is the one.
  const total = pages.at(-1)?.total;
  const count = loadedCount(entries, total, hasNextPage);
  const shown = typeof total === "number" ? entriesCount(total) : hasNextPage ? `${entries.toLocaleString()}+ entries` : entriesCount(entries);
  // Where the record could not be read, the strip says what the listing found and no registered count.
  const what = recordLayer === null ? shown : recordLayer && listedWhat(shown, recordLayer);
  const source = first && (first.listing.source === "live" ? `read live, ${relativeTime(first.listing.observed_at)}` : `inventory of ${utcTime(first.listing.observed_at) ?? first.listing.observed_at}`);
  const sourceTitle = first && `${readNote} Listed ${utcTime(first.listing.observed_at) ?? first.listing.observed_at}.`;
  // Until the last page is loaded, a registered path may simply not be loaded yet.
  const listed = new Set(items.map((child) => child.path));
  const recordOnly = hasNextPage ? [] : recordRows.filter((row) => !listed.has("folder" in row ? row.folder.path : row.child.path));
  // A name that is not valid text cannot be addressed, so it has no record to open.
  const inspectable = (child: Child) => child.key_base64 === undefined;
  const opened = inspector.row;

  const unread = listing?.unread_entries_only ?? warnings.get("unread_entries")?.count ?? 0;
  warnings.delete("unread_entries");
  const unreadPart = unread > 0 ? unreadNote(unread) : undefined;
  const diskNote = otherDiskNote(pages[0]?.listing.nested_mount_count ?? 0);
  // How many registered paths each unregistered folder here leads to, from the record's level. A
  // registered folder's own page counts the paths under it: no row asks for a count of its own.
  const below = new Map((recordLayer ?? []).flatMap((row) => "folder" in row ? [[row.folder.path, row.folder.count] as const] : []));

  const contentsRow = (child: Child) => <ContentsRow
    apparent={apparent}
    cols={cols}
    bound={bound}
    canRegister={canRegister}
    child={child}
    detailsRef={inspector.detailsRef(child)}
    key={identity(child)}
    kind={kind}
    listedInventory={listedInventory}
    newer={!ancestorScope && !live && first?.listing.source === "inventory" && (child.listing_stats || child.registered) && inspectable(child)
      ? newerMeasurement(child.path, first.listing.current_through, child)
      : undefined}
    onOpen={inspectable(child) ? (event) => {
      measurementTrigger.current = null;
      inspector.open(child, event);
    } : undefined}
    priced={priced}
    register={register}
    resource={resource}
    selected={inspector.isSelected(child)}
    below={below.get(child.path)}
    share={share}
    sizeBasis={sizeBasis}
    state={state}
    volumes={volumes}
  />;
  const recordOnlyRow = (row: (typeof recordOnly)[number]) => "folder" in row
    ? <RecordOnlyFolder apparent={apparent} cols={cols} folder={row.folder} key={`record:${row.folder.path}`} kind={kind} priced={priced} resource={resource} share={Boolean(share)} state={state} volumes={volumes} />
    : <ContentsRow apparent={apparent} bound={bound} canRegister={canRegister} child={row.child} cols={cols} detailsRef={inspector.detailsRef(row.child)} key={`record:${row.child.path}`} kind={kind} onOpen={inspectable(row.child) ? (event) => { measurementTrigger.current = null; inspector.open(row.child, event); } : undefined} priced={priced} recordOnly register={register} resource={resource} selected={inspector.isSelected(row.child)} share={share} sizeBasis={sizeBasis} state={state} volumes={volumes} />;

  return <>
    {!inside && <ScopeStrip source={source} sourceTitle={sourceTitle} what={ancestorScope ? null : what} where={where} />}
    {[...warnings.values()].map((warning) => <Notice key={warning.code} kind="warning">{warningText(warning)}</Notice>)}
    {ancestorScope
      ? <p className="meta">Inventory covers {scopeAddress(kind, resource, ancestorScope)}</p>
      : bound && <Notice kind="warning">The listing is not complete.</Notice>}
    {ancestorScope && ancestorTotal && <p className="meta">Storage total: {filesLabel(ancestorTotal.file_count, true)} · {sizeBasis === "allocated" ? onDiskText(sizeLabel(ancestorTotal.allocated_bytes, true)) : sizeLabel(ancestorTotal.size_bytes, true)}</p>}
    <div className="browse-source"><p>{lead}{unreadPart && <span className="contents-unread" tabIndex={0} title={unreadPart.title}>{unreadPart.text}</span>}</p><div className="contents-source-end">{controls}{inside
      ? entries > 0 && <span className="contents-columns"><ListColumnsMenu columns={insideColumns} display={display} onChange={setDisplay} size="sm" /></span>
      : entries > 0 && sizeBasis === "allocated" && <span className="contents-columns"><ListColumnsMenu columns={["apparentSize"]} display={display} onChange={setDisplay} /></span>}</div></div>
    {diskNote && <p className="meta">{diskNote}</p>}
    {unsized && unsized !== headerNote && <p className="meta">{unsized}</p>}
    {live && <p className="meta"><span>To see folder totals here, use a saved listing.</span>{" "}This listing saves nothing.</p>}
    {!ancestorScope && !live && first?.listing.source === "inventory" && newerMeasurement(relativePath, first.listing.current_through)}
    {pinnedRows.length === 0 && items.length === 0 && recordOnly.length === 0 ? <div className="panel empty-region"><h2>{listing?.coverage === "truncated" ? "No files listed" : "No files at this level"}</h2></div> : <div className="contents-region"><Table aria-label="Files" className="contents-table" data-inside={inside || undefined} data-no-about={!cols.about || undefined} data-testid="files-table">{header}<TableBody>
      {pinnedRows}
      {items.map(contentsRow)}
      {recordOnly.map(recordOnlyRow)}
    </TableBody></Table>
      {opened && <PathInspector
        {...inspector.sheet}
        finalFocus={measurementTrigger.current ? measurementTrigger : inspector.sheet.finalFocus}
        locationHref={resourceHref(kind, linkAddress(resource, opened.path), opened.path, state)}
        path={opened.path}
        listingFacts={<ListedFacts bound={bound} child={opened} sizeBasis={sizeBasis} />}
        row={opened}
        filesystems={resource.filesystems}
      storage={pathStorage(kind, resource)}
        unregistered={{
          onRegister: canRegister ? () => register.mutate(opened.path) : undefined,
          registering: register.isPending,
        }}
      />}
      {hasNextPage && <div className="contents-pagination">{contents.isFetchNextPageError && !contents.isFetching && <Notice kind="error">Loading more failed: {contents.error?.message}</Notice>}<Button disabled={contents.isFetching} onClick={() => void fetchNextPage()} variant="outline">{contents.isFetching ? "Loading…" : live ? "List next page live" : "Load more"}</Button><span className="meta">{count}</span></div>}
    </div>}
  </>;
}

/**
 * liveListingOf is this page load's mark on a history entry that shows a live listing. The mark is
 * the entry's state, not its address: a live listing has no address of its own, so a bookmark or
 * a link opens the inventory. Back and Forward step between the inventory and the live listing of
 * one folder; a reload, which starts a new page load, opens the inventory again.
 */
const liveListingOf = Date.now();

declare module "@tanstack/history" {
  interface HistoryState {
    /** The page load that opened a live listing in this entry (liveListingOf). */
    liveListing?: number;
  }
}

/**
 * FilesView opens the inventory or registered paths. Storage is read live only from the press
 * that opens a live listing, its sort headers and pages, and Back or Forward to it.
 */
export function FilesView(props: LocationProps & {
  base?: string;
  hasRun: boolean;
  search: RecordSearch;
  inventoryView?(controls: ReactNode, noInventory: ReactNode): ReactNode;
  /** What the page's header already says its size leaves out (unsizedNote): Inside says it only of another count. */
  headerNote?: string;
  /** inside lists the level as Inside does (ContentsList). */
  inside?: boolean;
  /** lead is one line over the inventory's list, beside its choice of columns. */
  lead?: ReactNode;
  /** Where the view looks, which its scope strip names; the location by default. */
  where?: ScopeWhere;
}) {
  return <FilesFolderView key={JSON.stringify([props.resource.id, props.relativePath, props.search.sort, Boolean(props.inventoryView)])} {...props} />;
}

function FilesFolderView({ base, hasRun, headerNote, inside = false, inventoryView, kind, lead, relativePath, resource, search, where = locationWhere(kind, resource, relativePath) }: Parameters<typeof FilesView>[0]) {
  const canWrite = useCanWrite();
  const canEdit = useCanEdit();
  const canList = listsFromHere(kind, resource);
  const canLive = canList && canWrite && resource.live_listing === true && resource.liveSupported !== false;
  const state = filesState(search);
  const listed = useMemo(() => parseSort(search.sort), [search.sort]);
  // The record's level sorts by its built-in fields alone.
  const recordSort = listed && sortOn(listed.field) === "builtin" ? listed : undefined;
  const router = useRouter();
  const href = useRouterState({ select: (current) => current.location.href });
  const listingLive = useRouterState({ select: (current) => current.location.state.liveListing === liveListingOf }) && canLive;
  const sized = hasRun && !listingLive;
  const sort = filesSort(listed, sized);
  const read = useInfiniteQuery({ ...contentsPagesQuery(resource.id, relativePath, contentsOrder(sort), "live"), enabled: listingLive });

  // This view keeps observing the live read after it closes, so the read is dropped then by hand:
  // each press, and Back or Forward to it, reads storage again.
  const queryClient = useQueryClient();
  useEffect(() => {
    if (!listingLive) return;

    return () => queryClient.removeQueries({ queryKey: contentsPagesQuery(resource.id, relativePath, contentsOrder(sort), "live").queryKey, exact: true });
  }, [listingLive, relativePath, queryClient, resource.id, sort]);

  const live = listingLive ? read : undefined;
  const openLive = (open: boolean, to = href) => void router.navigate({ href: to, state: open ? { liveListing: liveListingOf } : {} });
  // Overview has no registered level of its own; a live listing opened from it compares with one.
  const collection = useQuery({ ...registeredLayerQuery(resource.id, relativePath), enabled: !inventoryView || listingLive });
  const register = useRegistration(resource);
  const starts = kind === "filesystem" ? filesystemStarts(resource.filesystems, resource.id) : [];
  const pinned = pinnedVolumes(starts, relativePath, resource.filesystems);
  const volumes = volumesOf(kind === "filesystem" && !live ? resource.filesystems : undefined, resource.id, true, true);
  const here = (next: RecordSearch) => base ? recordHref(next, base) : resourceHref(kind, linkAddress(resource, relativePath), relativePath, next);
  const note = storageReadNote(kind);

  const controls = live
    ? <><Button onClick={() => openLive(false)} size="sm" variant="outline">{hasRun ? "Back to inventory" : "Back to registered paths"}</Button>
      {read.isError && !read.isFetchNextPageError && <Button onClick={() => void read.refetch()} size="sm" variant="outline">Try again</Button>}</>
    : canLive && <Hint title={note}><Button onClick={() => openLive(true)} size="sm" title={note} variant="outline">List this folder live</Button></Hint>;
  const inventoryHref = inventoriesHref(storageRef(resource));
  const recordLine = <><p><span>No inventory in use.</span>{" "}Showing registered paths and connecting folders{resource.machine && ` · this Filesystem is on ${resource.machine}, so it cannot be listed from here`}{!canList && kind === "bucket" && ` · this ${storageNoun(kind, resource)} is read by the client that runs a command, so it cannot be listed from here`}</p>
    <div className="contents-source-end">{canList && canWrite && <LocationLink href={inventoryHref}>Take inventory</LocationLink>}{canWrite && <Link to={inventoryHref} hash="inventory-import-title">Import inventory</Link>}{controls}</div></>;
  // Without a listing, the level is the record's: its rows, and those of them registered here.
  const layer = collection.data && browseLayer(kind, relativePath, collection.data.items, startsBelow(starts, relativePath));
  const recordStrip = !inside && <ScopeStrip source="from the record only" what={collection.error ? null : layer && listedWhat(entriesCount(layer.length), layer)} where={where} />;
  const noInventory = collection.isPending ? <>{recordStrip}<LoadingRegion label="Loading registered paths">Loading paths…</LoadingRegion></>
    : collection.error ? <>{recordStrip}<div className="browse-source">{recordLine}</div><AppError error={collection.error} /></>
    : collection.data.items.length === 0 && startsBelow(starts, relativePath).length === 0
    ? <>{recordStrip}<div className="browse-source">{recordLine}</div><NothingRegisteredInside /></>
    : <>{recordStrip}{collection.data.partial && <Notice kind="info">More than {REGISTERED_LAYER_LIMIT.toLocaleString()} registered paths lie under this folder, so the folders here are not all of them. Registered paths lists every one.</Notice>}<FilesList here={here} kind={kind} items={collection.data.items} lead={recordLine} pinned={pinned} relativePath={relativePath} resource={resource} sort={recordSort} starts={startsBelow(starts, relativePath)} state={state} volumes={volumes} /></>;

  if (inventoryView && !live) return inventoryView(controls, <FilesView base={base} hasRun={false} kind={kind} relativePath={relativePath} resource={resource} search={search} where={where} />);

  return <section aria-label="Files">
    {ownError(register.error) && <Notice kind="error">Registration failed: {register.error!.message}</Notice>}
    {register.data && <Notice kind="success">{printablePath(registrationOf(register.data)?.path || "Root")} was {register.data.created ? "registered" : "already registered"}.</Notice>}
    {hasRun || live ? <ContentsList key={live ? "live" : "inventory"} canRegister={canEdit} controls={controls} here={here} headerNote={headerNote} inside={inside} kind={kind} lead={live ? undefined : lead} live={live} noInventory={noInventory} pinned={pinned} relativePath={relativePath} registered={collection.data?.items ?? []} recordLayer={collection.error || collection.data?.partial ? null : collection.data && browseLayer(kind, relativePath, collection.data.items)} register={register} resource={resource} sort={sort} sortTo={(to) => openLive(Boolean(live), to)} state={state} volumes={volumes} where={where} />
      : noInventory}
  </section>;
}
