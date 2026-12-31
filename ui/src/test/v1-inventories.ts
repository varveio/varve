import type { Inventory } from "../api/v1/inventories";
import { archive, work } from "./v1";

/** archiveInUse is the contract's example: the inventory in use of the Bucket archive, listed by Varve. */
export const archiveInUse = {
  id: "inv_d6jd41gfctc5g3p2m7j0",
  storage_id: archive.id,
  origin: "server",
  files_kept: "in_record",
  refreshable: true,
  imported_from: null,
  status: "completed",
  in_use: true,
  location: "/home/dana/.varveio/inventories/bk_d6jc2u0fctc5g3p2m7hg/inv_d6jd41gfctc5g3p2m7j0",
  scope_prefix: null,
  anonymous: false,
  created_at: "2026-11-24T02:58:07.114093220Z",
  attempt: 1,
  attempt_started_at: "2026-11-24T02:58:07.530118406Z",
  finished_at: "2026-11-24T03:10:04.871200316Z",
  cancel_requested_at: null,
  deleted_inventory_ids: null,
  resumable: false,
  progress: null,
  result: {
    coverage: "full",
    file_count: 48210,
    size_bytes: 1318554959872,
    allocated_bytes: null,
    unsized_files: 0,
    unmeasured_entries: 0,
    listing_started_at: "2026-11-24T02:58:07.912000000Z",
    listing_finished_at: "2026-11-24T03:10:00.000000000Z", report: null, current_through: "2026-11-24T03:10:00.000000000Z",
    manifest_digest: "sha256:9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2",
  },
  error: null,
  use_error: null,
  analysis: null,
} satisfies Inventory;

/** archiveRunning is the contract's newer listing of archive, on its way. */
export const archiveRunning = {
  ...archiveInUse,
  id: "inv_d6jf8q0fctc5g3p2m7k0",
  status: "running",
  refreshable: false,
  in_use: false,
  location: "/home/dana/.varveio/inventories/bk_d6jc2u0fctc5g3p2m7hg/inv_d6jf8q0fctc5g3p2m7k0",
  created_at: "2026-11-26T09:14:02.660127045Z",
  attempt_started_at: "2026-11-26T09:14:03.018440771Z",
  finished_at: null,
  progress: { entry_count: 31200, size_bytes: 844102266880, allocated_bytes: null, updated_at: "2026-11-26T09:20:14.000000000Z" },
  result: null,
} satisfies Inventory;

/** archivePending is that listing before its attempt began, as createInventory answers it. */
export const archivePending = { ...archiveRunning, status: "pending", attempt_started_at: null, progress: null } satisfies Inventory;

/** archiveCanceling is that listing, asked to stop. */
export const archiveCanceling = { ...archiveRunning, status: "canceling", cancel_requested_at: "2026-11-26T09:21:40.730016294Z" } satisfies Inventory;

/** archiveInterrupted is that listing after the process that carried it ended; its folder is there. */
export const archiveInterrupted = { ...archiveRunning, status: "interrupted", finished_at: "2026-11-26T09:25:00.000000000Z", progress: null, resumable: true } satisfies Inventory;

/** archiveResumed is the contract's example: that listing resumed, a second attempt not yet begun. */
export const archiveResumed = { ...archivePending, attempt: 2, resumable: false } satisfies Inventory;

/** archiveFailed is that listing, refused by the provider. */
export const archiveFailed = {
  ...archiveRunning,
  status: "failed",
  finished_at: "2026-11-26T09:15:00.000000000Z",
  progress: null,
  error: { code: "LISTING_FAILED", message: "the listing failed", details: { reason: "access_denied" }, request_id: null },
} satisfies Inventory;

/** archiveExternal is the contract's example: an imported inventory of archive, kept in place and not in use. */
export const archiveExternal = {
  id: "inv_d6jd2n8fctc5g3p2m7jg",
  storage_id: archive.id,
  origin: "imported",
  files_kept: "in_place",
  refreshable: false,
  imported_from: null,
  status: "completed",
  in_use: false,
  location: "s3://example-inventories/archive/2026-11-20/",
  scope_prefix: null,
  anonymous: false,
  created_at: "2026-11-21T08:00:12.400913557Z",
  attempt: null,
  attempt_started_at: null,
  finished_at: "2026-11-21T08:00:12.400913557Z",
  cancel_requested_at: null,
  deleted_inventory_ids: null,
  resumable: false,
  progress: null,
  result: {
    coverage: "full",
    file_count: 47950,
    size_bytes: 1311020417024,
    allocated_bytes: null,
    unsized_files: 0,
    unmeasured_entries: 0,
    listing_started_at: "2026-11-20T01:00:00.000000000Z",
    listing_finished_at: "2026-11-20T01:11:42.000000000Z", report: null, current_through: "2026-11-20T01:11:42.000000000Z",
    manifest_digest: "sha256:41c7d09e2b6a5f8830e1c4b7a9d2f6053b8e7c1a4d0f9e2b6c5a8371d4e0f9b6",
  },
  error: null,
  use_error: null,
  analysis: null,
} satisfies Inventory;

/** archiveRefused is that imported inventory, refused use: its listing is of other storage. */
export const archiveRefused = {
  ...archiveExternal,
  use_error: { code: "INVENTORY_NOT_USABLE", message: "the inventory cannot be put in use", details: { storage_id: archive.id, inventory_id: archiveExternal.id, reason: "other_storage" }, request_id: null },
} satisfies Inventory;

/** workNamesRefused is an imported Filesystem inventory of names alone, which cannot be put in use. */
export const workNamesRefused = {
  ...archiveExternal,
  storage_id: work.id,
  location: "/fixtures/work-names",
  result: { ...archiveExternal.result, size_bytes: null, unsized_files: archiveExternal.result.file_count, unmeasured_entries: archiveExternal.result.file_count },
  use_error: {
    code: "INVENTORY_NOT_USABLE",
    message: "the inventory could not be put in use",
    details: { storage_id: work.id, inventory_id: archiveExternal.id, reason: "unreadable" },
    request_id: null,
  },
} satisfies Inventory;

/** workInUse is the inventory in use of the Filesystem work, listed by Varve. */
export const workInUse = {
  ...archiveInUse,
  id: "inv_d6jf9a8fctc5g3p2m7kg",
  storage_id: work.id,
  location: "/home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf9a8fctc5g3p2m7kg",
  result: { ...archiveInUse.result, file_count: 1204, size_bytes: 52428800, allocated_bytes: 53477376 },
} satisfies Inventory;

/** inventoryPage is one whole page of inventories, or the first of `total` with `next_cursor`. */
export function inventoryPage(items: Inventory[], total = items.length, next_cursor: string | null = null) {
  return { items, total, next_cursor };
}
