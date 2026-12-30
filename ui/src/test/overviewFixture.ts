import type { components } from "../api/v1.gen";
import { directFiles, measure } from "./v1-usage";

type PathUsage = components["schemas"]["PathUsage"];

/** Builds a root Overview containing only direct, unregistered files. */
export function rootUsage(
  storageID: PathUsage["storage_id"],
  files: Pick<PathUsage["subtree"], "file_count" | "size_bytes"> & { allocated_bytes?: number | null },
  inventoryID: PathUsage["inventory_id"],
  observedAt: PathUsage["observed_at"],
): PathUsage {
  const totals = measure(files.file_count, files.size_bytes, files.allocated_bytes ?? null);

  return {
    storage_id: storageID,
    path: "",
    kind: null,
    entry: null,
    inventory_id: inventoryID,
    observed_at: observedAt, current_through: observedAt,
    coverage: "full",
    unread_entries: 0,
    pricing: null,
    estimated_storage_cost: null,
    classes: [],
    subtree: totals,
    folder_markers: 0,
    direct: directFiles(totals),
    children: [],
    registered: [],
    unregistered: totals,
  };
}
