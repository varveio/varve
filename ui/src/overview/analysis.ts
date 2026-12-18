import { queryOptions } from "@tanstack/react-query";
import { usageKeys } from "../api/v1/usage";
import { get, type Query, type Route, route } from "../api/v1/request";
import type { components } from "../api/v1.gen";
import type { OverviewFilters } from "../navigation";
import { tokenizeQuery } from "../record/query";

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
 * overviewParameters are the query parameters of an Overview read of `parts` under the page's
 * filters and timeline unit: `include` once per part, the files query as `query`, and the timeline
 * unit only with parts.
 */
export function overviewParameters(parts: readonly UsagePart[], filters: OverviewFilters) {
  const parameters = new URLSearchParams();
  for (const part of parts) parameters.append("include", part);
  if (filters.query.trim()) parameters.set("query", filters.query);
  if (parts.length > 0 && filters.resolution !== undefined) parameters.set("resolution", filters.resolution);
  return parameters;
}

/**
 * partsQuery reads `endpoint` with `parts` under the page's filters, its key that of the read
 * without them (`key`) followed by the query it sends, under the prefix a path write invalidates;
 * a read with neither has that key alone, so it shares the plain read's (`usageQuery`).
 * A query the bar cannot split is refused without a read, as Registered paths does, under a key of
 * its own; the bar says why.
 */
function partsQuery<T>(key: readonly unknown[], endpoint: () => Route, path: string | undefined, parts: readonly UsagePart[], filters: OverviewFilters) {
  const problem = tokenizeQuery(filters.query).problem;
  const parameters = overviewParameters(parts, filters);
  if (path !== undefined) parameters.set("path", path);
  const asked = parameters.toString();
  const plain = [...parameters.keys()].every((name) => name === "path");

  return queryOptions({
    queryKey: problem ? [...key, asked, { refused: problem.message }] : plain ? key : [...key, asked],
    queryFn: ({ signal }) => {
      if (problem) return Promise.reject(new Error(problem.message));

      // Each parameter goes as every value it has, so `include` is sent once per part.
      const query: Query = {};
      for (const name of parameters.keys()) query[name] = parameters.getAll(name);
      return get<T>(endpoint(), query, signal);
    },
    staleTime: 0,
    ...(problem ? { retry: false } : {}),
  });
}

/**
 * overviewPartsQuery reads the Overview of a storage's path with `parts` under the page's filters;
 * the Overview page reads through this query and its plain form, `pageQuery`.
 */
export function overviewPartsQuery(storageID: string, path: string, parts: readonly UsagePart[], filters: OverviewFilters = { query: "" }) {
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

// getPathPatterns, “How much it reads”, refuses a known file count above limit_entries.
const PATH_PATTERNS_READ_LIMIT = 1_000_000;

/** overSummaryLimit says a count of files is more than a summary reads. */
export function overSummaryLimit(count: number | null | undefined) {
  return count != null && count > PATH_PATTERNS_READ_LIMIT;
}

/** isBigOverview reports whether the unfiltered usage count exceeds the patterns limit. */
export function isBigOverview(usage: components["schemas"]["PathUsage"] | undefined) {
  const count = usage?.subtree.file_count;
  return count != null && count > PATH_PATTERNS_READ_LIMIT;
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
