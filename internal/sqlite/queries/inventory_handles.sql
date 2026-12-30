-- name: UpsertInventoryHandle :exec
INSERT INTO inventory_handles (
  storage_pk,
  inventory_pk,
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
  (
    SELECT inventory_pk
    FROM inventories
    WHERE storage_pk = sqlc.arg(storage_pk)
      AND inventory_id = sqlc.arg(inventory_id)
  ),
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
  inventory_pk = excluded.inventory_pk,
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
  i.inventory_id,
  h.location,
  h.published_at,
  h.manifest_sha256,
  h.attached_at,
  h.snapshot,
  h.filesystem_total_bytes,
  h.filesystem_free_bytes,
  h.filesystem_available_bytes,
  h.filesystem_measured_at,
  i.observed_through AS listing_finished_at,
  CAST(i.report_format IS NOT NULL AS INTEGER) AS from_report,
  i.unread_entries_only,
  i.coverage,
  i.hierarchical_namespace,
  CAST(i.ownership = 'managed' AS INTEGER) AS managed,
  CAST(i.ownership = 'received' AS INTEGER) AS received
FROM inventory_handles AS h
JOIN inventories AS i
  ON i.inventory_pk = h.inventory_pk
WHERE h.storage_pk = ?;

-- name: GetInventoryHandleOwner :one
SELECT
  s.resource_kind,
  CASE
    WHEN s.resource_kind <> 'filesystem' THEN NULL
    WHEN s.machine_pk IS NULL THEN NULL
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

-- name: GetObservationLineage :one
SELECT
  i.inventory_id,
  h.manifest_sha256,
  CAST(coalesce(h.observation_lineage_sha256, h.manifest_sha256) AS TEXT) AS observation_lineage_sha256
FROM inventory_handles AS h
JOIN inventories AS i
  ON i.inventory_pk = h.inventory_pk
WHERE h.storage_pk = sqlc.arg(storage_pk);
