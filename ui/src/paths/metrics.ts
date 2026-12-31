import type { PathRow, Stats } from "../explorer/legacyRows";
import { countOf } from "../lib/count";

/** savedSizeBound reports whether a saved subtree measurement is a lower bound. */
export function savedSizeBound(observation: { coverage?: string | null; unread_entries_only?: number | null } | null | undefined) {
  return observation?.coverage === "truncated" && observation.unread_entries_only == null;
}

export type PathFacet = { hasDescendants: boolean; path: string; row: PathRow | null };

function immediateChildPath(scope: string, path: string): string | null {
  if (path === scope) return null;
  const containedPrefix = scope === "" ? "" : `${scope}/`;
  if (!path.startsWith(containedPrefix)) return null;
  const remainder = path.slice(containedPrefix.length);
  const separator = remainder.indexOf("/");
  return separator === -1 ? path : `${containedPrefix}${remainder.slice(0, separator)}`;
}

export function pathFacets(scope: string, rows: PathRow[]): PathFacet[] {
  const facets = new Map<string, PathFacet>();
  for (const row of rows) {
    const path = immediateChildPath(scope, row.path);
    if (!path) continue;
    const facet = facets.get(path) ?? { hasDescendants: false, path, row: null };
    if (row.path === path) facet.row = row;
    else facet.hasDescendants = true;
    facets.set(path, facet);
  }
  return [...facets.values()].sort((left, right) => left.path.localeCompare(right.path));
}

export function scopeBreadcrumbs(scope: string) {
  if (scope === "") return [""];
  const segments = scope.split("/");
  return ["", ...segments.map((_, index) => segments.slice(0, index + 1).join("/"))];
}

export function formatCount(stats: Stats | null) { return stats ? stats.count.toLocaleString() : "—"; }

export function formatSize(stats: Stats | null) {
  if (!stats) return "—";
  return formatBytes(stats.bytes);
}

const UNIT_PREFIXES = "KMGTPE";

/**
 * formatBytes writes a size as the command line does (`formatBytes` in internal/cli, and *Read a
 * byte figure* in api/v1/spec/cli/output-human.md): powers of 1024, one decimal, the next unit
 * where rounding reaches 1024, and no thousands separator. An unknown size is `unknown`.
 */
export function formatBytes(bytes: number | null, unknown = "—") {
  if (bytes === null) return unknown;
  if (bytes < 1024) return `${Math.round(bytes)} B`;

  let value = bytes / 1024;
  let exponent = 0;
  for (; value >= 1024 && exponent < UNIT_PREFIXES.length - 1; exponent++) value /= 1024;
  value = Math.round(value * 10) / 10;
  if (value === 1024 && exponent < UNIT_PREFIXES.length - 1) {
    value = 1;
    exponent++;
  }

  return `${value.toFixed(1)} ${UNIT_PREFIXES[exponent]}iB`;
}

/**
 * shareLabel writes part of a whole as a whole percentage (*Format figures in the table report* in
 * api/v1/spec/cli/commands/patterns-report.md): one that rounds to 100% and is not all of it is
 * `>99%`, one above nothing that rounds to 0% is `<1%`. Without a whole above zero it is `unknown`.
 */
export function shareLabel(part: number | null, whole: number | null, unknown = "—") {
  if (part === null || whole === null || whole <= 0 || part < 0) return unknown;

  const percent = Math.round((100 * part) / whole);
  if (part < whole && percent === 100) return ">99%";
  if (part > 0 && percent === 0) return "<1%";
  return `${percent}%`;
}

/**
 * ON_DISK and APPARENT_SIZE name a Filesystem's two sizes everywhere in the browser, here alone so
 * that renaming either is a one-line change: its space on disk, the one size it leads with, as
 * `varve du` prints it, and the length of its files, which is secondary (`varve du -o wide`, APPARENT
 * SIZE). A Bucket has one size, "Size".
 */
export const ON_DISK = "On disk";
export const APPARENT_SIZE = "Apparent size";

/** SizeBasis says whether a storage leads with space on disk ("allocated") or file length ("logical"). */
export type SizeBasis = "allocated" | "logical";

/** sizeBasisFor returns the SizeBasis of a storage from its explicit sizeBasis or kind. */
export function sizeBasisFor(kind: "filesystem" | "bucket", resource?: { sizeBasis?: SizeBasis }): SizeBasis {
  return resource?.sizeBasis ?? (kind === "filesystem" ? "allocated" : "logical");
}

function usesAllocated(basis: SizeBasis | "filesystem" | "bucket" | undefined) {
  return basis === "allocated" || basis === "filesystem";
}

/** idSizeBasis is the size a storage shows as far as its ID says: a page that holds its storage list asks storageSizeBasis. */
export function idSizeBasis(storageID: string): SizeBasis {
  return storageID.toLowerCase().startsWith("bk_") ? "logical" : "allocated";
}

/**
 * unsizedNote says how many files the lengths a page shows leave out, those with no recorded length
 * (`Measure.unsized_files`); undefined where they leave out none. The sizes themselves carry no mark
 * for it: a page says it once, for the measurement that holds the others (*A sum of what is known*
 * in api/v1/spec/api/schemas/Measure.md). An allocated storage leads with space on disk, which this
 * does not count; a list of both sizes has no one `basis` and shows lengths.
 */
export function unsizedNote(basis: SizeBasis | undefined, measure: { unsized_files?: number } | null | undefined) {
  const unsized = measure?.unsized_files ?? 0;
  return basis === "allocated" || unsized === 0 ? undefined : `Sizes exclude ${countOf(unsized, "file")} with no recorded length.`;
}

/** sizeHeading labels the size column for the storage it measures. */
export function sizeHeading(basis: SizeBasis | "filesystem" | "bucket" | undefined) {
  return usesAllocated(basis) ? ON_DISK : "Size";
}

/** lengthLabel names the length of a storage's files: an allocated storage's apparent size, a logical storage's one size. */
export function lengthLabel(basis: SizeBasis | "filesystem" | "bucket") {
  return usesAllocated(basis) ? APPARENT_SIZE : "Size";
}

/** sizeFacts labels formatted figures for a hover, the space on disk first, including unknown allocation. */
export function sizeFacts(basis: SizeBasis | "filesystem" | "bucket", size: string, onDisk: string) {
  return usesAllocated(basis) ? `${ON_DISK}: ${onDisk === "—" ? "unavailable" : onDisk} · ${APPARENT_SIZE}: ${size}` : `Size: ${size}`;
}

/** apparentSizeFact is a Filesystem's length as the quiet line or hover beside its space on disk says it. */
export function apparentSizeFact(size: string) {
  return `${APPARENT_SIZE}: ${size}`;
}

/** lengthWords follow a figure that is a length beside figures on disk, on an allocated storage: `680 KiB apparent size`. A logical storage's sizes are all lengths. */
export function lengthWords(basis: SizeBasis) {
  return basis === "allocated" ? ` ${APPARENT_SIZE.toLowerCase()}` : "";
}

/** onDiskText is a Filesystem's one figure where nothing heads it: its formatted space on disk, then "on disk". */
export function onDiskText(onDisk: string) {
  return `${onDisk} ${ON_DISK.toLowerCase()}`;
}

/** swathRunSuffix marks evidence computed from a Swath run, whose time is the run's publication, not the refresh. */
export function swathRunSuffix(source: string | null | undefined) {
  return source === "inventory" ? " · inventory" : "";
}
