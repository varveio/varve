import { Hint } from "../components/ui/hint";
import { useCanWrite } from "../app/access";
import { Info } from "lucide-react";
import { Toggle } from "@base-ui/react/toggle";
import { ToggleGroup } from "@base-ui/react/toggle-group";
import { keepPreviousData, queryOptions, useQuery } from "@tanstack/react-query";
import { vocabulary } from "../api/vocabulary.gen";
import { useRouter, useRouterState } from "@tanstack/react-router";
import { Fragment, type ReactNode, useCallback, useEffect, useId, useRef, useState } from "react";
import { type Measure, type MeasuredSpace, withoutStoredTotals, withoutStoredTotalsText, type PathUsage, usageLimited, usageQuery } from "../api/v1/usage";
import { getPath, nearestPathQuery, pathAbove, pathKeys } from "../api/v1/paths";
import { APIFailure } from "../api/v1/request";
import { AppError } from "../app/App";
import { OutsideInventory, outsideInventoryScope, scopeAddress, useAncestorScope } from "../inventories/scope";
import { LocationLink } from "../components/LocationLink";
import { BoundaryNote, otherDiskNote } from "../components/PathList";
import { pathSelector, SizeText } from "../components/PathRowParts";
import { LoadingRegion, Notice } from "../components/ui/region";
import { pathRecordQuery, registeredLayerQuery } from "../explorer/legacyRows";
import { newerInside, newerInsideNote } from "../explorer/measuredAfter";
import type { StorageResource } from "../explorer/StorageExplorer";
import { listsFromHere } from "../inventories/model";
import { filesState, inventoriesHref, overviewFilters, overviewState, recordHref, resourceHref, type OverviewFilters, type RecordSearch, withOverviewQuery } from "../navigation";
import { apparentSizeFact, formatBytes, lengthWords, ON_DISK, onDiskText, savedSizeBound, type SizeBasis, sizeBasisFor, sizeFacts, sizeHeading } from "../paths/metrics";
import { RelativeTime, relativeTime, utcTime } from "../paths/RelativeTime";
import { locationWhere, ScopeStrip, type ScopeWhere } from "../location/ScopeStrip";
import { queryFault } from "../record/QueryBar";
import { tokenizeQuery } from "../record/query";
import { CommandStrip } from "../components/CommandLine";
import { varveCommand } from "../lib/command";
import { Skeleton } from "../components/ui/skeleton";
import { bigPageParts, isBigOverview, type MachineUsage, machineUsageQuery, namesObject, overviewParameters, overviewPartsQuery, pageParts, pageQuery, type UsagePart } from "./analysis";
import { Bar, basisName, bytesOf, exactCount, type MeasureKey, Panel, PanelFolds, type PanelToggle, rowBasis, shareLabel, Strip, type StripPart, Tabs } from "./charts";
import { FileTags } from "./FileTags";
import { InTheRecord, RecordPart } from "./InTheRecord";
import { type FilterLinks, filterLinks, navigateTo, OverviewBar } from "./filters";
import { foldFolders, useCollapsed, useInspectionScope } from "./folders";
import { folderEntry, levelFoldersQuery } from "./levelFolders";
import { ModifiedPanel, recentTitle, type RecentWrites, recentWrites } from "./modified";
import { rollupShares, SizesPanel, WhatPanel } from "./WhatPanel";
import { bounded, costFact, CostNotes, costNotes, descending, filesLabel, micros, type OverviewMeasure, priced, sizeLabel, tagsTitle, UsdText } from "./cost";
import { groupMeasure, type TagScope, TagsPanel } from "./TagsPanel";
import { useStorageDisplay } from "../views/model";
import { type FolderList, FolderLists } from "./WorthALook";
import { linkAddress, rowAddress } from "../storage/addresses";
import { namedStorage, storageRef } from "../storage/storageLabels";
import { boundaryOf, type FilesystemStart, filesystemStarts, foldersHoldingVolumes, type PinnedVolume, pinnedVolumes, useSeen, useUnfailed, VolumesInside, volumesOf, volumeSize, type Volumes } from "../storage/volumes";
import { printablePath } from "../lib/printable";


type Kind = "filesystem" | "bucket";

/** Sizes is the count and sizes a row prints: a Measure's, or those a stored observation gives where no inventory is in use. */
type Sizes = Pick<Measure, "file_count" | "size_bytes" | "allocated_bytes">;

const MEASURE_NAMES: Record<OverviewMeasure, string> = { bytes: "Size", objects: "Files", cost: "Per month" };

/** requestedMeasure is what the URL asks the Overview to measure: files, cost, else size. */
function requestedMeasure(search: RecordSearch): OverviewMeasure {
  if (search.measure === "files") return "objects";

  return search.measure === "cost" ? "cost" : "bytes";
}

/** pageMeasure is the measure the Overview shows: a Cost asked for reads as Size unless the read names a price line. */
function pageMeasure(search: RecordSearch, overview: PathUsage | undefined): OverviewMeasure {
  const requested = requestedMeasure(search);

  return requested === "cost" && !priced(overview) ? "bytes" : requested;
}

/** sizedMeasure is the measure of a figure the Overview gives no cost for, such as a registered path's: size under Cost. */
function sizedMeasure(measure: OverviewMeasure): MeasureKey {
  return measure === "cost" ? "bytes" : measure;
}

/** figure is a part's amount in the page's measure, in dollars under Cost, where `cost` is its estimate; null where it has none. */
function figure(sizeBasis: SizeBasis, part: Sizes, measure: OverviewMeasure, cost?: PathUsage["estimated_storage_cost"]) {
  if (measure === "cost") {
    const amount = micros(cost);
    return amount === undefined ? null : Number(amount) / 1e6;
  }

  return measure === "bytes" ? (sizeBasis === "allocated" ? part.allocated_bytes : part.size_bytes) : part.file_count;
}

/** Priced is what a row's estimate needs: its cost and whether that amount is a lower bound. */
type Priced = { bounded: boolean; cost?: PathUsage["estimated_storage_cost"] };

/**
 * AmountText is a part's figure in the measure; under Cost a part with no estimate has a dash.
 * Under a truncated listing (`bound`) a count or size is a lower bound, "≥" before it as `du` marks it.
 */
function AmountText({ bound, measure, part, price, sizeBasis }: { bound: boolean; measure: OverviewMeasure; part: Sizes; price?: Priced; sizeBasis: SizeBasis }) {
  if (measure === "cost") return <UsdText bounded={price?.bounded ?? false} cost={price?.cost ?? null} />;
  if (measure === "objects") return <>{countLabel(part.file_count, bound)}</>;
  return <>{sizeLabel(figure(sizeBasis, part, measure), bound)}</>;
}

/** countLabel is a file count as a cell shows it, "≥" before a lower bound (`bound`), and a dash beyond the safe integer range. */
function countLabel(count: number | null, bound: boolean) {
  const exact = exactCount(count);

  return exact === undefined ? "—" : `${bound ? "≥" : ""}${exact}`;
}

/**
 * otherFacts supplies labels for both sizes, along with the other measures in hover and Details.
 * File counts beyond the safe integer range are omitted. Under a truncated listing
 * (`truncated`) the size and count are lower bounds.
 */
function otherFacts(sizeBasis: SizeBasis, part: Sizes, measure: OverviewMeasure, truncated: boolean, price?: Priced) {
  const size = sizeFacts(sizeBasis, sizeLabel(part.size_bytes, truncated), sizeLabel(part.allocated_bytes, truncated));

  return [
    size,
    measure === "objects" || exactCount(part.file_count) === undefined ? undefined : filesLabel(part.file_count, truncated),
    measure === "cost" ? undefined : costFact(price?.cost, price?.bounded ?? false),
  ].filter((fact) => fact !== undefined);
}

/**
 * phoneFacts are otherFacts for a row's phone line, without the figure the row already shows. Under
 * Size a logical storage's one size is left out and an allocated storage keeps only the apparent size
 * its On disk cell does not show; under Files or Cost the row shows no size, so the sizes stay.
 */
function phoneFacts(sizeBasis: SizeBasis, part: Sizes, measure: OverviewMeasure, truncated: boolean, price?: Priced) {
  const facts = otherFacts(sizeBasis, part, measure, truncated, price);
  if (measure !== "bytes") return facts;
  const [, ...rest] = facts;
  return sizeBasis === "logical" ? rest : [apparentSizeFact(sizeLabel(part.size_bytes, truncated)), ...rest];
}

/** otherTitle is otherFacts as a hover, none when it has no fact. */
function otherTitle(sizeBasis: SizeBasis, part: Sizes, measure: OverviewMeasure, truncated: boolean, price?: Priced) {
  return otherFacts(sizeBasis, part, measure, truncated, price).join(" · ") || undefined;
}

/** Links builds the page's drill-downs, so each one keeps the measure and the filters. */
type Links = { folder(path: string): string };

/** pageLinks builds the page's links: a folder opens this storage's view of it in `state`, the Overview filtered alike or Files. */
function pageLinks(kind: Kind, resource: StorageResource, state: RecordSearch): Links {
  return {
    folder: (path) => resourceHref(kind, linkAddress(resource, path), path, state),
  };
}

/**
 * machineRouteRefused says whether a read of a machine's Overview failed because the route is not
 * offered: by a server without it (`NOT_FOUND`), one that has not built it (`NOT_IMPLEMENTED`), a
 * read-only server, which does not show a machine's folders (`READ_ONLY`), or a browser bridge that
 * does not permit it (405). Only then does the page fall back to the Overview of the Filesystem at
 * `/`.
 */
function machineRouteRefused(error: unknown) {
  return error instanceof APIFailure && (error.status === 405 || ["NOT_FOUND", "NOT_IMPLEMENTED", "READ_ONLY"].includes(error.code));
}

/**
 * useMachineRead reads the machine's Overview twice under the page's filters: plain, for its
 * figures and folders (`combined`), and with the page's parts (`panels`). Where the route is
 * refused and no filter is on, the page reads its Filesystem at `/` instead (`storage`).
 */
function useMachineRead(machine: string | undefined, filters: OverviewFilters, filtered: boolean) {
  const enabled = machine !== undefined;
  const read = useQuery({ ...machineUsageQuery(machine ?? "", [], filters), enabled, retry: false });
  const parts = useQuery({ ...machineUsageQuery(machine ?? "", pageParts, filters), enabled, retry: false });
  const refused = enabled && !filtered && read.isError && machineRouteRefused(read.error);
  // Under a refused query the strip still says the size and files here, as with no filter.
  const plain = useQuery({ ...machineUsageQuery(machine ?? "", [], { query: "" }), enabled: enabled && queryRefused(read.error), retry: false });

  return {
    combined: enabled && read.isSuccess ? read.data : undefined,
    plain: enabled && plain.isSuccess ? plain.data : undefined,
    panels: enabled && parts.isSuccess ? parts.data : undefined,
    partsError: enabled && read.isSuccess ? parts.error : null,
    failure: enabled && read.isError && !refused ? read.error : undefined,
    pending: enabled && read.isLoading,
    storage: !enabled || refused,
  };
}

/**
 * PartsFailure says, where the panels would stand, that the page's parts could not be read: the
 * panels they fill are left out. A server that has no such read, an inventory that went out of use
 * between the page's two reads and a refused filter are not failures of the page.
 */
function PartsFailure({ error }: { error: unknown }) {
  if (!error || queryRefused(error) || inventoryRequired(error) || (error instanceof APIFailure && error.code === "NOT_IMPLEMENTED")) return null;
  const limited = usageLimited(error);
  if (limited) return <Notice kind="info">{limited.message}</Notice>;

  return <AppError action="The ages, sizes and types of the files could not be read" error={error} retry />;
}

/**
 * NewerRefresh is the note Inside gives over a folder's list, over its Overview: a registered path
 * in it was measured after the inventory these figures are from, and opens to its newer figures.
 */
function NewerRefresh({ kind, overview, path, resource }: { kind: Kind; overview: PathUsage; path: string; resource: StorageResource }) {
  const layer = useQuery(registeredLayerQuery(resource.id, path));
  const newer = newerInside(layer.data?.items ?? [], path, overview.current_through, overview.inventory_id);
  if (!newer) return null;

  return <p className="overview-note"><LocationLink href={resourceHref(kind, linkAddress(resource, newer.path), newer.path)}>{newerInsideNote(newer.path)}</LocationLink></p>;
}

/** machineRelativePath puts an absolute machine path in the page's terms. */
function machineRelativePath(path: string) {
  return path.replace(/^\/+/, "");
}

/**
 * machinePageOverview is a machine's Overview in the page's terms, those of its Filesystem at `/`
 * (`rootID`): each absolute path is that Filesystem's, without the leading slash, its parts' too.
 */
function machinePageOverview(read: MachineUsage, rootID: string): PathUsage {
  const input = read.inputs.find((item) => item.storage_id === rootID) ?? read.observed_from;
  const { hints, inspection, largest_files, panel_path } = read;
  const rebase = <T extends { path: string | null }>(row: T): T =>
    row.path === null ? row : { ...row, path: machineRelativePath(row.path) };

  return {
    ...read,
    storage_id: rootID,
    inventory_id: input.inventory_id,
    path: machineRelativePath(read.path),
    // No store reports on a Filesystem, so its listing is current through its end.
    current_through: read.observed_at,
    // A machine's usage is of its Filesystems, which hold no folder markers.
    folder_markers: 0,
    children: read.children.map((child) => child.path === null ? child : { ...child, path: machineRelativePath(child.path) }),
    registered: read.registered.map((row) => ({ ...row, path: machineRelativePath(row.path) })),
    panel_path: panel_path === undefined ? undefined : machineRelativePath(panel_path),
    largest_files: largest_files?.map(rebase),
    hints: hints && Object.fromEntries(Object.entries(hints).map(([path, hint]) => [machineRelativePath(path), hint])),
    inspection: inspection && {
      ...inspection,
      no_description: inspection.no_description.map(rebase),
      no_recent_writes: inspection.no_recent_writes.map(rebase),
      many_small_files: inspection.many_small_files.map(rebase),
    },
  };
}

/**
 * countedStarts finds, for a path of a machine's Overview in the page's terms, the nearest place at
 * or above it where a Filesystem the read counted starts, other than the Filesystem at `/`
 * (`resource`): undefined where that one holds the path. One the read did not count supplied no
 * figures, so the Filesystem at `/` holds its place.
 */
function countedStarts(resource: StorageResource, read: MachineUsage) {
  const uncounted = new Set(read.uncounted_filesystems.map((item) => item.storage_id));
  const starts = filesystemStarts(resource.filesystems, resource.id).filter((start) => !uncounted.has(start.filesystem.id));

  return (path: string): FilesystemStart | undefined => starts
    .filter((item) => path === item.path || path.startsWith(`${item.path}/`))
    .sort((left, right) => right.path.length - left.path.length)[0];
}

/**
 * machineLinks are the links of a machine's Overview: a folder at or inside the place where a
 * counted Filesystem starts (`startOf`) opens that Filesystem's own Overview of it, since the
 * machine's tree counts every volume where it starts; any other opens the Filesystem at `/`'s.
 */
function machineLinks(resource: StorageResource, state: RecordSearch, startOf: (path: string) => FilesystemStart | undefined): Links {
  const root = pageLinks("filesystem", resource, state);

  return {
    folder: (path) => {
      const start = startOf(path);
      if (!start) return root.folder(path);

      const inside = path === start.path ? "" : path.slice(start.path.length + 1);
      return resourceHref("filesystem", linkAddress(namedStorage(start.filesystem, resource.filesystems), inside), inside, state);
    },
  };
}

/**
 * machineTags scopes the Tags of a machine's Overview to every registered path on the machine's
 * Filesystems, `resource` being its Filesystem at `/`, each value opening the machine's own
 * Registered paths at `base`.
 */
function machineTags(resource: StorageResource, base: string, search: RecordSearch): TagScope {
  return {
    paths: (state) => recordHref({ inventory: search.inventory, view: "paths", ...state }, base),
    storageIDs: resource.filesystems?.map((filesystem) => filesystem.id) ?? [resource.id],
  };
}

/** UNCOUNTED_REASONS says why a machine's Overview left a Filesystem out. */
const UNCOUNTED_REASONS: Record<MachineUsage["uncounted_filesystems"][number]["reason"], string> = {
  no_inventory: "no inventory",
  names_only: "its listing has names only",
  same_place: "another Filesystem starts there",
};

/**
 * UncountedFilesystems names, as links, the Filesystems a machine's Overview did not count, each
 * with why: *Not counted: work, no inventory.*
 */
function UncountedFilesystems({ filesystems, uncounted }: { filesystems: StorageResource["filesystems"]; uncounted: MachineUsage["uncounted_filesystems"] }) {
  if (uncounted.length === 0) return null;

  return <p className="overview-note">
    Not counted: {uncounted.map((item, index) => {
      const filesystem = filesystems?.find((candidate) => candidate.id === item.storage_id);
      const boundary = filesystem && boundaryOf(filesystem, filesystems);
      const name = boundary ? <LocationLink className="overview-link" href={boundary.href}>{boundary.name}</LocationLink> : item.path;
      return <Fragment key={item.storage_id}>{index > 0 && "; "}{name}, {UNCOUNTED_REASONS[item.reason]}</Fragment>;
    })}.
  </p>;
}

/**
 * relativePath names a path from the scope that holds it: a Bucket prefix by the rest of its
 * key, a Filesystem path by the components below the scope directory.
 */
function relativePath(kind: Kind, path: string, scope: string) {
  if (kind === "bucket" || scope === "") return path.slice(scope.length);

  return path.slice(scope.length + 1);
}

/** PathText names a path, as printablePath writes it, and as a drill-down when the browser can address it. */
function PathText({ href, text, title }: { href: string | undefined; text: string; title?: string }) {
  return href
    ? <LocationLink className="overview-path font-mono" href={href} title={title && printablePath(title)}>{printablePath(text)}</LocationLink>
    : <span className="overview-path font-mono" title={title && printablePath(title)}>{printablePath(text)}</span>;
}

/**
 * PhoneFacts adds a folder row's secondary facts below 600 px, as one plain line, where the table
 * keeps only Folder and its value.
 */
function PhoneFacts({ facts }: { facts: (string | undefined)[] }) {
  const line = facts.filter((fact) => fact !== undefined).join(" · ");
  if (line === "") return null;

  return <div className="overview-mobile-facts">{line}</div>;
}

/**
 * FolderVolumes are the rows the Folders table gives other Filesystems of the machine: those that
 * start directly in the folder (`pinned`) and the folders that hold one deeper (`holders`).
 */
type FolderVolumes = { holders: string[]; pinned: PinnedVolume[] };

type ReportVolumeUnread = (key: string, unread: number | undefined) => void;

/** folderVolumes places a Filesystem's volumes for the Folders table of a path; a Bucket has none. */
function folderVolumes(kind: Kind, resource: StorageResource, path: string): FolderVolumes {
  if (kind !== "filesystem") return { holders: [], pinned: [] };

  const starts = filesystemStarts(resource.filesystems, resource.id);
  return { holders: foldersHoldingVolumes(starts, path), pinned: pinnedVolumes(starts, path, resource.filesystems) };
}

/**
 * FolderRows lists the folders here by this storage's own totals, in one value column: the
 * measure's, with its bar and share of the subtree, the largest first and one with no figure last;
 * the other measures are the row's hover and, on a phone, its quiet line. A folder where another Filesystem starts directly here is a pinned row of
 * that volume's own totals, first in name order and the one row for its place; a folder that
 * holds one deeper adds a quiet line, and one the Overview does not list is a row with no figures.
 * No volume enters the bars, shares or sizes. The files directly here end the table. A folder's
 * last write is of all its files, from the inventory's entries, so under a filter (`filtered`) it
 * says so. On a machine's Overview a folder held by another Filesystem (`startOf`) has no last
 * write or description from the entries, which are the Filesystem at `/`'s, and a folder where one
 * starts is never folded into Other.
 */
function FolderRows({ filtered, hints, kind, links, measure, overview, placed, reportVolumeUnread, sizeBasis, startOf, volumes }: { filtered: boolean; hints: PathUsage["hints"]; kind: Kind; links: Links; measure: OverviewMeasure; overview: PathUsage; placed: FolderVolumes; reportVolumeUnread: ReportVolumeUnread; sizeBasis: SizeBasis; startOf?: (path: string) => FilesystemStart | undefined; volumes: Volumes }) {
  const pinnedPaths = new Set(placed.pinned.map((volume) => volume.path));
  const amount = (child: PathUsage["children"][number]) => child.issue ? undefined : figure(sizeBasis, child.subtree, measure, child.estimated_storage_cost) ?? undefined;
  const listed = overview.children.filter((child) => kind === "bucket" || child.path === null || !pinnedPaths.has(child.path));
  const unlisted = placed.holders.filter((path) => !pinnedPaths.has(path) && !listed.some((child) => child.path === path));
  const starting = (child: PathUsage["children"][number]) => child.path !== null && startOf?.(child.path)?.path === child.path;
  const keep = (child: PathUsage["children"][number]) => child.issue != null || starting(child);
  const { leading, other } = foldFolders(listed.filter((child) => !keep(child)), amount);
  const children = [...leading, ...listed.filter(keep)].sort((left, right) => descending(amount(left), amount(right)));
  if (overview.inventory_id === null) throw new Error("Expected inventory usage");
  const level = useQuery(levelFoldersQuery(overview.storage_id, overview.inventory_id, overview.path)).data;
  // Bars are of the whole here, as the shares beside them are.
  const whole = figure(sizeBasis, overview.subtree, measure, overview.estimated_storage_cost);
  const truncated = overview.coverage === "truncated" && overview.unread_entries_only == null;
  const tone = measure === "objects" ? "files" as const : undefined;
  // Other of one folder is that folder, with its own estimate; the estimates of several are not added up here.
  const alone = other?.count === 1 ? other.rows[0] : undefined;
  // A file with several hard links counts once in each folder that holds a name of it, but once in the whole.
  const counts = [overview.direct.file_count, ...listed.filter((child) => !child.issue).map((child) => child.subtree.file_count)];
  const totalCount = overview.subtree.file_count;
  const overlap = sizeBasis === "allocated" && totalCount !== null && counts.every((count) => count !== null)
    && counts.reduce((total, count) => total + count, 0) > totalCount;

  return <>
    <table className="overview-table overview-folders">
      <thead>
        <tr>
          <th scope="col">Folder</th>
          <th aria-hidden className="overview-bar-cell" />
          <th className="overview-number" scope="col">{measure === "bytes" ? sizeHeading(sizeBasis) : MEASURE_NAMES[measure]}</th>
          <th className="overview-number overview-wide" scope="col">Share</th>
          <th className="overview-number overview-wide" scope="col">{filtered ? "Modified, all files" : "Modified"}</th>
        </tr>
      </thead>
      <tbody>
        {placed.pinned.map((volume) => <VolumeRow key={`volume:${volume.key}`} measure={sizedMeasure(measure)} reportUnread={reportVolumeUnread} volume={volume} />)}
        {children.map((child) => {
          // A folder whose name is not valid UTF-8 has no path (`UsageAddress`): its row has its
          // name and figures, and no link, volume, description or hint, which are all found by path.
          const path = child.path;
          const inside = kind === "filesystem" && path !== null ? volumes.inside(path) : [];
          const price = { bounded: bounded(child.estimated_storage_cost, truncated), cost: child.estimated_storage_cost };
          const share = shareLabel(amount(child) ?? null, figure(sizeBasis, overview.subtree, measure, overview.estimated_storage_cost));
          const entry = path === null || startOf?.(path) ? undefined : folderEntry(level, path);
          const description = entry?.description ?? (path === null ? undefined : overview.registered.find((row) => row.path === path)?.description);
          const written = entry?.subtree?.last_modified_at;
          const hint = path === null ? undefined : hints?.[path];
          const unavailable = child.issue === "nested_mount" ? "on another disk" : child.issue ? "unreadable" : undefined;

          return <tr key={path ?? `raw:${child.raw_key}`} title={unavailable ? undefined : otherTitle(sizeBasis, child.subtree, measure, truncated, price)}>
            <td className="overview-name">
              <div className="overview-name-line">
                <PathText href={path === null ? undefined : links.folder(path)} text={path === null ? child.display_name : relativePath(kind, path, overview.path)} />
                {hint && <HintChip value={hint} />}
              </div>
              {inside.length > 0 && <div className="overview-volumes"><VolumesInside canRead={volumes.canRead} className="" filesystems={inside} /></div>}
              {description && <div className="overview-description" title={description}>{description}</div>}
              <PhoneFacts facts={unavailable ? [unavailable] : [...phoneFacts(sizeBasis, child.subtree, measure, truncated, price), share === "—" ? undefined : `${share} share`, written ? `last write${filtered ? " of all files" : ""} ${relativeTime(written)}` : undefined]} />
            </td>
            <td className="overview-bar-cell"><Bar tone={tone} value={amount(child) ?? null} whole={whole} /></td>
            <td className="overview-number">{unavailable ?? <AmountText bound={truncated} measure={measure} part={child.subtree} price={price} sizeBasis={sizeBasis} />}</td>
            <td className="overview-number overview-dim overview-wide">{unavailable ? null : share}</td>
            <td className="overview-number overview-wide">{!unavailable && (written ? <RelativeTime value={written} /> : <span className="overview-dim">—</span>)}</td>
          </tr>;
        })}
        {unlisted.map((path) => <UnlistedFolderRow key={`unlisted:${path}`} kind={kind} links={links} overview={overview} path={path} volumes={volumes} />)}
        {other && <RemainderRow cost={alone?.estimated_storage_cost} label={otherLabel(measure, other.count)} whole={whole} measure={measure} overview={overview} part={other.subtree} sizeBasis={sizeBasis} unsummed={!alone} />}
        {overview.direct.file_count !== null && overview.direct.file_count > 0 && <RemainderRow cost={overview.direct.estimated_storage_cost} label="Files directly here" whole={whole} measure={measure} overview={overview} part={overview.direct} sizeBasis={sizeBasis} />}
      </tbody>
    </table>
    {sizeBasis === "allocated" && (other || overlap) && <p className="overview-note">
      {other && (measure === "bytes"
        ? "The smaller folders are added up, so they can count the same file more than once."
        : "Other adds up the folders it holds, so it can count the same file more than once.")}
      {other && overlap && " "}
      {overlap && vocabulary["hard-links"].sentence}
    </p>}
  </>;
}

/**
 * otherLabel names the folders folded past the leading ones: by size they are the smaller folders,
 * as `varve patterns` counts them, with no thousands separator; by files or cost, which rank by
 * another measure, they are Other.
 */
function otherLabel(measure: OverviewMeasure, count: number) {
  if (measure !== "bytes") return `Other, ${count.toLocaleString()} folders`;

  return count === 1 ? "+ 1 smaller folder" : `+ ${count} smaller folders`;
}

/**
 * HintChip is the folder's value of the tag that best tells the folders here apart, after its name.
 * It is never cut: a long name takes the ellipsis, and on a phone the chip wraps under the name.
 */
function HintChip({ value }: { value: string }) {
  return <span className="tag-chip overview-hint" title={value}><span className="tag-content"><span className="tag-value">{value}</span></span></span>;
}

/**
 * UnlistedFolderRow is a folder holding another Filesystem that the Overview does not list: its
 * own totals are not given, so it has none and no bar.
 */
function UnlistedFolderRow({ kind, links, overview, path, volumes }: { kind: Kind; links: Links; overview: PathUsage; path: string; volumes: Volumes }) {
  const unknown = <span className="overview-dim">—</span>;

  return <tr>
    <td className="overview-name">
      <div className="overview-name-line"><PathText href={links.folder(path)} text={relativePath(kind, path, overview.path)} /></div>
      <div className="overview-volumes"><VolumesInside canRead={volumes.canRead} className="" filesystems={volumes.inside(path)} /></div>
    </td>
    <td className="overview-bar-cell" />
    <td className="overview-number">{unknown}</td>
    <td className="overview-number overview-wide">{unknown}</td>
    <td className="overview-wide" />
  </tr>;
}

/**
 * VolumeRow is a folder where another Filesystem of the machine starts: that Filesystem's own size
 * or files, from its own Overview of its root once the row is on screen, marked as a separate
 * volume excluded from this total, with no bar or share, since none of its figures are this
 * Filesystem's. A volume with no inventory in use has its root's last refresh instead; one with
 * neither, or whose read failed otherwise, has a dash, even when that refresh is already cached.
 */
function VolumeRow({ measure, reportUnread, volume }: { measure: MeasureKey; reportUnread: ReportVolumeUnread; volume: PinnedVolume }) {
  const [rowRef, seen] = useSeen<HTMLTableRowElement>();
  const unfailed = useUnfailed();
  const read = usageQuery(volume.boundary.filesystem.id, "");
  const root = useQuery({ ...read, enabled: seen && unfailed(read.queryKey), retry: false });
  const record = pathRecordQuery(volume.boundary.filesystem.id, "");
  const recorded = useQuery({ ...record, enabled: inventoryRequired(root.error) && unfailed(record.queryKey), retry: false });
  const fallback = inventoryRequired(root.error) && recorded.isSuccess ? recorded.data : undefined;
  const refreshed = volumeSize(volume.boundary.name, fallback);

  const size = root.isSuccess ? root.data.subtree : refreshed && { file_count: refreshed.files, size_bytes: refreshed.bytes, allocated_bytes: refreshed.allocated };
  const truncated = root.isSuccess ? root.data.coverage === "truncated" && root.data.unread_entries_only == null
    : fallback?.coverage === "truncated" && fallback.unread_entries_only == null;
  const diskNote = otherDiskNote(root.isSuccess ? nestedMounts(root.data) : fallback?.exclusions?.nested_mount ?? 0);
  const source = root.isSuccess ? `From the filesystem ${volume.boundary.name} · observed ${relativeTime(root.data.observed_at)}` : refreshed?.source;

  const unread = size ? (root.isSuccess ? root.data.unread_entries_only : fallback?.unread_entries_only) : undefined;
  const id = volume.boundary.filesystem.id;
  useEffect(() => {
    if (unread == null) return;
    reportUnread(id, unread);
    return () => reportUnread(id, undefined);
  }, [id, reportUnread, unread]);

  return <tr ref={rowRef}>
    <td className="overview-name">
      <div className="overview-name-line">
        <LocationLink aria-label={`Open filesystem ${volume.boundary.name}`} className="overview-path font-mono" href={volume.boundary.href}>{volume.name}</LocationLink>
      </div>
      <div className="overview-volumes"><BoundaryNote boundary={volume.boundary} text="Separate volume · excluded from this total" /></div>
      <PhoneFacts facts={size ? phoneFacts("allocated", size, measure, truncated) : []} />
    </td>
    <td className="overview-bar-cell" />
    <td className="overview-number">
      {size
        ? <span title={[source, diskNote, otherTitle("allocated", size, measure, truncated)].filter((fact) => fact !== undefined).join(" · ")}><AmountText bound={truncated} measure={measure} part={size} sizeBasis="allocated" /></span>
        : <span className="overview-dim">—</span>}
    </td>
    <td className="overview-number overview-wide" />
    <td className="overview-wide" />
  </tr>;
}

/**
 * RemainderRow is a muted row of files no folder row shows: the folders folded into Other, or the
 * files directly here, with their own estimate (`cost`). Under Cost, the folders of an Other whose
 * estimates are not added up (`unsummed`) say so in place of an amount.
 */
function RemainderRow({ cost, label, measure, overview, part, sizeBasis, unsummed = false, whole }: { cost?: PathUsage["estimated_storage_cost"]; label: string; measure: OverviewMeasure; overview: PathUsage; part: Measure; sizeBasis: SizeBasis; unsummed?: boolean; whole: number | null }) {
  const truncated = overview.coverage === "truncated" && overview.unread_entries_only == null;
  const price = cost === undefined ? undefined : { bounded: bounded(cost, truncated), cost };
  const share = shareLabel(figure(sizeBasis, part, measure, cost), figure(sizeBasis, overview.subtree, measure, overview.estimated_storage_cost));

  return <tr title={otherTitle(sizeBasis, part, measure, truncated, price)}>
    <td className="overview-name">
      {label}
      <PhoneFacts facts={[...phoneFacts(sizeBasis, part, measure, truncated, price), share === "—" ? undefined : `${share} share`]} />
    </td>
    <td className="overview-bar-cell"><Bar muted value={figure(sizeBasis, part, measure, cost)} whole={whole} /></td>
    <td className="overview-number">{unsummed && measure === "cost" ? <span className="overview-dim">not worked out</span> : <AmountText bound={truncated} measure={measure} part={part} price={price} sizeBasis={sizeBasis} />}</td>
    <td className="overview-number overview-dim overview-wide">{share}</td>
    <td className="overview-wide" />
  </tr>;
}

/** WherePanel is the Folders panel, beside Tags: a note in place of the rows where the answer is `totals_only`. */
function WherePanel({ asked, control, note, ...props }: { asked: string; control?: ReactNode; filtered: boolean; hints: PathUsage["hints"]; kind: Kind; links: Links; measure: OverviewMeasure; note?: ReactNode; overview: PathUsage; placed: FolderVolumes; reportVolumeUnread: ReportVolumeUnread; sizeBasis: SizeBasis; startOf?: (path: string) => FilesystemStart | undefined; volumes: Volumes }) {
  const canWrite = useCanWrite();
  return <Panel control={control} id="overview-where" span={8} title="Folders">
    {note}
    {props.overview.path !== asked && <p className="overview-note">Showing <code>{relativePath(props.kind, props.overview.path, asked)}</code>, the only folder at this level.</p>}
    {/* The stored totals above an unregistered folder count it whole, without its folders. A count
        registers a folder this large, but none of a truncated inventory by its objects: registering it does. */}
    {props.overview.totals_only
      ? <p className="overview-note">The folders and files in this folder are not listed: it is counted whole, from the stored totals of the registered path above it.{canWrite && (props.overview.coverage === "full" ? " Run an inventory analysis to list them." : " Register this folder to list them.")}</p>
      : <FolderRows {...props} />}
  </Panel>;
}

/** registeredLabel names a row by its place relative to the scope, which may hold it. */
function registeredLabel(kind: Kind, path: string, scope: string) {
  if (path === "") return kind === "bucket" ? "Bucket root" : "Filesystem root";
  if (path === scope) return "This folder";
  const inside = kind === "bucket" || scope === "" ? path.startsWith(scope) : path.startsWith(`${scope}/`);

  return inside ? relativePath(kind, path, scope) : path;
}

/** Owner is the nearest registered path above an Overview's path: it holds the Overview's `unregistered` files. */
type Owner = { path: string; description: string | null };

/**
 * ownedRows are the Overview's registered paths with the owner above its path, when it holds files
 * here, as one more row: its own files are those no registered path here holds, and all of the
 * path's files are under it. The rows rank by their own figure in the measure, unknown last.
 */
function ownedRows(sizeBasis: SizeBasis, overview: PathUsage, owner: Owner | null | undefined, measure: MeasureKey): PathUsage["registered"] {
  const rows = !owner || overview.unregistered.file_count === null || overview.unregistered.file_count === 0
    ? [...overview.registered]
    : [...overview.registered, { path: owner.path, description: owner.description, own: overview.unregistered, subtree: overview.subtree }];

  return rows.sort((left, right) => descending(figure(sizeBasis, left.own, measure) ?? undefined, figure(sizeBasis, right.own, measure) ?? undefined));
}

/**
 * RegisteredRows lists the registered paths here in the measure; under files the own column counts
 * files, so no separate Own files column repeats it. Files no registered path here holds belong to
 * the nearest registered path above, read only when there are such files and the path has something
 * above it; while it is unknown, nothing is said of the files it would hold.
 */
function RegisteredRows({ kind, links, measure, overview, sizeBasis, storageID }: { kind: Kind; links: Links; measure: MeasureKey; overview: PathUsage; sizeBasis: SizeBasis; storageID: string }) {
  const needed = overview.path !== "" && overview.unregistered.file_count !== null && overview.unregistered.file_count > 0;
  const above = useQuery({ ...nearestPathQuery(storageID, pathAbove(kind, overview.path)), enabled: needed });
  const owner = !needed ? null : above.isSuccess && above.fetchStatus === "idle" ? above.data : undefined;
  const registered = ownedRows(sizeBasis, overview, owner, measure);
  const truncated = overview.coverage === "truncated" && overview.unread_entries_only == null;
  // Bars are of the whole here, as Share is.
  const whole = figure(sizeBasis, overview.subtree, measure);
  const width = (value: number) => ({ width: `${whole ? Math.min(100, (value / whole) * 100) : 0}%` });
  const ownHeader = measure === "bytes" ? (sizeBasis === "allocated" ? "Own on disk" : "Own size") : "Own files";

  return <>
    <table className="overview-table">
      <thead>
        <tr>
          <th scope="col">Registered path</th>
          <th aria-hidden className="overview-bar-cell" />
          <th className="overview-number" scope="col">{ownHeader}</th>
          <th className="overview-number" scope="col">Share</th>
          <th className="overview-number" scope="col">{measure === "bytes" ? "With children" : "Files with children"}</th>
          {measure === "bytes" && <th className="overview-number" scope="col">Own files</th>}
        </tr>
      </thead>
      <tbody>
        {registered.map((row) => {
          const subtree = figure(sizeBasis, row.subtree, measure);
          const own = figure(sizeBasis, row.own, measure);

          return <tr key={row.path}>
            <td className="overview-name">
              <div className="overview-name-line">
                <PathText href={kind === "filesystem" || row.path === "" || row.path.endsWith("/") ? links.folder(row.path) : undefined} text={registeredLabel(kind, row.path, overview.path)} title={row.path} />
              </div>
              {row.description && <div className="overview-description" title={row.description}>{row.description}</div>}
              {sizeBasis === "allocated" && measure === "bytes" && <PhoneFacts facts={[`${apparentSizeFact(sizeLabel(row.own.size_bytes, truncated))} own`, `${sizeLabel(row.subtree.size_bytes, truncated)} with children`]} />}
            </td>
            <td className="overview-bar-cell">
              <span aria-hidden className="overview-track overview-stack">
                {subtree ? <span className="overview-fill" data-tone="inclusive" style={width(subtree)} /> : null}
                {own ? <span className="overview-fill" style={width(own)} /> : null}
              </span>
            </td>
            <td className="overview-number" title={measure === "bytes" ? otherTitle(sizeBasis, row.own, measure, truncated) : undefined}><AmountText bound={truncated} measure={measure} part={row.own} sizeBasis={sizeBasis} /></td>
            <td className="overview-number overview-dim">{shareLabel(own, figure(sizeBasis, overview.subtree, measure))}</td>
            <td className="overview-number overview-dim" title={measure === "bytes" ? otherTitle(sizeBasis, row.subtree, measure, truncated) : undefined}><AmountText bound={truncated} measure={measure} part={row.subtree} sizeBasis={sizeBasis} /></td>
            {measure === "bytes" && <td className="overview-number">{countLabel(row.own.file_count, truncated)}</td>}
          </tr>;
        })}
      </tbody>
    </table>
    <p className="overview-note">
      {ownHeader} leaves out registered children, so rows do not count anything twice.
      {owner === null && overview.unregistered.file_count !== null && overview.unregistered.file_count > 0 && figure(sizeBasis, overview.unregistered, "bytes") !== null && ` ${sizeLabel(figure(sizeBasis, overview.unregistered, "bytes"), truncated)} sits under no registered path.`}
    </p>
  </>;
}

/** WrittenAt is a last write's age from now, as every age on the page says it, or a dash for none. */
function WrittenAt({ value }: { value: string | null | undefined }) {
  return value ? <RelativeTime value={value} /> : <span className="overview-dim">—</span>;
}

/** FileTable lists the largest files here, each by its path, or its name where its path is not UTF-8. */
function FileTable({ files, sizeBasis }: { files: NonNullable<PathUsage["largest_files"]>; sizeBasis: SizeBasis }) {
  return <table className="overview-table">
    <thead><tr><th scope="col">File</th><th className="overview-number" scope="col">{sizeHeading(sizeBasis)}</th><th className="overview-number" scope="col">Modified</th></tr></thead>
    <tbody>
      {files.map((file) => <tr key={file.path ?? file.raw_key}>
        <td className="overview-name">
          <div className="overview-name-line"><PathText href={undefined} text={file.path ?? file.display_name} title={file.path ?? file.display_name} /></div>
          {sizeBasis === "allocated" && <PhoneFacts facts={[apparentSizeFact(formatBytes(file.size_bytes))]} />}
        </td>
        <td className="overview-number" title={sizeBasis === "allocated" ? sizeFacts(sizeBasis, formatBytes(file.size_bytes), formatBytes(file.allocated_bytes ?? null)) : undefined}>{formatBytes(sizeBasis === "allocated" ? file.allocated_bytes ?? null : file.size_bytes)}</td>
        <td className="overview-number"><WrittenAt value={file.last_modified_at} /></td>
      </tr>)}
    </tbody>
  </table>;
}

/**
 * FolderTable lists folders of the analysis, each a drill-down where its path is UTF-8, else its
 * name. An allocated storage's folders are by their space on disk where any has it, else by their length
 * under an Apparent size heading. When the inspection scope is unknown, a row keeps its full path.
 */
function FolderTable({ bound, empty, folders, kind, links, scope, sizeBasis, sizeOrder = true }: { bound: boolean; empty: string; folders: NonNullable<PathUsage["inspection"]>["no_description"]; kind: Kind; links: Links; scope: string | null; sizeBasis: SizeBasis; sizeOrder?: boolean }) {
  if (folders.length === 0) return <p className="overview-note">{empty}</p>;

  const basis = rowBasis(sizeBasis, folders.map((folder) => folder.subtree));
  const ranked = sizeBasis === "allocated" && sizeOrder
    ? [...folders].sort((left, right) => descending(bytesOf(left.subtree, basis) ?? undefined, bytesOf(right.subtree, basis) ?? undefined))
    : folders;

  return <table className="overview-table">
    <thead>
      <tr>
        <th scope="col">Folder</th>
        <th className="overview-number" scope="col">{basisName(sizeBasis, basis)}</th>
        <th className="overview-number" scope="col">Files</th>
        <th className="overview-number" scope="col">Modified</th>
      </tr>
    </thead>
    <tbody>
      {ranked.map((folder) => <tr key={folder.path ?? folder.raw_key}>
        <td className="overview-name">
          <div className="overview-name-line">{folder.path === null
            ? <PathText href={undefined} text={folder.display_name} />
            : <PathText href={links.folder(folder.path)} text={scope === null ? folder.path : relativePath(kind, folder.path, scope)} title={folder.path} />}</div>
          {basis === "allocated" && <PhoneFacts facts={[apparentSizeFact(sizeLabel(folder.subtree.size_bytes, bound))]} />}
        </td>
        <td className="overview-number" title={sizeFacts(sizeBasis, sizeLabel(folder.subtree.size_bytes, bound), sizeLabel(folder.subtree.allocated_bytes, bound))}>{sizeLabel(bytesOf(folder.subtree, basis), bound)}</td>
        <td className="overview-number">{countLabel(folder.subtree.file_count, bound)}</td>
        <td className="overview-number"><WrittenAt value={folder.last_modified_at} /></td>
      </tr>)}
    </tbody>
  </table>;
}

/**
 * describedLine is the size under a description here: its bytes, with their
 * share of the size here when there are any.
 */
function describedLine(sizeBasis: SizeBasis, described: Measure, subtree: Measure) {
  const bytes = figure(sizeBasis, described, "bytes");
  const whole = figure(sizeBasis, subtree, "bytes");
  if (bytes === 0) return "0 B under a description";
  if (bytes !== null && bytes === whole) return `All ${formatBytes(bytes)} here is under a description`;

  return `${formatBytes(bytes)} (${shareLabel(bytes, whole)}) under a description`;
}

type LookTab = "largest" | FolderList;

/**
 * LookPanel is Worth a look: where the analysis gives them, the largest files with the share the
 * largest 1% hold; and folders with no recent write or many small files from the machine or
 * filtered analysis, or from the entries pages on unfiltered storage. An empty list names the
 * folders it looked at, since the analysis looks at some levels only and leaves out a folder
 * holding a file with no date.
 */
function LookPanel({ filtered, inspectionScope, kind, links, machine, overview, panels, sizeBasis }: { filtered: boolean; inspectionScope?: string | null; kind: Kind; links: Links; machine: boolean; overview: PathUsage; panels: PathUsage | undefined; sizeBasis: SizeBasis }) {
  const [chosen, setTab] = useState<LookTab>();
  const largest = panels?.largest_files;
  const inspection = panels?.inspection;
  const useInspection = machine || filtered;
  const names: [LookTab, string][] = [
    ...largest ? [["largest", "Largest files"] as [LookTab, string]] : [],
    ...useInspection && !inspection ? [] : [["quiet", "No recent writes"], ["small", "Many small files"]] as [LookTab, string][],
  ];
  if (names.length === 0) return null;

  // A folder list read from the entries pages reads each folder, so it waits to be chosen.
  const tab = names.some(([name]) => name === chosen) ? chosen : names[0][0] === "largest" || useInspection ? names[0][0] : undefined;
  const topShare = panels?.largest_one_percent_size_bytes;
  const scope = inspectionPath(overview, panels, inspectionScope);
  const inspectionBound = savedSizeBound(panels ?? overview);

  return <Panel id="overview-look" span={12} title="Worth a look">
    <Tabs<LookTab> label="Worth a look" names={names} onChange={setTab} selected={tab} />
    {tab === "largest" && largest && <>
      {topShare != null && overview.subtree.size_bytes !== null && (machine || overview.subtree.size_bytes > 0) && <p className="overview-takeaway">The largest 1% of files hold about {shareLabel(topShare, overview.subtree.size_bytes)} of the {basisName(sizeBasis, "length").toLowerCase()}.</p>}
      <FileTable files={largest} sizeBasis={sizeBasis} />
    </>}
    {(tab === "quiet" || tab === "small") && !useInspection && <FolderLists href={links.folder} kind={kind} list={tab} name={(path) => relativePath(kind, path, overview.path)} overview={overview} sizeBasis={sizeBasis} />}
    {tab === "quiet" && useInspection && inspection && <>
      <FolderTable bound={inspectionBound} empty="None of the folders looked at has gone 30 days without a write, leaving out any that hold a file with no date." folders={inspection.no_recent_writes} kind={kind} links={links} scope={scope} sizeBasis={sizeBasis} />
      {inspection.no_recent_writes.length > 0 && <p className="overview-note">Nothing written for 30 days or more. Reads are not visible here.</p>}
    </>}
    {tab === "small" && useInspection && inspection && <FolderTable bound={inspectionBound} empty="None of the folders looked at has 100 or more files averaging under 64 KiB." folders={inspection.many_small_files} kind={kind} links={links} scope={scope} sizeBasis={sizeBasis} sizeOrder={false} />}
    {inspection?.capped && useInspection && tab !== "largest" && <p className="overview-note">{vocabulary["folders-capped"].sentence}</p>}
  </Panel>;
}

/** inspectionPath is the path the analysis's folders are named under: the panels', else the one asked for, else null when it is unknown. */
function inspectionPath(overview: PathUsage, panels: PathUsage | undefined, inspectionScope: string | null | undefined) {
  return panels?.panel_path ?? (inspectionScope === undefined ? overview.path : inspectionScope);
}

/**
 * Undescribed is In the record's size under a description, from the analysis, and the folders
 * holding files under none, each opening Files. Where everything here is under one, no folder
 * list follows.
 */
function Undescribed({ inspectionScope, kind, links, overview, panels, sizeBasis }: { inspectionScope?: string | null; kind: Kind; links: Links; overview: PathUsage; panels: PathUsage | undefined; sizeBasis: SizeBasis }) {
  const inspection = panels?.inspection;
  const described = panels?.described;
  if (!inspection || !described) return null;

  const all = figure(sizeBasis, described, "bytes") === figure(sizeBasis, overview.subtree, "bytes");
  const folders = inspection.no_description;
  return <RecordPart title="Under a description">
    <p className="overview-takeaway">{describedLine(sizeBasis, described, overview.subtree)}</p>
    {folders.length > 0 && <p className="overview-note">Folders holding files with no description:</p>}
    {(folders.length > 0 || !all) && <FolderTable bound={savedSizeBound(panels)} empty="None of the folders looked at holds a file with no description." folders={folders} kind={kind} links={links} scope={inspectionPath(overview, panels, inspectionScope)} sizeBasis={sizeBasis} />}
    {folders.length > 0 && <p className="overview-note">{vocabulary["no-description"].sentence} No description does not mean unused.</p>}
    {inspection.capped && folders.length > 0 && <p className="overview-note">{vocabulary["folders-capped"].sentence}</p>}
  </RecordPart>;
}

/**
 * Total is one cell of the totals strip, all alike: a large figure whose unit is small, an
 * optional bar, and one quiet line saying what the figure is. The figure carries no share or
 * aside unless the share is the figure; the rest is the cell's hover.
 */
function Total({ bar, children, detail, info, title }: { bar?: ReactNode; children: ReactNode; detail: string; info?: string; title?: string }) {
  return <div className="overview-total" title={title}>
    <span className="overview-total-value">{children}</span>
    {bar}
    <span className="overview-total-detail">{detail}</span>
    {/* What the figure is and leaves out, in full, for the pointer and the keyboard alike. */}
    {info && <Hint title={info}><button aria-label="About this estimate" className="overview-info" type="button"><Info aria-hidden /></button></Hint>}
  </div>;
}

/**
 * DiskTotal is the volume holding a Filesystem's root as its listing measured it, led by what can
 * be acted on: the space the listing's user could still write, as available, and its share of the
 * volume; then a bar of its space in use (total less free), reserved for the system (free but not
 * available) and available, each at its share of the volume. Reserved space is never counted as
 * used. Where the measurements do not divide the volume so, as under a quota whose free space
 * exceeds the total, the cell keeps the reported figures with no bar. The bar does not split use
 * into these files and the rest, since their size counts every clone; it is never summed
 * across Filesystems, which may share one pool.
 */
function DiskTotal({ space }: { space: MeasuredSpace }) {
  const total = space.total_bytes;
  const available = space.available_bytes;
  const partitions = space.free_bytes <= total && available <= space.free_bytes;
  const used = total - space.free_bytes;
  const reserved = space.free_bytes - available;
  const figures = partitions
    ? `${formatBytes(used)} in use, ${formatBytes(available)} available${reserved > 0 ? `, ${formatBytes(reserved)} reserved for the system` : ""}, of ${formatBytes(total)}`
    : `${formatBytes(available)} available, ${formatBytes(space.free_bytes)} free, of ${formatBytes(total)}`;
  const title = `The volume holding this Filesystem, when the inventory measured it: ${figures}. The files' size counts a hard-linked file once and each clone in full. A shared folder or bind mount reports the volume behind it, which other Filesystems may share.`;
  const parts: StripPart[] = [
    { key: "used", label: `In use: ${formatBytes(used)}`, step: 0, value: used },
    { key: "reserved", label: `Reserved for the system: ${formatBytes(reserved)}`, muted: true, step: 2, value: reserved },
    { key: "available", label: `Available: ${formatBytes(available)}`, muted: true, step: 0, value: available },
  ];
  const bar = partitions ? <Strip label={figures} parts={parts} size="small" /> : undefined;

  return <Total bar={bar} detail={`${shareLabel(available, total)} of ${formatBytes(total)}`} title={title}>
    <SizeText value={formatBytes(available)} /><span className="meta dim"> available</span>
  </Total>;
}

/**
 * RecentTotal is the share of the files here modified in the 30 days before the listing: of a
 * Filesystem's space on disk, a Bucket's size, or the files under the Files measure or where the
 * ages give a Filesystem no space on disk; the amount is its hover. Where no file is recent it says
 * nothing was modified, or no known changes where some file has no usable date.
 */
function RecentTotal({ recent }: { recent: RecentWrites }) {
  if (recent.files === 0) return <Total detail="in the last 30 days">{recent.unknown ? "No known recent changes" : "Nothing modified"}</Total>;

  return <Total detail={recent.basis === "files" ? "of files modified in 30 days" : "modified in the last 30 days"} title={recentTitle(recent)}>
    {recent.share}
  </Total>;
}

/**
 * TotalsStrip is the size and count of every file at or under the path, as the Overview gives them,
 * a Filesystem's size being its space on disk, with its apparent size in the hover; then, from the
 * analysis where it gives them, the typical file, a priced Bucket's monthly estimate at the list
 * price of the region it names or the available space of the volume holding a Filesystem, and the
 * share modified in the last 30 days. Every cell follows Total's one rule. Under a filter (`filtered`)
 * the size says so, and every figure is of the files the filters keep. `slim` is the strip as one
 * quiet line, the cost's notes its hover; while the analysis is read (`waiting`) the line holds
 * the place of what it adds.
 */
function TotalsStrip({ combined, filtered, kind, measure, overview, panels, sizeBasis, slim, waiting }: { combined?: boolean; filtered: boolean; kind: Kind; measure: MeasureKey; overview: PathUsage; panels: PathUsage | undefined; sizeBasis: SizeBasis; slim?: { costNotes: string }; waiting?: boolean }) {
  const { estimated_storage_cost: cost, subtree } = overview;
  const pricing = overview.pricing;
  const space = kind === "filesystem" ? panels?.space : undefined;
  const median = panels?.median_bytes;
  const recent = recentWrites(panels?.ages, subtree, measure, sizeBasis);
  const cells = 2 + (pricing || space ? 1 : 0) + (recent ? 1 : 0);
  const truncated = overview.coverage === "truncated" && overview.unread_entries_only == null;
  const sized = sizeBasis === "allocated" ? ON_DISK.toLowerCase() : "size";
  const files = subtree.file_count === 1 ? "file" : "files";

  return <section aria-label="Totals" className={slim ? "overview-totals" : "panel overview-totals"} data-cells={cells > 2 ? cells : undefined} data-slim={slim ? "" : undefined}>
    <Total detail={filtered ? `${sized} · filtered` : sized} title={sizeBasis === "allocated" ? sizeFacts(sizeBasis, sizeLabel(subtree.size_bytes, truncated), sizeLabel(subtree.allocated_bytes, truncated)) : undefined}>
      <SizeText value={sizeLabel(figure(sizeBasis, subtree, "bytes"), truncated)} />
    </Total>
    <Total detail={median != null ? `${files} · typical ${combined ? "about " : ""}${formatBytes(median)}${lengthWords(sizeBasis)}` : files}>
      {countLabel(subtree.file_count, truncated)}
    </Total>
    {pricing && <Total detail={slim ? `est. at ${pricing.region} list price` : `${pricing.region} list price`} info={slim?.costNotes || undefined}>
      <UsdText bounded={bounded(cost, truncated)} cost={cost} />{cost?.monthly_usd != null && <span className="meta dim"> / month</span>}
    </Total>}
    {!pricing && space && <DiskTotal space={space} />}
    {recent && <RecentTotal recent={recent} />}
    {slim && !recent && waiting && <Skeleton className="overview-total-waiting" />}
  </section>;
}

function nestedMounts(overview: PathUsage) {
  return overview.nested_mount_count ?? 0;
}

/** unreadInventoryText describes unread entries whose count qualifies the inventory's measurements. */
function unreadInventoryText(unread: number) {
  return `${unread.toLocaleString()} ${unread === 1 ? "entry" : "entries"} could not be read in this inventory.`;
}

/**
 * unavailablePartText says why a panel's part is not shown (`unavailable_parts`): a path counted
 * whole has its totals alone, and a timeline of a large path is counted by the month or coarser.
 */
function unavailablePartText(part: UsagePart, answer: PathUsage) {
  if (answer.totals_only) return "Not shown: this path is counted whole, from the stored totals of the registered path above it.";
  if (part === "timeline") return "This timeline unit is not shown: this path holds too many files to count them by it. A month or coarser is.";
  return "Not shown: this path holds too many files to read them one by one.";
}

/**
 * StoredFiguresNote says what an answer from a path's stored totals leaves out: the parts it
 * does not hold (`unavailable_parts`) and the folders past those it lists (`children_left_out`).
 */
function StoredFiguresNote({ overview, panels }: { overview: PathUsage; panels: PathUsage | undefined }) {
  const parts = panels?.unavailable_parts ?? [];
  const left = overview.children_left_out;
  if (parts.length === 0 && !left) return null;
  const names: Partial<Record<UsagePart, string>> = {
    largest_files: "the largest files", median_bytes: "the median size", largest_one_percent_size_bytes: "the share of the largest 1%",
    inspection: "the folders worth a look", hints: "the folder hints", timeline: "this timeline unit", panel_path: "the single folder below",
    ages: "the file ages", size_bands: "the file sizes", types: "the file types",
  };
  const missing = parts.map((part) => names[part] ?? part.replaceAll("_", " "));
  // A path counted whole has its totals alone, from the stored totals of the registered path above it.
  const why = overview.totals_only
    ? "This path is counted whole, from the stored totals of the registered path above it."
    : "This path holds too many files to read them one by one; the rest is from its stored totals.";
  // Under a listing that left something out, what the folders hold is a lower bound.
  const atLeast = overview.coverage === "truncated" && overview.unread_entries_only == null ? "at least " : "";
  return <>
    {missing.length > 0 && <p className="overview-note">Not shown: {missing.join(", ")}. {why}</p>}
    {left && <p className="overview-note">{left.folder_count.toLocaleString()} more {left.folder_count === 1 ? "folder holds" : "folders hold"} {atLeast}{formatBytes(left.subtree.size_bytes)}.</p>}
  </>;
}

/** CoverageNote explains what the inventory's coverage means for this Overview's figures. */
function CoverageNote({ overview }: { overview: PathUsage }) {
  if (overview.coverage !== "truncated") return null;

  if (overview.unread_entries_only != null) {
    return <p className="overview-note">{unreadInventoryText(overview.unread_entries_only)}</p>;
  }

  const unread = overview.unread_entries;
  const count = `${unread.toLocaleString()} ${unread === 1 ? "entry" : "entries"}`;

  return <p className="overview-note">
    Inventory incomplete. Figures are lower bounds.
    {unread > 0 && ` ${count} in this storage could not be read. ${unread === 1 ? "It and everything under it" : "They and everything under them"} are excluded.`}
  </p>;
}

/**
 * MeasureSwitch chooses what the whole Overview measures, at the right of the page's view control:
 * Size, Files, and Cost where the Overview of `storageID` at `relativePath` names a price line. It reads
 * that from the page's own read, which it never makes itself: until the read has succeeded there is
 * no Cost, and a Cost the URL asks for reads as Size. The choice is the URL's `measure`, on this
 * page's address `base`, so every drill-down keeps it; switching reads nothing.
 */
export function MeasureSwitch({ base, relativePath, search, storageID }: { base: string; relativePath: string; search: RecordSearch; storageID: string }) {
  const router = useRouter();
  const filters = namesObject(storageID, relativePath) ? overviewFilters(search) : undefined;
  const read = useQuery({ ...pageQuery(storageID, relativePath, filters), enabled: false });
  const answer = read.isSuccess ? read.data : undefined;
  const measure = pageMeasure(search, answer);
  const hasCost = priced(answer);
  const measures: OverviewMeasure[] = hasCost ? ["bytes", "objects", "cost"] : ["bytes", "objects"];
  const named = { bytes: undefined, objects: "files", cost: "cost" } as const;
  const choose = (value: OverviewMeasure) => navigateTo(router, recordHref({ ...overviewState(search), measure: named[value] }, base));

  return <ToggleGroup aria-label={hasCost ? "Measure" : "Size or files"} className="segmented" value={[measure]} onValueChange={(value) => { if (value[0]) choose(value[0] as OverviewMeasure); }}>
    {measures.map((value) => <Toggle className="segment" key={value} value={value}>
      {value === "bytes" ? "Size" : value === "objects" ? "Files" : "Cost"}
    </Toggle>)}
  </ToggleGroup>;
}

/** queryRefused says whether a read failed because the server refused the files query it was sent. */
function queryRefused(error: unknown): error is APIFailure {
  return error instanceof APIFailure && error.body.details?.field === "query";
}

/** inventoryRequired says whether a read failed because the storage has no inventory in use. */
function inventoryRequired(error: unknown) {
  return error instanceof APIFailure && error.code === "INVENTORY_REQUIRED";
}

/**
 * StorageOverview is a dashboard of one Bucket path or Filesystem directory in its inventory in
 * use (`getUsage`); a Filesystem's files are its objects. Its search bar holds the files query,
 * `o.q`, sent as `query`; drilling into a folder, or clicking a tag value, band, type or date,
 * stays on this page as a link that writes its terms into that query, so the query lives in the
 * URL and Back undoes each change. A plain read (`pageQuery`) gives the figures and folders, and one read with the
 * parts the page shows fills the panels. A big storage folder loads three breakdowns on demand.
 * Under a filter, the parts read also gives the filtered figures and folders. It reads no live
 * storage or add up the figures. On a machine's page `resource` is its Filesystem at `/`, whose
 * `filesystems` are the
 * machine's, and the filters stay on the machine's page; where a server refuses the machine's
 * route, the page reads that Filesystem's.
 */
export function StorageOverview({ asks = false, kind, machine, noInventory, relativePath, resource, search, sectionLabel, where: stripWhere = locationWhere(kind, resource, relativePath) }: {
  /**
   * A location's lens: the totals are one line, Ask this record leads with the storage's pinned
   * views, the folders follow, and every other panel is folded to one row.
   */
  asks?: boolean;
  /** Ignored: the Overview is the inventory's dashboard and offers no live listing in its place. */
  controls?: React.ReactNode;
  noInventory?: React.ReactNode;
  kind: Kind;
  /** The ID of the machine whose page this is, at its root, with `resource` its Filesystem at `/`. */
  machine?: string;
  /** Accessible label for the dashboard section. */
  sectionLabel?: string;
  relativePath: string;
  resource: StorageResource;
  search: RecordSearch;
  /** Where the Overview looks, which its scope strip names; the location by default. */
  where?: ScopeWhere;
}) {
  const canWrite = useCanWrite();
  const [volumeUnread, setVolumeUnread] = useState<Record<string, number>>({});
  const { featuredTags } = useStorageDisplay(asks ? resource.id : undefined);
  const reportVolumeUnread = useCallback<ReportVolumeUnread>((key, unread) => {
    setVolumeUnread((previous) => {
      if (previous[key] === unread) return previous;
      const next = { ...previous };
      if (unread === undefined) delete next[key];
      else next[key] = unread;
      return next;
    });
  }, []);

  // The router's href keeps the path encoded, as its pathname does not.
  const page = useRouterState({ select: (state) => state.location.href.split(/[?#]/, 1)[0] });
  const filters = overviewFilters(search);
  const filtering = filterLinks(search, page);
  const filtered = filters.query.trim() !== "";
  const machineRead = useMachineRead(machine, filters, filtered);
  const combined = machineRead.combined;
  const machineOverview = combined && machinePageOverview(combined, resource.id);
  const object = namesObject(resource.id, relativePath);
  const plain = useQuery({ ...pageQuery(resource.id, relativePath, object ? filters : undefined), enabled: machineRead.storage });
  const canReadParts = machineRead.storage && !object;
  const visit = useId();
  const confirmed = plain.isSuccess && plain.isFetchedAfterMount ? plain.data : undefined;
  const plainID = confirmed?.inventory_id;
  const big = canReadParts && isBigOverview(confirmed);
  const withoutResolution = { ...filters, resolution: undefined };
  const [recovered, setRecovered] = useState<ReadonlySet<string>>(() => new Set());
  const attempted = useRef(new Set<string>());
  const partsQuery = overviewPartsQuery(resource.id, relativePath, big ? bigPageParts(kind) : pageParts, big ? withoutResolution : filters);
  const recoveryKey = JSON.stringify([plainID, partsQuery.queryKey]);
  const currentRead = [visit, plainID, recovered.has(recoveryKey)] as const;
  const parts = useQuery({
    ...partsQuery,
    queryKey: [...partsQuery.queryKey, ...currentRead],
    enabled: canReadParts && confirmed !== undefined,
    retry: false,
  });
  // The fallback still has to agree with the unfiltered read before it can supply figures.
  const fallbackQuery = pageQuery(resource.id, relativePath, filters);
  const filteredFallback = useQuery({
    ...fallbackQuery,
    queryKey: [...fallbackQuery.queryKey, ...currentRead],
    enabled: canReadParts && confirmed !== undefined && filtered && parts.isError && !queryRefused(parts.error) && !usageLimited(parts.error),
  });
  const selected = parts.isError ? filteredFallback : parts;
  const mismatch = confirmed !== undefined && selected.isSuccess && selected.data.inventory_id !== plainID;
  const { refetch: refreshPlain } = plain;
  useEffect(() => {
    if (!mismatch || attempted.current.has(recoveryKey)) return;
    attempted.current.add(recoveryKey);
    void refreshPlain({ cancelRefetch: false }).then(({ data, isSuccess }) => {
      // If the inventory stayed the same, allow one fresh read for this selection. A
      // replacement selects its own bundle and key from the new plain result.
      if (isSuccess && data.inventory_id === plainID) setRecovered((keys) => new Set([...keys, recoveryKey]));
    });
  }, [mismatch, plainID, recoveryKey, refreshPlain]);

  const pagePanels = canReadParts && confirmed && parts.isSuccess && !mismatch ? parts.data : undefined;
  const overview = canReadParts && filtered && confirmed ? selected : plain;
  const filteredPending = canReadParts && filtered && !plain.isError && (!confirmed || mismatch || overview.isPending);
  const panels = machineRead.panels ? machinePageOverview(machineRead.panels, resource.id) : pagePanels;
  const scopedRead = combined || filteredPending ? undefined : overview.isSuccess ? overview.data : undefined;
  const ancestorScope = useAncestorScope(resource.id, scopedRead?.coverage === "truncated" ? scopedRead.inventory_id : null, relativePath);
  const collapsed = useCollapsed(kind, resource, !machineRead.storage || filtered ? undefined : overview.data);
  const inspectionScope = useInspectionScope(resource.id, big && filtered && pagePanels?.inspection && pagePanels.panel_path === undefined ? confirmed : undefined);
  // A query the bar cannot split, or one the server refuses, is said under the bar, and nothing is
  // shown as if it applied: the strip says the size and files here, as with no filter.
  const problem = tokenizeQuery(filters.query).problem;
  const fault = queryFault(filters.query, problem, [machineRead.failure, parts.error, overview.error].find(queryRefused));
  const applied = filtered && !fault;
  // The strip says the size and files here, or under a filter how much of the size matches, and the inventory counted.
  const counted = machineOverview ?? (fault ? confirmed ?? (machineRead.plain && machinePageOverview(machineRead.plain, resource.id)) : overview.data);
  const whole = applied ? big ? confirmed?.subtree : panels?.unfiltered : counted?.subtree;
  const matched = (machineOverview ?? scopedRead)?.subtree;
  const basis = sizeBasisFor(kind, resource);
  const bytes = (part: Measure) => basis === "allocated" ? part.allocated_bytes : part.size_bytes;
  const sized = (part: Measure) => formatBytes(bytes(part));
  const noneHere = !combined && inventoryRequired(overview.error);
  const strip = <ScopeStrip
    source={noneHere ? "no inventory in use" : counted && `inventory of ${utcTime(counted.observed_at) ?? counted.observed_at}`}
    what={noneHere || (machineRead.failure && !fault) || (!combined && overview.error && !fault) ? null : applied ? whole && matched && `${sized(matched)} of ${sized(whole)} (${shareLabel(bytes(matched), bytes(whole))})` : whole && `${sized(whole)} in ${filesLabel(whole.file_count)}`}
    where={stripWhere}
  />;
  const frame = (dashboard: ReactNode, filterable = true, totals?: ReactNode) => {
    const lead = totals && <div className="overview overview-lead">{totals}</div>;
    const bar = <>
      {strip}
      {filterable && <OverviewBar base={page} fault={fault} search={search} />}
    </>;
    // A lens's section holds all of it, the totals that lead it too.
    if (asks && sectionLabel !== undefined) return <section aria-label={sectionLabel}>{lead}{bar}{dashboard}</section>;
    return <>
      {lead}
      {bar}
      {sectionLabel === undefined ? dashboard : <section aria-label={sectionLabel}>{dashboard}</section>}
    </>;
  };
  const startOf = combined ? countedStarts(resource, combined) : undefined;
  const linksIn = (state: RecordSearch) => startOf ? machineLinks(resource, state, startOf) : pageLinks(kind, resource, state);
  const links = linksIn(overviewState(search));
  const loading = frame(<LoadingRegion label="Reading the inventory" />);
  const clear = <LocationLink href={recordHref(overviewState(withOverviewQuery(search, "")), page)}>Clear the filter</LocationLink>;

  if (fault) return frame(<Notice kind="info">This filter can't be applied to files, so nothing is shown. {clear}</Notice>);
  // The machine's own read comes first: the Filesystem at `/`'s stands in only where the route is refused.
  if (machineRead.failure) return frame(<AppError error={machineRead.failure} />);
  if (machineRead.pending || filteredPending) return loading;
  if (!combined && overview.error) {
    const outsideScope = outsideInventoryScope(overview.error, resource.id);
    if (outsideScope) return frame(<OutsideInventory kind={kind} resource={resource} scope={outsideScope} />, false);

    if (inventoryRequired(overview.error)) {
      if (noInventory) return frame(noInventory, false);
      return frame(<Notice kind="info">
        This {kind === "filesystem" ? "filesystem" : resource.provider === "azblob" ? "container" : "bucket"} has no inventory in use, so there is nothing to summarize. <LocationLink href={inventoriesHref(storageRef(resource))}>Its inventories page</LocationLink> {listsFromHere(kind, resource) ? "starts a listing or imports one" : "imports one"}.
      </Notice>, false);
    }
    const unsized = withoutStoredTotals(overview.error);
    if (unsized) return frame(<Notice kind="info">{withoutStoredTotalsText(unsized, canWrite)}</Notice>, false);
    // A filter, a deeper read or stored totals not there yet, of a path too large to read one by one:
    // the refusal says which, and what answers it.
    const limited = usageLimited(overview.error);
    if (limited) return frame(<Notice kind="info">{limited.message}</Notice>);
    return frame(<AppError error={overview.error} />);
  }

  if (!combined && overview.data?.issue === "nested_mount") return frame(<div className="overview">
    <Notice kind="info">{otherDiskNote(nestedMounts(overview.data)) ?? "on another disk"}</Notice>
  </div>);

  const result = machineOverview ?? (filtered ? overview.data : collapsed.data ?? overview.data);
  if (!result || (!combined && overview.isPending) || collapsed.isLoading) return loading;

  if (ancestorScope && result.inventory_id === scopedRead?.inventory_id) return frame(<div className="overview">
    <p className="meta">Inventory covers {scopeAddress(kind, resource, ancestorScope)}</p>
    <TotalsStrip filtered={filtered} kind={kind} measure={sizedMeasure(pageMeasure(search, result))} overview={result} panels={undefined} sizeBasis={basis} />
    {result.children.map((child) => child.path !== null && <p key={child.path}>
      <LocationLink href={links.folder(child.path)}>{printablePath(child.display_name)}</LocationLink>
    </p>)}
  </div>);

  const asked = combined ? result.path : overview.data?.path ?? result.path;
  const measure = pageMeasure(search, machineOverview ?? overview.data);
  // A machine's Overview counts its volumes as folders, so it places none apart.
  const placed = combined ? { holders: [], pinned: [] } : folderVolumes(kind, resource, result.path);
  const volumes = volumesOf(kind === "filesystem" && !combined ? resource.filesystems : undefined, resource.id, true, true);
  const uncounted = combined?.uncounted_filesystems ?? [];
  const note = <UncountedFilesystems filesystems={resource.filesystems} uncounted={uncounted} />;
  const target = pathSelector(kind, rowAddress(resource, asked), asked, resource.id);
  const duCommand = asks && !combined ? <CommandStrip className="record-command overview-command" command={varveCommand(["du", target, ...(applied ? ["-q", filters.query] : [])])} /> : undefined;
  const where = <WherePanel asked={asked} control={duCommand} filtered={filtered} hints={panels?.hints} kind={kind} links={links} measure={measure} note={note} overview={result} placed={placed} reportVolumeUnread={reportVolumeUnread} sizeBasis={basis} startOf={startOf} volumes={volumes} />;
  const scope = combined && machineTags(resource, page, search);
  const tags = scope
    ? panels?.tags
      ? <FileTags filtered={filtered} kind={kind} links={filtering} measure={measure} overview={result} paths={scope.paths({})} sizeBasis={basis} tags={panels.tags} />
      : <TagsPanel kind={kind} measure={measure} path={result.path} resource={resource} scope={scope} search={search} sizeBasis={basis} />
    : <PageTags filtered={filtered} filtering={filtering} kind={kind} loading={parts.isLoading} measure={measure} overview={result} path={asked} resource={resource} search={search} sizeBasis={basis} tags={pagePanels?.tags} />;
  const lookScope = big && filtered ? inspectionScope.data ?? null : undefined;
  const record = <InTheRecord location={!scope} path={asked} storageIDs={scope ? scope.storageIDs : [resource.id]}
    paths={scope ? scope.paths : (state) => resourceHref(kind, linkAddress(resource, asked), asked, { inventory: search.inventory, view: "paths", ...state })}>
    <Undescribed inspectionScope={lookScope} kind={kind} links={linksIn(filesState(search))} overview={result} panels={panels} sizeBasis={basis} />
    <RecordPart title="Own size of registered paths">
      <RegisteredRows kind={kind} links={links} measure={sizedMeasure(measure)} overview={result} sizeBasis={basis} storageID={resource.id} />
    </RecordPart>
  </InTheRecord>;
  // With no file here, the volumes, the folders holding one, the folders listed and those left uncounted stay in the Folders panel.
  const hasFolders = [placed.holders, placed.pinned, result.children, uncounted].some((found) => found.length > 0);
  // Under a truncated listing the files here may be among those it left out.
  const empty = result.coverage === "truncated"
    ? filtered ? <>No files listed here match the filter. {clear}</> : "No files listed here."
    : filtered ? <>No files here match the filter. {clear}</> : "No files here.";
  const bound = savedSizeBound(result);

  const deferredKey = JSON.stringify([resource.id, relativePath, result.inventory_id, overviewParameters([], filters).toString()]);
  const deferred = (part: UsagePart, children: DeferredPartProps["children"]) => {
    const query = overviewPartsQuery(resource.id, relativePath, [part], part === "timeline" ? filters : withoutResolution);
    // A part the stored totals do not hold says so in its panel, which would otherwise open empty.
    return <DeferredPart current={result} filtered={filtered} key={`${deferredKey}:${part}`} onlyWhileOpen={part === "timeline"}
      onInventoryChange={refreshPlain} onMeasureChange={selected.refetch} query={query}>
      {(data, toggle, status) => children(data, toggle, data?.unavailable_parts?.includes(part) ? <p className="overview-note">{unavailablePartText(part, data)}</p> : status)}
    </DeferredPart>;
  };

  const diskNote = kind === "filesystem" && otherDiskNote(nestedMounts(result));

  const notes = <>
    {diskNote && <p className="overview-note">{diskNote}</p>}
    <CoverageNote overview={result} />
    {!combined && !object && <NewerRefresh kind={kind} overview={result} path={asked} resource={resource} />}
    <StoredFiguresNote overview={result} panels={pagePanels} />
    <PartsFailure error={machineRead.partsError ?? parts.error} />
    {placed.pinned.map((volume) => {
      const unread = volumeUnread[volume.boundary.filesystem.id];
      return unread === undefined ? null : <p className="overview-note" key={volume.key}>
        <LocationLink href={volume.boundary.href}>{volume.boundary.name}</LocationLink>{" · "}
        <span>{unreadInventoryText(unread)}</span>
      </p>;
    })}
  </>;
  const panelsBelow = <>
    {tags}
    {big ? deferred("timeline", (data, toggle, status) => <>
      <ModifiedPanel ages={panels?.ages} bound={bound} chosen={filters.resolution} kind={kind} links={filtering} listingEnd={data?.observed_at ?? result.observed_at} measure={sizedMeasure(measure)} sizeBasis={basis} status={status} subtree={data?.subtree ?? result.subtree} timeline={data?.timeline} toggle={toggle} />
    </>)
      : panels?.timeline && <ModifiedPanel ages={panels.ages} bound={bound} chosen={filters.resolution} kind={kind} links={filtering} listingEnd={result.observed_at} measure={sizedMeasure(measure)} sizeBasis={basis} subtree={result.subtree} timeline={panels.timeline} />}
    {big ? deferred("size_bands", (data, toggle, status) =>
      <SizesPanel bands={data?.size_bands} bound={bound} kind={kind} links={filtering} median={panels?.median_bytes} sizeBasis={basis} status={status} total={data?.subtree ?? result.subtree} toggle={toggle} />)
      : panels?.size_bands && <SizesPanel bands={panels.size_bands} bound={bound} combined={combined !== undefined} kind={kind} links={filtering} median={panels.median_bytes} sizeBasis={basis} total={result.subtree} />}
    {big ? deferred("types", (data, toggle, status) => <WhatPanel kind={kind} links={filtering} measure={measure} overview={result} readTypes={toggle.load} sizeBasis={basis} types={data?.types} typesTotal={data?.subtree} typesStatus={status} />)
      : <WhatPanel kind={kind} links={filtering} measure={measure} overview={result} sizeBasis={basis} types={panels?.types} />}
    {record}
    <LookPanel filtered={filtered} inspectionScope={lookScope} kind={kind} links={links} machine={combined !== undefined} overview={result} panels={panels} sizeBasis={basis} />
  </>;

  if (asks) {
    const costNotesText = costNotes(resource.slug, result).join(" ");
    // The estimate keeps its short caveat beside it, "est. at … list price"; the rest is its info control's.
    const totals = result.subtree.file_count === 0 ? undefined
      : <TotalsStrip filtered={filtered} kind={kind} measure={sizedMeasure(measure)} overview={result} panels={panels} sizeBasis={basis} slim={{ costNotes: costNotesText }} waiting={parts.isLoading} />;
    return frame(<div className="overview" data-asks="">
      {notes}
      {result.subtree.file_count === 0 && <Notice kind="info">{empty}</Notice>}
      {(result.subtree.file_count !== 0 || hasFolders) && where}
      {(result.subtree.file_count !== 0 || !filtered) && <PanelFolds.Provider value={foldSummaries(basis, result, panels, pagePanels?.tags, sizedMeasure(measure), featuredTags)}>
        <div className="overview-folds">{result.subtree.file_count === 0 ? tags : panelsBelow}</div>
      </PanelFolds.Provider>}
    </div>, true, filtered ? undefined : totals);
  }

  return frame(<div className="overview">
    {notes}
    {result.subtree.file_count === 0
      ? <>
        <Notice kind="info">{empty}</Notice>
        <div className="overview-grid">{hasFolders && where}{!filtered && tags}</div>
      </>
      : <>
        <TotalsStrip combined={combined !== undefined} filtered={filtered} kind={kind} measure={sizedMeasure(measure)} overview={result} panels={panels} sizeBasis={basis} />
        <CostNotes name={resource.slug} overview={result} />
        <div className="overview-grid">
          {where}
          {panelsBelow}
        </div>
      </>}
  </div>);
}

/** leading joins the first `limit` of some labeled shares in one line: `bam 52% · cram 11%`. */
function leading(rows: { label: string; amount: number | null }[], whole: number | null, limit: number) {
  return [...rows].sort((left, right) => (right.amount ?? 0) - (left.amount ?? 0)).slice(0, limit)
    .filter((row) => row.amount !== null && row.amount > 0).map((row) => `${row.label} ${shareLabel(row.amount, whole)}`).join(" · ");
}

/**
 * foldSummaries sums each folded panel up in one line, by the panel's id, from what the page has
 * already read: the tag keys the files divide by, the share modified in 30 days, the typical file,
 * the leading types and storage classes by size, the size under a description, and the largest
 * file; the keys the storage features (`featured`) lead the tags. A panel with nothing read yet to say has no line.
 */
function foldSummaries(sizeBasis: SizeBasis, overview: PathUsage, panels: PathUsage | undefined, tags: PathUsage["tags"], measure: MeasureKey, featured: string[]): Record<string, ReactNode> {
  const rank = (key: string) => featured.includes(key) ? featured.indexOf(key) : featured.length;
  const keys = (tags ?? []).filter((tag) => tag.distinct > 1).map((tag) => tag.key).sort((left, right) => rank(left) - rank(right));
  const recent = recentWrites(panels?.ages, overview.subtree, measure, sizeBasis);
  // The table under the line reads the same shares, so the two never disagree.
  const shares = panels?.types && rollupShares(panels.types, sizeBasis, overview.subtree);
  const types = shares && leading(shares.rows.map((group) => ({ label: group.label || "no extension", amount: bytesOf(group.subtree, shares.basis) })), shares.whole, 4);
  const classes = leading(overview.classes.map((row) => ({ label: row.storage_class ?? "no class", amount: row.subtree.size_bytes })), overview.subtree.size_bytes, 2);
  const largest = panels?.largest_files?.[0];
  const largestSize = largest && (sizeBasis === "allocated" ? largest.allocated_bytes ?? null : largest.size_bytes);

  return {
    "overview-tags": keys.length > 0 && [...keys.slice(0, 3), keys.length > 3 && `${keys.length - 3} more ${keys.length === 4 ? "tag" : "tags"}`].filter(Boolean).join(" · "),
    "overview-modified": recent && (recent.files === 0 ? recent.unknown ? "no known recent changes" : "nothing modified in the last 30 days" : `${recent.share} modified in the last 30 days`),
    "overview-size": panels?.median_bytes != null && `typical file ${formatBytes(panels.median_bytes)}${lengthWords(sizeBasis)}`,
    "overview-what": (types || classes) && `${basisName(sizeBasis, shares?.basis ?? "length").toLowerCase()}: ${[types, classes].filter(Boolean).join(" · ")}`,
    "overview-record": panels?.described && describedLine(sizeBasis, panels.described, overview.subtree),
    "overview-look": largest ? `largest file ${sizeBasis === "allocated" ? onDiskText(formatBytes(largestSize ?? null)) : formatBytes(largestSize ?? null)} · no recent writes · many small files` : "no recent writes · many small files",
  };
}

type DeferredPartProps = {
  children(data: PathUsage | undefined, toggle: PanelToggle & { load(): void }, status: ReactNode): ReactNode;
  current: PathUsage;
  filtered: boolean;
  onlyWhileOpen: boolean;
  onInventoryChange(): void;
  onMeasureChange(): void;
  query: ReturnType<typeof overviewPartsQuery>;
};

/** DeferredPart retains completed reads across reopen and checks them against the displayed figures. */
function DeferredPart({ children, current, filtered, onlyWhileOpen, onInventoryChange, onMeasureChange, query }: DeferredPartProps) {
  const [open, setOpen] = useState(false);
  const [requested, setRequested] = useState(false);
  const visit = useId();
  const enabled = onlyWhileOpen ? open : requested;
  const read = useQuery({ ...query, queryKey: [...query.queryKey, current.inventory_id, visit], enabled, retry: false, staleTime: Infinity });
  const changedInventory = read.data !== undefined && read.data.inventory_id !== current.inventory_id;
  const shown = current.subtree;
  const measured = read.data?.subtree;
  const changedMeasure = filtered && measured !== undefined && (
    measured.file_count !== shown.file_count || measured.size_bytes !== shown.size_bytes ||
    measured.allocated_bytes !== shown.allocated_bytes || measured.unsized_files !== shown.unsized_files ||
    measured.unmeasured_entries !== shown.unmeasured_entries
  );
  const mismatch = changedInventory || changedMeasure;
  useEffect(() => {
    if (!enabled) return;
    if (changedInventory) onInventoryChange();
    else if (changedMeasure) onMeasureChange();
  }, [changedInventory, changedMeasure, enabled, onInventoryChange, onMeasureChange, read.data]);
  const status = read.isError ? <AppError error={read.error} /> : (read.isPending || mismatch) ? <LoadingRegion label="Reading the inventory" /> : null;
  return children(mismatch ? undefined : read.data, {
    load: () => setRequested(true),
    open,
    toggle: () => {
      if (!open) setRequested(true);
      setOpen(!open);
    },
  }, status);
}

/**
 * PageTags is the Tags panel of the page's `path`: the files the Overview counts by tag, from the
 * page's parts read, each value filtering the Overview; where that read gives no tags, or is not
 * made, the tags of the registered paths below here.
 */
function PageTags({ filtered, filtering, kind, loading, measure, overview, path, resource, search, sizeBasis, tags }: { filtered: boolean; filtering: FilterLinks; kind: Kind; loading: boolean; measure: OverviewMeasure; overview: PathUsage; path: string; resource: StorageResource; search: RecordSearch; sizeBasis: SizeBasis; tags: PathUsage["tags"] }) {
  const { featuredTags } = useStorageDisplay(resource.id);
  if (loading) return <Panel id="overview-tags" title={tagsTitle(measure)}><LoadingRegion label="Reading tags" /></Panel>;
  if (tags === undefined) return <TagsPanel kind={kind} measure={measure} path={path} resource={resource} search={search} sizeBasis={sizeBasis} />;

  const paths = resourceHref(kind, linkAddress(resource, path), path, { inventory: search.inventory, view: "paths" });
  const groupHref = (key: string) => resourceHref(kind, linkAddress(resource, path), path, { inventory: search.inventory, view: "paths", group: `t:${key}`, measure: groupMeasure(measure) });
  return <FileTags featured={featuredTags} filtered={filtered} groupHref={groupHref} kind={kind} links={filtering} measure={measure} overview={overview} paths={paths} sizeBasis={sizeBasis} tags={tags} />;
}
