import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { type Inventory, inventoryPagesQuery } from "../api/v1/inventories";
import { type Machine, machineListQuery } from "../api/v1/machines";
import { type Storage, storageListQuery, storageSizeBasis } from "../api/v1/storage";
import { AppError } from "../app/App";
import { useCanWrite } from "../app/access";
import { LocationLink } from "../components/LocationLink";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { LoadingRegion, Notice } from "../components/ui/region";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../components/ui/table";
import { inventoriesHref } from "../navigation";
import { sizeLabel } from "../overview/cost";
import { apparentSizeFact, formatBytes, idSizeBasis, savedSizeBound, type SizeBasis, sizeFacts } from "../paths/metrics";
import { RelativeTime } from "../paths/RelativeTime";
import { recordFilesystems } from "../storage/machines";
import { namedStorage, storageName, storageRef } from "../storage/storageLabels";
import { inventoryState } from "./model";
import { ScopeNote } from "./scope";

/** ALL_INVENTORIES_PAGE_SIZE is how many inventories one Load more adds. */
export const ALL_INVENTORIES_PAGE_SIZE = 50;

/**
 * AllInventoriesPage is `/inventories`: every resource's inventories, newest request first,
 * with the storage each lists, its state and what it listed. Each row links to the inventory on
 * its resource's inventories page, by the storage's slug or, without one, its ID. Pages load
 * only when asked.
 */
export function AllInventoriesPage() {
  const storage = useQuery(storageListQuery);
  const machines = useQuery(machineListQuery);
  const pages = useInfiniteQuery(inventoryPagesQuery(ALL_INVENTORIES_PAGE_SIZE));
  const canWrite = useCanWrite();

  const names = storageNames(storage.data ?? [], machines.data ?? []);
  const items = pages.data?.pages.flatMap((page) => page.items) ?? [];

  return <div className="flex min-w-0 flex-col gap-4">
    <div className="flex flex-col gap-1">
      <h1 className="page-title">Inventories</h1>
      <p className="secondary text-sm">Every listing Varve keeps of a bucket or folder, newest first.</p>
    </div>
    {pages.isPending
      ? <LoadingRegion label="Loading inventories" />
      : pages.error && !pages.isFetchNextPageError
      ? <AppError error={pages.error} />
      : <>
        <InventoriesSummary items={items} total={pages.data?.pages[0]?.total ?? items.length} />
        {items.length === 0
          ? <div className="panel empty-region"><h2>No inventories yet</h2>{canWrite && <p className="secondary">A storage's inventories page starts one, or imports an existing listing.</p>}</div>
          : <InventoriesTable items={items} names={names} />}
        {pages.hasNextPage && <div className="contents-pagination">
          {pages.isFetchNextPageError && <Notice kind="error">Loading more failed: {pages.error?.message}</Notice>}
          <Button disabled={pages.isFetchingNextPage} onClick={() => void pages.fetchNextPage()} variant="outline">{pages.isFetchingNextPage ? "Loading…" : "Load more"}</Button>
          <span className="meta">{items.length.toLocaleString()} of {(pages.data?.pages[0]?.total ?? items.length).toLocaleString()} shown</span>
        </div>}
      </>}
  </div>;
}

/** StorageNames are how a row shows its storage, the segment its link uses, and the size the storage shows. */
type StorageNames = { basis: SizeBasis; name: string; ref: string };

/**
 * storageNames names each listed storage as the record shows it: its slug, or a Filesystem
 * without one by its machine and path, as far as the machine list places it.
 */
function storageNames(storage: Storage[], machines: Machine[]) {
  const filesystems = recordFilesystems(storage, machines);
  const names = new Map<string, StorageNames>();
  for (const filesystem of filesystems) names.set(filesystem.id, { basis: "allocated", name: storageName(namedStorage(filesystem, filesystems)), ref: storageRef(filesystem) });
  for (const item of storage) {
    if (!names.has(item.id)) names.set(item.id, { basis: storageSizeBasis(item), name: storageName(item), ref: storageRef(item) });
  }

  return names;
}

/**
 * InventoriesSummary counts the inventories and adds up the disk of the loaded ones that report
 * what their files take, saying how many those are: one whose files were not measured reports
 * none, and the sum is not a total for it. `partial` names the loaded ones while fewer than all
 * are loaded.
 */
export function InventoriesSummary({ items, partial = "of those shown", total }: { items: Inventory[]; partial?: string; total: number }) {
  const measured = items.flatMap((item) => typeof item.stored_bytes === "number" ? [item.stored_bytes] : []);
  const onDisk = measured.reduce((sum, bytes) => sum + bytes, 0);

  return <p className="secondary inventories-summary">
    <span className="inventory-number">{total.toLocaleString()}</span> {total === 1 ? "inventory" : "inventories"}
    {measured.length > 0 && <> · <span className="inventory-number">{formatBytes(onDisk)}</span> on disk across {measured.length.toLocaleString()} measured {measured.length === 1 ? "inventory" : "inventories"}{items.length < total ? `, ${partial}` : ""}</>}
  </p>;
}

function InventoriesTable({ items, names }: { items: Inventory[]; names: Map<string, StorageNames> }) {
  return <div className="contents-region">
    <Table aria-label="Inventories" className="contents-table all-inventories-table">
      <TableHeader>
        <TableRow>
          <TableHead scope="col">Storage</TableHead>
          <TableHead scope="col">Status</TableHead>
          <TableHead className="text-right" scope="col">Files / objects</TableHead>
          <TableHead className="text-right" scope="col">Listed size</TableHead>
          <TableHead className="text-right" scope="col">On disk</TableHead>
          <TableHead scope="col">Origin</TableHead>
          <TableHead scope="col">Current through</TableHead>
          <TableHead scope="col">ID</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {items.map((item) => <InventoryRow item={item} key={item.id} storage={names.get(item.storage_id)} />)}
      </TableBody>
    </Table>
  </div>;
}

/**
 * InventoryRow is one inventory; a storage the storage list does not name shows its ID, unlinked.
 * An inventory of one key prefix or folder says which under its storage.
 * A Filesystem's result counts files, a Bucket's objects, each with the size the storage shows;
 * the listing's coverage and qualifier determine whether its size is bounded. On disk is what
 * the inventory's own files take where they are kept.
 */
function InventoryRow({ item, storage }: { item: Inventory; storage: StorageNames | undefined }) {
  const state = inventoryState(item);
  const result = item.result;
  const bucket = item.storage_id.toLowerCase().startsWith("bk_");
  const basis = storage?.basis ?? idSizeBasis(item.storage_id);
  const bound = savedSizeBound(result);
  const partial = result?.coverage === "truncated" ? " (partial)" : "";
  const listed = result ? sizeLabel(basis === "logical" ? result.size_bytes : result.allocated_bytes ?? null, bound) : "—";

  return <TableRow>
    <TableCell data-label="Storage">
      {storage
        ? <LocationLink aria-label={`${storage.name}: inventory ${item.id}`} href={inventoriesHref(storage.ref, item.id)}>{storage.name}</LocationLink>
        : <code className="inventory-id">{item.storage_id}</code>}
      <ScopeNote className="block" inventory={item} />
    </TableCell>
    <TableCell data-label="Status">{state.status && <Badge variant={state.tone}>{state.status}</Badge>}</TableCell>
    <TableCell className="contents-number" data-label={bucket ? "Objects" : "Files"}>{result ? `${countOf(result.file_count, bucket)}${partial}` : "—"}</TableCell>
    <TableCell className="contents-number" data-label="Listed size" title={result ? sizeFacts(basis, sizeLabel(result.size_bytes, bound), listed) : undefined}>{listed}{result && basis === "allocated" && <span className="phone-facts"> · {apparentSizeFact(sizeLabel(result.size_bytes, bound))}</span>}</TableCell>
    <TableCell className="contents-number" data-label="On disk">{formatBytes(item.stored_bytes ?? null)}</TableCell>
    <TableCell data-label="Origin">{item.origin}</TableCell>
    <TableCell data-label="Current through">{result ? <RelativeTime value={result.current_through} /> : "—"}</TableCell>
    <TableCell data-label="ID"><code className="inventory-id">{item.id}</code></TableCell>
  </TableRow>;
}

/** countOf is a result's count with its noun: a Bucket's objects, or a Filesystem's files. */
function countOf(count: number, bucket: boolean) {
  const noun = bucket ? ["object", "objects"] : ["file", "files"];

  return `${count.toLocaleString()} ${noun[count === 1 ? 0 : 1]}`;
}
