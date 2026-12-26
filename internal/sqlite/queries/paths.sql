-- name: InsertEmptyRegisteredPath :exec
INSERT INTO paths (
  storage_pk,
  path,
  description,
  registered_at,
  updated_at
) VALUES (
  sqlc.arg(storage_pk),
  '',
  sqlc.narg(description),
  sqlc.arg(registered_at),
  sqlc.arg(updated_at)
);

-- name: GetRegisteredPath :one
SELECT
  p.registration_pk,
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
WHERE p.storage_pk = ?
  AND p.path = ?;

-- name: GetRegistrationPath :one
SELECT
  p.path,
  p.registration_method
FROM paths AS p
JOIN storage_resources AS s ON s.storage_pk = p.storage_pk
WHERE p.registration_pk = sqlc.arg(registration_pk)
  AND s.resource_kind = sqlc.arg(resource_kind)
  AND s.storage_id = sqlc.arg(storage_id);

-- name: ListStoragePaths :many
SELECT path
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
ORDER BY path COLLATE BINARY;

-- name: ListStoragePathsInRange :many
SELECT path
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path >= sqlc.arg(lower_path)
  AND path < sqlc.arg(upper_path)
ORDER BY path COLLATE BINARY;

-- name: ListTagsForPaths :many
SELECT
  path,
  key,
  value
FROM path_tags
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path IN (sqlc.slice('paths'))
ORDER BY
  path,
  key;

-- name: ListFilterTags :many
SELECT
  path,
  key,
  value
FROM path_tags
WHERE storage_pk = sqlc.arg(storage_pk)
  AND key IN (sqlc.slice('keys'))
ORDER BY
  path,
  key;

-- name: ListAttributesForPath :many
SELECT
  key,
  value_json
FROM path_attributes
WHERE storage_pk = ?
  AND path = ?
ORDER BY key;

-- name: ListUsagePaths :many
SELECT
  path,
  description,
  registration_method
FROM paths
WHERE storage_pk = ?
ORDER BY path;

-- name: ListUsagePathsInRange :many
SELECT
  path,
  description,
  registration_method
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path >= sqlc.arg(lower_path)
  AND path < sqlc.arg(upper_path)
ORDER BY path;

-- name: ListUsageTags :many
SELECT
  path,
  key,
  value
FROM path_tags
WHERE storage_pk = ?
ORDER BY path, key;

-- name: ListUsageTagsInRange :many
SELECT
  path,
  key,
  value
FROM path_tags
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path >= sqlc.arg(lower_path)
  AND path < sqlc.arg(upper_path)
ORDER BY path, key;

-- name: UpsertRegistration :execresult
INSERT INTO paths (
  storage_pk,
  path,
  registered_at,
  updated_at
) VALUES (
  ?,
  ?,
  ?,
  ?
)
ON CONFLICT(storage_pk, path) DO NOTHING;

-- name: ChooseRegistration :execrows
-- Makes an automatic registration a manual one, registered at now and with
-- no observation, as a new row is. Its stored totals stay.
UPDATE paths
SET
  registration_method = 'manual',
  registered_at = sqlc.arg(now),
  updated_at = sqlc.arg(now),
  refresh_generation = refresh_generation + 1,
  kind = NULL,
  coverage = NULL,
  entry_allocated_bytes = NULL,
  entry_size_bytes = NULL,
  entry_last_modified_at = NULL,
  subtree_file_count = NULL,
  subtree_allocated_bytes = NULL,
  subtree_size_bytes = NULL,
  subtree_last_modified_at = NULL,
  subtree_unsized_files = 0,
  subtree_unmeasured_entries = 0,
  observed_from = NULL,
  observed_at = NULL,
  observation_from_report = 0,
  permission_denied_count = NULL,
  nested_mount_count = NULL,
  symlink_count = NULL,
  over_budget_count = NULL,
  io_error_count = NULL,
  unread_entries_only = NULL,
  observation_inventory_id = NULL,
  observation_source = NULL,
  observation_run = NULL,
  version_inventory_id = NULL,
  version_manifest_sha256 = NULL
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path)
  AND registration_method <> 'manual';

-- name: SetDescription :execresult
UPDATE paths
SET
  description = ?,
  updated_at = ?
WHERE storage_pk = ?
  AND path = ?
  AND description IS NOT ?;

-- name: SetVarveHomeDescription :exec
-- The varve home's row, just inserted by Varve: its description, and the
-- mark that Varve registered it.
UPDATE paths
SET
  description = sqlc.arg(description),
  varve_home = 1,
  updated_at = sqlc.arg(updated_at)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: ClearDescription :execresult
UPDATE paths
SET
  description = NULL,
  updated_at = ?
WHERE storage_pk = ?
  AND path = ?
  AND description IS NOT NULL;

-- name: UpsertTag :execresult
INSERT INTO path_tags (
  storage_pk,
  path,
  key,
  value
) VALUES (
  ?,
  ?,
  ?,
  ?
)
ON CONFLICT(storage_pk, path, key) DO UPDATE SET
  value = excluded.value
WHERE path_tags.value <> excluded.value;

-- name: DeleteDirectTag :execresult
DELETE FROM path_tags
WHERE storage_pk = ?
  AND path = ?
  AND key = ?;

-- name: UpsertAttribute :execresult
INSERT INTO path_attributes (
  storage_pk,
  path,
  key,
  value_json
) VALUES (
  ?,
  ?,
  ?,
  ?
)
ON CONFLICT(storage_pk, path, key) DO UPDATE SET
  value_json = excluded.value_json
WHERE path_attributes.value_json <> excluded.value_json;

-- name: DeleteDirectAttribute :execresult
DELETE FROM path_attributes
WHERE storage_pk = ?
  AND path = ?
  AND key = ?;

-- name: TouchRegisteredPath :exec
UPDATE paths
SET updated_at = ?
WHERE storage_pk = ?
  AND path = ?;

-- name: DeleteWritableTags :execresult
DELETE FROM path_tags
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path)
  AND NOT key GLOB CAST(sqlc.arg(reserved_glob) AS TEXT);

-- name: DeleteWritableAttributes :execresult
DELETE FROM path_attributes
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path)
  AND NOT key GLOB CAST(sqlc.arg(reserved_glob) AS TEXT);

-- name: GetStoragePKWithSlug :one
SELECT storage_pk
FROM storage_resources
WHERE resource_kind = sqlc.arg(resource_kind)
  AND storage_id = sqlc.arg(storage_id)
  AND slug = CAST(sqlc.arg(slug) AS TEXT);

-- name: DeleteRegisteredPath :execrows
DELETE FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path)
  AND path <> '';

-- name: GetFirstReservedKey :one
-- The first key in Varve's namespace among the direct tags and attributes
-- of one path, '' when it has none.
SELECT CAST(coalesce(min(key), '') AS TEXT) AS reserved_key
FROM (
  SELECT tag.key
  FROM path_tags AS tag
  WHERE tag.storage_pk = sqlc.arg(storage_pk)
    AND tag.path = sqlc.arg(path)
    AND tag.key GLOB CAST(sqlc.arg(reserved_glob) AS TEXT)
  UNION ALL
  SELECT attribute.key
  FROM path_attributes AS attribute
  WHERE attribute.storage_pk = sqlc.arg(storage_pk)
    AND attribute.path = sqlc.arg(path)
    AND attribute.key GLOB CAST(sqlc.arg(reserved_glob) AS TEXT)
);

-- name: DeleteAutomaticAtOrUnder :many
-- Unregisters the automatic registrations of a Bucket at path, or under it
-- when it ends in '/', but keep.
DELETE FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND registration_method <> 'manual'
  AND path <> sqlc.arg(keep)
  AND (
    path = sqlc.arg(path)
    OR substr(sqlc.arg(path), -1) = '/'
    AND substr(path, 1, length(sqlc.arg(path))) = sqlc.arg(path)
  )
RETURNING path;

-- name: CopyRegisteredPath :execrows
-- A new row at to_path with the description of the row at from_path, made
-- at now and with no observation.
INSERT INTO paths (
  storage_pk,
  path,
  description,
  registered_at,
  updated_at
)
SELECT
  source.storage_pk,
  CAST(sqlc.arg(to_path) AS TEXT),
  source.description,
  CAST(sqlc.arg(now) AS TEXT),
  CAST(sqlc.arg(now) AS TEXT)
FROM paths AS source
WHERE source.storage_pk = sqlc.arg(storage_pk)
  AND source.path = sqlc.arg(from_path);

-- name: CopyPathTags :exec
INSERT INTO path_tags (
  storage_pk,
  path,
  key,
  value
)
SELECT
  source.storage_pk,
  CAST(sqlc.arg(to_path) AS TEXT),
  source.key,
  source.value
FROM path_tags AS source
WHERE source.storage_pk = sqlc.arg(storage_pk)
  AND source.path = sqlc.arg(from_path);

-- name: CopyPathAttributes :exec
INSERT INTO path_attributes (
  storage_pk,
  path,
  key,
  value_json
)
SELECT
  source.storage_pk,
  CAST(sqlc.arg(to_path) AS TEXT),
  source.key,
  source.value_json
FROM path_attributes AS source
WHERE source.storage_pk = sqlc.arg(storage_pk)
  AND source.path = sqlc.arg(from_path);
