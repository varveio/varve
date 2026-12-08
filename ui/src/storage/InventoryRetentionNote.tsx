import type { Storage } from "../api/v1/storage";

/** retentionCommand is the command that changes how many inventories a storage keeps. */
export function retentionCommand(storageRef: string) {
  return `varve storage edit ${storageRef} --inventory-retention RETENTION`;
}

export function InventoryRetentionNote({ storage }: { storage: Storage }) {
  return <p className="meta">Inventory retention: {storage.inventory_retention}. Change it with <code>{retentionCommand(storage.slug ?? storage.id)}</code>.</p>;
}
