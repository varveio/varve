import { vocabulary } from "../api/vocabulary.gen";
import { ChevronRight } from "lucide-react";
import { Fragment, type ReactNode } from "react";
import type { PathRow } from "../explorer/legacyRows";
import { FilesystemSizeText, resourceKind } from "../components/PathList";
import { SizeText } from "../components/PathRowParts";
import type { RefreshSource } from "../inventories/model";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { LocationLink } from "../components/LocationLink";
import { readGaps } from "./coverage";
import { sizeLabel } from "../overview/cost";
import { formatBytes, lengthLabel, ON_DISK, savedSizeBound, swathRunSuffix } from "./metrics";
import { ExactTime, RelativeTime } from "./RelativeTime";

function label(value: string) {
  return value.replaceAll("_", " ").replace(/^./, (first) => first.toUpperCase());
}

/** observationFacts lists a path's nullable measurements, refresh age and coverage, each with its contract field. */
export function observationFacts(row: PathRow) {
  const inclusive = row.kind === "directory" || row.kind === "prefix" || row.kind === "object_and_prefix";
  const bound = inclusive && savedSizeBound(row);
  const size = inclusive ? row.stats?.bytes : row.exact?.bytes;
  const allocated = inclusive ? row.stats?.allocated_bytes : row.exact?.allocated_bytes;
  const measured = inclusive ? row.stats : row.exact;
  const files = inclusive ? row.stats?.count : null;
  const observed = row.observed_at ? <><RelativeTime value={row.observed_at} />{swathRunSuffix(row.observation_source)}</> : row.kind === null ? "not refreshed yet" : null;

  return [
    { contractLabel: inclusive ? "subtree.size_bytes" : "entry.size_bytes", label: lengthLabel(resourceKind(row.storage_id)), value: size === undefined || size === null ? null : <SizeText value={sizeLabel(size, bound)} /> },
    { contractLabel: "allocated_bytes", label: ON_DISK, value: typeof allocated === "number" ? <SizeText value={sizeLabel(allocated, bound)} /> : resourceKind(row.storage_id) === "filesystem" && measured ? "unavailable" : null },
    { contractLabel: "subtree.file_count", label: "Files", value: files === undefined || files === null ? null : files.toLocaleString() },
    { contractLabel: "observed_at", label: "Observed", value: observed },
    { contractLabel: "coverage", label: "Coverage", value: row.coverage === "truncated" || row.coverage === "full" ? <CoveragePill coverage={row.coverage} /> : null },
  ];
}

/** CoveragePill states a refresh's coverage in words, with an amber or green dot beside them. */
function CoveragePill({ coverage }: { coverage: "full" | "truncated" }) {
  const partial = coverage === "truncated";

  return <Badge variant={partial ? "warning" : "success"} className="gap-1.5">
    <span aria-hidden className={`size-1.5 rounded-full ${partial ? "bg-[var(--warning)]" : "bg-[var(--success)]"}`} />
    {partial ? "Partly refreshed" : "Complete"}
  </Badge>;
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

function observedKind(row: PathRow) {
  if (row.kind === null) return "not refreshed yet";
  if (row.kind === "absent") return "missing when last refreshed";

  return label(row.kind);
}

/** Detail is one row of a key/value facts grid; contractLabel names the API field it shows. */
export function Detail({ contractLabel, label: detailLabel, value }: { contractLabel?: string; label: string; value: ReactNode }) {
  return <div className="facts-row">
    <dt aria-label={contractLabel} title={contractLabel}>{detailLabel}</dt>
    <dd>{value}</dd>
  </div>;
}

/** AttachedRun is what the header needs to know about a storage's attached Swath run. */
export type AttachedRun = { publishedAt: string };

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

/**
 * UsageFigures are what the header says while Overview is the view: the inventory the Overview
 * counts, by its inventory date, `none` where there is no inventory, or `pending` while it is read.
 * The Overview's totals strip carries the figures.
 */
export type UsageFigures = { publishedAt: string } | "none" | "pending";

/** ListingToggle is the root's control over the attached inventory's details, which its words name. */
export type ListingToggle = { controls: string; expanded: boolean; onToggle(): void };

/** HeaderLineProps are what one location's header line is read from. */
type HeaderLineProps = {
  /** What ends the line after its source, such as a machine's count of its Filesystems. */
  end?: ReactNode;
  machine?: string;
  /** While Overview is the view, the inventory the Overview counts, which the line names in place of the refresh's figures. */
  overview?: UsageFigures;
  /** The path's own read; without it the line says only the Overview's figures and `end`. */
  row?: PathRow;
  /** What the location's refresh button does, where it has one. */
  refresh?: RefreshPress;
  run?: AttachedRun;
  /** At a root with an attached inventory, the words naming it open its details. */
  listing?: ListingToggle;
  /** At a listed root, its Overview, where it has one. */
  overviewHref?: string;
};

/**
 * HeaderLine is a location's one header line: one fact from the path's own last refresh. A
 * measurement is its size, file count and age, ending at its source, its figures plain whatever
 * the refresh could not open. A root listed with no measurement says so; otherwise the path was
 * not refreshed. The line never mixes sources: when the attached run is newer than
 * the refresh, a second line says so. While Overview is the view, the line instead names the
 * inventory the Overview counts, with no figures: the Overview's totals strip has them.
 */
export function HeaderLine({ end, listing, machine, overview, overviewHref, row, refresh, run }: HeaderLineProps) {
  const newerRun = !overview && run && row?.observed_at && Date.parse(run.publishedAt) > Date.parse(row.observed_at) ? run : undefined;
  const own = overview ? overviewParts(overview, listing) : row ? lineParts({ listing, overviewHref, row, refresh, run }) : [];
  const parts = [...own, ...(end ? [end] : [])];

  return <div className="flex min-w-0 flex-col gap-1">
    <p aria-label="Path facts" className="header-line">
      {machine && <>On {machine} · </>}
      {parts.map((part, index) => <Fragment key={index}>{index > 0 && " · "}{part}</Fragment>)}
    </p>
    {newerRun && <p className="meta m-0">A newer inventory is in use. {vocabulary["inventory-date"].term}: <RelativeTime value={newerRun.publishedAt} />.{refresh && ` ${newerRunWords(refresh)}`}</p>}
  </div>;
}

/** ListingWords are the words that name the attached inventory, a disclosure of its details where the root offers one. */
function ListingWords({ children, listing }: { children: ReactNode; listing?: ListingToggle }) {
  if (!listing) return <>{children}</>;
  return <Button aria-controls={listing.controls} aria-expanded={listing.expanded} className="header-link" onClick={listing.onToggle} variant="link">{children}</Button>;
}

/** overviewParts name the inventory the Overview counts by its age and, at a root, its details. */
function overviewParts(overview: UsageFigures, listing: ListingToggle | undefined): ReactNode[] {
  if (overview === "pending") return [];
  if (overview === "none") return ["This storage has no inventory in use."];

  return [
    <>Inventory as of <RelativeTime value={overview.publishedAt} /></>,
    ...(listing ? [<ListingWords listing={listing}>Inventory details</ListingWords>] : []),
  ];
}

function lineParts(props: Omit<HeaderLineProps, "end" | "machine" | "overview"> & { row: PathRow }): ReactNode[] {
  const { listing, row, run } = props;
  const parts = stateParts(props);
  // The attached inventory's details are always one click away from a root: a line that does not
  // name the inventory ends with it.
  const named = row.kind === null || row.observation_source === "inventory";
  if (listing && run && row.path === "" && !named) parts.push(<ListingWords listing={listing}>inventory listed <RelativeTime value={run.publishedAt} /></ListingWords>);
  return parts;
}

function stateParts({ listing, overviewHref, row, refresh, run }: Omit<HeaderLineProps, "end" | "machine" | "overview"> & { row: PathRow }): ReactNode[] {
  const fromRun = row.observation_source === "inventory";
  const observed = row.observed_at && <>observed <RelativeTime value={row.observed_at} /></>;
  const source = fromRun && <ListingWords listing={listing}>inventory</ListingWords>;

  if (row.kind === null) {
    // A root listed with no measurement says so; any other path was not refreshed.
    if (row.path !== "" || !run) return [neverRefreshed(run, refresh)];
    return [
      <ListingWords listing={listing}>Listed <RelativeTime value={run.publishedAt} /></ListingWords>,
      "no total yet",
      ...(overviewHref ? [<LocationLink href={overviewHref}>See sizes in Overview</LocationLink>] : []),
    ];
  }
  if (row.kind === "absent") return ["Missing when last refreshed", observed, source].filter(Boolean);

  // A Filesystem's figure is both of its sizes, either one known; a Bucket's is its one size.
  const inclusive = row.kind === "directory" || row.kind === "prefix" || row.kind === "object_and_prefix";
  const measured = inclusive ? row.stats : row.exact;
  const size = measured?.bytes ?? null;
  const allocated = measured?.allocated_bytes ?? null;
  const filesystem = resourceKind(row.storage_id) === "filesystem";
  const files = inclusive ? row.stats?.count : null;
  if (size === null && !(filesystem && allocated !== null)) return [<>Observed <RelativeTime value={row.observed_at ?? ""} /></>, source].filter(Boolean);

  const figure = filesystem ? <FilesystemSizeText length={size} onDisk={allocated} /> : <SizeText value={formatBytes(size)} />;
  return [
    <>
      <span className="header-figure">{figure}</span>
      {typeof files === "number" && <> in <span className="header-figure">{files.toLocaleString()}</span> {files === 1 ? "file" : "files"}</>}
    </>,
    observed,
    source,
  ].filter(Boolean);
}

/**
 * ReadGaps is a refresh's or a scan's result telling, once, what it could not open: one quiet
 * sentence whose count opens what is known about it, the Filesystem's Details (`onOpen`) or its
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

/** ExactDetails discloses the retained identifiers, timestamps and evidence behind the facts. */
export function ExactDetails({ open = false, row }: { open?: boolean; row: PathRow }) {
  const modifiedAt = row.kind === "directory" || row.kind === "prefix" || row.kind === "object_and_prefix"
    ? row.stats?.modified_at
    : row.exact?.modified_at;

  return <details className="inspector-disclosure" open={open}>
    <summary aria-label="Observation details" className="disclosure">
      <ChevronRight aria-hidden className="size-4" />
      <span aria-hidden>Observation details</span>
    </summary>
    <dl className="facts-grid">
      <Detail contractLabel="storage_id" label="Storage ID" value={<code>{row.storage_id}</code>} />
      <Detail contractLabel="kind" label="Kind" value={observedKind(row)} />
      <Detail contractLabel="observed_at" label="Observed at" value={row.observed_at ? <><ExactTime value={row.observed_at} />{swathRunSuffix(row.observation_source)}</> : "not refreshed yet"} />
      <Detail contractLabel="registered_at" label="Registered at" value={row.registered_at ? <ExactTime value={row.registered_at} /> : "unknown"} />
      {!(row.exact && row.stats) && modifiedAt && <Detail label="Modified at" value={<ExactTime value={modifiedAt} />} />}
      {coverageDetail(row) && <Detail label="Coverage" value={coverageDetail(row)} />}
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
