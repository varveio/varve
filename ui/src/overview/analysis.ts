import { queryOptions } from "@tanstack/react-query";
import { usageKeys } from "../api/v1/usage";
import { get, type Route, route } from "../api/v1/request";
import type { components } from "../api/v1.gen";
import type { OverviewFilters } from "../navigation";

/** UsagePart names a part a usage read asks for in `include` (`UsageParts`). */
export type UsagePart = components["schemas"]["UsagePart"];

/** MachineUsage is the overview of a machine's folder (`getMachineUsage`), its paths absolute. */
export type MachineUsage = components["schemas"]["MachineUsage"];

/** pageParts are the parts the Overview page shows; its parts read asks for every one of them. */
export const pageParts: readonly UsagePart[] = [
  "panel_path", "unfiltered", "timeline", "ages", "size_bands", "types", "largest_files",
  "largest_one_percent_size_bytes", "median_bytes", "described", "inspection", "tags", "hints", "space",
];

/** sizeBandKeys are the keys of the size bands (`UsageSizeBand`) by the label a filter link carries. */
const sizeBandKeys: Record<string, components["schemas"]["UsageSizeBand"]> = {
  "0 B": "empty", "<16 KiB": "under_16_kib", "16 KiB-1 MiB": "16_kib_to_1_mib", "1-64 MiB": "1_mib_to_64_mib", ">=64 MiB": "64_mib_and_over",
};

/**
 * overviewParameters are the query parameters of an Overview read of `parts` under the page's
 * filters and timeline unit: `include`, one `tag` for each tag filter, as `KEY=VALUE`, and one
 * parameter for each other filter set, the timeline unit only with parts. An empty type is kept,
 * since it asks for the files with none.
 */
export function overviewParameters(parts: readonly UsagePart[], filters: OverviewFilters) {
  const parameters = new URLSearchParams();
  if (parts.length > 0) parameters.set("include", parts.join(","));
  for (const tag of filters.tags) parameters.append("tag", `${tag.key}=${tag.value}`);

  const single: [string, string | undefined][] = [
    ["size_band", filters.size === undefined ? undefined : sizeBandKeys[filters.size] ?? filters.size],
    ["extension", filters.type],
    ["modified_at_gte", filters.modifiedFrom],
    ["modified_at_lt", filters.modifiedBefore],
    ["resolution", parts.length > 0 ? filters.resolution : undefined],
  ];
  for (const [name, value] of single) {
    if (value !== undefined) parameters.set(name, value);
  }

  return parameters;
}

/**
 * partsQuery reads `endpoint` with `parts` under the page's filters, its key that of the read
 * without them (`key`) followed by the query it sends, under the prefix a path write invalidates;
 * a read with neither has that key alone, so it shares the plain read's (`usageQuery`).
 * A tag filter whose key holds `=` is refused without a read: the server splits a condition at its
 * first `=`, so it would filter by another key and value. A refused filter has a key of its own:
 * its parameters can spell another, valid filter's.
 */
function partsQuery<T>(key: readonly unknown[], endpoint: () => Route, path: string | undefined, parts: readonly UsagePart[], filters: OverviewFilters) {
  const split = filters.tags.find((tag) => tag.key.includes("="));
  const parameters = overviewParameters(parts, filters);
  if (path !== undefined) parameters.set("path", path);
  const asked = parameters.toString();
  const plain = [...parameters.keys()].every((name) => name === "path");

  return queryOptions({
    queryKey: split ? [...key, asked, { refused: split.key }] : plain ? key : [...key, asked],
    queryFn: ({ signal }) => {
      if (split) return Promise.reject(new Error(`the tag key "${split.key}" holds "=", which no tag key can`));

      // `tag` repeats, which a `Query` cannot hold, so the checked route takes the query as built here.
      return get<T>((asked ? `${endpoint()}?${asked}` : endpoint()) as Route, undefined, signal);
    },
    staleTime: 0,
    ...(split ? { retry: false } : {}),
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
