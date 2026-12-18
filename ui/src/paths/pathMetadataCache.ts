import type { InfiniteData, QueryClient } from "@tanstack/react-query";
import { usageKeys } from "../api/v1/usage";
import { pathKeys, registrationOf, type PathWriteResult } from "../api/v1/paths";
import { type Child, isLiveContents, pathRowFromRegistration, type PathRow, rowKeys } from "../explorer/legacyRows";
import { recordKeys } from "../record/reads";

type ChildCollection = { items: Child[] };

/**
 * updateCachedPathMetadata applies an update to the cached rows of one path in the legacy
 * shapes the explorer and the inspector still render, so an edit shows before its reads return.
 */
function updateCachedPathMetadata(
  queryClient: QueryClient,
  storageID: string,
  path: string,
  update: (row: PathRow) => PathRow,
) {
  queryClient.setQueriesData<PathRow | null>({ queryKey: rowKeys.path(storageID, path) }, (row) => {
    if (!row || row.path !== path) return row;

    return update(row);
  });

  // Children caches hold a collected listing or, for Storage contents, its loaded pages.
  const updateItems = <T extends { items: Child[] }>(collection: T): T => ({
    ...collection,
    items: collection.items.map((child): Child => child.path === path ? { ...child, ...update(child) } : child),
  });
  queryClient.setQueriesData<ChildCollection | InfiniteData<ChildCollection>>({ queryKey: rowKeys.levelsForStorage(storageID) }, (collection) => {
    if (!collection) return collection;
    if ("pages" in collection) return { ...collection, pages: collection.pages.map(updateItems) };

    return updateItems(collection);
  });
}

/**
 * applyPathWrite applies what a registration or an edit stored to the cached rows of its path,
 * and marks stale every read the write can change: a write can register the path and changes
 * what the paths below it inherit, the record's list and its tag keys, and the Overview of every
 * storage, since a machine's page shows each of its Filesystems'.
 */
export function applyPathWrite(queryClient: QueryClient, storageID: string, result: PathWriteResult) {
  const stored = registrationOf(result);
  if (stored) {
    const written = pathRowFromRegistration(stored);
    updateCachedPathMetadata(queryClient, storageID, stored.path, (row) => ({
      ...row,
      attributes: written.attributes,
      description: written.description,
      registered: true,
      registered_at: written.registered_at,
      // A write that sets something on an automatic registration makes it manual.
      registration_method: written.registration_method,
      tags: written.tags,
    }));
  }

  return invalidatePathReads(queryClient, storageID);
}

/** invalidatePathReads marks stale every read a write to, or a refresh of, a storage's paths can change. */
export function invalidatePathReads(queryClient: QueryClient, storageID: string) {
  const reads = [
    // A nested Filesystem's root compares its tags with the effective tags of its folder here.
    pathKeys.pathsForStorage(storageID),
    rowKeys.pathsForStorage(storageID),
    rowKeys.levelsForStorage(storageID),
    usageKeys.all,
    // A refresh can write into the inventory in use, which keeps its ID: the summary read from it is then old.
    ["patterns", storageID],
    recordKeys.all,
    recordKeys.tagKeys,
    // The location page's count of registered paths.
    ["record"],
  ];

  // A live listing reads storage only on a press; a write reaches its rows through updateCachedPathMetadata.
  return Promise.all(reads.map((queryKey) => queryClient.invalidateQueries({ queryKey, predicate: (query) => !isLiveContents(query.queryKey) })));
}
