import type { Measure, PathUsage } from "../api/v1/usage";
import { archive, work } from "./v1";

/** measure is a count and size of files with no space on disk, as a Bucket's are, that leaves nothing out. */
export function measure<T extends number | null>(file_count: T, size_bytes: number | null, allocated_bytes: number | null = null) {
  return { file_count, size_bytes, allocated_bytes, unsized_files: 0, unmeasured_entries: 0 };
}

/** unpricedCost describes the cost of a Bucket measure with no price line. */
export function unpricedCost(subtree: Measure & { file_count: number }) {
  return { monthly_usd: null, billable_bytes: 0, unpriced_objects: subtree.file_count, unpriced_bytes: subtree.size_bytes, price_basis: null, objects_at_minimum: 0 };
}

/** directFiles is an Overview's `direct`: the measure of the files directly there with their cost, null in a Filesystem. */
export function directFiles(files: Measure, estimated_storage_cost: PathUsage["direct"]["estimated_storage_cost"] = null): PathUsage["direct"] {
  return { ...files, estimated_storage_cost };
}

/** usageChild builds a leaf at the requested overview depth. */
export function usageChild<T extends Measure>(path: string, kind: "prefix" | "directory", subtree: T) {
  const display_name = path.slice(path.replace(/\/$/, "").lastIndexOf("/") + 1);

  return { path, raw_key: null, display_name, kind, subtree, estimated_storage_cost: kind === "prefix" && subtree.file_count !== null ? unpricedCost({ ...subtree, file_count: subtree.file_count }) : null, children: [] } satisfies PathUsage["children"][number];
}

const atlasTotal = measure(322, 8250000000);
const archiveTotal = measure(323, 8250000100);

/** atlasUsage is the Overview of `atlas/` in archive's inventory in use, without a price line. */
export const atlasUsage = {
  storage_id: archive.id,
  path: "atlas/",
  kind: null,
  entry: null,
  inventory_id: "inv_d6jd41gfctc5g3p2m7j0",
  observed_at: "2026-11-24T03:10:00.000000000Z", current_through: "2026-11-24T03:10:00.000000000Z",
  coverage: "full",
  unread_entries: 0,
  pricing: null,
  subtree: atlasTotal,
  folder_markers: 0,
  estimated_storage_cost: unpricedCost(atlasTotal),
  classes: [{ storage_class: "STANDARD", subtree: atlasTotal, estimated_storage_cost: unpricedCost(atlasTotal) }],
  direct: directFiles(measure(2, 1024), unpricedCost(measure(2, 1024))),
  children: [
    usageChild("atlas/2026/", "prefix", measure(310, 8246337208)),
    usageChild("atlas/drafts/", "prefix", measure(10, 3661768)),
  ],
  registered: [
    { path: "atlas/2026/", description: "Atlas results kept for the 2026 paper", own: measure(310, 8246337208), subtree: measure(310, 8246337208) },
  ],
  unregistered: measure(12, 3662792),
} satisfies PathUsage;

/** archiveOverview is the Overview of archive's root, which holds atlas/ and one file of its own. */
export const archiveOverview = {
  ...atlasUsage,
  path: "",
  subtree: archiveTotal,
  estimated_storage_cost: unpricedCost(archiveTotal),
  classes: [{ storage_class: "STANDARD", subtree: archiveTotal, estimated_storage_cost: unpricedCost(archiveTotal) }],
  direct: directFiles(measure(1, 100), unpricedCost(measure(1, 100))),
  children: [usageChild("atlas/", "prefix", atlasUsage.subtree)],
  registered: [
    { path: "", description: null, own: measure(13, 3662892), subtree: measure(323, 8250000100) },
    ...atlasUsage.registered,
  ],
  unregistered: measure(0, 0),
} satisfies PathUsage;

/** workUsage is the Overview of work's root: two folders and a file directly there. */
export const workUsage = {
  storage_id: work.id,
  path: "",
  kind: null,
  entry: null,
  inventory_id: "inv_d6jd41gfctc5g3p2m7k0",
  observed_at: "2026-11-24T03:10:00.000000000Z", current_through: "2026-11-24T03:10:00.000000000Z",
  coverage: "full",
  unread_entries: 0,
  pricing: null,
  subtree: measure(40, 4096, 8192),
  folder_markers: 0,
  estimated_storage_cost: null,
  classes: [],
  direct: directFiles(measure(1, 96, 4096)),
  children: [
    usageChild("data", "directory", measure(30, 3000, 3072)),
    usageChild("home", "directory", measure(9, 1000, 1024)),
  ],
  registered: [],
  unregistered: measure(40, 4096, 8192),
} satisfies PathUsage;
