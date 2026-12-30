import type { PathRow, Stats } from "../explorer/legacyRows";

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

export function formatBytes(bytes: number | null) {
  if (bytes === null) return "—";
  if (bytes < 1024) return `${bytes.toLocaleString()} B`;
  const units = ["KiB", "MiB", "GiB", "TiB", "PiB"];
  let value = bytes;
  let unit = "B";
  for (const candidate of units) { value /= 1024; unit = candidate; if (value < 1024) break; }
  return `${value.toFixed(value >= 10 ? 0 : 1)} ${unit}`;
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
