import { appPathname } from "../basePath";
import { useQuery } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { machineListQuery } from "../api/v1/machines";
import { storageListQuery } from "../api/v1/storage";
import { LocationLink } from "../components/LocationLink";
import { Button } from "../components/ui/button";
import { LoadingRegion } from "../components/ui/region";
import type { RecordSearch } from "../navigation";
import { readSegment, storageLists } from "../storage/addresses";
import { StoragePage } from "../storage/StoragePage";

/** MovedPage is a page of the browser's own that had an address under `/s/` before it moved. */
type MovedPage = { name: string; old: string; now: string };

/** ADD_STORAGE_MOVED and INVENTORIES_MOVED are the pages whose old bookmarks still open them. */
export const ADD_STORAGE_MOVED: MovedPage = { name: "Add storage", old: "/s/new", now: "/add-storage" };
export const INVENTORIES_MOVED: MovedPage = { name: "Inventories", old: "/s/inventories", now: "/inventories" };

/**
 * OldAddress opens a bookmark of a page's address from before it moved out of `/s/`: `/s/new`,
 * `/s/inventories` and `/s/inventories/{storage}`. When no storage or machine is named like the
 * old word, it opens the page at its address now, with the rest of the address, its query and
 * its fragment. When one is, or the lists cannot be read to tell, the address names both: it
 * offers both and opens neither until one is chosen.
 */
export function OldAddress({ moved, search, slug }: { moved: MovedPage; search: RecordSearch; slug: string }) {
  const storage = useQuery(storageListQuery);
  const machines = useQuery(machineListQuery);
  const router = useRouter();
  const [storageChosen, setStorageChosen] = useState(false);
  const pathname = appPathname();
  const target = `${moved.now}${pathname.slice(moved.old.length)}${window.location.search}${window.location.hash}`;
  const known = storage.isSuccess && machines.isSuccess;
  const reading = known ? readSegment(slug, storageLists(storage.data, machines.data, undefined)) : undefined;
  const moves = reading?.kind === "none";

  useEffect(() => {
    if (moves) void router.navigate({ href: target, replace: true });
  }, [moves, router, target]);

  if (storageChosen) return <StoragePage pathname={pathname} search={search} slug={slug} />;
  if (moves || storage.isPending || machines.isPending) return <LoadingRegion label="Opening the page" />;

  const other = reading?.kind === "machine" ? `the machine ${slug}` : reading ? `the storage ${slug}` : `the storage or machine named ${slug}`;
  return <div className="panel empty-region">
    <h2>Which page?</h2>
    <p className="secondary">
      This address is where {moved.name} was before it moved{reading ? `, and is also the address of ${other}` : `. The record could not be read to tell whether it is also the address of ${other}`}.
    </p>
    <div className="flex flex-wrap items-center gap-3">
      <LocationLink href={target}>Open {moved.name}</LocationLink>
      <Button onClick={() => setStorageChosen(true)} type="button" variant="outline">Open {other}</Button>
    </div>
  </div>;
}
