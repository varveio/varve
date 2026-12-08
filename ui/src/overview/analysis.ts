import { queryOptions } from "@tanstack/react-query";
import { usageKeys } from "../api/v1/usage";
import { get, type Route, route } from "../api/v1/request";
import type { components } from "../api/v1.gen";
import type { OverviewFilters } from "../navigation";
import { tagField, valuesTerm, withTerm } from "../record/query";

/** UsagePart names a part a usage read asks for in `include` (`UsageParts`). */
export type UsagePart = components["schemas"]["UsagePart"];

/** MachineUsage is the overview of a machine's folder (`getMachineUsage`), its paths absolute. */
export type MachineUsage = components["schemas"]["MachineUsage"];

/** pageParts are the parts the Overview page shows; its parts read asks for every one of them. */
export const pageParts: readonly UsagePart[] = [
  "panel_path", "unfiltered", "timeline", "ages", "size_bands", "types", "largest_files",
  "largest_one_percent_size_bytes", "median_bytes", "described", "inspection", "tags", "hints", "space",
];

/**
 * sizeBandQueries are the conditions that keep the files of a size band, by the label a filter
 * link carries: two terms on one field narrow to one half-open range, as the band is.
 */
const sizeBandQueries: Record<string, string> = {
  "0 B": "file_size:0",
  "<16 KiB": "file_size:>0 file_size:<16KiB",
  "16 KiB-1 MiB": "file_size:>=16KiB file_size:<1MiB",
  "1-64 MiB": "file_size:>=1MiB file_size:<64MiB",
  ">=64 MiB": "file_size:>=64MiB",
};

/**
 * overviewParameters are the query parameters of an Overview read of `parts` under the page's
 * filters and timeline unit: `include`, one `query` that holds every filter set, and the timeline
 * unit only with parts. An empty tag value or type keeps the files with none. A size that names
 * no band is refused without a read (`partsQuery`), so it adds no condition here.
 */
export function overviewParameters(parts: readonly UsagePart[], filters: OverviewFilters) {
  const parameters = new URLSearchParams();
  if (parts.length > 0) parameters.set("include", parts.join(","));

  let query = "";
  for (const tag of filters.tags) {
    query = withTerm(query, tag.value === "" ? `-${tagField(tag.key)}:*` : valuesTerm(tagField(tag.key), [tag.value]));
  }
  const band = filters.size === undefined ? undefined : sizeBandQueries[filters.size];
  if (band !== undefined) query = withTerm(query, band);
  if (filters.type !== undefined) query = withTerm(query, filters.type === "" ? "-ext:*" : valuesTerm("ext", [filters.type]));
  if (filters.modifiedFrom !== undefined) query = withTerm(query, `modified:>=${filters.modifiedFrom}`);
  if (filters.modifiedBefore !== undefined) query = withTerm(query, `modified:<${filters.modifiedBefore}`);
  if (query) parameters.set("query", query);

  if (parts.length > 0 && filters.resolution !== undefined) parameters.set("resolution", filters.resolution);
  return parameters;
}

/**
 * partsQuery reads `endpoint` with `parts` under the page's filters, its key that of the read
 * without them (`key`) followed by the query it sends, under the prefix a path write invalidates;
 * a read with neither has that key alone, so it shares the plain read's (`usageQuery`).
 * A size that names no band is refused without a read. A refused filter has a key of its own:
 * its parameters are those of the read without it.
 */
function partsQuery<T>(key: readonly unknown[], endpoint: () => Route, path: string | undefined, parts: readonly UsagePart[], filters: OverviewFilters) {
  const unknownBand = filters.size !== undefined && !(filters.size in sizeBandQueries) ? filters.size : undefined;
  const parameters = overviewParameters(parts, filters);
  if (path !== undefined) parameters.set("path", path);
  const asked = parameters.toString();
  const plain = [...parameters.keys()].every((name) => name === "path");

  return queryOptions({
    queryKey: unknownBand !== undefined ? [...key, asked, { refused: unknownBand }] : plain ? key : [...key, asked],
    queryFn: ({ signal }) => {
      if (unknownBand !== undefined) return Promise.reject(new Error(`"${unknownBand}" is not a size band`));

      return get<T>(endpoint(), Object.fromEntries(parameters), signal);
    },
    staleTime: 0,
    ...(unknownBand !== undefined ? { retry: false } : {}),
  });
}

/**
 * overviewPartsQuery reads the Overview of a storage's path with `parts` under the page's filters;
 * the Overview page reads through this query and its plain form, `pageQuery`.
 */
export function overviewPartsQuery(storageID: string, path: string, parts: readonly UsagePart[], filters: OverviewFilters = { tags: [] }) {
  return partsQuery<components["schemas"]["PathUsage"]>(usageKeys.one(storageID, path), () => route`/storage/${storageID}/usage`, path, parts, filters);
}

/**
 * namesObject says whether `path` of `storageID` is a Bucket key that does not end in `/`, which
 * names one object and has no parts.
 */
export function namesObject(storageID: string, path: string) {
  return storageID.toLowerCase().startsWith("bk_") && path !== "" && !path.endsWith("/");
}

/**
 * pageQuery is the Overview read without parts. By default it counts the entire folder and
 * supplies the header and measure switch.
 */
export function pageQuery(storageID: string, path: string, filters?: OverviewFilters) {
  return overviewPartsQuery(storageID, path, [], filters);
}

// getFilePatterns, “How much it reads”, refuses a known file count above limit_rows.
const FILE_PATTERNS_ROW_LIMIT = 1_000_000;

/** isBigOverview reports whether the unfiltered usage count exceeds the file-patterns limit. */
export function isBigOverview(usage: components["schemas"]["PathUsage"] | undefined) {
  const count = usage?.subtree.file_count;
  return count != null && count > FILE_PATTERNS_ROW_LIMIT;
}

/** bigPageParts loads the initial panels and the figures used by Totals. */
export function bigPageParts(kind: "filesystem" | "bucket"): readonly UsagePart[] {
  const parts: UsagePart[] = ["ages", "largest_files", "median_bytes", "described", "inspection", "tags", "hints"];
  if (kind === "filesystem") parts.push("space");
  return parts;
}

/** machineUsageQuery reads a machine's root folder with `parts` under the page's filters. */
export function machineUsageQuery(machineID: string, parts: readonly UsagePart[], filters: OverviewFilters) {
  return partsQuery<MachineUsage>([...usageKeys.all, "machine", machineID], () => route`/machines/${machineID}/usage`, undefined, parts, filters);
}
