-- name: UpsertInventoryHandle :one
INSERT INTO inventory_handles (
  storage_pk,
  location,
  published_at,
  manifest_sha256,
  attached_at,
  snapshot,
  filesystem_total_bytes,
  filesystem_free_bytes,
  filesystem_available_bytes,
  filesystem_measured_at
) VALUES (
  ?,
  ?,
  ?,
  ?,
  ?,
  ?,
  ?,
  ?,
  ?,
  ?
)
ON CONFLICT(storage_pk) DO UPDATE SET
  location = excluded.location,
  published_at = excluded.published_at,
  manifest_sha256 = excluded.manifest_sha256,
  attached_at = excluded.attached_at,
  snapshot = excluded.snapshot,
  filesystem_total_bytes = excluded.filesystem_total_bytes,
  filesystem_free_bytes = excluded.filesystem_free_bytes,
  filesystem_available_bytes = excluded.filesystem_available_bytes,
  filesystem_measured_at = excluded.filesystem_measured_at,
  profiles_manifest_sha256 = NULL
RETURNING
  refresh_from;

-- name: SetInventoryRefreshFrom :one
UPDATE inventory_handles
SET
  refresh_from = sqlc.arg(refresh_from)
WHERE inventory_handles.storage_pk = sqlc.arg(storage_pk)
RETURNING
  (SELECT inventory_id FROM storage_resources AS s WHERE s.storage_pk = inventory_handles.storage_pk) AS inventory_id,
  location,
  published_at,
  manifest_sha256,
  attached_at,
  snapshot,
  refresh_from,
  filesystem_total_bytes,
  filesystem_free_bytes,
  filesystem_available_bytes,
  filesystem_measured_at,
  -- sqlc names a subquery in RETURNING by its inner column alone.
  (
    SELECT inventories.observed_through AS listing_finished_at
    FROM storage_resources AS s
    JOIN inventories
      ON inventories.storage_pk = s.storage_pk
      AND inventories.id = s.inventory_id
    WHERE s.storage_pk = inventory_handles.storage_pk
  ) AS listing_finished_at,
  (
    SELECT inventories.unread_entries_only AS unread_entries_only
    FROM storage_resources AS s
    JOIN inventories
      ON inventories.storage_pk = s.storage_pk
      AND inventories.id = s.inventory_id
    WHERE s.storage_pk = inventory_handles.storage_pk
  ) AS unread_entries_only,
  (
    SELECT EXISTS (
      SELECT 1
      FROM storage_resources AS s
      JOIN inventories
        ON inventories.storage_pk = s.storage_pk
        AND inventories.id = s.inventory_id
      WHERE s.storage_pk = inventory_handles.storage_pk
        AND inventories.ownership = 'managed'
    ) AS managed
  ) AS managed;

-- name: GetInventoryHandle :one
SELECT
  (SELECT inventory_id FROM storage_resources AS s WHERE s.storage_pk = inventory_handles.storage_pk) AS inventory_id,
  location,
  published_at,
  manifest_sha256,
  attached_at,
  snapshot,
  refresh_from,
  filesystem_total_bytes,
  filesystem_free_bytes,
  filesystem_available_bytes,
  filesystem_measured_at,
  (
    SELECT inventories.observed_through
    FROM storage_resources AS s
    JOIN inventories
      ON inventories.storage_pk = s.storage_pk
      AND inventories.id = s.inventory_id
    WHERE s.storage_pk = inventory_handles.storage_pk
  ) AS listing_finished_at,
  (
    SELECT inventories.unread_entries_only
    FROM storage_resources AS s
    JOIN inventories
      ON inventories.storage_pk = s.storage_pk
      AND inventories.id = s.inventory_id
    WHERE s.storage_pk = inventory_handles.storage_pk
  ) AS unread_entries_only,
  EXISTS (
    SELECT 1
    FROM storage_resources AS s
    JOIN inventories
      ON inventories.storage_pk = s.storage_pk
      AND inventories.id = s.inventory_id
    WHERE s.storage_pk = inventory_handles.storage_pk
      AND inventories.ownership = 'managed'
  ) AS managed
FROM inventory_handles
WHERE inventory_handles.storage_pk = ?;

-- name: GetInventoryHandleOwner :one
SELECT
  s.resource_kind,
  CASE
    WHEN s.resource_kind <> 'filesystem' THEN NULL
    WHEN s.machine_pk = (SELECT machine_pk FROM record_machine) THEN NULL
    ELSE COALESCE(machines.name, '')
  END AS machine,
  EXISTS (
    SELECT 1
    FROM inventory_handles AS h
    WHERE h.storage_pk = s.storage_pk
  ) AS attached
FROM storage_resources AS s
LEFT JOIN machines ON machines.machine_pk = s.machine_pk
WHERE s.storage_pk = ?;

-- name: SetStorageInventory :exec
UPDATE storage_resources
SET inventory_id = sqlc.narg(inventory_id)
WHERE storage_pk = sqlc.arg(storage_pk);
