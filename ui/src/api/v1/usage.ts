import { queryOptions } from "@tanstack/react-query";
import type { components } from "../v1.gen";
import { get, route } from "./request";

/**
 * PathUsage is the summary of one folder or key prefix from the inventory in use (`getUsage`,
 * experimental): its `subtree`, its `direct` files, its children and its registered paths.
 */
export type PathUsage = components["schemas"]["PathUsage"];

/** Measure is a count and size of files, in every member of an PathUsage. */
export type Measure = components["schemas"]["Measure"];

/** MeasuredSpace is the space of the volume holding a Filesystem listing's root, as the listing measured it and when (`space`). */
export type MeasuredSpace = components["schemas"]["MeasuredSpace"];

/**
 * usageKeys are the query keys of PathUsage reads; a storage is named by its ID. `all` is the
 * prefix of every one, which a path write invalidates.
 */
export const usageKeys = {
  all: ["usage"] as const,
  forStorage: (storageID: string) => ["usage", storageID] as const,
  one: (storageID: string, path: string) => ["usage", storageID, "v1", path] as const,
};

/** getUsage reads the PathUsage of a path of one storage; the root is the empty path. */
export async function getUsage(storage: string, path: string, signal?: AbortSignal) {
  return get<PathUsage>(route`/storage/${storage}/usage`, { path }, signal);
}

/**
 * usageQuery reads the PathUsage of a path. The inventory read is fixed, but registrations are
 * not, so a read is fresh only until something invalidates `usageKeys.forStorage`.
 */
export const usageQuery = (storageID: string, path: string) => queryOptions({
  queryKey: usageKeys.one(storageID, path),
  queryFn: ({ signal }) => getUsage(storageID, path, signal),
  staleTime: 0,
});
