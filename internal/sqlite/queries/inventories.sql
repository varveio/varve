-- name: InsertInventory :one
INSERT INTO inventories (
  inventory_id,
  storage_pk,
  status,
  stage,
  location,
  attempt,
  created_at,
  auth_mode,
  ownership,
  origin,
  report_format,
  report_request_key
) VALUES (
  sqlc.arg(inventory_id),
  sqlc.arg(storage_pk),
  sqlc.arg(status),
  sqlc.narg(stage),
  sqlc.narg(location),
  sqlc.narg(attempt),
  sqlc.arg(created_at),
  sqlc.narg(auth_mode),
  'managed',
  'server',
  sqlc.narg(report_format),
  sqlc.narg(report_request_key)
)
RETURNING
  *;

-- name: InsertImportedInventory :one
-- An imported row is recorded settled, with its result and with no
-- request, attempt or access mode.
INSERT INTO inventories (
  inventory_id,
  storage_pk,
  status,
  scope_prefix,
  created_at,
  ownership,
  origin,
  commit_key,
  committed_manifest_sha256,
  imported_from,
  location,
  snapshot,
  storage_match,
  finished_at,
  coverage,
  unread_entries_only,
  file_count,
  size_bytes,
  allocated_bytes,
  unsized_files,
  unmeasured_entries,
  observed_from,
  observed_at,
  report_format,
  hierarchical_namespace,
  manifest_sha256,
  use_error,
  use_error_details
) VALUES (
  sqlc.arg(inventory_id),
  sqlc.arg(storage_pk),
  'completed',
  sqlc.arg(scope_prefix),
  sqlc.arg(created_at),
  sqlc.arg(ownership),
  sqlc.arg(origin),
  sqlc.narg(commit_key),
  sqlc.arg(manifest_sha256),
  sqlc.narg(imported_from),
  sqlc.arg(location),
  sqlc.arg(snapshot),
  sqlc.narg(storage_match),
  sqlc.arg(finished_at),
  sqlc.arg(coverage),
  sqlc.narg(unread_entries_only),
  sqlc.arg(file_count),
  sqlc.arg(size_bytes),
  sqlc.narg(allocated_bytes),
  sqlc.arg(unsized_files),
  sqlc.arg(unmeasured_entries),
  sqlc.arg(observed_from),
  sqlc.arg(observed_at),
  sqlc.narg(report_format),
  sqlc.narg(hierarchical_namespace),
  sqlc.arg(manifest_sha256),
  sqlc.arg(use_error),
  sqlc.narg(use_error_details)
)
RETURNING
  *;

-- name: InsertCommittedInventory :one
-- An inventory a client commits, recorded before its listing is read: it is
-- running from the start, with no attempt.
INSERT INTO inventories (
  inventory_id,
  storage_pk,
  status,
  created_at,
  attempt_started_at,
  ownership,
  origin,
  commit_key,
  committed_manifest_sha256,
  imported_from,
  location
) VALUES (
  sqlc.arg(inventory_id),
  sqlc.arg(storage_pk),
  'running',
  sqlc.arg(created_at),
  sqlc.arg(created_at),
  sqlc.arg(ownership),
  sqlc.arg(origin),
  sqlc.narg(commit_key),
  sqlc.narg(committed_manifest_sha256),
  sqlc.narg(imported_from),
  sqlc.narg(location)
)
RETURNING
  *;

-- name: SettleCommittedInventory :execrows
-- An active inventory that a client committed ends: its status, when, and
-- what the status holds. Only a completed one keeps its commit_key, so that
-- the drop-off of any other can be committed again. A cancel asked for since
-- the status was decided (cancel_seen) leaves the row as it is, to be decided
-- again.
UPDATE inventories
SET
  status = sqlc.arg(status),
  stage = NULL,
  finished_at = sqlc.arg(finished_at),
  interruption_reason = sqlc.narg(interruption_reason),
  listing_error = sqlc.narg(listing_error),
  commit_key = CASE WHEN sqlc.arg(status) = 'completed' THEN commit_key END,
  committed_manifest_sha256 = coalesce(sqlc.narg(manifest_sha256), committed_manifest_sha256),
  scope_prefix = sqlc.narg(scope_prefix),
  snapshot = sqlc.arg(snapshot),
  storage_match = sqlc.narg(storage_match),
  coverage = sqlc.narg(coverage),
  unread_entries_only = sqlc.narg(unread_entries_only),
  file_count = sqlc.narg(file_count),
  size_bytes = sqlc.narg(size_bytes),
  allocated_bytes = sqlc.narg(allocated_bytes),
  unsized_files = sqlc.arg(unsized_files),
  unmeasured_entries = sqlc.arg(unmeasured_entries),
  observed_from = sqlc.narg(observed_from),
  observed_at = sqlc.narg(observed_at),
  report_format = sqlc.narg(report_format),
  hierarchical_namespace = sqlc.narg(hierarchical_namespace),
  manifest_sha256 = sqlc.narg(manifest_sha256)
WHERE inventory_id = sqlc.arg(inventory_id)
  AND ownership <> 'managed'
  AND (cancel_requested_at IS NOT NULL) = CAST(sqlc.arg(cancel_seen) AS INTEGER)
  AND status IN ('pending', 'running', 'canceling');

-- name: GetImportedInventory :one
SELECT
  *
FROM inventories
WHERE storage_pk = sqlc.arg(storage_pk)
  AND location = sqlc.arg(location)
  AND manifest_sha256 = sqlc.arg(manifest_sha256);

-- name: GetCommittedInventory :one
-- The inventory of the storage that the commit with this key recorded.
SELECT
  *
FROM inventories
WHERE storage_pk = sqlc.arg(storage_pk)
  AND commit_key = sqlc.arg(commit_key);

-- name: ListCompletedManagedInventories :many
SELECT
  inventory_id,
  location,
  manifest_sha256
FROM inventories
WHERE storage_pk = ?
  AND status = 'completed'
  AND ownership = 'managed'
ORDER BY inventory_pk DESC;

-- name: GetInventoryByID :one
-- One inventory, with its storage and whether that storage has it in use.
SELECT
  sqlc.embed(inventories),
  CAST(storages.resource_kind AS TEXT) AS resource_kind,
  storages.storage_id,
  CAST(coalesce(h.inventory_pk = inventories.inventory_pk, 0) AS INTEGER) AS in_use
FROM inventories
JOIN storages
  ON storages.storage_pk = inventories.storage_pk
LEFT JOIN inventory_selections AS h
  ON h.storage_pk = inventories.storage_pk
WHERE inventories.inventory_id = sqlc.arg(inventory_id);

-- name: ListInventoryPage :many
-- One page of inventories, newest first: by the time each was recorded
-- from the latest, then by ID from the highest. A null filter or cursor
-- takes every inventory.
SELECT
  sqlc.embed(inventories),
  CAST(storages.resource_kind AS TEXT) AS resource_kind,
  storages.storage_id,
  CAST(coalesce(h.inventory_pk = inventories.inventory_pk, 0) AS INTEGER) AS in_use
FROM inventories
JOIN storages
  ON storages.storage_pk = inventories.storage_pk
LEFT JOIN inventory_selections AS h
  ON h.storage_pk = inventories.storage_pk
WHERE (
    sqlc.narg(status) IS NULL
    OR instr(',' || sqlc.narg(status) || ',', ',' || inventories.status || ',') > 0
  )
  AND (
    sqlc.narg(after_created_at) IS NULL
    OR inventories.created_at < sqlc.narg(after_created_at)
    OR (
      inventories.created_at = sqlc.narg(after_created_at)
      AND inventories.inventory_id < sqlc.narg(after_id)
    )
  )
ORDER BY
  inventories.created_at DESC,
  inventories.inventory_id DESC
LIMIT sqlc.arg(page_limit);

-- name: ListStorageInventoryPage :many
-- ListInventoryPage of one storage, by the index that begins with it.
SELECT
  sqlc.embed(inventories),
  CAST(storages.resource_kind AS TEXT) AS resource_kind,
  storages.storage_id,
  CAST(coalesce(h.inventory_pk = inventories.inventory_pk, 0) AS INTEGER) AS in_use
FROM inventories
JOIN storages
  ON storages.storage_pk = inventories.storage_pk
LEFT JOIN inventory_selections AS h
  ON h.storage_pk = inventories.storage_pk
WHERE inventories.storage_pk = sqlc.arg(storage_pk)
  AND (
    sqlc.narg(status) IS NULL
    OR instr(',' || sqlc.narg(status) || ',', ',' || inventories.status || ',') > 0
  )
  AND (
    sqlc.narg(after_created_at) IS NULL
    OR inventories.created_at < sqlc.narg(after_created_at)
    OR (
      inventories.created_at = sqlc.narg(after_created_at)
      AND inventories.inventory_id < sqlc.narg(after_id)
    )
  )
ORDER BY
  inventories.created_at DESC,
  inventories.inventory_id DESC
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
-- The storage's inventory that is pending, running or canceling, with
-- its storage and whether that storage has it in use. The record holds
-- at most one (inventories_live_idx).
SELECT
  sqlc.embed(inventories),
  CAST(storages.resource_kind AS TEXT) AS resource_kind,
  storages.storage_id,
  CAST(coalesce(h.inventory_pk = inventories.inventory_pk, 0) AS INTEGER) AS in_use
FROM inventories
JOIN storages
  ON storages.storage_pk = inventories.storage_pk
LEFT JOIN inventory_selections AS h
  ON h.storage_pk = inventories.storage_pk
WHERE inventories.storage_pk = sqlc.arg(storage_pk)
  AND inventories.status IN ('pending', 'running', 'canceling');

-- name: ListActiveInventories :many
-- Every inventory that is pending, running or canceling, with its storage:
-- those a reader asks whether a process still carries.
SELECT
  sqlc.embed(inventories),
  CAST(storages.resource_kind AS TEXT) AS resource_kind,
  storages.storage_id,
  CAST(coalesce(h.inventory_pk = inventories.inventory_pk, 0) AS INTEGER) AS in_use
FROM inventories
JOIN storages
  ON storages.storage_pk = inventories.storage_pk
LEFT JOIN inventory_selections AS h
  ON h.storage_pk = inventories.storage_pk
WHERE inventories.status IN ('pending', 'running', 'canceling')
ORDER BY inventories.inventory_pk;

-- name: MarkInventoryStarting :execrows
UPDATE inventories
SET stage = 'starting'
WHERE inventory_id = sqlc.arg(inventory_id)
  AND attempt = CAST(sqlc.arg(attempt) AS INTEGER)
  AND ownership = 'managed'
  AND status = 'pending';

-- name: StartInventoryAttempt :execrows
-- A pending inventory's attempt begins: it becomes running, once, and
-- never goes back to pending.
UPDATE inventories
SET
  status = 'running',
  stage = NULL,
  attempt_started_at = sqlc.arg(attempt_started_at)
WHERE inventory_id = sqlc.arg(inventory_id)
  AND attempt = CAST(sqlc.arg(attempt) AS INTEGER)
  AND status = 'pending';

-- name: SettleListing :execrows
-- An active managed inventory ends: its status, when, and what the status
-- holds. An interrupted one keeps observed_from, the beginning of the
-- earliest attempt its checkpoint keeps, for the attempt that carries it
-- on. A cancel asked for since the status was decided (cancel_seen)
-- leaves the row as it is, to be decided again.
UPDATE inventories
SET
  status = sqlc.arg(status),
  stage = NULL,
  finished_at = sqlc.arg(finished_at),
  interruption_reason = sqlc.narg(interruption_reason),
  listing_error = sqlc.narg(listing_error),
  coverage = sqlc.narg(coverage),
  unread_entries_only = sqlc.narg(unread_entries_only),
  file_count = sqlc.narg(file_count),
  size_bytes = sqlc.narg(size_bytes),
  allocated_bytes = sqlc.narg(allocated_bytes),
  unsized_files = sqlc.arg(unsized_files),
  unmeasured_entries = sqlc.arg(unmeasured_entries),
  observed_from = CASE
    WHEN sqlc.arg(status) = 'interrupted' THEN observed_from
    ELSE sqlc.narg(observed_from)
  END,
  observed_at = sqlc.narg(observed_at),
  report_format = coalesce(sqlc.narg(report_format), report_format),
  report_request_key = NULL,
  storage_match = sqlc.narg(storage_match),
  manifest_sha256 = sqlc.narg(manifest_sha256),
  hierarchical_namespace = sqlc.narg(hierarchical_namespace),
  volume_id_kind = sqlc.narg(volume_id_kind),
  volume_id_value = sqlc.narg(volume_id_value)
WHERE inventory_id = sqlc.arg(inventory_id)
  AND attempt = CAST(sqlc.arg(attempt) AS INTEGER)
  AND ownership = 'managed'
  AND (cancel_requested_at IS NOT NULL) = CAST(sqlc.arg(cancel_seen) AS INTEGER)
  AND status IN ('pending', 'running', 'canceling');
