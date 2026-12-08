import { useQuery } from "@tanstack/react-query";
import { machineListQuery } from "../api/v1/machines";
import { APIFailure, lookupHandle } from "../api/v1/request";
import { storageQuery } from "../api/v1/storage";
import { AppError } from "../app/App";
import { useCanWrite } from "../app/access";
import { LocationLink } from "../components/LocationLink";
import { LoadingRegion } from "../components/ui/region";
import { StorageNotFound, storageSegments } from "../explorer/StorageExplorer";
import { LocationBreadcrumb } from "../paths/LocationBreadcrumb";
import { ALL_INVENTORIES_HREF, inventoriesHref, resourceHref, type RecordSearch } from "../navigation";
import { InventoryRetentionNote } from "../storage/InventoryRetentionNote";
import { storageResource, useRecordMachine } from "../storage/machines";
import { linkAddress } from "../storage/addresses";
import { storageRef } from "../storage/storageLabels";
import { InventoryPanel } from "./InventoryPanel";

/**
 * InventoriesPage is `/inventories/{slug}`: one resource's inventories, newest first, the
 * selected one's details and the actions the server allows, and the ways to get another (list
 * again, or import an existing dataset). The slug, or the storage's ID, picks the resource (`getStorage`); a
 * Filesystem waits for the machines, which say whether it is on the record's own.
 */
export function InventoriesPage({ search, slug }: { search: RecordSearch; slug: string }) {
  const handle = lookupHandle("storage", slug);
  const storage = useQuery({ ...storageQuery(handle ?? ""), enabled: handle !== null });
  const filesystem = storage.data?.kind === "filesystem";
  const machines = useQuery({ ...machineListQuery, enabled: filesystem });
  const own = useRecordMachine();
  const canWrite = useCanWrite();

  if (handle === null || (storage.error instanceof APIFailure && storage.error.code === "STORAGE_NOT_FOUND")) return <StorageNotFound slug={slug} />;
  if (storage.isPending) return <LoadingRegion label="Loading storage" />;
  if (storage.error) return <AppError error={storage.error} />;
  if (filesystem && (machines.isPending || own.pending)) return <LoadingRegion label="Loading storage" />;

  const kind = storage.data.kind;
  const resource = storageResource(storage.data, machines.data ?? [], own.machine);
  const home = resourceHref(kind, linkAddress(resource, ""), "");
  return <>
    <LocationBreadcrumb segments={[{ href: "/", label: "Record" }, ...storageSegments(kind, resource, home), { label: "Inventories" }]} />
    <div className="flex min-w-0 flex-col gap-4">
      <div className="flex flex-col gap-1">
        <h1 className="page-title">Inventories</h1>
        <p className="secondary text-sm">An inventory is a listing of the {kind === "bucket" ? "bucket" : "folder"}. Files and Overview read the one in use.</p>
        {canWrite && <InventoryRetentionNote storage={storage.data} />}
        <p className="meta"><LocationLink href={ALL_INVENTORIES_HREF}>Every inventory</LocationLink></p>
      </div>
      {/* Another storage opens a new panel, which reads that storage again as it opens. */}
      <InventoryPanel base={inventoriesHref(storageRef(resource))} browseHref={home} key={resource.id} kind={kind} resource={resource} search={search} />
    </div>
  </>;
}
