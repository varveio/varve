import { queryOptions, useQuery } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { useEffect } from "react";
import { getPath, pathAbove } from "../api/v1/paths";
import { APIFailure } from "../api/v1/request";
import { getUsage, listsNothing, usageKeys } from "../api/v1/usage";
import { LocationLink } from "../components/LocationLink";
import { locationName } from "../components/PathRowParts";
import { LoadingRegion } from "../components/ui/region";
import type { StorageResource } from "../explorer/StorageExplorer";
import { resourceHref } from "../navigation";
import { utcDate } from "../paths/RelativeTime";
import { linkAddress } from "../storage/addresses";
import { storageName } from "../storage/storageLabels";

type StorageKind = "filesystem" | "bucket";

/** ANCESTOR_READS is the most paths above a missing one that are asked for; past it the storage's root is the answer. */
const ANCESTOR_READS = 8;

/**
 * nearestListedQuery finds what the inventory in use does hold near a path it does not: for a
 * Bucket key written without its closing slash, the folder of that name (`folder`), listed or registered; otherwise the
 * nearest path above that the inventory lists (`above`), the root at the last. Each step is one
 * usage read, which answers a missing path without refusing it.
 */
export function nearestListedQuery(kind: StorageKind, storageID: string, path: string) {
  return queryOptions({
    queryKey: [...usageKeys.one(storageID, path), "nearest-listed"] as const,
    queryFn: async ({ signal }): Promise<{ folder: string } | { above: string }> => {
      if (kind === "bucket" && !path.endsWith("/")) {
        if (!listsNothing(await getUsage(storageID, `${path}/`, signal))) return { folder: `${path}/` };
        // A folder the record holds and the inventory does not list is still the place this address means.
        const registered = await getPath(storageID, `${path}/`, signal).then(() => true, (error: unknown) => {
          if (error instanceof APIFailure && error.code === "PATH_NOT_REGISTERED") return false;
          throw error;
        });
        if (registered) return { folder: `${path}/` };
      }

      let above = pathAbove(kind, path);
      for (let read = 0; above !== "" && read < ANCESTOR_READS; read++) {
        if (!listsNothing(await getUsage(storageID, above, signal))) return { above };
        above = pathAbove(kind, above);
      }
      return { above: "" };
    },
    staleTime: Infinity,
  });
}

/**
 * AbsentPath is the page of a path that is not registered and that the inventory in use does not
 * list: one plain statement of that, and the nearest place above that is listed. A Bucket folder
 * addressed without its closing slash opens as the folder instead.
 */
export function AbsentPath({ inventoryDate, kind, relativePath, resource }: {
  /** When the inventory in use was taken. */
  inventoryDate: string | undefined;
  kind: StorageKind;
  relativePath: string;
  resource: StorageResource;
}) {
  const router = useRouter();
  const nearest = useQuery(nearestListedQuery(kind, resource.id, relativePath));
  const href = (path: string) => resourceHref(kind, linkAddress(resource, path), path);
  const folder = nearest.data && "folder" in nearest.data ? nearest.data.folder : undefined;
  useEffect(() => {
    // The router takes two addresses that differ by a closing slash for one place and would not move,
    // so the history is told itself; its addresses carry the base path, which the page's links leave out.
    if (folder !== undefined) router.history.replace((router.basepath === "/" ? "" : router.basepath.replace(/\/$/, "")) + resourceHref(kind, linkAddress(resource, folder), folder) + window.location.search + window.location.hash);
    // The address bar is written before the page reads it again.
    if (folder !== undefined) router.history.flush();
  }, [folder, kind, resource, router]);

  // A Bucket key written without a closing slash may be a folder: nothing is said until that is known.
  if (folder !== undefined || (kind === "bucket" && !relativePath.endsWith("/") && nearest.isPending)) return <LoadingRegion label="Looking for this path">Loading…</LoadingRegion>;

  const above = nearest.data && "above" in nearest.data ? nearest.data.above : undefined;
  const date = inventoryDate && utcDate(inventoryDate);
  return <section aria-label="Nothing at this path" className="panel empty-region absent-path">
    <h2>Nothing is recorded or listed at this path</h2>
    <p className="secondary">It may have been deleted since the inventory{date ? ` of ${date}` : ""} was taken, or the address may be mistyped.</p>
    {above !== undefined && <p>The nearest folder the inventory lists is <LocationLink href={href(above)}>{above === "" ? storageName(resource) : locationName(above, storageName(resource))}</LocationLink>.</p>}
  </section>;
}
