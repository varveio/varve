import type { Storage } from "../api/v1/storage";
import { varveCommand } from "../lib/command";

/** retentionCommand is the command that changes how many inventories a storage keeps. */
export function retentionCommand(storageRef: string) {
  return varveCommand(["storage", "edit", storageRef, "--inventory-retention", "RETENTION"]).full;
}

const RETENTION_WORDS: Record<string, string> = { latest: "the latest inventory only", two: "the two latest inventories", all: "every inventory" };

/** RetentionValue says how many inventories a storage keeps in words, with the setting's own value, the one the command takes, beside them. */
export function RetentionValue({ value }: { value: string }) {
  return <>{RETENTION_WORDS[value] ? <>{RETENTION_WORDS[value]} (<code>{value}</code>)</> : value}</>;
}

export function InventoryRetentionNote({ storage }: { storage: Storage }) {
  return <p className="meta">Inventory retention: <RetentionValue value={storage.inventory_retention} />. Change it with <code>{retentionCommand(storage.slug ?? storage.id)}</code>.</p>;
}
