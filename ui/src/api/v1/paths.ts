import { queryOptions } from "@tanstack/react-query";
import type { components, operations } from "../v1.gen";
import type { CreateInventoryResult } from "./inventories";
import { APIFailure, every, get, type Page, patch, post, route } from "./request";

export type Path = components["schemas"]["Path"];

/** pathKeys are the query keys of registered-path reads. */
export const pathKeys = {
  pathsForStorage: (storage: string) => ["v1", "path", storage] as const,
  path: (storage: string, path: string) => ["v1", "path", storage, path] as const,
};

/**
 * getPath reads one registered path; the root of a storage is the empty path. An automatic
 * registration is read as the registered path it is, which the pages mark as automatic
 * (`include_automatic`); the root is never one.
 */
export async function getPath(storage: string, path: string, signal?: AbortSignal) {
  return get<Path>(route`/storage/${storage}/path`, path === "" ? { path } : { path, include_automatic: true }, signal);
}

/**
 * pathAbove is the path whose nearest registered path at or above it is the nearest above `path`:
 * a Bucket key's prefix through its last "/" before the end, a Filesystem path's parent folder.
 */
export function pathAbove(kind: "filesystem" | "bucket", path: string) {
  const trimmed = kind === "bucket" ? path.slice(0, -1) : path;
  const slash = trimmed.lastIndexOf("/");

  return kind === "bucket" ? trimmed.slice(0, slash + 1) : trimmed.slice(0, Math.max(slash, 0));
}

/**
 * nearestPathQuery reads the nearest registered path at or above `path` (`getPath`): the path
 * itself, or the one its PATH_NOT_REGISTERED refusal names; null when none is.
 */
export function nearestPathQuery(storage: string, path: string) {
  return queryOptions({
    queryKey: [...pathKeys.path(storage, path), "nearest"] as const,
    queryFn: async ({ signal }): Promise<Path | null> => {
      try {
        return await getPath(storage, path, signal);
      } catch (error) {
        if (!(error instanceof APIFailure) || error.code !== "PATH_NOT_REGISTERED") throw error;
        const nearest = error.body.details.nearest_registered_path;
        if (nearest === null) return null;
        if (typeof nearest !== "string") throw error;
        return await getPath(storage, nearest, signal);
      }
    },
  });
}

/**
 * PathSelection is what `listPaths` selects by: `under_path`, and with it `nearest_descendants`,
 * and `include_automatic`, which lists the automatic registrations too.
 */
export type PathSelection = Pick<NonNullable<operations["listPaths"]["parameters"]["query"]>, "under_path" | "nearest_descendants" | "include_automatic">;

/** listPaths reads every registered path of one storage, in path order, comparing bytes. */
export async function listPaths(storage: string, selection: PathSelection = {}, signal?: AbortSignal) {
  return every<Path>(route`/storage/${storage}/paths`, selection, signal);
}

/** listPathsPage reads one page of `listPaths`: up to `limit` paths, after `cursor` when given. */
export async function listPathsPage(storage: string, selection: PathSelection, page: { limit: number; cursor?: string }, signal?: AbortSignal) {
  return get<Page<Path>>(route`/storage/${storage}/paths`, { ...selection, ...page }, signal);
}

export type Observation = components["schemas"]["Observation"];

/**
 * rootQuery reads a storage's root once and keeps it for the session: a failed read is not
 * retried, and a row seen again is not read again.
 */
export const rootQuery = (storage: string) => queryOptions({
  queryKey: pathKeys.path(storage, ""),
  queryFn: ({ signal }) => getPath(storage, "", signal),
  gcTime: Infinity,
  retry: false,
  retryOnMount: false,
  staleTime: Infinity,
});

/** observationOf is what a path's last refresh found, or null when it was never refreshed. */
export function observationOf(path: Path): Observation | null {
  return path.observation;
}

/** subtreeOf is the figures of everything at or under a path, or null where its last refresh has none. */
export function subtreeOf(path: Path) {
  return observationOf(path)?.subtree ?? null;
}

/** PathWriteResult is what a registration or an edit stored: the path after it, and what changed. */
export type PathWriteResult = components["schemas"]["PathWriteResult"];

/** PathPatch is an edit of a path's description, tags and attributes, as a JSON Merge Patch. */
export type PathPatch = components["schemas"]["PathPatch"];

/** registrationOf is the path a write stored, or null for a removal from a path not registered. */
export function registrationOf(result: PathWriteResult): Path | null {
  return result.registration;
}

/** registerPath registers a path; a path already registered answers `created: false`. */
export async function registerPath(storage: string, path: string) {
  return post<PathWriteResult>(route`/storage/${storage}/paths`, { path });
}

/** updatePath applies one edit to a path, registering it when the edit sets something. */
export async function updatePath(storage: string, path: string, edit: PathPatch) {
  return patch<PathWriteResult>(route`/storage/${storage}/path`, edit, undefined, { path });
}

export type RefreshResult = components["schemas"]["RefreshResult"];

export type Source = components["schemas"]["Source"];

/**
 * RefreshAnswer is a refresh's answer: the read of a path, or, for the root of a storage, the
 * listing of the whole storage it started or joined.
 */
export type RefreshAnswer = RefreshResult | CreateInventoryResult;

/** listedAnew reports whether a refresh's answer is a listing of the whole storage, not a read. */
export function listedAnew(answer: RefreshAnswer): answer is CreateInventoryResult {
  return "inventory" in answer;
}

/** refreshPath reads storage again for a registered path, from `source` when one is named. */
export async function refreshPath(storage: string, path: string, source?: Source) {
  return post<RefreshAnswer>(route`/storage/${storage}/path/refresh`, source ? { source } : {}, undefined, { path });
}
