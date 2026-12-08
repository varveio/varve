import { LocationLink } from "../components/LocationLink";
import { vocabulary } from "../api/vocabulary.gen";
import { Bookmark, PanelRight, RefreshCw } from "lucide-react";
import { Button } from "../components/ui/button";
import { Badge } from "../components/ui/badge";
import { LoadingRegion, Notice } from "../components/ui/region";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../components/ui/table";
import { type MouseEvent, type ReactNode, type Ref, useEffect, useRef, useState } from "react";
import { type InfiniteData, type UseInfiniteQueryResult, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useRouter, useRouterState } from "@tanstack/react-router";
import type { BucketProvider, Filesystem } from "../storage/machines";
import { inventoryKeys, inventoryQuery } from "../api/v1/inventories";
import { usageQuery } from "../api/v1/usage";
import { registerPath, listedAnew, refreshPath, registrationOf } from "../api/v1/paths";
import type { EntryPage } from "../api/v1/contents";
import { APIFailure } from "../api/v1/request";
import { AppError } from "../app/App";
import { tagField, valuesTerm } from "../record/query";
import { absolutePath, ADD_STORAGE_HREF, browseState, contentsSort, inventoriesHref, machineAddressPath, machineHref, pathComponents, recordHref, recordSort, resourceHref, type ContentsSort, type MountedAt, type RecordSearch } from "../navigation";
import { DescriptionField } from "../paths/DescriptionField";
import type { LocationSegment, LocationSegmentPart } from "../paths/LocationBreadcrumb";
import { APPARENT_SIZE, apparentSizeFact, formatBytes, lengthLabel, ON_DISK, sizeFacts, sizeHeading } from "../paths/metrics";
import { kindLabels } from "../paths/kindLabels";
import { linkAddress, resolveMachinePath, rowAddress } from "../storage/addresses";
import { locatorComponents } from "../storage/placement";
import { FilesystemsBelowLine, FolderTagsNotApplied } from "../storage/NestedFilesystems";
import { type FilesystemStart, filesystemStarts, type PinnedVolume, pinnedVolumes, useVolumeRoot, VolumesInside, volumesOf, type Volumes, type VolumeSize } from "../storage/volumes";
import { locatorPath, storageLabel, storageName, storageRef } from "../storage/storageLabels";
import { CloudAccountName } from "../storage/CloudAccountName";
import { invalidateAfterUse, POLL_INTERVAL, useReadThrough } from "../inventories/InventoryPanel";
import { isActive, listsFromHere, refreshPlan, type RefreshSource } from "../inventories/model";
import { refreshedExclusions } from "../paths/coverage";
import { HeaderLine, ReadGaps, type AttachedRun, type ListingToggle, type UsageFigures, type RefreshPress } from "../paths/Observation";
import { MeaningLine } from "../paths/MeaningLine";
import { HeaderFacts } from "../attributes/AttributeValue";
import { OutsideInventory, outsideInventoryScope, scopeAddress, useAncestorScope } from "../inventories/scope";
import { useOverviewFigures } from "../overview/StorageOverview";
import { bounded, costFact, filesLabel, sizeLabel, UsdText } from "../overview/cost";
import { PathInspector } from "../paths/PathInspector";
import { exactTime, RelativeTime, relativeTime } from "../paths/RelativeTime";
import { TagsField } from "../paths/TagsField";
import { applyPathWrite, invalidatePathReads } from "../paths/pathMetadataCache";
import { ListColumnsMenu, useListDisplay } from "../components/ListDisplay";
import { CopySelector, PathText, SizeText } from "../components/PathRowParts";
import { TagChipRow, TagOverflow } from "../components/TagChip";
import { type Boundary, BoundaryNote, FolderRow, listColumnChoices, otherDiskNote, type VolumeFacts, ROW_CONTROLS, PathListHeader, PathListRow, pathListStyle, promotedTags, rowColumns, SortHeader, tagCountLabel, useCompactList, useRowInspector } from "../components/PathList";
import { rowTags, sortRows, type RecordListSort } from "../record/model";
import { type Child, type ContentsOrder, type ContentsPage, contentsPagesQuery, pathRecordQuery, type PathRow, registeredLayerQuery } from "./legacyRows";

/**
 * StorageResource is one configured storage. A Filesystem's slug is null when it has none, and
 * its machine and locator then name it; its machine is set to that machine's name when it lives
 * on another, mountedAt says where it is on its own machine, and filesystems are the loaded
 * Filesystems a machine address is checked against. An Azure container names its storage account.
 * live_listing is false where Varve may not list the storage live.
 * byID marks a page reached by the storage's ID, whose links keep that ID.
 */
export type StorageResource = { aws_profile?: string | null; byID?: boolean; cloud_account_id?: string | null; filesystems?: Filesystem[]; id: string; inventory_retention?: string; live_listing?: boolean; liveSupported?: boolean; inventory_id?: string | null; locator?: string; machine?: string | null; mountedAt?: MountedAt; provider?: BucketProvider; slug: string | null; storage_account?: string | null };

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
function refreshNote(kind: "filesystem" | "bucket", reads: RefreshSource, relativePath: string, resource: Pick<StorageResource, "machine" | "provider">) {
  const storage = storageNoun(kind, resource);
  if (relativePath === "") return `${rootRefreshNote(kind, resource)} It never runs on page load.`;
  if (reads === "live") return `Reads storage live at ${relativePath} and refreshes the observation of that path and the registered paths under it. It never runs on page load.`;

  return `Reads the inventory in use, not the ${storage}, for this path and the registered paths under it. ${readAgainNote(kind, resource)}`;
}

/** rootRefreshNote is the words beside a root's Refresh button: it lists the whole storage again. */
function rootRefreshNote(kind: "filesystem" | "bucket", resource: Pick<StorageResource, "provider">) {
  const again = `Lists the whole ${storageNoun(kind, resource)} again.`;

  return kind === "bucket" ? `${again} Provider requests may be charged.` : again;
}

/** readAgainNote says how the storage itself is read again: listed from its inventories, or a newer listing imported. */
function readAgainNote(kind: "filesystem" | "bucket", { machine, provider }: Pick<StorageResource, "machine" | "provider">) {
  if (kind === "filesystem" && machine) return `This Filesystem is on ${machine}, so it cannot be read from here. A newer inventory made there can be imported.`;

  return `To read the ${storageNoun(kind, { provider })} again, list it again from its inventories.`;
}

/** storageNoun is what the page calls a storage as a whole: a disk, a bucket or a container. */
function storageNoun(kind: "filesystem" | "bucket", { provider }: Pick<StorageResource, "provider">) {
  if (kind === "filesystem") return "disk";

  return provider === "azblob" ? "container" : "bucket";
}

function finalComponent(path: string) {
  const trimmed = path.endsWith("/") ? path.slice(0, -1) : path;
  return trimmed.split("/").at(-1) || "/";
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
 * measuredAfter says that child's own measurement is later than a listing read at observedAt, of
 * the inventory listed when one was: a measurement in that inventory, which a refresh wrote into
 * it, is one of its figures however late it was taken.
 */
function measuredAfter(child: Child, observedAt: string, listed: string | null) {
  if (!child.observed_at) return false;
  if (listed !== null && child.observation_inventory_id === listed) return false;

  const measured = Date.parse(child.observed_at);
  const readTime = Date.parse(observedAt);
  // The v1 UTC timestamps have nine fractional digits. Date only compares three.
  return measured > readTime || (measured === readTime
    && child.observed_at.length === observedAt.length && child.observed_at > observedAt);
}

/**
 * ContentsFact is one listed cell’s value and source, with labelled measurements for size cells.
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

function contentsSize(child: Child, lowerBounds: boolean): ContentsFact | null {
  if (child.listing_exact) return { source: "From listing", text: formatBytes(child.listing_exact.bytes) };
  if (typeof child.listing_stats?.bytes === "number") return { source: "From the inventory", text: sizeLabel(child.listing_stats.bytes, subtreeBound(child, lowerBounds)) };
  return null;
}

/** contentsSizeCell shows the listing’s allocated bytes for Filesystems and size for Buckets. */
function contentsSizeCell(child: Child, kind: "filesystem" | "bucket", lowerBounds: boolean): ContentsFact | null {
  const measured = child.listing_exact ?? child.listing_stats;
  if (!measured) return null;

  const bound = subtreeBound(child, lowerBounds);
  const size = sizeLabel(measured.bytes, bound);
  const onDisk = sizeLabel(measured.allocated_bytes ?? null, bound);
  const source = child.listing_exact ? "From listing" : "From the inventory";
  return { source, text: kind === "filesystem" ? onDisk : size, detail: sizeFacts(kind, size, onDisk) };
}

function contentsItems(child: Child, lowerBounds: boolean): ContentsFact | null {
  if (child.listing_stats?.count == null) return null;

  return { source: "From the inventory", text: `${subtreeBound(child, lowerBounds) ? "≥" : ""}${child.listing_stats.count.toLocaleString()}` };
}

function contentsModified(child: Child): ContentsFact | null {
  const modified = child.listing_exact ? child.listing_exact.modified_at : child.listing_stats?.modified_at;
  if (!modified) return null;

  const source = child.listing_exact ? "From listing" : "From the inventory";
  return { source: `${source} · ${exactTime(modified) ?? modified}`, text: relativeTime(modified) };
}

/** ContentsValue renders a listing fact or a dash for an unknown value. */
function ContentsValue({ fact, size = false, suffix = "" }: { fact: ContentsFact | null; size?: boolean; suffix?: string }) {
  if (!fact) return <span className="secondary">—</span>;

  const value = size ? <SizeText value={fact.text} /> : fact.text;
  return <span title={fact.detail ? `${fact.source} · ${fact.detail}` : fact.source}>{value}{suffix}</span>;
}

/** ListingRefused explains a file or object identified by the listing or the last refresh. */
function ListingRefused({ error, kind, relativePath, storageID }: { error: Error; kind: "filesystem" | "bucket"; relativePath: string; storageID: string }) {
  const refused = error instanceof APIFailure && error.code === "INVALID_PATH";
  const reason = refused ? error.body.details.reason : undefined;
  const record = useQuery({ ...pathRecordQuery(storageID, relativePath), enabled: refused && reason === undefined });
  const noun = kind === "bucket" ? "an object" : "a file";
  if (reason === "not_a_folder") return <p className="secondary p-3">This is {noun}, so it has no contents to list.</p>;

  const found = record.data?.kind;
  if (!refused || reason !== undefined || (found !== "file" && found !== "object")) return <AppError error={error} />;

  return <p className="secondary p-3">The last refresh found {noun} here, so it has no contents to list.</p>;
}

/** UNREAD_ISSUES are the row issues that say the listing could not read the entry itself. */
const UNREAD_ISSUES = new Set<Child["issue"]>(["entry_error", "io_error", "permission_denied"]);

/** Unreadable is the one quiet word a row the listing could not read shows in place of its figures. */
function Unreadable() {
  return <span className="secondary" title="The listing could not read this entry, so it has no figures">unreadable</span>;
}

/** contentsOrder maps a Storage contents URL sort to the listing's order; name ascending is its default. */
function contentsOrder(sort: ContentsSort, kind: "filesystem" | "bucket"): ContentsOrder {
  const field = sort.replace(/-desc$/, "");
  const direction = sort.endsWith("-desc") ? "desc" : "asc";
  if (field === "path") return direction === "asc" ? {} : { direction, sort: "name" };
  return { direction, sort: field === "size" ? (kind === "filesystem" ? "allocated_bytes" : "size_bytes") : "last_modified_at" };
}

/** listingSourceLine names where a contents listing came from and how old it is. */
function listingSourceLine(listing: EntryPage["listing"] | undefined) {
  if (!listing) return null;

  const date = new Date(listing.observed_at);
  if (Number.isNaN(date.valueOf())) return `${listing.source === "live" ? "Listed live at" : "Inventory as of"} ${listing.observed_at}`;

  const clock = date.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit", timeZone: "UTC" });
  if (listing.source === "live") return `Listed live at ${clock} UTC · one level`;
  const day = date.toLocaleDateString("en-GB", { day: "numeric", month: "short", year: "numeric", timeZone: "UTC" });
  return `Inventory as of ${day}, ${clock} UTC · ${relativeTime(listing.observed_at)}`;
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
  /** Content shown directly under the title row. */
  below?: ReactNode;
  capabilities?: string[];
  kind: "filesystem" | "bucket";
  relativePath: string;
  resource: StorageResource;
  /** The storage's attached Swath run, when it has one. */
  run?: AttachedRun;
  /** At a root whose inventory is read, the words naming it open its details. */
  listing?: ListingToggle;
  /** stableHref is the same place by its storage's ID, which the title's copy button and Details give where the page is addressed otherwise. */
  stableHref?: string;
  /** At a root whose inventories are read, its inventories page. */
  inventoriesHref?: string;
  /** While Overview is the view, the page's search: the header line then says the Overview's own figures. */
  overview?: RecordSearch;
};

/** locationName is a location's visible title: its final component, or the storage's name at the root. */
function locationName(relativePath: string, storage: string) {
  if (!relativePath) return storage;

  const name = finalComponent(relativePath);
  return relativePath.endsWith("/") && name !== "/" ? `${name}/` : name;
}

/**
 * LocationDetails is the addressed path's header, on the canvas without a panel. A
 * registered path shows its name, kind and actions (Refresh, Details), then its description,
 * one facts row and its tags, each edited in place; Details opens the inspector with its
 * attributes and exact evidence. An unregistered path says so and offers Register. The
 * breadcrumb carries the parents, so the title is the final component; its accessible name
 * stays the whole path.
 */
export function LocationDetails(props: LocationProps) {
  return <LocationDetailsForPath key={JSON.stringify([props.resource.id, props.relativePath])} {...props} />;
}

// Each address owns its draft, pending callbacks and focus targets for its whole lifetime.
function LocationDetailsForPath(props: LocationProps) {
  const { kind, relativePath, resource } = props;
  const current = useQuery(pathRecordQuery(resource.id, relativePath));
  const registered = !current.isPending && !current.error && Boolean(current.data?.registered);
  const storageKind = kind === "bucket" ? "Bucket" : "Filesystem";
  // The Overview's figures follow its own read, whether or not this path's read succeeds.
  const figures = useOverviewFigures(resource.id, relativePath, props.overview);

  return <section aria-label={registered ? "About this path" : `Current ${storageKind} path`} className="location-header">
    {/* What the caller puts under the title row, the inventory and the stable link do not depend on this path's own read. */}
    {!current.isSuccess && (props.below || props.listing || props.inventoriesHref || props.stableHref || figures) && <>
      <div className="location-title-row"><LocationName {...props} /></div>
      {props.below}
      {figures
        ? <HeaderLine end={props.inventoriesHref && <LocationLink href={props.inventoriesHref}>All inventories</LocationLink>} listing={relativePath === "" ? props.listing : undefined} overview={figures} />
        : <RootInventoryLine inventoriesHref={props.inventoriesHref} listing={props.listing} run={props.run} />}
    </>}
    {current.isPending && <LoadingRegion label="Loading path…" />}
    {current.error && <AppError error={current.error} />}
    {!current.isPending && !current.error && (current.data?.registered
      ? <RegisteredLocation {...props} current={current.data} figures={figures} />
      : <UnregisteredLocation {...props} figures={figures} />)}
  </section>;
}

/**
 * locationBadge names what the breadcrumb and sidebar icon do not: the observed kind, or at a
 * Bucket's root its provider. A Filesystem's root has none.
 */
function locationBadge(kind: "filesystem" | "bucket", resource: StorageResource, relativePath: string, current?: PathRow | null) {
  if (!relativePath) return kind === "bucket" && resource.provider ? storageLabel(kind, resource.provider) : undefined;
  return current?.kind ? kindLabels[current.kind] : undefined;
}

/**
 * LocationName is the title with, where the page has one, the copy button for its stable link,
 * at most one badge, and at a Bucket's root an Azure container's storage account and the cloud
 * account it belongs to.
 */
function LocationName({ current, kind, relativePath, resource, stableHref }: LocationProps & { current?: PathRow | null }) {
  const badge = locationBadge(kind, resource, relativePath, current);
  const cloudAccountID = kind === "bucket" && !relativePath ? resource.cloud_account_id : null;
  const storageAccount = kind === "bucket" && !relativePath ? resource.storage_account : null;

  return <div className="location-name">
    <h1 aria-label={relativePath || storageName(resource)} className="page-title">{locationName(relativePath, storageName(resource))}</h1>
    {stableHref && <CopySelector label="Copy stable link" value={new URL(stableHref, window.location.origin).href} />}
    {badge && <Badge>{badge}</Badge>}
    {storageAccount && <span className="account-name secondary text-sm" title="Storage account">{storageAccount}</span>}
    {cloudAccountID && <CloudAccountName awsProfile={resource.aws_profile ?? null} cloudAccountID={cloudAccountID} />}
  </div>;
}

/**
 * UnregisteredLocation is one line saying the path is not registered, with Register where the
 * server allows it, then, while Overview is the view, the inventory's figures for it.
 */
function UnregisteredLocation(props: LocationProps & { figures: UsageFigures | undefined }) {
  const { capabilities = [], figures, relativePath, resource } = props;
  const register = useRegistration(resource);

  return <>
    <div className="location-title-row"><LocationName {...props} /></div>
    {props.below}
    <div className="location-unregistered">
      <p className="secondary">This path is not registered</p>
      {capabilities.includes("registration.manual-set") && <Button aria-label="Register this path" disabled={register.isPending} onClick={() => register.mutate(relativePath)} variant="outline">{register.isPending ? "Registering…" : "Register"}</Button>}
    </div>
    {figures && <HeaderLine listing={relativePath === "" ? props.listing : undefined} overview={figures} />}
    {register.error && <Notice kind="error">Registration failed: {register.error.message}</Notice>}
    {register.data && <Notice kind="success">{registrationOf(register.data)?.path || "Root"} was {register.data.created ? "registered" : "already registered"}.</Notice>}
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
 * where its result's count of what it could not open leads: the location's Details (`onGaps`) or
 * another page (`gapsHref`).
 */
type RefreshTarget = Pick<LocationProps, "capabilities" | "kind" | "relativePath" | "resource" | "run"> & { current: PathRow | undefined; gapsHref?: string; onGaps?(): void };

/** useRefresh refreshes a registered path, or at the root starts a whole-storage inventory. */
export function useRefresh({ capabilities = [], current, gapsHref, kind, onGaps, relativePath, resource, run }: RefreshTarget) {
  const root = relativePath === "";
  const refreshes = capabilities.includes(kind === "filesystem" ? "filesystems.refresh" : "buckets.refresh") && (relativePath !== "" || listsFromHere(kind, resource));
  const listsHere = listsFromHere(kind, resource) && (relativePath === "" || resource.live_listing !== false);
  const plan = refreshes ? refreshPlan({ inventoryInUse: Boolean(run || resource.inventory_id), listsHere }) : undefined;
  // At the root the button lists the whole storage again, whatever the plan reads below it.
  const press: RefreshPress | undefined = plan && (root ? { lists: storageNoun(kind, resource) } : { reads: plan.reads });
  // A path never refreshed on storage with an inventory in use is the page's next step.
  const awaitsRefresh = !root && Boolean(run) && current !== undefined && !current.observed_at && current.kind === null;

  const queryClient = useQueryClient();
  const refresh = useMutation({
    mutationFn: () => refreshPath(resource.id, relativePath, !root && plan?.named ? plan.reads : undefined),
    onSuccess: async (receipt) => {
      if (listedAnew(receipt)) {
        queryClient.setQueryData(inventoryKeys.one(receipt.inventory.id), receipt.inventory);
        await queryClient.invalidateQueries({ queryKey: inventoryKeys.forStorage(resource.id) });
      } else {
        await invalidatePathReads(queryClient, resource.id);
      }
    },
  });
  const started = refresh.data && listedAnew(refresh.data) ? refresh.data.inventory : undefined;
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
    note: root && plan && <span className="meta">{rootRefreshNote(kind, resource)}</span>,
    button: plan && press && (current || root) && <Button disabled={refresh.isPending || taking} onClick={() => refresh.mutate()} title={refreshNote(kind, plan.reads, relativePath, resource)} variant={awaitsRefresh ? "default" : "outline"}><RefreshCw />{vocabulary["refresh"].term}</Button>,
    failure: refresh.error && <AppError action="Refresh failed" error={refresh.error} />,
    press,
    result: started ? <>
      {taking && <Notice kind="info">Inventory started. Inventory figures update when it is put in use.</Notice>}
      {settled && <Notice kind={inUse ? "success" : "info"}>{inUse
        ? "Refreshed from a new inventory. Contents and Overview totals now use this inventory, and eligible registered paths were refreshed from it."
        : "This inventory is not currently in use."}</Notice>}
      {inventory.error && <AppError action="Could not check inventory progress" error={inventory.error} />}
    </> : refresh.data && !listedAnew(refresh.data) && <>
      <Notice kind="success">
        {refresh.data.source === "live" ? "Refreshed live" : "Refreshed from inventory"} · <RelativeTime value={refresh.data.observed_at} />.
        {" "}Registered paths: {refresh.data.updated_count.toLocaleString()} updated, {refresh.data.unchanged_count.toLocaleString()} unchanged.
        {" "}Overview reads the inventory in use. Contents reads it by default and can read storage live when live listing is available.
      </Notice>
      <ReadGaps exclusions={refreshedExclusions(refresh.data, relativePath)} href={gapsHref} onOpen={onGaps} />
    </>,
  };
}

function RegisteredLocation(props: LocationProps & { current: PathRow; figures: UsageFigures | undefined }) {
  const { capabilities = [], current, figures, kind, relativePath, resource } = props;
  const canEditDescription = capabilities.includes("descriptions.direct");
  const canEditTags = capabilities.includes("tags.direct");
  const [inspecting, setInspecting] = useState(false);
  // A refresh result's count of what it could not open opens Details with Observation details open.
  const [exactOpen, setExactOpen] = useState(false);
  const refresh = useRefresh({ ...props, onGaps: () => { setExactOpen(true); setInspecting(true); } });
  const detailsRef = useRef<HTMLButtonElement>(null);
  const root = relativePath === "";
  const listed = root && Boolean(props.run) && current.kind === null;
  const canOverview = capabilities.includes(kind === "filesystem" ? "filesystems.usage" : "buckets.usage");
  const overviewHref = listed && canOverview ? resourceHref(kind, linkAddress(resource, ""), "", { view: "overview" }) : undefined;

  return <>
    <div className="location-title-row">
      <LocationName {...props} />
      <div className="location-actions">
        {refresh.note}
        {refresh.button}
        <Button ref={detailsRef} aria-haspopup="dialog" onClick={() => setInspecting(true)} variant="outline"><PanelRight />Details</Button>
      </div>
    </div>
    {refresh.failure}
    {props.below}
    <MeaningLine
      description={<DescriptionField canEdit={canEditDescription} clamp description={current.description} path={relativePath} storageID={resource.id} />}
      tags={<TagsField canEdit={canEditTags} effective={current.tags} entryNote={kind === "filesystem" && <FilesystemsBelowLine filesystems={resource.filesystems} path={relativePath} storageID={resource.id} />} offersAdd path={relativePath} storageID={resource.id} />}
    />
    {/* A storage's root is described by its own header; its attributes hold provenance and display settings. */}
    {!root && <HeaderFacts attributes={current.attributes} storageID={resource.id} />}
    <HeaderLine
      listing={root ? props.listing : undefined}
      // A breadcrumb that names the machine says it once; the line then does not.
      machine={resource.mountedAt ? undefined : resource.machine ?? undefined}
      overview={figures}
      overviewHref={overviewHref}
      row={current}
      refresh={refresh.press}
      run={props.run}
    />
    {refresh.result}
    {kind === "filesystem" && relativePath === "" && <FolderTagsNotApplied capabilities={capabilities} filesystems={resource.filesystems} root={current.tags ?? {}} storageID={resource.id} />}
    {!canEditTags && !canEditDescription && <p className="meta">Description and tags are read-only on this server.</p>}
    <PathInspector
      capabilities={capabilities}
      exactOpen={exactOpen}
      finalFocus={detailsRef}
      inventory={root && props.inventoriesHref ? { publishedAt: props.run?.publishedAt, href: props.inventoriesHref, retention: resource.inventory_retention ? { value: resource.inventory_retention, storageRef: resource.slug ?? resource.id } : undefined } : undefined}
      onOpenChange={(open) => { setInspecting(open); if (!open) setExactOpen(false); }}
      open={inspecting}
      placement={root ? bootPlacement(resource) : undefined}
      stableHref={props.stableHref}
      path={relativePath}
      row={current}
      filesystems={resource.filesystems}
      storage={{ id: resource.id, kind, name: storageName(resource), provider: resource.provider }}
    />
  </>;
}

/**
 * bootPlacement is where a Mac's boot Data volume is shown and where it is scanned, for its root's
 * Details: its boot volume group's root and its locator's path. Any other Filesystem has none.
 */
function bootPlacement(resource: StorageResource) {
  const group = resource.filesystems?.find((item) => item.id === resource.id)?.boot_volume_group;
  return group && resource.locator ? { machinePath: group.root, scanLocation: locatorPath(resource.locator) } : undefined;
}

/** startsBelow lists the placed paths strictly below `relativePath`, once each, for Browse showing the record alone. */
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
  return <div aria-label={`No filesystem or bucket named ${slug}`} role="group" className="panel empty-region"><h2>There's no filesystem or bucket named <code>{slug}</code></h2><Button nativeButton={false} render={<Link to="/" />}>Open the record</Button><p className="meta">It may have been renamed or removed. <LocationLink href={ADD_STORAGE_HREF}>Add storage</LocationLink> adds one.</p></div>;
}

/**
 * sortBrowseLayer orders one Browse layer as the registered-path list orders its rows. A
 * path sort interleaves folders by name; any measured sort puts folders, which have no
 * facts, after the registered paths.
 */
function sortBrowseLayer(layer: ReturnType<typeof browseLayer>, parentPrefix: string, sort: RecordListSort, resource: StorageResource) {
  const folders = layer.flatMap((row) => "folder" in row ? [row] : []);
  if (sort === "path" || sort === "path-desc") {
    const ordered = [...layer].sort((left, right) => browseName(left, parentPrefix).localeCompare(browseName(right, parentPrefix)));
    return sort === "path" ? ordered : ordered.reverse();
  }

  const children = sortRows(layer.flatMap((row) => "child" in row ? [{ ...row.child, selectorRef: rowAddress(resource, row.child.path), storageName: storageName(resource), storageRef: linkAddress(resource, row.child.path) }] : []), sort);
  return [...children.map((child) => ({ child })), ...folders];
}

/**
 * BrowseList renders one location's next level with the registered-path list's rows:
 * registered paths and navigation-only folders. A row shows only the tags set on it, and a tag
 * opens the location's registered paths filtered to it.
 */
function BrowseList({ capabilities, here, items, kind, lead, pinned, relativePath, resource, sort = "path", starts, state, volumes }: {
  capabilities: string[];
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
  sort?: RecordListSort;
  /** Paths below this folder where another Filesystem starts. */
  starts: string[];
  /** Browse's URL state, kept on every link that walks to another level. */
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
  const columns = rowColumns(display, false, promoted, kind === "filesystem");
  const linkSearch: RecordSearch = { ...state, sort: sort === "path" ? undefined : sort };
  const inspector = useRowInspector(rows.flatMap((row) => "child" in row ? [row.child] : []), (child) => child.path);
  const inspected = inspector.row;

  function navigate(search: RecordSearch) {
    void router.navigate({ href: here(search) });
  }

  return <div><div className="browse-source">{lead}<span className="contents-columns"><ListColumnsMenu columns={listColumnChoices(promoted, kind === "filesystem")} display={display} onChange={setDisplay} /></span></div>
    <section aria-label="Registered paths" className="path-list-grid" style={pathListStyle(columns)}><div className="path-subgrid path-list-panel">
      <PathListHeader columns={columns} kind={kind} sort={{ disabled: () => false, onSelect: (next) => navigate({ ...state, sort: next === "path" ? undefined : next }), selected: sort }} />
      <ul aria-label="Browse list" className="path-subgrid m-0 p-0">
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
                compact={compact}
                detailsRef={inspector.detailsRef(row.child)}
                display={display}
                key={row.child.path}
                linkSearch={linkSearch}
                note={note("path-description")}
                onOpen={() => inspector.open(row.child)}
                onTag={(key, value) => navigate({ inventory: state.inventory, q: valuesTerm(tagField(key), [value]), view: "paths" })}
                row={{ ...row.child, selectorRef: rowAddress(resource, row.child.path), storageName: storageName(resource), storageRef: linkAddress(resource, row.child.path) }}
                selected={inspector.isSelected(row.child)}
                terms={[]}
                visiblePath={pathBelowParent(row.child.path, relativePath)}
              />;
          })}
      </ul>
    </div></section>
    {inspected && <PathInspector
      {...inspector.sheet}
      capabilities={capabilities}
      locationHref={resourceHref(kind, linkAddress(resource, inspected.path), inspected.path, linkSearch)}
      path={inspected.path}
      row={inspected}
      filesystems={resource.filesystems}
      storage={{ id: resource.id, kind, name: storageName(resource), provider: resource.provider }}
    />}
  </div>;
}

/**
 * VolumeStartRow is a row of the record's own level where another Filesystem starts: a folder like
 * its neighbours, with that Filesystem's own size and files, read from its root once the row is on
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

/** contentsTagHint says a listed row's chip is read-only, since Browse has no filter bar to apply it to. */
function contentsTagHint() {
  return "Read-only here; open the path to filter by or edit its tags";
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

/**
 * RowMark is a Browse row's place in Varve, as a browser bookmarks a page: a registered row's
 * filled bookmark opens it, and an unregistered row's outline bookmark registers it. A row that
 * cannot be registered, by the same rules as Register this path, has none.
 */
function RowMark({ canRegister, child, href, path, register }: {
  canRegister: boolean;
  child: Child;
  /** The row's own page, absent where the browser cannot address it. */
  href?: string;
  path: string;
  register: ReturnType<typeof useRegistration>;
}) {
  if (child.registered) {
    const label = `Registered — open ${path}`;
    return href
      ? <LocationLink aria-label={label} className="row-mark" href={href} title={label}><Bookmark aria-hidden fill="currentColor" /></LocationLink>
      : <span aria-label="Registered" className="row-mark" role="img" title="Registered"><Bookmark aria-hidden fill="currentColor" /></span>;
  }
  if (!canRegister || !href) return null;

  const label = `Register ${path}`;
  return <Button aria-label={label} className="row-mark" disabled={register.isPending} onClick={() => register.mutate(child.path)} size="icon-sm" title={label} variant="ghost"><Bookmark aria-hidden /></Button>;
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

/** lowerBounds says that a listing's subtree figures are lower bounds, as `ls -c` marks them: it is truncated by more than unread entries. */
function lowerBounds(listing: EntryPage["listing"] | undefined) {
  return listing?.coverage === "truncated" && listing.unread_entries_only == null;
}

/**
 * ContentsRow is one listed entry: its bookmark, name, Size, Files and Modified. A registered
 * entry's description and tags follow the path lists' rule: only the tags set on the entry, as
 * "+N tags" on the description line while Show tags is off, or a third line of read-only chips
 * while it is on. An entry
 * the listing could not read says so in place of its figures.
 */
function ContentsRow({ apparent, bound, canRegister, child, detailsRef, kind, newer, onOpen, priced, recordOnly = false, register, resource, selected, showTags, state, volumes }: {
  /** Set where a Filesystem's listing shows the optional Apparent size column. */
  apparent: boolean;
  /** Set where the listing's subtree figures are lower bounds (`lowerBounds`). */
  bound: boolean;
  canRegister: boolean;
  child: Child;
  /** The row's own control that the inspector returns focus to when it closes. */
  detailsRef?: Ref<HTMLButtonElement>;
  /** Opens the row in the inspector; a click on a link or button in the row keeps its own action. */
  onOpen?(): void;
  newer?: ReactNode;
  selected?: boolean;
  kind: "filesystem" | "bucket";
  /** Set where the listing prices its rows, which adds the Per month column. */
  priced?: Priced;
  /** A registered path the listing did not return; it says nothing about storage. */
  recordOnly?: boolean;
  register: ReturnType<typeof useRegistration>;
  resource: StorageResource;
  showTags: boolean;
  state: RecordSearch;
  volumes: Volumes;
}) {
  // A Filesystem inventory row whose name is not valid UTF-8 carries its key bytes and is
  // inert: its path is display text, so it opens nothing and cannot be registered.
  const inert = child.key_base64 !== undefined;
  const page = inert ? undefined : resourceHref(kind, linkAddress(resource, child.path), child.path, state);
  // A folder and a registered file or object open their own page, still in Browse; an
  // unregistered file has nothing more to open than this row, so it is not a link.
  const href = child.navigable || child.registered || recordOnly ? page : undefined;
  const name = finalComponent(child.path);
  // A folder reads as one, as in Browse; the accessible name stays the bare name.
  const shownName = child.path.endsWith("/") || child.type === "directory" ? `${name}/` : name;
  const unavailable = child.issue === "nested_mount" ? "on another disk" : UNREAD_ISSUES.has(child.issue) ? <Unreadable /> : null;
  const size = contentsSizeCell(child, kind, bound);
  const length = apparent ? contentsSize(child, bound) : null;
  const items = contentsItems(child, bound);
  const modified = contentsModified(child);
  const costBound = priced ? bounded(child.estimated_storage_cost, priced.truncated) : false;
  // Below 600 px a priced row's amount folds under the name, as "$312.40 / month".
  const perMonth = priced ? costFact(child.estimated_storage_cost, costBound) : undefined;
  const inside = inert ? [] : volumes.inside(child.path);
  const tags = rowTags(child).filter((tag) => !tag.inherited);
  const description = child.registered ? child.description : null;
  const tagCount = !showTags && tags.length > 0;

  function openFromRow(event: MouseEvent<HTMLTableRowElement>) {
    const target = event.target as Element;
    // Portalled popups bubble through the row in React; a drag that selected text is not a press.
    if (!event.currentTarget.contains(target) || target.closest(ROW_CONTROLS) || !(window.getSelection()?.isCollapsed ?? true)) return;
    onOpen?.();
  }

  return <TableRow className="contents-row" data-inspectable={onOpen ? true : undefined} data-selected={selected || undefined} onClick={onOpen ? openFromRow : undefined}>
    <TableCell className="contents-mark"><RowMark canRegister={canRegister} child={child} href={page} path={markedPath(kind, resource, child.path)} register={register} /></TableCell>
    <TableCell className="contents-name">{href ? <LocationLink aria-label={`Open path ${name}`} href={href} className="path-link"><PathText value={shownName} /></LocationLink> : <span className="path-link"><PathText value={shownName} /></span>}
      {recordOnly && <>{" "}<Badge title="Registered, and not in this listing. That alone does not say it is gone from storage.">Record only</Badge></>}
      {inert && <span className="visually-hidden">Name is not valid text; Varve cannot record it</span>}
      {inside.length > 0 && <div className="contents-detail"><VolumesInside canRead={volumes.canRead} className="path-description" filesystems={inside} /></div>}
      {(description || tagCount) && <div className="contents-detail">
        {description && <span className="path-description" title={description}>{description}</span>}
        {tagCount && <TagOverflow count={tags.length} label={tagCountLabel(tags.length)} tags={tags} />}
      </div>}
      {newer && <div className="contents-detail contents-newer">{newer}</div>}
      {showTags && tags.length > 0 && <TagChipRow className="contents-tag-line" fit maxVisible={3} tagHint={contentsTagHint} tags={tags} />}
      {unavailable
        ? <div className="contents-mobile-facts">{unavailable}</div>
        : (size || items || perMonth || modified) && <div className="contents-mobile-facts">{size && <ContentsValue fact={size} size />}{length && <ContentsValue fact={{ ...length, text: apparentSizeFact(length.text) }} />}{items && <ContentsValue fact={items} suffix=" files" />}{perMonth && <span>{perMonth}</span>}{modified && <ContentsValue fact={modified} />}</div>}
    </TableCell>
    {unavailable
      ? <TableCell className="wide-only contents-unreadable" colSpan={3 + (priced ? 1 : 0) + (apparent ? 1 : 0)}>{unavailable}</TableCell>
      : <>
        <TableCell className="wide-only contents-number"><ContentsValue fact={size} size /></TableCell>
        {apparent && <TableCell className="wide-only contents-number"><ContentsValue fact={length} size /></TableCell>}
        <TableCell className="wide-only contents-number"><ContentsValue fact={items} /></TableCell>
        {priced && <TableCell className="wide-only contents-number"><UsdText bounded={costBound} cost={child.estimated_storage_cost} /></TableCell>}
        <TableCell className="wide-only contents-number secondary"><ContentsValue fact={modified} /></TableCell>
      </>}
    <TableCell className="contents-actions">{onOpen && <Button aria-label={`Details for ${name}`} className="contents-details" onClick={onOpen} ref={detailsRef} size="icon-sm" variant="ghost"><PanelRight /></Button>}</TableCell>
  </TableRow>;
}

/** warningText explains a listing warning. */
function warningText(warning: EntryPage["warnings"][number]) {
  if (warning.code === "multi_name_limit") {
    return vocabulary["multi-name-limit"].sentence;
  }
  if (warning.code === "unknown_lengths") {
    return vocabulary["unknown-lengths"].sentence;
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
    text: count === 1 ? "1 entry could not be read in this inventory." : ` · ${entries} unreadable`,
    title: `The inventory could not read ${entries} somewhere in this Filesystem, so ${count === 1 ? "it is" : "they are"} missing, with anything under them, from every listing and total of this run. The run does not record where.`,
  };
}

/** ListedFacts are a listed entry's own facts, each naming its source, for the inspector; `bound` as for its row. */
function ListedFacts({ bound, child, kind }: { bound: boolean; child: Child; kind: "filesystem" | "bucket" }) {
  const measured = child.listing_exact ?? child.listing_stats;
  const onDisk = kind === "filesystem" && measured ? {
    source: child.listing_exact ? "From listing" : "From the inventory",
    text: measured.allocated_bytes == null ? "unavailable" : sizeLabel(measured.allocated_bytes, subtreeBound(child, bound)),
  } : null;
  const facts: Array<[string, ContentsFact | null, boolean]> = [[ON_DISK, onDisk, true], [lengthLabel(kind), contentsSize(child, bound), true], ["Files", contentsItems(child, bound), false], ["Modified", contentsModified(child), false]];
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
function RecordOnlyFolder({ apparent, folder, kind, priced, resource, state, volumes }: { apparent: boolean; folder: BrowseFolder; kind: "filesystem" | "bucket"; priced?: Priced; resource: StorageResource; state: RecordSearch; volumes: Volumes }) {
  const href = resourceHref(kind, linkAddress(resource, folder.path), folder.path, state);
  const name = `${folder.name}/`;
  const inside = volumes.inside(folder.path);

  return <TableRow>
    <TableCell className="contents-mark" />
    <TableCell className="contents-name">{href ? <LocationLink aria-label={`Open path ${folder.name}`} href={href} className="path-link"><PathText value={name} /></LocationLink> : <span className="path-link"><PathText value={name} /></span>}
      {" "}<Badge title="Leads to registered paths, and not in this listing. That alone does not say it is gone from storage.">Record only</Badge>
      <div className="contents-detail"><div className="path-description">Leads to {folder.count.toLocaleString()} registered {folder.count === 1 ? "path" : "paths"}{inside.length > 0 && " · "}{inside.length > 0 && <VolumesInside canRead={volumes.canRead} className="" filesystems={inside} />}</div></div>
    </TableCell>
    <TableCell className="wide-only contents-number"><span className="secondary">—</span></TableCell>
    {apparent && <TableCell className="wide-only contents-number"><span className="secondary">—</span></TableCell>}
    <TableCell className="wide-only contents-number"><span className="secondary">—</span></TableCell>
    {priced && <TableCell className="wide-only contents-number"><span className="secondary">—</span></TableCell>}
    <TableCell className="wide-only contents-number"><span className="secondary">—</span></TableCell>
    <TableCell className="contents-actions" />
  </TableRow>;
}

/** VolumeContentsRow links to a separate Filesystem that begins here. */
function VolumeContentsRow({ apparent, canRead, priced, volume }: { apparent: boolean; canRead: boolean; priced?: Priced; volume: PinnedVolume }) {
  const [ref, size] = useVolumeRoot<HTMLTableRowElement>(volume.boundary.filesystem, canRead);
  const onDisk = volumeFact(size, "size");

  return <TableRow className="contents-row" ref={ref}>
    <TableCell className="contents-mark" />
    <TableCell className="contents-name">
      <LocationLink aria-label={`Open filesystem ${volume.boundary.name}`} href={volume.boundary.href} className="path-link"><PathText value={`${volume.name}/`} /></LocationLink>
      <div className="contents-detail"><BoundaryNote boundary={volume.boundary} /></div>
      <div className="contents-mobile-facts"><ContentsValue fact={onDisk} size />{size && <span>{apparentSizeFact(sizeLabel(size.bytes, size.bound))}</span>}</div>
    </TableCell>
    <TableCell className="wide-only contents-number"><ContentsValue fact={onDisk} size /></TableCell>
    {apparent && <TableCell className="wide-only contents-number"><ContentsValue fact={volumeFact(size, "apparent")} size /></TableCell>}
    <TableCell className="wide-only contents-number"><ContentsValue fact={volumeFact(size, "files")} /></TableCell>
    {priced && <TableCell className="wide-only contents-number"><ContentsValue fact={null} /></TableCell>}
    <TableCell className="wide-only contents-number"><ContentsValue fact={null} /></TableCell>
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
function ContentsList({ canRegister, capabilities, controls, here, kind, live, noInventory, pinned, relativePath, registered, recordLayer, register, resource, sort, sortTo, state, volumes }: {
  /** The open live listing's pages; undefined while the inventory, or the record, is shown. */
  live?: UseInfiniteQueryResult<InfiniteData<ContentsPage>>;
  registered: Child[];
  noInventory: ReactNode;
  canRegister: boolean;
  capabilities: string[];
  /** Browse's source controls, on the listing's source line. */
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
  recordLayer?: ReturnType<typeof browseLayer>;
  register: ReturnType<typeof useRegistration>;
  resource: StorageResource;
  sort: ContentsSort;
  state: RecordSearch;
  volumes: Volumes;
}) {
  const [display, setDisplay] = useListDisplay();
  // A Filesystem's listing can add its entries' lengths beside their space on disk; a Bucket's one size is its length.
  const apparent = kind === "filesystem" && display.apparentSize;
  const order = contentsOrder(sort, kind);
  const inventory = useInfiniteQuery({ ...contentsPagesQuery(resource.id, relativePath, order), enabled: !live });
  // The pages are kept until an inventory put in use rereads them, so the inventory they were
  // listed through is remembered for the next page that reads which one is in use.
  useReadThrough(resource.id, inventory.data?.pages[0]?.listing.inventory_id ?? undefined);
  const contents = live ?? inventory;
  const pages = contents.data?.pages ?? [];
  const pending = contents.isPending;
  const error = contents.error;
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
  const priced: Priced | undefined = pages.some((page) => (page.pricing ?? null) !== null) ? { truncated: bound } : undefined;
  // A pinned row is the one row for its place, so a listed or registered entry there is not repeated.
  const shownPinned = ancestorScope ? [] : pinned;
  const pinnedPaths = new Set(shownPinned.map((volume) => volume.path));
  const unpinned = (path: string) => !pinnedPaths.has(path);
  const items = listedItems.filter((child) => child.key_base64 !== undefined || unpinned(child.path));
  const recordRows = (ancestorScope ? [] : recordLayer ?? []).filter((row) => unpinned("folder" in row ? row.folder.path : row.child.path));
  const inspector = useRowInspector([...items, ...recordRows.flatMap((row) => "child" in row ? [row.child] : [])].filter((child) => child.key_base64 === undefined), (child) => child.path);
  const measurementTrigger = useRef<HTMLButtonElement | null>(null);
  const listedInventory = pages[0]?.listing.inventory_id ?? null;
  const newerThan = (path: string, observedAt: string) => {
    const below = path.endsWith("/") ? path : `${path}/`;
    return measurements.find((child) => child.path !== path && (path === "" || child.path.startsWith(below)) && measuredAfter(child, observedAt, listedInventory));
  };
  const measurements = [...registered, ...items].filter((child) => child.registered && child.key_base64 === undefined);
  /** newerMeasurement links to a registered path measured after the listing read at observedAt: the row itself first, when given, and otherwise one under path. */
  function newerMeasurement(path: string, observedAt: string, row?: Child) {
    const own = row?.registered && measuredAfter(row, observedAt, listedInventory);
    const newer = own ? row : newerThan(path, observedAt);
    if (!newer) return null;

    return <Button className="header-link" variant="link" onClick={(event) => {
      measurementTrigger.current = event.currentTarget;
      inspector.open(newer);
    }}>{own ? "Newer refresh of this path" : `Newer refresh inside: ${finalComponent(newer.path)}`}</Button>;
  }

  const sortContentsBy = (next: ContentsSort) => sortTo(here({ ...state, sort: next === "path" ? undefined : next }));
  const contentsHeader = (field: "path" | "size" | "modified", label: string) => {
    const active = sort.replace(/-desc$/, "") === field;
    const direction = sort.endsWith("-desc") ? "desc" : "asc";

    return <TableHead className={field === "path" ? undefined : `wide-only contents-${field} text-right`} scope="col" aria-sort={active ? direction === "asc" ? "ascending" : "descending" : undefined}><SortHeader disabled={false} field={field} label={label} onSelect={sortContentsBy} selected={sort} /></TableHead>;
  };

  const header = <TableHeader><TableRow>
    <TableHead className="contents-mark" scope="col"><span className="visually-hidden">Registered</span></TableHead>
    {contentsHeader("path", "Name")}
    {contentsHeader("size", sizeHeading(kind))}
    {apparent && <TableHead className="wide-only contents-size text-right" scope="col">{APPARENT_SIZE}</TableHead>}
    <TableHead className="wide-only contents-items text-right" scope="col">Files</TableHead>
    {priced && <TableHead className="wide-only contents-cost text-right" scope="col">Per month</TableHead>}
    {contentsHeader("modified", "Modified")}
    <TableHead className="contents-actions" scope="col"><span className="visually-hidden">Details</span></TableHead>
  </TableRow></TableHeader>;
  const pinnedRows = shownPinned.map((volume) => <VolumeContentsRow apparent={apparent} canRead={volumes.canRead} key={`boundary:${volume.key}`} priced={priced} volume={volume} />);

  if (pending) return <><div className="browse-source"><p /><div className="contents-source-end">{controls}</div></div><LoadingRegion label="Loading Contents">Loading contents…</LoadingRegion></>;
  if (!live && error instanceof APIFailure && error.code === "INVENTORY_REQUIRED") return noInventory;
  if (outsideScope) return <><div className="contents-source-end">{controls}</div><OutsideInventory kind={kind} resource={resource} scope={outsideScope} /></>;
  if (error && pages.length === 0) {
    // The pinned rows come from the Filesystem list, so a listing that fails leaves them shown.
    return <>
      <div className="browse-source"><p>The listing could not be read.</p><div className="contents-source-end">{controls}</div></div>
      <ListingRefused error={error} kind={kind} relativePath={relativePath} storageID={resource.id} />
      {pinned.length > 0 && <div className="contents-region"><Table aria-label="Contents" className="contents-table">{header}<TableBody>{pinnedRows}</TableBody></Table></div>}
    </>;
  }

  const first = pages[0];
  const entries = listedItems.length;
  const warnings = new Map<string, EntryPage["warnings"][number]>();
  for (const warning of pages.flatMap((page) => page.warnings)) {
    const current = warnings.get(warning.code);
    if (!current || warning.count > current.count) warnings.set(warning.code, warning);
  }
  const sourceLine = listingSourceLine(first?.listing);
  const readNote = first?.listing.source === "inventory" ? "Reads the inventory in use; nothing is refreshed or saved." : storageReadNote(kind);
  // A live page counts the level as its own read found it, so the latest page's total is the one.
  const count = loadedCount(entries, pages.at(-1)?.total, hasNextPage);
  // Until the last page is loaded, a registered path may simply not be loaded yet.
  const listed = new Set(items.map((child) => child.path));
  const recordOnly = hasNextPage ? [] : recordRows.filter((row) => !listed.has("folder" in row ? row.folder.path : row.child.path));
  const recordOnlyChildren = recordOnly.flatMap((row) => "child" in row ? [row.child] : []);
  // A name that is not valid text cannot be addressed, so it has no record to open.
  const inspectable = (child: Child) => child.key_base64 === undefined;
  const opened = inspector.row;

  const unread = listing?.unread_entries_only ?? warnings.get("unread_entries")?.count ?? 0;
  warnings.delete("unread_entries");
  const unreadPart = unread > 0 ? unreadNote(unread) : undefined;
  const diskNote = otherDiskNote(pages[0]?.listing.nested_mount_count ?? 0);

  return <>
    {[...warnings.values()].map((warning) => <Notice key={warning.code} kind="warning">{warningText(warning)}</Notice>)}
    {ancestorScope
      ? <p className="meta">Inventory covers {scopeAddress(kind, resource, ancestorScope)}</p>
      : bound && <Notice kind="warning">The listing is not complete.</Notice>}
    {ancestorScope && ancestorTotal && <p className="meta">Storage total: {filesLabel(ancestorTotal.file_count, true)} · {sizeLabel(ancestorTotal.size_bytes, true)}</p>}
    <div className="browse-source"><p><span title={first?.listing ? `${readNote} Listed ${exactTime(first.listing.observed_at) ?? first.listing.observed_at}.` : undefined}>{sourceLine ?? readNote}</span>{unreadPart && <>{unread === 1 && " · "}<span className="contents-unread" tabIndex={0} title={unreadPart.title}>{unreadPart.text}</span></>}</p><div className="contents-source-end">{controls}{entries > 0 && <>{!ancestorScope && <span>{count}</span>}<span className="contents-columns"><ListColumnsMenu columns={kind === "filesystem" ? ["showTags", "apparentSize"] : ["showTags"]} display={display} onChange={setDisplay} /></span></>}</div></div>
    {diskNote && <p className="meta">{diskNote}</p>}
    {live && <p className="meta"><span>To see folder totals here, use a saved listing.</span>{" "}This listing saves nothing.</p>}
    {!ancestorScope && !live && first?.listing.source === "inventory" && newerMeasurement(relativePath, first.listing.observed_at)}
    {pinnedRows.length === 0 && items.length === 0 && recordOnly.length === 0 ? <div className="panel empty-region"><h2>{listing?.coverage === "truncated" ? "No contents listed" : "No contents at this level"}</h2></div> : <div className="contents-region"><Table aria-label="Contents" className="contents-table">{header}<TableBody>
      {pinnedRows}
      {items.map((child) => <ContentsRow
        apparent={apparent}
        bound={bound}
        canRegister={canRegister}
        child={child}
        detailsRef={inspector.detailsRef(child)}
        key={identity(child)}
        kind={kind}
        newer={!ancestorScope && !live && first?.listing.source === "inventory" && (child.listing_stats || child.registered) && inspectable(child)
          ? newerMeasurement(child.path, first.listing.observed_at, child)
          : undefined}
        onOpen={inspectable(child) ? () => {
          measurementTrigger.current = null;
          inspector.open(child);
        } : undefined}
        priced={priced}
        register={register}
        resource={resource}
        selected={inspector.isSelected(child)}
        showTags={display.showTags}
        state={state}
        volumes={volumes}
      />)}
      {recordOnly.map((row) => "folder" in row
        ? <RecordOnlyFolder apparent={apparent} folder={row.folder} key={`record:${row.folder.path}`} kind={kind} priced={priced} resource={resource} state={state} volumes={volumes} />
        : <ContentsRow apparent={apparent} bound={bound} canRegister={canRegister} child={row.child} detailsRef={inspector.detailsRef(row.child)} key={`record:${row.child.path}`} kind={kind} onOpen={inspectable(row.child) ? () => { measurementTrigger.current = null; inspector.open(row.child); } : undefined} priced={priced} recordOnly register={register} resource={resource} selected={inspector.isSelected(row.child)} showTags={display.showTags} state={state} volumes={volumes} />)}
    </TableBody></Table>
      {opened && <PathInspector
        {...inspector.sheet}
        finalFocus={measurementTrigger.current ? measurementTrigger : inspector.sheet.finalFocus}
        capabilities={capabilities}
        locationHref={resourceHref(kind, linkAddress(resource, opened.path), opened.path, state)}
        path={opened.path}
        listingFacts={<ListedFacts bound={bound} child={opened} kind={kind} />}
        row={opened}
        filesystems={resource.filesystems}
      storage={{ id: resource.id, kind, name: storageName(resource), provider: resource.provider }}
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
 * BrowseView opens the inventory or registered paths. Storage is read live only from the press
 * that opens a live listing, its sort headers and pages, and Back or Forward to it.
 */
export function BrowseView(props: LocationProps & {
  base?: string;
  hasRun: boolean;
  search: RecordSearch;
  inventoryView?(controls: ReactNode, noInventory: ReactNode): ReactNode;
}) {
  return <BrowseFolderView key={JSON.stringify([props.resource.id, props.relativePath, props.search.sort, Boolean(props.inventoryView)])} {...props} />;
}

function BrowseFolderView({ base, capabilities = [], hasRun, inventoryView, kind, relativePath, resource, search }: Parameters<typeof BrowseView>[0]) {
  const canRegister = capabilities.includes("registration.manual-set");
  const canList = listsFromHere(kind, resource);
  const canLive = canList && resource.live_listing === true && resource.liveSupported !== false
    && (kind === "filesystem" || resource.provider === "s3" || resource.provider === "gcs" || resource.provider === "azblob");
  const state = browseState(search);
  const sort = contentsSort(search.sort) ?? "path";
  const router = useRouter();
  const href = useRouterState({ select: (current) => current.location.href });
  const listingLive = useRouterState({ select: (current) => current.location.state.liveListing === liveListingOf }) && canLive;
  const read = useInfiniteQuery({ ...contentsPagesQuery(resource.id, relativePath, contentsOrder(sort, kind), "live"), enabled: listingLive });

  // This view keeps observing the live read after it closes, so the read is dropped then by hand:
  // each press, and Back or Forward to it, reads storage again.
  const queryClient = useQueryClient();
  useEffect(() => {
    if (!listingLive) return;

    return () => queryClient.removeQueries({ queryKey: contentsPagesQuery(resource.id, relativePath, contentsOrder(sort, kind), "live").queryKey, exact: true });
  }, [kind, listingLive, relativePath, queryClient, resource.id, sort]);

  const live = listingLive ? read : undefined;
  const openLive = (open: boolean, to = href) => void router.navigate({ href: to, state: open ? { liveListing: liveListingOf } : {} });
  // Overview has no registered level of its own; a live listing opened from it compares with one.
  const collection = useQuery({ ...registeredLayerQuery(resource.id, relativePath), enabled: !inventoryView || listingLive });
  const register = useRegistration(resource);
  const starts = kind === "filesystem" ? filesystemStarts(resource.filesystems, resource.id) : [];
  const pinned = pinnedVolumes(starts, relativePath, resource.filesystems);
  const volumes = volumesOf(kind === "filesystem" && !live ? resource.filesystems : undefined, resource.id, capabilities.includes("paths.sparse"), true);
  const here = (next: RecordSearch) => base ? recordHref(next, base) : resourceHref(kind, linkAddress(resource, relativePath), relativePath, next);
  const note = storageReadNote(kind);

  const controls = live
    ? <><Button onClick={() => openLive(false)} size="sm" variant="outline">{hasRun ? "Back to inventory" : "Back to registered paths"}</Button>
      {read.isError && !read.isFetchNextPageError && <Button onClick={() => void read.refetch()} size="sm" variant="outline">Try again</Button>}</>
    : canLive && <><Button onClick={() => openLive(true)} size="sm" variant="outline">List this folder live</Button><span>{note}</span></>;
  const inventoryHref = inventoriesHref(storageRef(resource));
  const recordLine = <><p><span>No inventory in use.</span>{" "}Showing registered paths and connecting folders{resource.machine && ` · this Filesystem is on ${resource.machine}, so it cannot be listed from here`}</p>
    <div className="contents-source-end">{canList && <LocationLink href={inventoryHref}>Take inventory</LocationLink>}<Link to={inventoryHref} hash="inventory-import-title">Import inventory</Link>{controls}</div></>;
  const noInventory = collection.isPending ? <LoadingRegion label="Loading registered paths">Loading paths…</LoadingRegion>
    : collection.error ? <><div className="browse-source">{recordLine}</div><AppError error={collection.error} /></>
    : collection.data.items.length === 0 && startsBelow(starts, relativePath).length === 0
    ? <><div className="browse-source">{recordLine}</div><NothingRegisteredInside /></>
    : <BrowseList capabilities={capabilities} here={here} kind={kind} items={collection.data.items} lead={recordLine} pinned={pinned} relativePath={relativePath} resource={resource} sort={recordSort(search.sort)} starts={startsBelow(starts, relativePath)} state={state} volumes={volumes} />;

  if (inventoryView && !live) return inventoryView(controls, <BrowseView base={base} capabilities={capabilities} hasRun={false} kind={kind} relativePath={relativePath} resource={resource} search={search} />);

  return <section aria-label="Browse">
    {register.error && <Notice kind="error">Registration failed: {register.error.message}</Notice>}
    {register.data && <Notice kind="success">{registrationOf(register.data)?.path || "Root"} was {register.data.created ? "registered" : "already registered"}.</Notice>}
    {hasRun || live ? <ContentsList key={live ? "live" : "inventory"} canRegister={canRegister} capabilities={capabilities} controls={controls} here={here} kind={kind} live={live} noInventory={noInventory} pinned={pinned} relativePath={relativePath} registered={collection.data?.items ?? []} recordLayer={collection.data && browseLayer(kind, relativePath, collection.data.items)} register={register} resource={resource} sort={sort} sortTo={(to) => openLive(Boolean(live), to)} state={state} volumes={volumes} />
      : noInventory}
  </section>;
}
