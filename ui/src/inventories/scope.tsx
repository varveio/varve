import { useQuery } from "@tanstack/react-query";
import { inventoryQuery } from "../api/v1/inventories";
import { APIFailure } from "../api/v1/request";
import { LocationLink } from "../components/LocationLink";
import { pathSelector } from "../components/PathRowParts";
import { Notice } from "../components/ui/region";
import type { StorageResource } from "../explorer/StorageExplorer";
import { resourceHref } from "../navigation";
import { linkAddress, rowAddress } from "../storage/addresses";

/** useAncestorScope names a scoped read by its own inventory ID, including while selection changes. */
export function useAncestorScope(storageID: string, inventoryID: string | null, path: string) {
  const inventory = useQuery({ ...inventoryQuery(inventoryID ?? ""), enabled: inventoryID !== null, retry: false });
  const scope = inventory.data?.storage_id === storageID && inventory.data.id === inventoryID
    ? inventory.data.scope_prefix ?? null
    : null;
  const base = path === "" || path.endsWith("/") ? path : `${path}/`;

  return scope && scope !== path && scope !== base && scope.startsWith(base) ? scope : null;
}

/** scopeAddress pairs the storage name with the folder or key prefix the inventory reads. */
export function scopeAddress(kind: "filesystem" | "bucket", resource: StorageResource, scope: string) {
  return pathSelector(kind, rowAddress(resource, scope), scope, resource.id);
}

/** outsideInventoryScope extracts the scope from the refusal of this particular read. */
export function outsideInventoryScope(error: unknown, storageID: string) {
  if (!(error instanceof APIFailure) || error.status !== 409 || error.code !== "INVENTORY_NOT_USABLE") return null;

  const { reason, scope_prefix, storage_id, inventory_id } = error.body.details;
  return reason === "outside_prefix" && storage_id === storageID && typeof inventory_id === "string" && typeof scope_prefix === "string"
    ? scope_prefix
    : null;
}

/** OutsideInventory links directly to the scope named in the refusal. */
export function OutsideInventory({ kind, resource, scope }: { kind: "filesystem" | "bucket"; resource: StorageResource; scope: string }) {
  const href = resourceHref(kind, linkAddress(resource, scope), scope, { view: "browse" });
  return <Notice kind="info">
    <p>Not covered by this inventory</p>
    <LocationLink href={href}>Browse {scopeAddress(kind, resource, scope)}</LocationLink>
  </Notice>;
}
