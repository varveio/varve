-- name: InsertInventory :one
INSERT INTO inventories (
  id,
  storage_pk,
  status,
  engine_phase,
  location,
  attempt,
  requested_at,
  auth_mode,
  ownership,
  launch_options,
  resupply
) VALUES (
  sqlc.arg(id),
  sqlc.arg(storage_pk),
  sqlc.arg(status),
  sqlc.narg(engine_phase),
  sqlc.narg(location),
  sqlc.narg(attempt),
  sqlc.narg(requested_at),
  sqlc.narg(auth_mode),
  'managed',
  sqlc.arg(launch_options),
  sqlc.arg(resupply)
)
RETURNING
  *;

-- name: InsertImportedInventory :one
-- An imported row is recorded settled, with its result and with no
-- request, attempt or access mode.
INSERT INTO inventories (
  id,
  storage_pk,
  status,
  scope_prefix,
  imported_at,
  ownership,
  location,
  snapshot,
  storage_match,
  settled_at,
  launch_options,
  resupply,
  coverage,
  unread_entries_only,
  object_count,
  total_bytes,
  allocated_bytes,
  unsized_files,
  unmeasured_entries,
  observed_from,
  observed_through,
  manifest_sha256,
  dataset_bytes,
  artifact_state,
  use_error,
  use_error_details
) VALUES (
  sqlc.arg(id),
  sqlc.arg(storage_pk),
  'completed',
  sqlc.arg(scope_prefix),
  sqlc.arg(imported_at),
  sqlc.arg(ownership),
  sqlc.arg(location),
  sqlc.arg(snapshot),
  sqlc.narg(storage_match),
  sqlc.arg(settled_at),
  '[]',
  '[]',
  sqlc.arg(coverage),
  sqlc.narg(unread_entries_only),
  sqlc.arg(object_count),
  sqlc.arg(total_bytes),
  sqlc.narg(allocated_bytes),
  sqlc.arg(unsized_files),
  sqlc.arg(unmeasured_entries),
  sqlc.arg(observed_from),
  sqlc.arg(observed_through),
  sqlc.arg(manifest_sha256),
  sqlc.arg(dataset_bytes),
  sqlc.arg(artifact_state),
  sqlc.arg(use_error),
  sqlc.narg(use_error_details)
)
RETURNING
  *;

-- name: GetImportedInventory :one
SELECT
  *
FROM inventories
WHERE storage_pk = sqlc.arg(storage_pk)
  AND location = sqlc.arg(location)
  AND manifest_sha256 = sqlc.arg(manifest_sha256);

-- name: GetInventory :one
SELECT
  *
FROM inventories
WHERE storage_pk = sqlc.arg(storage_pk)
  AND id = sqlc.arg(id);

-- name: ListAllInventories :many
-- Every resource's inventories, with the resource each belongs to.
-- Positional parameters: the inventory_pk the page is below, and its size.
SELECT
  sqlc.embed(inventories),
  storage_resources.resource_kind,
  storage_resources.storage_id
FROM inventories
JOIN storage_resources
  ON storage_resources.storage_pk = inventories.storage_pk
WHERE inventories.engine_status IN (sqlc.slice('statuses'))
  AND inventories.inventory_pk < ?
ORDER BY inventories.inventory_pk DESC
LIMIT ?;

-- name: CountAllInventories :one
SELECT
  count(*)
FROM inventories
WHERE engine_status IN (sqlc.slice('statuses'));

-- name: ListCompletedManagedInventories :many
SELECT
  id,
  location,
  manifest_sha256
FROM inventories
WHERE storage_pk = ?
  AND status = 'completed'
  AND ownership = 'managed'
  AND manifest_sha256 IS NOT NULL
ORDER BY inventory_pk DESC;

-- name: GetInventoryByID :one
-- One inventory, with its storage and the inventory that storage has in
-- use.
SELECT
  sqlc.embed(inventories),
  storage_resources.resource_kind,
  storage_resources.storage_id,
  storage_resources.inventory_id AS in_use_id
FROM inventories
JOIN storage_resources
  ON storage_resources.storage_pk = inventories.storage_pk
WHERE inventories.id = sqlc.arg(id);

-- name: ListInventoryPage :many
-- One page of inventories, newest first: by the time each was recorded
-- from the latest, then by ID from the highest. A null filter or cursor
-- takes every inventory.
SELECT
  sqlc.embed(inventories),
  storage_resources.resource_kind,
  storage_resources.storage_id,
  storage_resources.inventory_id AS in_use_id
FROM inventories
JOIN storage_resources
  ON storage_resources.storage_pk = inventories.storage_pk
WHERE (
    sqlc.narg(storage_pk) IS NULL
    OR inventories.storage_pk = sqlc.narg(storage_pk)
  )
  AND (
    sqlc.narg(status) IS NULL
    OR instr(',' || sqlc.narg(status) || ',', ',' || inventories.status || ',') > 0
  )
  AND (
    sqlc.narg(after_created_at) IS NULL
    OR coalesce(inventories.requested_at, inventories.imported_at) < sqlc.narg(after_created_at)
    OR (
      coalesce(inventories.requested_at, inventories.imported_at) = sqlc.narg(after_created_at)
      AND inventories.id < sqlc.narg(after_id)
    )
  )
ORDER BY
  coalesce(inventories.requested_at, inventories.imported_at) DESC,
  inventories.id DESC
LIMIT sqlc.arg(page_limit);

-- name: CountInventoryPage :one
-- How many inventories ListInventoryPage's filters take, on every page.
SELECT
  count(*)
FROM inventories
WHERE (
    sqlc.narg(storage_pk) IS NULL
    OR inventories.storage_pk = sqlc.narg(storage_pk)
  )
  AND (
    sqlc.narg(status) IS NULL
    OR instr(',' || sqlc.narg(status) || ',', ',' || inventories.status || ',') > 0
  );

-- name: GetActiveInventoryOfStorage :one
-- The storage's inventory that is pending, running or cancelling, with
-- its storage and the inventory that storage has in use. The record holds
-- at most one (inventories_live_idx).
SELECT
  sqlc.embed(inventories),
  storage_resources.resource_kind,
  storage_resources.storage_id,
  storage_resources.inventory_id AS in_use_id
FROM inventories
JOIN storage_resources
  ON storage_resources.storage_pk = inventories.storage_pk
WHERE inventories.storage_pk = sqlc.arg(storage_pk)
  AND inventories.status IN ('pending', 'running', 'cancelling');

-- name: ListActiveManagedInventories :many
-- Every managed inventory that is pending, running or cancelling, with
-- its storage: those a reader asks whether a process still carries.
SELECT
  sqlc.embed(inventories),
  storage_resources.resource_kind,
  storage_resources.storage_id,
  storage_resources.inventory_id AS in_use_id
FROM inventories
JOIN storage_resources
  ON storage_resources.storage_pk = inventories.storage_pk
WHERE inventories.ownership = 'managed'
  AND inventories.status IN ('pending', 'running', 'cancelling')
ORDER BY inventories.inventory_pk;

-- name: MarkInventoryStarting :execrows
UPDATE inventories
SET engine_phase = 'starting'
WHERE id = sqlc.arg(id)
  AND attempt = CAST(sqlc.arg(attempt) AS INTEGER)
  AND ownership = 'managed'
  AND status = 'pending'
  AND (engine_phase IS NULL OR engine_phase = 'requested');

-- name: StartInventoryAttempt :execrows
-- A pending inventory's attempt begins: it becomes running, once, and
-- never goes back to pending.
UPDATE inventories
SET
  status = 'running',
  engine_phase = NULL,
  attempt_started_at = sqlc.arg(attempt_started_at)
WHERE id = sqlc.arg(id)
  AND attempt = CAST(sqlc.arg(attempt) AS INTEGER)
  AND status = 'pending';

-- name: SettleListing :execrows
-- An active managed inventory ends: its status, when, and what the status
-- holds. Progress belongs to an active listing and is cleared. An
-- interrupted one keeps observed_from, the beginning of the earliest
-- attempt its checkpoint keeps, for the attempt that carries it on. A
-- cancel asked for since the status was decided (cancel_seen) leaves the
-- row as it is, to be decided again.
UPDATE inventories
SET
  status = sqlc.arg(status),
  engine_phase = NULL,
  settled_at = sqlc.arg(settled_at),
  interruption_reason = sqlc.narg(interruption_reason),
  listing_error = sqlc.narg(listing_error),
  coverage = sqlc.narg(coverage),
  unread_entries_only = sqlc.narg(unread_entries_only),
  artifact_state = CASE WHEN sqlc.arg(status) = 'completed' THEN 'available' END,
  object_count = sqlc.narg(object_count),
  total_bytes = sqlc.narg(total_bytes),
  allocated_bytes = sqlc.narg(allocated_bytes),
  unsized_files = sqlc.arg(unsized_files),
  unmeasured_entries = sqlc.arg(unmeasured_entries),
  observed_from = CASE
    WHEN sqlc.arg(status) = 'interrupted' THEN observed_from
    ELSE sqlc.narg(observed_from)
  END,
  observed_through = sqlc.narg(observed_through),
  manifest_sha256 = sqlc.narg(manifest_sha256),
  volume_id_kind = sqlc.narg(volume_id_kind),
  volume_id_value = sqlc.narg(volume_id_value),
  progress_phase = NULL,
  progress_entries_listed = NULL,
  progress_entries_retained = NULL,
  progress_object_bytes_listed = NULL,
  progress_allocated_bytes = NULL,
  progress_as_of = NULL
WHERE id = sqlc.arg(id)
  AND attempt = CAST(sqlc.arg(attempt) AS INTEGER)
  AND ownership = 'managed'
  AND (cancel_requested_at IS NOT NULL) = CAST(sqlc.arg(cancel_seen) AS INTEGER)
  AND status IN ('pending', 'running', 'cancelling');
