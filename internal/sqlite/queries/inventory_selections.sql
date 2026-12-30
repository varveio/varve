-- name: UpsertInventorySelection :exec
INSERT INTO inventory_selections (
  storage_pk,
  inventory_pk,
  manifest_sha256,
  observation_lineage_sha256,
  put_in_use_at
) VALUES (
  sqlc.arg(storage_pk),
  (
    SELECT inventory_pk
    FROM inventories
    WHERE storage_pk = sqlc.arg(storage_pk)
      AND inventory_id = sqlc.arg(inventory_id)
  ),
  sqlc.arg(manifest_sha256),
  sqlc.arg(manifest_sha256),
  sqlc.arg(put_in_use_at)
)
ON CONFLICT(storage_pk) DO UPDATE SET
  inventory_pk = excluded.inventory_pk,
  manifest_sha256 = excluded.manifest_sha256,
  observation_lineage_sha256 = excluded.manifest_sha256,
  put_in_use_at = excluded.put_in_use_at,
  profiles_manifest_sha256 = NULL;

-- name: SetInventoryPublication :exec
-- What putting an inventory in use read from its listing: when the manifest
-- was published, and the space of the filesystem that holds its root.
UPDATE inventories
SET
  published_at = sqlc.arg(published_at),
  filesystem_total_bytes = sqlc.narg(filesystem_total_bytes),
  filesystem_free_bytes = sqlc.narg(filesystem_free_bytes),
  filesystem_available_bytes = sqlc.narg(filesystem_available_bytes),
  filesystem_measured_at = sqlc.narg(filesystem_measured_at)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND inventory_id = sqlc.arg(inventory_id)
  AND manifest_sha256 = sqlc.arg(manifest_sha256);

-- name: GetInventorySelection :one
SELECT
  i.inventory_id,
  i.location,
  i.published_at,
  h.manifest_sha256,
  h.put_in_use_at,
  i.snapshot,
  i.filesystem_total_bytes,
  i.filesystem_free_bytes,
  i.filesystem_available_bytes,
  i.filesystem_measured_at,
  i.observed_at AS listing_finished_at,
  CAST(i.report_format IS NOT NULL AS INTEGER) AS from_report,
  i.unread_entries_only,
  i.coverage,
  i.hierarchical_namespace,
  CAST(i.ownership = 'managed' AS INTEGER) AS managed,
  CAST(i.ownership = 'received' AS INTEGER) AS received
FROM inventory_selections AS h
JOIN inventories AS i
  ON i.inventory_pk = h.inventory_pk
WHERE h.storage_pk = ?;

-- name: GetObservationLineage :one
SELECT
  i.inventory_id,
  h.manifest_sha256,
  CAST(coalesce(h.observation_lineage_sha256, h.manifest_sha256) AS BLOB) AS observation_lineage_sha256
FROM inventory_selections AS h
JOIN inventories AS i
  ON i.inventory_pk = h.inventory_pk
WHERE h.storage_pk = sqlc.arg(storage_pk);
