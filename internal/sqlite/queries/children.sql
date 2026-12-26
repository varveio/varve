-- name: ListRegistrationsForPaths :many
SELECT
  p.path,
  p.description,
  p.registered_at,
  p.updated_at,
  p.refresh_generation,
  p.kind,
  p.coverage,
  p.entry_size_bytes,
  p.entry_allocated_bytes,
  p.entry_last_modified_at,
  p.subtree_file_count,
  p.subtree_size_bytes,
  p.subtree_allocated_bytes,
  p.subtree_last_modified_at,
  p.subtree_unsized_files,
  p.subtree_unmeasured_entries,
  p.observed_from,
  p.observed_at,
  p.observation_from_report,
  p.permission_denied_count,
  p.nested_mount_count,
  p.symlink_count,
  p.over_budget_count,
  p.io_error_count,
  p.unread_entries_only,
  p.observation_source,
  p.observation_inventory_id,
  CASE
    WHEN p.observation_run IS NOT NULL
      AND s.inventory_id IS NOT NULL
      AND p.observation_inventory_id = s.inventory_id
      AND p.observation_run = coalesce(h.observation_lineage_sha256, h.manifest_sha256)
      THEN h.manifest_sha256
    ELSE p.observation_run
  END AS observation_run,
  p.version_inventory_id,
  CASE
    WHEN p.version_manifest_sha256 IS NOT NULL
      AND s.inventory_id IS NOT NULL
      AND p.version_inventory_id = s.inventory_id
      AND p.version_manifest_sha256 = coalesce(h.observation_lineage_sha256, h.manifest_sha256)
      THEN h.manifest_sha256
    ELSE p.version_manifest_sha256
  END AS version_manifest_sha256,
  p.registration_method
FROM paths AS p
JOIN storage_resources AS s
  ON s.storage_pk = p.storage_pk
LEFT JOIN inventory_handles AS h
  ON h.storage_pk = p.storage_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND p.path IN (SELECT value FROM json_each(sqlc.arg(paths_json)))
ORDER BY p.path;

-- name: ListAttributesForPaths :many
SELECT
  path,
  key,
  value_json
FROM path_attributes
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path IN (SELECT value FROM json_each(sqlc.arg(paths_json)))
ORDER BY
  path,
  key;
