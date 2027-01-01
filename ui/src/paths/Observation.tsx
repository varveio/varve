import { Hint } from "../components/ui/hint";
import { vocabulary } from "../api/vocabulary.gen";
import { ChevronRight } from "lucide-react";
import { Fragment, type ReactNode } from "react";
import type { PathRow } from "../explorer/legacyRows";
import { FilesystemSizeText } from "../components/PathList";
import { SizeText } from "../components/PathRowParts";
import type { RefreshSource } from "../inventories/model";
import { Button } from "../components/ui/button";
import { listsNothing, type Measure, type PathUsage } from "../api/v1/usage";
import { LocationLink } from "../components/LocationLink";
import type { components } from "../api/v1.gen";
import { readGaps } from "./coverage";
import { sizeLabel } from "../overview/cost";
import { formatBytes, idSizeBasis, lengthLabel, ON_DISK, savedSizeBound, type SizeBasis, swathRunSuffix, unsizedNote } from "./metrics";
import { ExactTime, isAfter, RelativeTime, utcDate, utcTime } from "./RelativeTime";

function label(value: string) {
  return value.replaceAll("_", " ").replace(/^./, (first) => first.toUpperCase());
}

/** measuresSubtree says whether a measurement is of a folder and all in it, not of one entry. */
function measuresSubtree(row: Pick<PathRow, "kind">) {
  return row.kind === "directory" || row.kind === "prefix" || row.kind === "object_and_prefix";
}

/** observationFacts lists a path's nullable measurements and refresh age, each with its contract field. */
export function observationFacts(row: PathRow, basis: SizeBasis = idSizeBasis(row.storage_id)) {
  const inclusive = measuresSubtree(row);
  const bound = inclusive && savedSizeBound(row);
  const size = inclusive ? row.stats?.bytes : row.exact?.bytes;
  const allocated = inclusive ? row.stats?.allocated_bytes : row.exact?.allocated_bytes;
  const measured = inclusive ? row.stats : row.exact;
  const files = inclusive ? row.stats?.count : null;
  const source = row.observation_source === "inventory" ? " from the inventory" : row.observation_source === "live" ? ", read live" : "";
  const refreshed = row.observed_at ? <><RelativeTime value={row.observed_at} />{source}</> : row.kind === null ? "never refreshed" : null;

  return [
    { contractLabel: inclusive ? "subtree.size_bytes" : "entry.size_bytes", label: lengthLabel(basis), value: size === undefined || size === null ? null : <SizeText value={sizeLabel(size, bound)} /> },
    { contractLabel: "allocated_bytes", label: ON_DISK, value: typeof allocated === "number" ? <SizeText value={sizeLabel(allocated, bound)} /> : basis === "allocated" && measured ? "unavailable" : null },
    { contractLabel: "subtree.file_count", label: "Files", value: files === undefined || files === null ? null : files.toLocaleString() },
    { contractLabel: "observed_at", label: "Refreshed", value: refreshed },
  ];
}

/**
 * coverageDetail says what a path's coverage means for its figures, as `show` says it: they are lower
 * bounds, except where unread entries are the only reason it is truncated, when they are as measured
 * and the note of the unread entries is said instead.
 */
function coverageDetail(row: PathRow) {
  const unread = row.unread_entries_only;
  if (row.coverage === "truncated" && unread !== undefined) {
    const inInventory = row.observation_source === "inventory" && row.path !== "";
    return `Partly refreshed — ${unread.toLocaleString()} ${unread === 1 ? "entry" : "entries"} could not be read${inInventory ? " in this inventory" : ""}.`;
  }
  if (row.coverage === "truncated") return `Partly refreshed. ${vocabulary["truncated"].sentence}`;
  if (row.coverage === "full") return "Complete — the last refresh covered everything inside this path.";

  return null;
}

function exclusionsDetail(row: PathRow) {
  if (!row.exclusions) return null;

  const exclusions = Object.entries(row.exclusions).filter(([, count]) => Number(count) > 0);
  if (exclusions.length === 0) return "None recorded";

  return exclusions.map(([reason, count]) => `${label(reason)}: ${Number(count).toLocaleString()}`).join(" · ");
}

/** Detail is one row of a key/value facts grid; contractLabel names the API field it shows. */
export function Detail({ contractLabel, label: detailLabel, value }: { contractLabel?: string; label: string; value: ReactNode }) {
  return <div className="facts-row">
    <dt aria-label={contractLabel} title={contractLabel}>{detailLabel}</dt>
    <dd>{value}</dd>
  </div>;
}

type InventoryResult = components["schemas"]["InventoryResult"];

/** AttachedRun is what the header needs to know about a storage's attached Swath run. */
export type AttachedRun = { publishedAt: string; currentThrough: string };

/** attachedRun is the run of an inventory with this result: a report is dated by its own time. */
export function attachedRun(result: InventoryResult | null | undefined): AttachedRun | undefined {
  const publishedAt = result && (result.report?.reported_at ?? result.listing_finished_at);
  return publishedAt ? { publishedAt, currentThrough: result.current_through } : undefined;
}

/**
 * RefreshPress is what a location's refresh button does: at a root it lists the whole storage,
 * named by `lists` (disk, bucket or container), again; below it, it reads the path live or the
 * inventory in use.
 */
export type RefreshPress = { lists: string } | { reads: RefreshSource };

/**
 * neverRefreshed says a path has no observation and, on storage with an inventory in use, what
 * pressing its button reads. It says nothing about whether the inventory has the path: a path can
 * lack an observation because it was registered after the last refresh, because the server
 * refused to refresh from the inventory, or because the listing does not hold it, and the page
 * cannot tell these apart.
 */
function neverRefreshed(run: AttachedRun | undefined, refresh: RefreshPress | undefined) {
  if (!run || !refresh || !("reads" in refresh)) return "Not refreshed yet.";

  return `Not refreshed yet. Refresh reads ${refresh.reads === "live" ? "this path live" : "the inventory in use"}.`;
}

/** newerRunWords say what pressing the button does once an inventory newer than the path's refresh is in use. */
function newerRunWords(refresh: RefreshPress) {
  if ("lists" in refresh) return `Refresh lists the whole ${refresh.lists} again.`;

  return `Refresh reads ${refresh.reads === "inventory" ? "that inventory" : "storage directly, not the inventory"}.`;
}

/** ListingToggle is the root's control over the attached inventory's details, which its words name. */
export type ListingToggle = { controls: string; expanded: boolean; onToggle(): void };

/** HeaderLineProps are what one location's header line is read from. */
type HeaderLineProps = {
  /** What an inventory in use counts here, which the line gives in place of the row's own measurement (countedInUse); `pending` until it is read. */
  counted?: Counted | "pending";
  /** What ends the line after its source, such as a machine's count of its Filesystems. */
  end?: ReactNode;
  /** What the figures are on, where the page does not already say: a machine, or one Filesystem of the page's machine. */
  machine?: string;
  /** The path's own read; without it the line says only `end`. */
  row?: PathRow;
  /** What the location's refresh button does, where it has one. */
  refresh?: RefreshPress;
  run?: AttachedRun;
  /** At a root with an attached inventory, the words naming it open its details. */
  listing?: ListingToggle;
  /** At a listed root, its Overview, where it has one. */
  overviewHref?: string;
  /** The path's estimated monthly cost (headerCost), which ends the line; nothing where there is none. */
  cost?: ReactNode;
  /** sizeBasis is the size the path's storage shows; without it, the kind in its ID says. */
  sizeBasis?: SizeBasis;
};

/** Counted is what the inventory in use counts at a place, and the time the inventory is of. */
export type Counted = { subtree: Measure; observed_at: string };

/**
 * countedInUse is what the header of a registered folder gives in place of the folder's own
 * measurement, so that it agrees with the views under it: what the inventory in use (`inventoryID`)
 * counts there, from the page's usage read. It is undefined where the folder's own measurement is
 * in that inventory, whose figures it then has, or is all there is: nothing was measured, no
 * inventory is in use, or the inventory lists nothing there, lists a file or another disk, whose
 * subtree counts nothing, or was refused. The usage read names the inventory it is of, which a
 * page open since before `inventory use` learns from it first. Once an inventory is put in use on
 * the page itself, the answer kept from the one before is not its count: until the read is made
 * again it is pending, and where that fails there is none.
 */
export function countedInUse(row: PathRow | undefined, inventoryID: string | null, usage: { data?: PathUsage; isError: boolean; isFetching: boolean; isLoading: boolean }): Counted | "pending" | undefined {
  const answer = usage.isError ? undefined : usage.data;
  if (!row || !(measuresSubtree(row) || row.kind === "absent") || inventoryID === null) return undefined;
  if (answer && usage.isFetching && answer.inventory_id !== inventoryID) return "pending";
  if (row.observation_inventory_id === (answer?.inventory_id ?? inventoryID)) return undefined;
  if (usage.isLoading) return "pending";

  const folder = answer && !listsNothing(answer) && answer.issue !== "nested_mount" && (answer.kind === null || measuresSubtree(answer));
  return folder ? answer : undefined;
}

/**
 * HeaderLine is a location's one header line: one fact from the path's own last refresh, or from
 * the inventory in use where the two are different measurements (`counted`), when a line under it
 * gives the path's own if its figures differ. A measurement is its size, file count and age, ending
 * at its source, its figures plain whatever the refresh could not open. A root listed with no
 * measurement says so; otherwise the path was not refreshed. A line under it says what its size
 * leaves out (unsizedNote). The line never mixes sources: when the attached run is newer than the
 * refresh the line is of, a last line says so. It reads the same on every view.
 */
export function HeaderLine({ cost, counted, end, listing, machine, overviewHref, row, refresh, run, sizeBasis = row && idSizeBasis(row.storage_id) }: HeaderLineProps) {
  const read = counted === "pending" ? undefined : counted;
  const newerRun = !counted && run && row?.current_through && isAfter(run.currentThrough, row.current_through) ? run : undefined;
  const own = counted === "pending" ? [<span aria-hidden className="animate-pulse rounded-md bg-muted scope-strip-skeleton" data-slot="skeleton" />]
    : read ? [figureText(sizeBasis, read.subtree.size_bytes, read.subtree.allocated_bytes, read.subtree.file_count), <ListingWords listing={listing}>inventory of <ExactDate value={read.observed_at} /></ListingWords>]
    : row ? lineParts({ listing, overviewHref, row, refresh, run, sizeBasis }) : [];
  // What another read says arrives later, so it ends the line and moves nothing already shown: the
  // estimate, for a path with figures to price, or one below the root never refreshed, as show prices it.
  const late = cost && counted !== "pending" && row && (row.kind != null || row.path !== "") && own.length > 0 ? [cost] : [];
  const parts = [...own, ...late, ...(end ? [end] : [])];
  const unsized = counted === "pending" ? undefined : unsizedNote(sizeBasis, read ? read.subtree : row?.stats);
  const apart = read && row?.stats && row.observed_at && !sameFigures(sizeBasis, read.subtree, row.stats) ? row.stats : undefined;

  return <div className="flex min-w-0 flex-col gap-1">
    <p aria-label="Path facts" className="header-line">
      {machine && <>On {machine} · </>}
      {parts.map((part, index) => <Fragment key={index}>{index > 0 && " · "}{part}</Fragment>)}
    </p>
    {unsized && <p className="meta m-0">{unsized}</p>}
    {apart && <p className="meta m-0">This path's last measurement in the record is {figureText(sizeBasis, apart.bytes, apart.allocated_bytes ?? null, apart.count)}, taken <RelativeTime value={row!.observed_at!} />.</p>}
    {read && row?.kind === "absent" && row.observed_at && <p className="meta m-0">Missing when last refreshed, <RelativeTime value={row.observed_at} />.</p>}
    {newerRun && <p className="meta m-0">A newer inventory is in use. {vocabulary["inventory-date"].term}: <RelativeTime value={newerRun.publishedAt} />.{refresh && ` ${newerRunWords(refresh)}`}</p>}
  </div>;
}

/** sameFigures says whether an inventory counts what a measurement did: as many files, and as much in the size the page shows. */
function sameFigures(basis: SizeBasis | undefined, counted: Measure, own: NonNullable<PathRow["stats"]>) {
  return counted.file_count === own.count && (basis === "allocated" ? counted.allocated_bytes === (own.allocated_bytes ?? null) : counted.size_bytes === own.bytes);
}

/** figureText is a header line's figure, `3.4 MiB on disk in 401 files`: a Filesystem's both sizes, a Bucket's one. */
function figureText(basis: SizeBasis | undefined, size: number | null, allocated: number | null, files: number | null | undefined) {
  return <>
    <span className="header-figure">{basis === "allocated" ? <FilesystemSizeText length={size} onDisk={allocated} /> : <SizeText value={formatBytes(size)} />}</span>
    {typeof files === "number" && <> in <span className="header-figure">{files.toLocaleString()}</span> {files === 1 ? "file" : "files"}</>}
  </>;
}

/** ExactDate is a day as a header line says it, "6 Dec 2026", its time in the hover. */
function ExactDate({ value }: { value: string }) {
  return <time dateTime={value} title={utcTime(value) ?? value}>{utcDate(value)}</time>;
}

/** ListingWords are the words that name the attached inventory, a disclosure of its details where the root offers one. */
function ListingWords({ children, listing }: { children: ReactNode; listing?: ListingToggle }) {
  if (!listing) return <>{children}</>;
  return <Button aria-controls={listing.controls} aria-expanded={listing.expanded} className="header-link" onClick={listing.onToggle} variant="link">{children}</Button>;
}

function lineParts(props: Omit<HeaderLineProps, "end" | "machine"> & { row: PathRow }): ReactNode[] {
  const { listing, row, run } = props;
  const parts = stateParts(props);
  // The attached inventory's details are always one click away from a root: a line that does not
  // name the inventory ends with it.
  const named = row.kind === null || row.observation_source === "inventory";
  if (listing && run && row.path === "" && !named) parts.push(<ListingWords listing={listing}>inventory listed <RelativeTime value={run.publishedAt} /></ListingWords>);
  return parts;
}

function stateParts({ listing, overviewHref, row, refresh, run, sizeBasis = idSizeBasis(row.storage_id) }: Omit<HeaderLineProps, "end" | "machine"> & { row: PathRow }): ReactNode[] {
  const fromRun = row.observation_source === "inventory";
  // The line says when, not from what: the source is in Refresh details. A storage's root, whose
  // figures are an inventory's, dates that inventory, "inventory of 6 Dec 2026"; where the attached
  // inventory has details to open, those words open them.
  const observed = row.observed_at && (row.path === "" && fromRun
    ? <ListingWords listing={listing}>inventory of <ExactDate value={row.observed_at} /></ListingWords>
    : <>refreshed <RelativeTime value={row.observed_at} /></>);

  if (row.kind === null) {
    // A root listed with no measurement says so; any other path was not refreshed.
    if (row.path !== "" || !run) return [neverRefreshed(run, refresh)];
    return [
      <ListingWords listing={listing}>Listed <RelativeTime value={run.publishedAt} /></ListingWords>,
      "no total yet",
      ...(overviewHref ? [<LocationLink href={overviewHref}>See sizes in Overview</LocationLink>] : []),
    ];
  }
  if (row.kind === "absent") return ["Missing when last refreshed", observed].filter(Boolean);

  // A Filesystem's figure is both of its sizes, either one known; a Bucket's is its one size.
  const inclusive = measuresSubtree(row);
  const measured = inclusive ? row.stats : row.exact;
  const size = measured?.bytes ?? null;
  const allocated = measured?.allocated_bytes ?? null;
  const filesystem = sizeBasis === "allocated";
  const files = inclusive ? row.stats?.count : null;
  if (size === null && !(filesystem && allocated !== null)) return [<ListingWords listing={fromRun ? listing : undefined}>Refreshed <RelativeTime value={row.observed_at ?? ""} /></ListingWords>];

  return [figureText(sizeBasis, size, allocated, files), observed].filter(Boolean);
}

/**
 * ReadGaps is a refresh's or a scan's result telling, once, what it could not open: one quiet
 * sentence whose count opens what is known about it, the path's Refresh details (`onOpen`) or its
 * page (`href`), and whether it stopped at its limit. It says nothing when it opened everything.
 */
export function ReadGaps({ exclusions, href, onOpen }: { exclusions: PathRow["exclusions"] | undefined; href?: string; onOpen?(): void }) {
  const { stopped, unopened } = readGaps(exclusions);
  if (unopened === 0 && !stopped) return null;

  const words = `${unopened.toLocaleString()} ${unopened === 1 ? "entry" : "entries"}`;
  const count = onOpen
    ? <Button className="header-link" onClick={onOpen} variant="link">{words}</Button>
    : href ? <LocationLink href={href}>{words}</LocationLink> : words;

  return <p className="meta">
    {unopened > 0 && <>Couldn't open {count}; sizes leave {unopened === 1 ? "it" : "them"} out.</>}
    {unopened > 0 && stopped && " "}
    {stopped && "The refresh stopped at its limit; sizes leave out what it did not reach."}
  </p>;
}

/**
 * RefreshDetails discloses what the record's facts leave out: `children`, the caller's rows (where
 * the path is stored, what the refresh found it to be), then the retained identifiers, timestamps
 * and evidence behind the facts.
 */
export function RefreshDetails({ children, id, row }: { children?: ReactNode; id?: string; row: PathRow }) {
  const modifiedAt = measuresSubtree(row)
    ? row.stats?.modified_at
    : row.exact?.modified_at;

  return <details className="inspector-disclosure" id={id}>
    <summary className="disclosure">
      <ChevronRight aria-hidden className="size-4" />
      Refresh details
    </summary>
    <dl className="facts-grid">
      {children}
      {coverageDetail(row) && <Detail contractLabel="coverage" label="Coverage" value={coverageDetail(row)} />}
      <Detail contractLabel="storage_id" label="Storage ID" value={<code>{row.storage_id}</code>} />
      <Detail contractLabel="observed_at" label="Observed at" value={row.observed_at ? <><ExactTime value={row.observed_at} />{swathRunSuffix(row.observation_source)}</> : "never refreshed"} />
      <Detail contractLabel="registered_at" label="Registered at" value={row.registered_at ? <ExactTime value={row.registered_at} /> : "unknown"} />
      {!(row.exact && row.stats) && modifiedAt && <Detail label="Modified at" value={<ExactTime value={modifiedAt} />} />}
      {exclusionsDetail(row) && <Detail label="Exclusions" value={exclusionsDetail(row)} />}
      {row.exact && row.stats && <>
        <Detail contractLabel="entry.size_bytes" label="Own size" value={row.exact.bytes === null ? null : formatBytes(row.exact.bytes)} />
        {row.exact.modified_at && <Detail contractLabel="entry.last_modified_at" label="Own modified at" value={<ExactTime value={row.exact.modified_at} />} />}
        <Detail contractLabel="subtree.size_bytes" label="Size with contents" value={row.stats.bytes === null ? null : sizeLabel(row.stats.bytes, savedSizeBound(row))} />
        {row.stats.modified_at && <Detail contractLabel="subtree.last_modified_at" label="Contents modified at" value={<ExactTime value={row.stats.modified_at} />} />}
      </>}
      <Detail label="Interpretation" value={<span title="The subtrees of nested registered paths overlap">{vocabulary["subtree"].sentence}</span>} />
    </dl>
  </details>;
}
