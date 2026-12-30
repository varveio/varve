-- name: ListRegistrationsForPaths :many
SELECT
  p.path_pk,
  p.path,
  p.description,
  p.registered_at,
  p.updated_at,
  p.refresh_generation,
  p.observed_kind,
  p.observation_coverage,
  p.entry_size_bytes,
  p.entry_allocated_bytes,
  p.entry_last_modified_at,
  p.subtree_file_count,
  p.subtree_size_bytes,
  p.subtree_allocated_bytes,
  p.subtree_last_modified_at,
  p.observed_from,
  p.observed_at,
  p.current_through_at,
  p.observation_source,
  p.observation_inventory_id,
  CASE
    WHEN p.observation_version_stamp_sha256 IS NOT NULL
      AND in_use.inventory_id IS NOT NULL
      AND p.observation_inventory_id = in_use.inventory_id
      AND p.observation_version_stamp_sha256 = coalesce(h.observation_lineage_sha256, h.manifest_sha256)
      THEN h.manifest_sha256
    ELSE p.observation_version_stamp_sha256
  END AS observation_version_stamp_sha256,
  p.observation_details,
  p.registration_method
FROM paths AS p
LEFT JOIN inventory_selections AS h
  ON h.storage_pk = p.storage_pk
LEFT JOIN inventories AS in_use
  ON in_use.inventory_pk = h.inventory_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND p.path IN (SELECT value FROM json_each(sqlc.arg(paths_json)))
ORDER BY p.path;

-- name: ListAttributesForPaths :many
SELECT
  p.path,
  a.key,
  a.kind,
  a.value,
  a.numeric_value
FROM paths AS p
JOIN path_attributes AS a
  ON a.path_pk = p.path_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND p.path IN (SELECT value FROM json_each(sqlc.arg(paths_json)))
ORDER BY
  p.path,
  a.key,
  a.value;
