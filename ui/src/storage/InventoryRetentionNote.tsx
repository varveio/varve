import type { Storage } from "../api/v1/storage";

export function InventoryRetentionNote({ storage }: { storage: Storage }) {
  return <p className="meta">Inventory retention: {storage.inventory_retention}. Change it with <code>varve storage edit {storage.slug ?? storage.id} --inventory-retention RETENTION</code>.</p>;
}
