import { useQueries, useQuery } from "@tanstack/react-query";
import type { PathUsage } from "../api/v1/usage";
import { LocationLink } from "../components/LocationLink";
import { LoadingRegion } from "../components/ui/region";
import { apparentSizeFact, type SizeBasis, sizeBasisFor, sizeFacts, sizeHeading } from "../paths/metrics";
import { RelativeTime } from "../paths/RelativeTime";
import { exactCount } from "./charts";
import { descending, sizeLabel } from "./cost";
import { type Folder, folderEntry, levelFoldersQuery } from "./levelFolders";
import { printablePath } from "../lib/printable";

/** FOLDER_ROWS is how many folders a list shows. */
const FOLDER_ROWS = 8;

/** INSPECTED is how many folders here, the largest by size and again by files, the lists look inside. */
const INSPECTED = 16;

/** INSPECTED_PAGES is how many entries pages, shared out among the inspected folders, the lists read inside them. */
const INSPECTED_PAGES = 2 * INSPECTED;

/** QUIET is how long before the listing a folder's newest write has to be for No recent writes. */
const QUIET = 30 * 86_400_000;

/** SMALL_FILES and SMALL_AVERAGE are the least files, and the average size they stay under, of Many small files. */
const SMALL_FILES = 100;
const SMALL_AVERAGE = 64 * 1024;

/** FolderList is which list of folders Worth a look shows. */
export type FolderList = "quiet" | "small";

/** Candidate is a folder a list may show, with what the inventory counted at or under it. */
type Candidate = Folder & { path: string; subtree: NonNullable<Folder["subtree"]> };

/** Addressed is a folder here that has a path; one whose name is not valid UTF-8 has none (`UsageAddress`). */
type Addressed = PathUsage["children"][number] & { path: string };

/** displayedBytes is the size basis for the storage. */
function displayedBytes(sizeBasis: SizeBasis, subtree: Pick<NonNullable<Folder["subtree"]>, "allocated_bytes" | "size_bytes">) {
  return (sizeBasis === "allocated" ? subtree.allocated_bytes : subtree.size_bytes) ?? undefined;
}

/**
 * inspected are the folders here the lists look inside: the largest by size, and the largest by
 * files, among those that have a path. A folder with none cannot be read, so it is left out, and a
 * list that left one out is read from part of the folders.
 */
function inspected(sizeBasis: SizeBasis, children: PathUsage["children"]) {
  const addressed = children.filter((child): child is Addressed => child.path !== null);
  const bySize = [...addressed].sort((left, right) => descending(displayedBytes(sizeBasis, left.subtree), displayedBytes(sizeBasis, right.subtree)));
  const byFiles = [...addressed].sort((left, right) => descending(left.subtree.file_count ?? undefined, right.subtree.file_count ?? undefined));

  return [...new Set([...bySize.slice(0, INSPECTED), ...byFiles.slice(0, INSPECTED)])];
}

/** FOLDER_KINDS are the entries that are a folder or key prefix. */
const FOLDER_KINDS = new Set<Folder["kind"]>(["directory", "prefix", "object_and_prefix"]);

/** isFolder says whether an entry is a folder or key prefix the inventory counted, with a path to open. */
function isFolder(entry: Folder): entry is Candidate {
  return entry.path !== null && entry.subtree !== null && FOLDER_KINDS.has(entry.kind);
}

/**
 * useCandidates reads, from the inventory of `overview`, the folders here and those inside the
 * inspected `folders`, every page of each level before anything is ranked, within an equal share
 * of INSPECTED_PAGES each and with no retry, which would read past it. The candidates are the
 * folders inside the inspected folders, and the inspected folders that hold none. `complete` says
 * nothing was left out: no level unread, cut short or in an inventory with incomplete coverage, no
 * folder in it uncounted or without a path, and no folder here left uninspected.
 */
function useCandidates(overview: PathUsage, folders: Addressed[]) {
  const inventoryID = overview.inventory_id;
  if (inventoryID === null) throw new Error("Expected inventory usage");
  const read = (path: string, pages?: number) => levelFoldersQuery(overview.storage_id, inventoryID, path, pages);
  const here = useQuery(read(overview.path));
  const levels = useQueries({ queries: folders.map((child) => ({ ...read(child.path, Math.floor(INSPECTED_PAGES / folders.length)), retry: false })) });

  const candidates: Candidate[] = [];
  const foldersHere = here.data?.entries.filter((entry) => FOLDER_KINDS.has(entry.kind)) ?? [];
  let complete = overview.coverage === "full" && here.data?.complete === true && foldersHere.every(isFolder) && folders.length === overview.children.length;
  folders.forEach((child, index) => {
    const level = levels[index].data;
    const kept = level?.entries.filter((entry) => FOLDER_KINDS.has(entry.kind)) ?? [];
    const inside = kept.filter(isFolder);
    const own = folderEntry(here.data, child.path);
    const counted = own !== undefined && isFolder(own);
    if (inside.length > 0) candidates.push(...inside);
    else if (level && counted) candidates.push(own);
    complete &&= level?.complete === true && inside.length === kept.length && (inside.length > 0 || counted);
  });

  return { candidates, complete, pending: here.isPending || levels.some((level) => level.isPending) };
}

/** pick is a list's folders, ranked, and whether a folder with no known figure for its test was passed over. */
function pick(sizeBasis: SizeBasis, list: FolderList, candidates: Candidate[], observedAt: string) {
  if (list === "small") {
    const small = candidates.filter(({ subtree }) => {
      const { file_count, size_bytes } = subtree;
      return file_count !== null && file_count >= SMALL_FILES && size_bytes !== null && size_bytes / file_count < SMALL_AVERAGE;
    });
    const unknown = candidates.some(({ subtree }) => subtree.file_count === null || (subtree.file_count >= SMALL_FILES && subtree.size_bytes === null));
    small.sort((left, right) => descending(left.subtree.file_count ?? undefined, right.subtree.file_count ?? undefined));

    return { folders: small.slice(0, FOLDER_ROWS), unknown };
  }

  const cutoff = Date.parse(observedAt) - QUIET;
  const quiet = candidates.filter(({ subtree }) => subtree.last_modified_at !== null && Date.parse(subtree.last_modified_at) <= cutoff);
  const unknown = candidates.some(({ subtree }) => subtree.last_modified_at === null);
  quiet.sort((left, right) => descending(displayedBytes(sizeBasis, left.subtree), displayedBytes(sizeBasis, right.subtree)));

  return { folders: quiet.slice(0, FOLDER_ROWS), unknown };
}

/** EMPTY says that no folder passed a list's test, of every folder here or of those read. */
const EMPTY: Record<FolderList, [string, string]> = {
  quiet: ["Every folder here has a write in the last 30 days.", "No folder read here goes 30 days without a write."],
  small: ["No folder has 100 or more files averaging under 64 KiB.", "No folder read here has 100 or more files averaging under 64 KiB."],
};

/**
 * FolderLists is a Worth a look list of folders here, read when it is chosen: No recent writes,
 * the largest folders whose newest write was 30 days or more before the listing, or Many small
 * files, those with the most files where 100 or more average under 64 KiB. A list read from part
 * of the folders, or with a folder whose time or size is unknown, never says every folder passes.
 */
export function FolderLists({ href, kind, list, name, overview, sizeBasis: givenBasis }: { href(path: string): string; kind: "filesystem" | "bucket"; list: FolderList; name(path: string): string; overview: PathUsage; sizeBasis?: SizeBasis }) {
  const basis = givenBasis ?? sizeBasisFor(kind);
  const looked = inspected(basis, overview.children);
  const { candidates, complete, pending } = useCandidates(overview, looked);
  if (pending) return <LoadingRegion label="Reading the folders" />;

  const { folders, unknown } = pick(basis, list, candidates, overview.observed_at);
  const capped = looked.length < overview.children.length;

  return <>
    {folders.length === 0
      ? <p className="overview-note">{overview.children.length === 0 && complete ? "No folders here." : EMPTY[list][complete && !unknown ? 0 : 1]}</p>
      : <table className="overview-table">
        <thead>
          <tr>
            <th scope="col">Folder</th>
            <th className="overview-number" scope="col">{sizeHeading(basis)}</th>
            <th className="overview-number" scope="col">Files</th>
            <th className="overview-number" scope="col">Modified</th>
          </tr>
        </thead>
        <tbody>
          {folders.map(({ path, subtree, sizeBound }) => <tr key={path}>
            <td className="overview-name">
              <LocationLink className="overview-path font-mono" href={href(path)} title={printablePath(path)}>{printablePath(name(path))}</LocationLink>
              {basis === "allocated" && <div className="overview-mobile-facts">{apparentSizeFact(sizeLabel(subtree.size_bytes, sizeBound))}</div>}
            </td>
            <td className="overview-number" title={sizeFacts(basis, sizeLabel(subtree.size_bytes, sizeBound), sizeLabel(subtree.allocated_bytes, sizeBound))}>{sizeLabel(displayedBytes(basis, subtree) ?? null, sizeBound)}</td>
            <td className="overview-number">{exactCount(subtree.file_count) ?? "—"}</td>
            <td className="overview-number">{subtree.last_modified_at ? <RelativeTime value={subtree.last_modified_at} /> : <span className="overview-dim">—</span>}</td>
          </tr>)}
        </tbody>
      </table>}
    {list === "quiet" && folders.length > 0 && <p className="overview-note">Nothing written for 30 days or more before the listing. Reads are not visible here.</p>}
    {capped && <p className="overview-note">Looked inside the {looked.length.toLocaleString()} largest of {overview.children.length.toLocaleString()} folders here, by size and by files.</p>}
    {!complete && !capped && <p className="overview-note">The inventory, or a read of it, left folders out, so this list may miss some.</p>}
  </>;
}
