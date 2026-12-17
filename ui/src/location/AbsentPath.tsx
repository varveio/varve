import { queryOptions, useQuery } from "@tanstack/react-query";
import { pathAbove } from "../api/v1/paths";
import { getUsage, listsNothing, usageKeys } from "../api/v1/usage";
import { LocationLink } from "../components/LocationLink";
import { locationName } from "../components/PathRowParts";
import type { StorageResource } from "../explorer/StorageExplorer";
import { resourceHref } from "../navigation";
import { utcDate } from "../paths/RelativeTime";
import { linkAddress } from "../storage/addresses";
import { storageName } from "../storage/storageLabels";

type StorageKind = "filesystem" | "bucket";

/** ANCESTOR_READS is the most paths above a missing one that are asked for; past it the storage's root is the answer. */
const ANCESTOR_READS = 8;

/**
 * nearestListedQuery finds the nearest path above a path the inventory in use does not list that
 * it does list (`above`), the root at the last. Each step is one usage read, which answers a
 * missing path without refusing it. A Bucket key written without its closing slash whose folder
 * exists is never missing: the server answers for the folder (LocationPage).
 */
export function nearestListedQuery(kind: StorageKind, storageID: string, path: string) {
  return queryOptions({
    queryKey: [...usageKeys.one(storageID, path), "nearest-listed"] as const,
    queryFn: async ({ signal }): Promise<{ above: string }> => {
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
 * list: one plain statement of that, and the nearest place above that is listed.
 */
export function AbsentPath({ inventoryDate, kind, relativePath, resource }: {
  /** When the inventory in use was taken. */
  inventoryDate: string | undefined;
  kind: StorageKind;
  relativePath: string;
  resource: StorageResource;
}) {
  const nearest = useQuery(nearestListedQuery(kind, resource.id, relativePath));
  const href = (path: string) => resourceHref(kind, linkAddress(resource, path), path);
  const above = nearest.data?.above;
  const date = inventoryDate && utcDate(inventoryDate);
  return <section aria-label="Nothing at this path" className="panel empty-region absent-path">
    <h2>Nothing is recorded or listed at this path</h2>
    <p className="secondary">It may have been deleted since the inventory{date ? ` of ${date}` : ""} was taken, or the address may be mistyped.</p>
    {above !== undefined && <p>The nearest folder the inventory lists is <LocationLink href={href(above)}>{above === "" ? storageName(resource) : locationName(above, storageName(resource))}</LocationLink>.</p>}
  </section>;
}
