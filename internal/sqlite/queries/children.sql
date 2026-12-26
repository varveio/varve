-- name: ListRegistrationsForPaths :many
SELECT
  path,
  description,
  registered_at,
  updated_at,
  refresh_generation,
  kind,
  coverage,
  entry_size_bytes,
  entry_allocated_bytes,
  entry_last_modified_at,
  subtree_file_count,
  subtree_size_bytes,
  subtree_allocated_bytes,
  subtree_last_modified_at,
  subtree_unsized_files,
  subtree_unmeasured_entries,
  observed_from,
  observed_at,
  observation_from_report,
  permission_denied_count,
  nested_mount_count,
  symlink_count,
  over_budget_count,
  io_error_count,
  unread_entries_only,
  observation_source,
  observation_inventory_id,
  observation_run,
  version_inventory_id,
  version_manifest_sha256,
  registration_method
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path IN (SELECT value FROM json_each(sqlc.arg(paths_json)))
ORDER BY path;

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
