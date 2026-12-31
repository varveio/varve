import { type QueryClient, useQuery, useQueryClient } from "@tanstack/react-query";
import { type Measure, type PathUsage, usageKeys, usageLimited, usageQuery } from "../api/v1/usage";
import type { StorageResource } from "../explorer/StorageExplorer";
import { filesystemStarts, foldersHoldingVolumes, pinnedVolumes } from "../storage/volumes";
import { descending } from "./cost";
import { levelFoldersQuery } from "./levelFolders";

/** LEADING_FOLDERS is how many folders the Folders table lists before it folds the rest into Other. */
const LEADING_FOLDERS = 10;

/** COLLAPSE_LEVELS bounds how many single-folder levels one page passes through. */
const COLLAPSE_LEVELS = 16;

/**
 * sumMeasures adds measures up: the file count is unknown where any part's is, a size is the sum of
 * the parts that know it and unknown where none does, and the counts of what is left out add up. The
 * length is unknown too where that of every counted file is: the 0 of an empty folder is not their size.
 */
function sumMeasures(parts: Measure[]): Measure {
  const count = (values: number[]) => values.reduce((total, value) => total + value, 0);
  const all = (values: (number | null)[]) => values.every((value) => value !== null) ? count(values as number[]) : null;
  const known = (values: (number | null)[]) => values.some((value) => value !== null) ? count(values.filter((value) => value !== null)) : null;

  const unsized_files = count(parts.map((part) => part.unsized_files));

  return {
    file_count: all(parts.map((part) => part.file_count)),
    size_bytes: unsized_files > 0 && unsized_files === known(parts.map((part) => part.file_count)) ? null : known(parts.map((part) => part.size_bytes)),
    allocated_bytes: known(parts.map((part) => part.allocated_bytes)),
    unsized_files,
    unmeasured_entries: count(parts.map((part) => part.unmeasured_entries)),
  };
}

/**
 * foldFolders ranks folders by `figure`, largest first and unknown last, and keeps the leading ones;
 * `other` is the folders it folds, how many, and their measures added up, never a remainder of the
 * total, which on a Filesystem counts a hard-linked file once where several folders each count it.
 */
export function foldFolders<Row extends { subtree: Measure }>(rows: Row[], figure: (row: Row) => number | undefined) {
  const ranked = [...rows].sort((left, right) => descending(figure(left), figure(right)));
  const leading = ranked.slice(0, LEADING_FOLDERS);
  const folded = ranked.slice(LEADING_FOLDERS);
  if (folded.length === 0) return { leading, other: undefined };

  return { leading, other: { count: folded.length, rows: folded, subtree: sumMeasures(folded.map((row) => row.subtree)) } };
}

/**
 * onlyFolder is the one folder of `overview` the page shows in its place, if any: the level is
 * fully listed, holds no file and one folder, and on a Filesystem no other entry and no other
 * volume, so passing through it hides nothing.
 */
async function onlyFolder(client: QueryClient, kind: "filesystem" | "bucket", resource: StorageResource, overview: PathUsage) {
  const [child] = overview.children;
  if (overview.coverage !== "full" || overview.direct.file_count !== 0 || overview.children.length !== 1) return undefined;
  if (child.kind !== "prefix" && child.kind !== "directory") return undefined;
  // A folder whose name is not valid UTF-8 has no path to read it by.
  if (child.path === null) return undefined;
  if (kind === "bucket") return child.path;
  if (overview.inventory_id === null) return undefined;

  const starts = filesystemStarts(resource.filesystems, resource.id);
  if (pinnedVolumes(starts, overview.path, resource.filesystems).length > 0 || foldersHoldingVolumes(starts, overview.path).length > 0) return undefined;

  const level = await client.fetchQuery(levelFoldersQuery(resource.id, overview.inventory_id, overview.path));
  const alone = level.complete && level.entries.length === 1 && level.entries[0].path === child.path && level.entries[0].readable;

  return alone ? child.path : undefined;
}

/**
 * useCollapsed follows a chain of single folders down from `overview`, up to 16 levels, reading
 * each level's Overview as a page of it would, and is the Overview of where the chain stops. It
 * reads nothing where `overview` holds files or more than one folder, and stops before a level read
 * from another inventory, whose folders the level above it was not checked against.
 */
export function useCollapsed(kind: "filesystem" | "bucket", resource: StorageResource, overview: PathUsage | undefined) {
  const client = useQueryClient();

  return useQuery({
    queryKey: [...usageKeys.forStorage(resource.id), "collapsed", overview?.inventory_id, overview?.path] as const,
    queryFn: async () => {
      let scope = overview as PathUsage;
      for (let level = 0; level < COLLAPSE_LEVELS; level++) {
        const next = await onlyFolder(client, kind, resource, scope);
        if (next === undefined) break;

        let deeper: PathUsage;
        try {
          deeper = await client.fetchQuery(usageQuery(resource.id, next));
        } catch (error) {
          // A folder too large to read one by one ends the chain where it is.
          if (usageLimited(error)) break;
          throw error;
        }
        if (deeper.inventory_id !== scope.inventory_id) break;

        scope = deeper;
      }

      return scope;
    },
    enabled: overview !== undefined && overview.direct.file_count === 0 && overview.children.length === 1,
    staleTime: 0,
  });
}

/** useInspectionScope follows the unfiltered file-bearing chain that inspection summarizes. */
export function useInspectionScope(storageID: string, overview: PathUsage | undefined) {
  const client = useQueryClient();

  return useQuery({
    queryKey: [...usageKeys.forStorage(storageID), "inspection-scope", overview?.inventory_id, overview?.path] as const,
    queryFn: async () => {
      let scope = overview!;
      for (let level = 0; level < COLLAPSE_LEVELS; level++) {
        if (scope.direct.file_count !== 0) return scope.direct.file_count === null ? null : scope.path;
        const bearing = scope.children.filter((child) => child.subtree.file_count !== 0);
        if (bearing.length !== 1) return bearing.some((child) => child.subtree.file_count === null) ? null : scope.path;
        const [child] = bearing;
        if (child.path === null || child.subtree.file_count === null) return null;
        const deeper = await client.fetchQuery({ ...usageQuery(storageID, child.path), retry: false });
        if (deeper.inventory_id !== scope.inventory_id || deeper.path !== child.path) return null;
        scope = deeper;
      }

      return null;
    },
    enabled: overview !== undefined,
    retry: false,
  });
}
