-- name: UpsertInventoryHandle :exec
INSERT INTO inventory_handles (
  storage_pk,
  location,
  published_at,
  manifest_sha256,
  observation_lineage_sha256,
  attached_at,
  snapshot,
  filesystem_total_bytes,
  filesystem_free_bytes,
  filesystem_available_bytes,
  filesystem_measured_at
) VALUES (
  sqlc.arg(storage_pk),
  sqlc.arg(location),
  sqlc.arg(published_at),
  sqlc.arg(manifest_sha256),
  sqlc.arg(manifest_sha256),
  sqlc.arg(attached_at),
  sqlc.arg(snapshot),
  sqlc.narg(filesystem_total_bytes),
  sqlc.narg(filesystem_free_bytes),
  sqlc.narg(filesystem_available_bytes),
  sqlc.narg(filesystem_measured_at)
)
ON CONFLICT(storage_pk) DO UPDATE SET
  location = excluded.location,
  published_at = excluded.published_at,
  manifest_sha256 = excluded.manifest_sha256,
  observation_lineage_sha256 = excluded.manifest_sha256,
  attached_at = excluded.attached_at,
  snapshot = excluded.snapshot,
  filesystem_total_bytes = excluded.filesystem_total_bytes,
  filesystem_free_bytes = excluded.filesystem_free_bytes,
  filesystem_available_bytes = excluded.filesystem_available_bytes,
  filesystem_measured_at = excluded.filesystem_measured_at,
  profiles_manifest_sha256 = NULL;

-- name: SetInventoryRefreshFrom :exec
UPDATE inventory_handles
SET
  refresh_from = sqlc.arg(refresh_from)
WHERE inventory_handles.storage_pk = sqlc.arg(storage_pk);

-- name: GetInventoryHandle :one
SELECT
  (SELECT inventory_id FROM storage_resources AS s WHERE s.storage_pk = inventory_handles.storage_pk) AS inventory_id,
  location,
  published_at,
  manifest_sha256,
  attached_at,
  snapshot,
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
  EXISTS (
    SELECT 1
    FROM storage_resources AS s
    JOIN inventories
      ON inventories.storage_pk = s.storage_pk
      AND inventories.id = s.inventory_id
    WHERE s.storage_pk = inventory_handles.storage_pk
      AND inventories.report_format IS NOT NULL
  ) AS from_report,
  (
    SELECT inventories.unread_entries_only
    FROM storage_resources AS s
    JOIN inventories
      ON inventories.storage_pk = s.storage_pk
      AND inventories.id = s.inventory_id
    WHERE s.storage_pk = inventory_handles.storage_pk
  ) AS unread_entries_only,
  (
    SELECT inventories.coverage
    FROM storage_resources AS s
    JOIN inventories
      ON inventories.storage_pk = s.storage_pk
      AND inventories.id = s.inventory_id
    WHERE s.storage_pk = inventory_handles.storage_pk
  ) AS coverage,
  (
    SELECT inventories.hierarchical_namespace
    FROM storage_resources AS s
    JOIN inventories
      ON inventories.storage_pk = s.storage_pk
      AND inventories.id = s.inventory_id
    WHERE s.storage_pk = inventory_handles.storage_pk
  ) AS hierarchical_namespace,
  EXISTS (
    SELECT 1
    FROM storage_resources AS s
    JOIN inventories
      ON inventories.storage_pk = s.storage_pk
      AND inventories.id = s.inventory_id
    WHERE s.storage_pk = inventory_handles.storage_pk
      AND inventories.ownership = 'managed'
  ) AS managed,
  EXISTS (
    SELECT 1
    FROM storage_resources AS s
    JOIN inventories
      ON inventories.storage_pk = s.storage_pk
      AND inventories.id = s.inventory_id
    WHERE s.storage_pk = inventory_handles.storage_pk
      AND inventories.ownership = 'received'
  ) AS received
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

-- name: GetObservationLineage :one
SELECT
  s.inventory_id,
  h.manifest_sha256,
  CAST(coalesce(h.observation_lineage_sha256, h.manifest_sha256) AS TEXT) AS observation_lineage_sha256
FROM storage_resources AS s
JOIN inventory_handles AS h
  ON h.storage_pk = s.storage_pk
WHERE s.storage_pk = sqlc.arg(storage_pk)
  AND s.inventory_id IS NOT NULL;
