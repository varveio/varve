import { queryOptions } from "@tanstack/react-query";
import { type Entry, listEntries } from "../api/v1/contents";
import { APIFailure } from "../api/v1/request";
import { usageKeys } from "../api/v1/usage";
import { savedSizeBound } from "../paths/metrics";

/** FOLDER_PAGE is the largest page `listEntries` gives. */
const FOLDER_PAGE = 1000;

/** FOLDER_PAGES bounds how many pages one level's folders are read from, unless a reader gives fewer. */
const FOLDER_PAGES = 10;

/** FILE_KINDS are the entries that are a file or an object and nothing more. */
const FILE_KINDS = new Set<Entry["kind"]>(["file", "object"]);

/**
 * Folder is an entry that is no file or object, with what a page of it needs: its path, null when
 * it cannot be addressed; what the inventory counted at or under it, with its newest write, null
 * where it could not count; whether its sizes are lower bounds and the listing could read it; and
 * its registered description.
 */
export type Folder = {
  path: string | null;
  kind: Entry["kind"];
  readable: boolean;
  sizeBound: boolean;
  subtree: { file_count: number; size_bytes: number | null; allocated_bytes: number | null; last_modified_at: string | null } | null;
  description: string | null;
};

/** folderOf is an entry as a Folder. */
function folderOf(entry: Entry, sizeBound: boolean): Folder {
  const subtree = entry.subtree;

  return {
    path: entry.path,
    kind: entry.kind,
    readable: entry.issue === null,
    sizeBound,
    subtree: subtree && { file_count: subtree.file_count, size_bytes: subtree.size_bytes, allocated_bytes: subtree.allocated_bytes, last_modified_at: subtree.last_modified_at },
    description: entry.registration?.description ?? null,
  };
}

/**
 * LevelFolders are the entries directly inside a path that are no file or object: its folders and
 * key prefixes, and a Filesystem's links and other entries. `complete` says the read reached the
 * last of them in an inventory whose coverage is full.
 */
export type LevelFolders = { entries: Folder[]; complete: boolean };

/**
 * readLevelFolders reads a level from the inventory `inventoryID`, ordered by kind, last first:
 * every entry that is no file or object then comes before the files and objects, so the read
 * follows cursors only until the first file or object. A page from another inventory is refused,
 * so nothing it says is joined to an Overview of this one.
 */
async function readLevelFolders(storageID: string, inventoryID: string, path: string, pages: number, signal: AbortSignal): Promise<LevelFolders> {
  const entries: Folder[] = [];
  let cursor: string | undefined;
  for (let page = 0; page < pages; page++) {
    let answer;
    try {
      answer = await listEntries(storageID, { path: path || undefined, source: "inventory", sort: "kind", direction: "desc", limit: FOLDER_PAGE, cursor }, signal);
    } catch (error) {
      // A Bucket level of more than 1,000,000 objects refuses an order by kind before it reads
      // anything (SORT_READ_LIMIT), so its Overview reads no level: its folders are not known here
      // and the Overview shows none. Showing them wants each folder's figures stored, which this
      // branch does not have; Files lists such a level by name a page at a time.
      if (error instanceof APIFailure && error.code === "SORT_READ_LIMIT") return { entries, complete: false };
      throw error;
    }
    if (answer.listing.inventory_id !== inventoryID) throw new Error("the inventory in use changed");

    const folders = answer.items.filter((entry) => !FILE_KINDS.has(entry.kind));
    const sizeBound = savedSizeBound(answer.listing);
    entries.push(...folders.map((entry) => folderOf(entry, sizeBound)));
    if (folders.length < answer.items.length || answer.next_cursor === null) return { entries, complete: answer.listing.coverage === "full" };

    cursor = answer.next_cursor;
  }

  return { entries, complete: false };
}

/**
 * levelFoldersQuery reads the folders directly inside `path` from the inventory an Overview read,
 * `inventoryID`, in at most `pages` pages: an Overview of another inventory reads afresh. That
 * inventory does not change, so the read stays fresh, as Files' pages do, until a path write
 * invalidates the storage's Overview reads it is keyed under; every view that needs a level within
 * the same bound shares its one read.
 */
export const levelFoldersQuery = (storageID: string, inventoryID: string, path: string, pages = FOLDER_PAGES) => queryOptions({
  queryKey: [...usageKeys.forStorage(storageID), "folders", inventoryID, path, pages] as const,
  queryFn: ({ signal }) => readLevelFolders(storageID, inventoryID, path, pages, signal),
  staleTime: Infinity,
});

/** folderEntry is the entry at `path` among a level's folders, when the level was read. */
export function folderEntry(level: LevelFolders | undefined, path: string) {
  return level?.entries.find((entry) => entry.path === path);
}
