-- name: GetFilesystemRefreshTarget :one
SELECT
  s.storage_pk,
  CAST(s.current_locator AS TEXT) AS current_locator,
  CASE
    WHEN s.machine_pk = (SELECT machine_pk FROM record_machine) THEN NULL
    ELSE COALESCE(machines.machine_id, X'')
  END AS other_machine_id
FROM storage_resources AS s
LEFT JOIN machines ON machines.machine_pk = s.machine_pk
WHERE s.resource_kind = 'filesystem'
  AND s.storage_id = ?;

-- name: GetBucketRefreshTarget :one
SELECT
  s.storage_pk,
  b.provider,
  b.namespace,
  b.bucket_name,
  b.settings,
  a.settings AS cloud_account_settings
FROM storage_resources AS s
JOIN bucket_bindings AS b ON b.storage_pk = s.storage_pk
LEFT JOIN cloud_accounts AS a ON a.cloud_account_pk = b.cloud_account_pk
WHERE s.resource_kind = 'bucket'
  AND s.storage_id = ?;

-- name: ListRefreshTargetPaths :many
SELECT
  path,
  observed_from,
  observed_at,
  observation_from_report,
  kind,
  coverage,
  registered_at,
  registration_method,
  observation_source,
  observation_inventory_id,
  version_inventory_id
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND (
    path = sqlc.arg(path)
    OR sqlc.arg(resource_kind) = 'filesystem'
      AND (
        sqlc.arg(path) = ''
        OR path >= sqlc.arg(path) || '/'
          AND path < sqlc.arg(path) || '0'
      )
    OR sqlc.arg(resource_kind) = 'bucket'
      AND (
        sqlc.arg(path) = ''
        OR substr(sqlc.arg(path), -1) = '/'
          AND substr(path, 1, length(sqlc.arg(path))) = sqlc.arg(path)
      )
  )
ORDER BY path COLLATE BINARY;

-- name: PublishFirstObservation :execresult
UPDATE paths
SET
  kind = sqlc.arg(kind),
  coverage = sqlc.arg(coverage),
  entry_size_bytes = sqlc.narg(entry_size_bytes),
  entry_allocated_bytes = sqlc.narg(entry_allocated_bytes),
  entry_last_modified_at = sqlc.narg(entry_last_modified_at),
  subtree_file_count = sqlc.narg(subtree_file_count),
  subtree_size_bytes = sqlc.narg(subtree_size_bytes),
  subtree_allocated_bytes = sqlc.narg(subtree_allocated_bytes),
  subtree_last_modified_at = sqlc.narg(subtree_last_modified_at),
  subtree_unsized_files = sqlc.arg(subtree_unsized_files),
  subtree_unmeasured_entries = sqlc.arg(subtree_unmeasured_entries),
  observed_from = sqlc.narg(observed_from),
  observed_at = sqlc.arg(observed_at),
  observation_from_report = sqlc.arg(observation_from_report),
  permission_denied_count = sqlc.arg(permission_denied_count),
  nested_mount_count = sqlc.arg(nested_mount_count),
  symlink_count = sqlc.arg(symlink_count),
  over_budget_count = sqlc.arg(over_budget_count),
  io_error_count = sqlc.arg(io_error_count),
  unread_entries_only = sqlc.narg(unread_entries_only),
  observation_source = sqlc.narg(observation_source),
  observation_inventory_id = sqlc.narg(observation_inventory_id),
  observation_run = sqlc.narg(observation_run),
  version_inventory_id = sqlc.narg(version_inventory_id),
  version_manifest_sha256 = sqlc.narg(version_manifest_sha256),
  refresh_generation = CASE
    WHEN CAST(sqlc.arg(replace_observation) AS BOOLEAN)
      AND refresh_generation < 9223372036854775807 THEN refresh_generation + 1
    ELSE refresh_generation
  END
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path)
  AND refresh_generation = sqlc.arg(refresh_generation);

-- name: GetRefreshInventory :one
SELECT
  i.id,
  i.status,
  i.observed_from,
  i.observed_through,
  i.report_format,
  i.coverage,
  i.object_count,
  i.total_bytes,
  i.allocated_bytes,
  i.unsized_files,
  i.unmeasured_entries
FROM storage_resources AS s
JOIN inventories AS i
  ON i.storage_pk = s.storage_pk
  AND i.id = s.inventory_id
WHERE s.storage_pk = ?;

-- name: PublishPathObservation :exec
UPDATE paths
SET
  kind = sqlc.arg(kind),
  coverage = sqlc.arg(coverage),
  entry_size_bytes = sqlc.narg(entry_size_bytes),
  entry_allocated_bytes = sqlc.narg(entry_allocated_bytes),
  entry_last_modified_at = sqlc.narg(entry_last_modified_at),
  subtree_file_count = sqlc.narg(subtree_file_count),
  subtree_size_bytes = sqlc.narg(subtree_size_bytes),
  subtree_allocated_bytes = sqlc.narg(subtree_allocated_bytes),
  subtree_last_modified_at = sqlc.narg(subtree_last_modified_at),
  subtree_unsized_files = sqlc.arg(subtree_unsized_files),
  subtree_unmeasured_entries = sqlc.arg(subtree_unmeasured_entries),
  observed_from = sqlc.narg(observed_from),
  observed_at = sqlc.arg(observed_at),
  observation_from_report = sqlc.arg(observation_from_report),
  permission_denied_count = sqlc.arg(permission_denied_count),
  nested_mount_count = sqlc.arg(nested_mount_count),
  symlink_count = sqlc.arg(symlink_count),
  over_budget_count = sqlc.arg(over_budget_count),
  io_error_count = sqlc.arg(io_error_count),
  unread_entries_only = sqlc.narg(unread_entries_only),
  observation_source = sqlc.arg(observation_source),
  observation_inventory_id = sqlc.narg(observation_inventory_id),
  observation_run = sqlc.narg(observation_run),
  version_inventory_id = sqlc.narg(version_inventory_id),
  version_manifest_sha256 = sqlc.narg(version_manifest_sha256),
  refresh_generation = CASE
    WHEN refresh_generation < 9223372036854775807 THEN refresh_generation + 1
    ELSE refresh_generation
  END
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: ListVersionedPathsIn :many
SELECT path
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path IN (SELECT value FROM json_each(sqlc.arg(paths_json)))
  AND (
    observation_source = 'inventory'
      AND observation_inventory_id = sqlc.arg(inventory_id)
      AND observation_run = sqlc.arg(lineage_sha256)
    OR version_inventory_id = sqlc.arg(inventory_id)
      AND version_manifest_sha256 = sqlc.arg(lineage_sha256)
  );

-- name: ListVersionedPathsInRange :many
SELECT path
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path >= sqlc.arg(lower_path)
  AND path < sqlc.arg(upper_path)
  AND (
    observation_source = 'inventory'
      AND observation_inventory_id = sqlc.arg(inventory_id)
      AND observation_run = sqlc.arg(lineage_sha256)
    OR version_inventory_id = sqlc.arg(inventory_id)
      AND version_manifest_sha256 = sqlc.arg(lineage_sha256)
  );

-- name: PinPathFiguresToVersion :exec
UPDATE paths
SET
  observation_run = CASE
    WHEN observation_source = 'inventory'
      AND observation_inventory_id = sqlc.arg(inventory_id)
      AND observation_run = sqlc.arg(lineage_sha256)
    THEN sqlc.arg(manifest_sha256)
    ELSE observation_run
  END,
  version_manifest_sha256 = CASE
    WHEN version_inventory_id = sqlc.arg(inventory_id)
      AND version_manifest_sha256 = sqlc.arg(lineage_sha256)
    THEN sqlc.arg(manifest_sha256)
    ELSE version_manifest_sha256
  END
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path IN (SELECT value FROM json_each(sqlc.arg(paths_json)))
  AND (
    observation_source = 'inventory'
      AND observation_inventory_id = sqlc.arg(inventory_id)
      AND observation_run = sqlc.arg(lineage_sha256)
    OR version_inventory_id = sqlc.arg(inventory_id)
      AND version_manifest_sha256 = sqlc.arg(lineage_sha256)
  );

-- name: MaterializeObservationLineage :exec
-- Writes the handle's current manifest onto every path observation of
-- inventory_id still carrying lineage_sha256 before that lineage is
-- retired (non-carrying publish, handle replacement, or detach).
UPDATE paths
SET
  observation_run = CASE
    WHEN observation_source = 'inventory'
      AND observation_inventory_id = sqlc.arg(inventory_id)
      AND observation_run = sqlc.arg(lineage_sha256)
    THEN sqlc.arg(manifest_sha256)
    ELSE observation_run
  END,
  version_manifest_sha256 = CASE
    WHEN version_inventory_id = sqlc.arg(inventory_id)
      AND version_manifest_sha256 = sqlc.arg(lineage_sha256)
    THEN sqlc.arg(manifest_sha256)
    ELSE version_manifest_sha256
  END
WHERE storage_pk = sqlc.arg(storage_pk)
  AND (
    observation_source = 'inventory'
      AND observation_inventory_id = sqlc.arg(inventory_id)
      AND observation_run = sqlc.arg(lineage_sha256)
    OR version_inventory_id = sqlc.arg(inventory_id)
      AND version_manifest_sha256 = sqlc.arg(lineage_sha256)
  );

-- name: RebasePathFiguresOutsideReplaced :exec
-- Fallback used only on the first carrying hop of a lineage (when the
-- lineage stamp still equals the replaced manifest) if an un-updated path
-- at, under, or above replaced_path must keep naming the replaced manifest
-- while unaffected paths outside replaced_path advance to manifest_sha256.
UPDATE paths
SET
  observation_run = CASE
    WHEN observation_source = 'inventory'
      AND observation_inventory_id = sqlc.arg(inventory_id)
      AND observation_run = sqlc.arg(expected_manifest_sha256)
    THEN sqlc.arg(manifest_sha256)
    ELSE observation_run
  END,
  version_manifest_sha256 = CASE
    WHEN version_inventory_id = sqlc.arg(inventory_id)
      AND version_manifest_sha256 = sqlc.arg(expected_manifest_sha256)
    THEN sqlc.arg(manifest_sha256)
    ELSE version_manifest_sha256
  END
WHERE storage_pk = sqlc.arg(storage_pk)
  AND (
    observation_source = 'inventory'
      AND observation_inventory_id = sqlc.arg(inventory_id)
      AND observation_run = sqlc.arg(expected_manifest_sha256)
    OR version_inventory_id = sqlc.arg(inventory_id)
      AND version_manifest_sha256 = sqlc.arg(expected_manifest_sha256)
  )
  AND path <> sqlc.arg(replaced_path)
  AND NOT (
    sqlc.arg(resource_kind) = 'filesystem'
      AND (
        sqlc.arg(replaced_path) = ''
        OR path >= sqlc.arg(replaced_path) || '/'
          AND path < sqlc.arg(replaced_path) || '0'
      )
    OR sqlc.arg(resource_kind) = 'bucket'
      AND (
        sqlc.arg(replaced_path) = ''
        OR substr(sqlc.arg(replaced_path), -1) = '/'
          AND substr(path, 1, length(sqlc.arg(replaced_path))) = sqlc.arg(replaced_path)
      )
  )
  AND NOT (
    path = ''
    OR sqlc.arg(resource_kind) = 'filesystem'
      AND sqlc.arg(replaced_path) >= path || '/'
      AND sqlc.arg(replaced_path) < path || '0'
    OR sqlc.arg(resource_kind) = 'bucket'
      AND substr(path, -1) = '/'
      AND substr(sqlc.arg(replaced_path), 1, length(path)) = path
  );

-- name: SetInventoryVersion :exec
UPDATE inventories
SET
  manifest_sha256 = sqlc.arg(manifest_sha256),
  coverage = sqlc.arg(coverage),
  unread_entries_only = sqlc.narg(unread_entries_only),
  object_count = sqlc.narg(object_count),
  total_bytes = sqlc.narg(total_bytes),
  allocated_bytes = sqlc.narg(allocated_bytes),
  unsized_files = sqlc.arg(unsized_files),
  unmeasured_entries = sqlc.arg(unmeasured_entries),
  dataset_bytes = sqlc.narg(dataset_bytes)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND id = sqlc.arg(id);

-- name: SetInventoryHandleVersion :exec
UPDATE inventory_handles
SET
  manifest_sha256 = sqlc.arg(manifest_sha256),
  observation_lineage_sha256 = sqlc.arg(observation_lineage_sha256),
  published_at = sqlc.arg(published_at)
WHERE storage_pk = sqlc.arg(storage_pk);
