-- name: GetFilesystemRefreshTarget :one
SELECT
  s.storage_pk,
  s.kind,
  s.filesystem_uri,
  CASE
    WHEN s.machine_pk IS NULL THEN NULL
    WHEN s.machine_pk = (SELECT machine_pk FROM record_machine) THEN NULL
    ELSE COALESCE(machines.machine_id, X'')
  END AS other_machine_id,
  s.protocol,
  s.options,
  s.reader
FROM storages AS s
LEFT JOIN machines ON machines.machine_pk = s.machine_pk
WHERE s.kind <> 'bucket'
  AND s.storage_id = ?;

-- name: GetBucketRefreshTarget :one
SELECT
  s.storage_pk,
  s.protocol,
  s.bucket_namespace,
  s.bucket_name,
  s.options,
  s.pricing_settings,
  s.anonymous,
  a.account_settings
FROM storages AS s
LEFT JOIN cloud_accounts AS a ON a.cloud_account_pk = s.cloud_account_pk
WHERE s.kind = 'bucket'
  AND s.storage_id = ?;

-- name: ListRefreshTargetPaths :many
-- The path and what is under it: of a Filesystem, what begins with it and a
-- '/'; of a Bucket, what begins with a path that ends in '/'. Every one is in
-- one range of the index of paths. A BLOB is above every text.
SELECT
  path_pk,
  path,
  observed_from,
  observed_at,
  current_through_at,
  observed_kind,
  observation_coverage,
  registered_at,
  registration_method,
  observation_source,
  observation_inventory_id,
  observation_details
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path >= sqlc.arg(path)
  AND path < CASE
    WHEN sqlc.arg(path) = '' THEN X''
    WHEN sqlc.arg(resource_kind) = 'filesystem' THEN sqlc.arg(path) || '0'
    WHEN substr(sqlc.arg(path), -1) = '/' THEN substr(sqlc.arg(path), 1, length(sqlc.arg(path)) - 1) || '0'
    ELSE sqlc.arg(path) || char(0)
  END
  AND (
    sqlc.arg(resource_kind) = 'bucket'
    OR sqlc.arg(path) = ''
    OR path = sqlc.arg(path)
    OR path >= sqlc.arg(path) || '/'
  )
ORDER BY path COLLATE BINARY;

-- name: PublishFirstObservation :execresult
UPDATE paths
SET
  observed_kind = sqlc.arg(observed_kind),
  observation_coverage = sqlc.arg(observation_coverage),
  entry_size_bytes = sqlc.narg(entry_size_bytes),
  entry_allocated_bytes = sqlc.narg(entry_allocated_bytes),
  entry_last_modified_at = sqlc.narg(entry_last_modified_at),
  subtree_file_count = sqlc.narg(subtree_file_count),
  subtree_size_bytes = sqlc.narg(subtree_size_bytes),
  subtree_allocated_bytes = sqlc.narg(subtree_allocated_bytes),
  subtree_last_modified_at = sqlc.narg(subtree_last_modified_at),
  observed_from = sqlc.narg(observed_from),
  observed_at = sqlc.arg(observed_at),
  current_through_at = sqlc.arg(current_through_at),
  observation_source = sqlc.arg(observation_source),
  observation_inventory_id = sqlc.narg(observation_inventory_id),
  observation_version_stamp_sha256 = sqlc.narg(observation_version_stamp_sha256),
  observation_details = sqlc.narg(observation_details),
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
  i.inventory_id,
  i.status,
  i.observed_from,
  i.observed_at,
  i.report_format,
  i.coverage,
  i.file_count,
  i.size_bytes,
  i.allocated_bytes,
  i.unsized_files,
  i.unmeasured_entries
FROM inventory_selections AS h
JOIN inventories AS i
  ON i.inventory_pk = h.inventory_pk
WHERE h.storage_pk = ?;

-- name: PublishPathObservation :exec
UPDATE paths
SET
  observed_kind = sqlc.arg(observed_kind),
  observation_coverage = sqlc.arg(observation_coverage),
  entry_size_bytes = sqlc.narg(entry_size_bytes),
  entry_allocated_bytes = sqlc.narg(entry_allocated_bytes),
  entry_last_modified_at = sqlc.narg(entry_last_modified_at),
  subtree_file_count = sqlc.narg(subtree_file_count),
  subtree_size_bytes = sqlc.narg(subtree_size_bytes),
  subtree_allocated_bytes = sqlc.narg(subtree_allocated_bytes),
  subtree_last_modified_at = sqlc.narg(subtree_last_modified_at),
  observed_from = sqlc.narg(observed_from),
  observed_at = sqlc.arg(observed_at),
  current_through_at = sqlc.arg(current_through_at),
  observation_source = sqlc.arg(observation_source),
  observation_inventory_id = sqlc.narg(observation_inventory_id),
  observation_version_stamp_sha256 = sqlc.narg(observation_version_stamp_sha256),
  observation_details = sqlc.narg(observation_details),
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
  AND observation_inventory_id = sqlc.arg(inventory_id)
  AND observation_version_stamp_sha256 = sqlc.arg(lineage_sha256);

-- name: ListVersionedPathsInRange :many
SELECT path
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path >= sqlc.arg(lower_path)
  AND path < sqlc.arg(upper_path)
  AND observation_inventory_id = sqlc.arg(inventory_id)
  AND observation_version_stamp_sha256 = sqlc.arg(lineage_sha256);

-- name: PinPathFiguresToVersion :exec
UPDATE paths
SET
  observation_version_stamp_sha256 = sqlc.arg(manifest_sha256)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path IN (SELECT value FROM json_each(sqlc.arg(paths_json)))
  AND observation_inventory_id = sqlc.arg(inventory_id)
  AND observation_version_stamp_sha256 = sqlc.arg(lineage_sha256);

-- name: MaterializeObservationLineage :exec
-- Writes the handle's current manifest onto every path observation of
-- inventory_id still carrying lineage_sha256 before that lineage is
-- retired (non-carrying publish, handle replacement, or detach).
UPDATE paths
SET
  observation_version_stamp_sha256 = sqlc.arg(manifest_sha256)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND observation_inventory_id = sqlc.arg(inventory_id)
  AND observation_version_stamp_sha256 = sqlc.arg(lineage_sha256);

-- name: RebasePathFiguresOutsideReplaced :exec
-- Fallback used only on the first carrying hop of a lineage (when the
-- lineage stamp still equals the replaced manifest) if an un-updated path
-- at, under, or above replaced_path must keep naming the replaced manifest
-- while unaffected paths outside replaced_path advance to manifest_sha256.
UPDATE paths
SET
  observation_version_stamp_sha256 = sqlc.arg(manifest_sha256)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND observation_inventory_id = sqlc.arg(inventory_id)
  AND observation_version_stamp_sha256 = sqlc.arg(expected_manifest_sha256)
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
-- Publishes a version of the inventory. The storage's inventory_selections row
-- that has it in use takes the new manifest with it, by its foreign key.
UPDATE inventories
SET
  manifest_sha256 = sqlc.arg(manifest_sha256),
  published_at = sqlc.arg(published_at),
  coverage = sqlc.arg(coverage),
  unread_entries_only = sqlc.narg(unread_entries_only),
  file_count = sqlc.narg(file_count),
  size_bytes = sqlc.narg(size_bytes),
  allocated_bytes = sqlc.narg(allocated_bytes),
  unsized_files = sqlc.arg(unsized_files),
  unmeasured_entries = sqlc.arg(unmeasured_entries)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND inventory_id = sqlc.arg(inventory_id);

-- name: SetObservationLineage :exec
UPDATE inventory_selections
SET
  observation_lineage_sha256 = sqlc.arg(observation_lineage_sha256)
WHERE storage_pk = sqlc.arg(storage_pk);
