import { queryOptions } from "@tanstack/react-query";
import type { components } from "../v1.gen";
import { APIFailure, get, route } from "./request";

/**
 * PathUsage is the summary of one folder or key prefix from the inventory in use (`getUsage`):
 * its `subtree`, its `direct` files, its children and its registered paths.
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

/**
 * listsNothing says an inventory's answer holds nothing at or under its path: no entry of that
 * name, no file and no child (`getUsage`, *Inventory coverage*). The path is then not in the
 * inventory, a folder with nothing in it apart: that one has a kind.
 */
export function listsNothing(usage: PathUsage) {
  return usage.kind === null && usage.entry === null && usage.children.length === 0 && (usage.subtree?.file_count ?? 0) === 0;
}

/** getUsage reads the PathUsage of a path of one storage; the root is the empty path. */
export async function getUsage(storage: string, path: string, signal?: AbortSignal) {
  return get<PathUsage>(route`/storage/${storage}/usage`, { path }, signal);
}

/**
 * subtreeQuery reads the totals at and under one path and nothing of its children (`getUsage` at
 * depth 0), as a key prefix that a listing left unsized asks for. It reads every object under the
 * path, so it is read only when asked for, and kept until a path write invalidates it.
 */
export const subtreeQuery = (storageID: string, path: string) => queryOptions({
  queryKey: [...usageKeys.one(storageID, path), "subtree"] as const,
  queryFn: ({ signal }) => get<PathUsage>(route`/storage/${storageID}/usage`, { path, depth: 0 }, signal),
  staleTime: Infinity,
});

/**
 * usageQuery reads the PathUsage of a path. The inventory read is fixed, but registrations are
 * not, so a read is fresh only until something invalidates `usageKeys.forStorage`.
 */
export const usageQuery = (storageID: string, path: string) => queryOptions({
  queryKey: usageKeys.one(storageID, path),
  queryFn: ({ signal }) => getUsage(storageID, path, signal),
  staleTime: 0,
});

/** NotSized is a path a request does not size: the most objects it sizes one by one, and whether the path itself holds more (`exact`) or a folder holding it does. */
export type NotSized = { limit: number; exact: boolean };

/**
 * notSized says when `error` is the refusal of a path that is not sized: it holds more objects than
 * a request sizes one by one and is not registered (`USAGE_FILE_LIMIT`, reason `not_registered`).
 * Registering it and an inventory count size it. It is undefined for any other answer.
 */
export function notSized(error: unknown): NotSized | undefined {
  if (!(error instanceof APIFailure) || error.code !== "USAGE_FILE_LIMIT" || error.body.details?.reason !== "not_registered") return undefined;
  const limit = error.body.details?.limit_files;
  return typeof limit === "number" ? { limit, exact: error.body.details?.exact === true } : undefined;
}

/** notSizedText says a path is not sized and, where the server writes, how to size it. */
export function notSizedText({ limit, exact }: NotSized, writes: boolean) {
  const why = exact ? `more than ${limit.toLocaleString()} objects` : `in a folder of more than ${limit.toLocaleString()} objects`;
  return writes ? `Not sized: ${why}. Run an inventory count to size it.` : `Not sized: ${why}.`;
}

/**
 * usageLimited is `error` when it is a refusal of a usage read of a path that holds more objects
 * than a request reads one by one (`USAGE_FILE_LIMIT`), for any reason: its message says why and
 * what answers it. Another read of the same path is refused the same way until the record changes.
 */
export function usageLimited(error: unknown): APIFailure | undefined {
  return error instanceof APIFailure && error.code === "USAGE_FILE_LIMIT" ? error : undefined;
}
