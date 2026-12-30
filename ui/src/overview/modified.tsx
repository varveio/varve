import type { ReactNode } from "react";
import { vocabulary } from "../api/vocabulary.gen";
import { useRouter } from "@tanstack/react-router";
import { ChevronDown } from "lucide-react";
import type { Measure, PathUsage } from "../api/v1/usage";
import { LocationLink } from "../components/LocationLink";
import { Button } from "../components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from "../components/ui/dropdown-menu";
import { RESOLUTIONS, type Resolution } from "../navigation";
import { formatBytes, type SizeBasis as StorageSizeBasis, sizeBasisFor, shareLabel } from "../paths/metrics";
import { type Band, basisName, Columns, type MeasureKey, Panel, type PanelToggle, sizeBasis, type StorageKind, wholeOf } from "./charts";
import { filesLabel, sizeLabel, bytesOf } from "./cost";
import { type FilterLinks, instantLabel, navigateTo, periodLabel, timeValue } from "./filters";

const RESOLUTION_NAMES: Record<Resolution, string> = { hour: "Hour", day: "Day", week: "Week", month: "Month", quarter: "Quarter", year: "Year" };

/**
 * RecentBasis is what the 30 days are a share of: a Filesystem's space on disk (`allocated`), a
 * Bucket's size (`length`), or the files (`files`), under the Files measure or where the ages give
 * a Filesystem no space on disk, as from a server that sends none for them.
 */
export type RecentBasis = "allocated" | "length" | "files";

/**
 * recentWrites is what was modified in the 30 days before the listing ended, the analysis's first
 * two age bands, newest first: its files, `unknown` where none are but some file has no date or
 * one after the listing, so whether anything was is not known, and its amount, the whole that
 * amount is a share of, and the share, all on one basis. A Filesystem's is its space on disk,
 * never its length, which beside its on-disk total would read as on disk; with no space on disk
 * in the ages it is the files. It is undefined where the analysis gives no ages.
 */
export function recentWrites(ages: PathUsage["ages"], subtree: Measure, measure: MeasureKey, target: StorageSizeBasis | StorageKind = "logical") {
  if (ages === undefined) return undefined;

  const recent = ages.slice(0, 2);
  const counts = recent.map((band) => band.subtree.file_count);
  if (!counts.every((count) => count !== null)) return undefined;

  const files = counts.reduce((sum, count) => sum + count, 0);
  const total = wholeOf(subtree, ages.map((band) => band.subtree));
  const allocated = target === "allocated" || target === "filesystem";
  const bytes = sizeBasis(target, [...recent.map((band) => band.subtree), total]);
  const basis: RecentBasis = measure === "objects" || (allocated && bytes === "length") ? "files" : bytes;
  const sizes = recent.map((band) => bytesOf(band.subtree, bytes));
  const amount = basis === "files" ? files : sizes.every((size) => size !== null) ? sizes.reduce((sum, size) => sum + size, 0) : null;
  const whole = basis === "files" ? subtree.file_count : bytesOf(total, bytes);
  const text = basis === "files" ? filesLabel(files) : formatBytes(amount);
  const unknown = files === 0 && ages.some((band) => (band.label === "unknown" || band.label === "future") && band.subtree.file_count !== 0);

  return { amount, basis, files, share: shareLabel(amount, whole), text, unknown, whole };
}

/** RecentWrites is what recentWrites finds. */
export type RecentWrites = NonNullable<ReturnType<typeof recentWrites>>;

/**
 * recentTitle is the amount behind the 30 days' share, as its hover: the size, on disk for a
 * Filesystem, or the files, against the whole here.
 */
export function recentTitle(recent: RecentWrites) {
  const before = "modified in the 30 days before the listing";
  if (recent.basis === "files") return `${recent.files.toLocaleString()} of ${filesLabel(recent.whole)} ${before}`;

  return `${recent.text}${recent.basis === "allocated" ? " on disk" : ""} of ${formatBytes(recent.whole)}, files ${before}`;
}

/** ResolutionControl chooses the timeline's unit; Auto lets the server fit the dates. */
function ResolutionControl({ chosen, links, used }: { chosen: Resolution | undefined; links: FilterLinks; used: Resolution }) {
  const router = useRouter();
  const name = `${RESOLUTION_NAMES[used]}${chosen === undefined ? " · auto" : ""}`;
  const choose = (value: string) => navigateTo(router, links.resolution(RESOLUTIONS.find((unit) => unit === value)));

  return <DropdownMenu>
    <DropdownMenuTrigger render={<Button aria-label={`Resolution: ${name}`} size="sm" variant="ghost" />}>
      {name}<ChevronDown aria-hidden data-icon="inline-end" />
    </DropdownMenuTrigger>
    <DropdownMenuContent align="end" aria-label="Resolution">
      <DropdownMenuRadioGroup onValueChange={choose} value={chosen ?? "auto"}>
        <DropdownMenuRadioItem value="auto">Auto</DropdownMenuRadioItem>
        {RESOLUTIONS.map((resolution) => <DropdownMenuRadioItem key={resolution} value={resolution}>{RESOLUTION_NAMES[resolution]}</DropdownMenuRadioItem>)}
      </DropdownMenuRadioGroup>
    </DropdownMenuContent>
  </DropdownMenu>;
}

/**
 * ModifiedPanel is Last modified: what was modified in the last 30 days, then the files by the
 * timeline's unit, each bar zooming into its period, and a link to the files older than the first.
 * A Filesystem's bars and amounts are its space on disk where every bin has one, else the length,
 * named so under the bars. Under a truncated listing (`bound`) its amounts are lower bounds.
 *
 * A bar's link asks for the files of its period. The last period's calendar end can lie after the
 * listing ended (`listingEnd`), and a file dated after that end is in no bar but in the undated
 * count, so the last link ends at the listing's end, inclusive, and counts the files its bar does.
 */
export function ModifiedPanel({ ages, bound = false, chosen, kind, links, listingEnd, measure, sizeBasis: givenBasis, status, subtree, timeline, toggle }: { ages: PathUsage["ages"]; bound?: boolean; chosen: Resolution | undefined; kind?: StorageKind; links: FilterLinks; listingEnd?: string; measure: MeasureKey; sizeBasis?: StorageSizeBasis; status?: ReactNode; subtree: Measure; timeline: PathUsage["timeline"]; toggle?: PanelToggle }) {
  if (!timeline) return <Panel id="overview-modified" title="Last modified" toggle={toggle}>{status}</Panel>;

  const storageBasis = givenBasis ?? sizeBasisFor(kind ?? "bucket");
  const { bins, older, resolution } = timeline;
  const bands: Band[] = bins.map((bin, index) => ({
    href: links.range("modified", [
      `modified:>=${timeValue(bin.start)}`,
      index === bins.length - 1 && listingEnd && Date.parse(listingEnd) < Date.parse(bin.end) ? `modified:<=${listingEnd}` : `modified:<${timeValue(bin.end)}`,
    ]),
    key: bin.start,
    label: periodLabel(bin.start, bin.end),
    subtree: bin.subtree,
  }));
  const recent = recentWrites(ages, subtree, measure, storageBasis);
  const basis = sizeBasis(storageBasis, [...bins.map((bin) => bin.subtree), older]);

  return <Panel control={<ResolutionControl chosen={chosen} links={links} used={resolution} />} id="overview-modified" title="Last modified" toggle={toggle}>
    {recent && subtree.file_count !== null && subtree.file_count > 0 && <p className="overview-takeaway">{recent.unknown ? "No known recent changes" : recent.files === 0 ? "Nothing modified in the past 30 days" : `${recent.text} (${recent.share}) last modified in the past 30 days`}</p>}
    {bands.length > 0 && <>
      <Columns axis={[bands[0].label, bands[bands.length - 1].label]} bands={bands} basis={basis} bound={bound} kind={kind} label={`Files by ${resolution} of last modification`} measure={measure} sizeBasis={storageBasis} />
      <p className="overview-note">
        {measure === "bytes" ? basisName(storageBasis, basis) : "Files"} by {resolution}{chosen === undefined && " (auto)"}, in UTC. Click a bar to zoom into it.
      </p>
    </>}
    {older.file_count !== null && older.file_count > 0 && bins.length > 0 && <LocationLink className="overview-more" href={links.range("modified", [`modified:<${timeValue(bins[0].start)}`])}>
      {bound ? "≥" : ""}{older.file_count.toLocaleString()} older {older.file_count === 1 ? "file" : "files"} ({sizeLabel(bytesOf(older, basis), bound)}) before {instantLabel(bins[0].start)}
    </LocationLink>}
    <p className="overview-note">
      Files in the inventory, by write date. {vocabulary["inventory-date"].sentence}
      {timeline.undated_count > 0 && ` ${timeline.undated_count.toLocaleString()} files have no usable date.`}
    </p>
  </Panel>;
}
