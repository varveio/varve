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
  p.path_pk,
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
WHERE p.storage_pk = ?
  AND p.path = ?;

-- name: GetPathPK :one
SELECT path_pk
FROM paths
WHERE storage_pk = ?
  AND path = ?;

-- name: GetRegistrationPath :one
SELECT
  p.path,
  p.registration_method
FROM paths AS p
JOIN storages AS s ON s.storage_pk = p.storage_pk
WHERE p.path_pk = sqlc.arg(path_pk)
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
  p.path,
  t.key,
  t.value
FROM paths AS p
JOIN path_tags AS t
  ON t.path_pk = p.path_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND p.path IN (sqlc.slice('paths'))
ORDER BY
  p.path,
  t.key;

-- name: ListFilterTags :many
SELECT
  p.path,
  t.key,
  t.value
FROM paths AS p
JOIN path_tags AS t
  ON t.path_pk = p.path_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND t.key IN (sqlc.slice('keys'))
ORDER BY
  p.path,
  t.key;

-- name: ListAttributesForPath :many
SELECT
  key,
  kind,
  value,
  numeric_value
FROM path_attributes
WHERE path_pk = ?
ORDER BY
  key,
  value;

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
  p.path,
  t.key,
  t.value
FROM paths AS p
JOIN path_tags AS t
  ON t.path_pk = p.path_pk
WHERE p.storage_pk = ?
ORDER BY p.path, t.key;

-- name: ListUsageTagsInRange :many
SELECT
  p.path,
  t.key,
  t.value
FROM paths AS p
JOIN path_tags AS t
  ON t.path_pk = p.path_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND p.path >= sqlc.arg(lower_path)
  AND p.path < sqlc.arg(upper_path)
ORDER BY p.path, t.key;

-- name: InsertRegistration :one
INSERT INTO paths (
  storage_pk,
  path,
  registered_at,
  updated_at
) VALUES (
  sqlc.arg(storage_pk),
  sqlc.arg(path),
  sqlc.arg(now),
  sqlc.arg(now)
)
RETURNING path_pk;

-- name: ChooseRegistration :execrows
-- Makes an automatic registration a manual one, registered at now and with
-- no observation, as a new row is. Its stored totals stay.
UPDATE paths
SET
  registration_method = 'manual',
  registered_at = sqlc.arg(now),
  updated_at = sqlc.arg(now),
  refresh_generation = refresh_generation + 1,
  observed_kind = NULL,
  observation_coverage = NULL,
  entry_allocated_bytes = NULL,
  entry_size_bytes = NULL,
  entry_last_modified_at = NULL,
  subtree_file_count = NULL,
  subtree_allocated_bytes = NULL,
  subtree_size_bytes = NULL,
  subtree_last_modified_at = NULL,
  observed_from = NULL,
  observed_at = NULL,
  current_through_at = NULL,
  observation_source = NULL,
  observation_inventory_id = NULL,
  observation_version_stamp_sha256 = NULL,
  observation_details = NULL
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path)
  AND registration_method <> 'manual';

-- name: SetDescription :execresult
UPDATE paths
SET
  description = ?,
  updated_at = ?
WHERE path_pk = ?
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
WHERE path_pk = ?
  AND description IS NOT NULL;

-- name: UpsertTag :execresult
INSERT INTO path_tags (
  path_pk,
  key,
  value
) VALUES (
  ?,
  ?,
  ?
)
ON CONFLICT(path_pk, key) DO UPDATE SET
  value = excluded.value
WHERE path_tags.value <> excluded.value;

-- name: DeleteDirectTag :execresult
DELETE FROM path_tags
WHERE path_pk = ?
  AND key = ?;

-- name: InsertPathAttributeRow :exec
INSERT INTO path_attributes (
  path_pk,
  key,
  kind,
  value,
  numeric_value
) VALUES (
  sqlc.arg(path_pk),
  sqlc.arg(key),
  sqlc.arg(kind),
  sqlc.arg(value),
  sqlc.narg(numeric_value)
);

-- name: DeletePathAttributeKey :execresult
DELETE FROM path_attributes
WHERE path_pk = ?
  AND key = ?;

-- name: TouchRegisteredPath :exec
UPDATE paths
SET updated_at = ?
WHERE path_pk = ?;

-- name: DeleteWritableTags :execresult
DELETE FROM path_tags
WHERE path_pk = sqlc.arg(path_pk)
  AND NOT key GLOB CAST(sqlc.arg(reserved_glob) AS TEXT);

-- name: GetStoragePKWithSlug :one
SELECT storage_pk
FROM storages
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
  WHERE tag.path_pk = sqlc.arg(path_pk)
    AND tag.key GLOB CAST(sqlc.arg(reserved_glob) AS TEXT)
  UNION ALL
  SELECT attribute.key
  FROM path_attributes AS attribute
  WHERE attribute.path_pk = sqlc.arg(path_pk)
    AND attribute.key GLOB CAST(sqlc.arg(reserved_glob) AS TEXT)
);

-- name: DeleteAutomaticAtOrUnder :many
-- Unregisters the automatic registrations of a Bucket at path, or under it
-- when it ends in '/', but keep.
DELETE FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND registration_method <> 'manual'
  AND path <> sqlc.arg(keep)
  AND path >= sqlc.arg(path)
  AND path < CASE
    WHEN substr(sqlc.arg(path), -1) = '/' THEN substr(sqlc.arg(path), 1, length(sqlc.arg(path)) - 1) || '0'
    ELSE sqlc.arg(path) || char(0)
  END
RETURNING path;

-- name: CopyRegisteredPath :one
-- A new row at to_path with the description of the row at from_path, made
-- at now and with no observation, returning the new path_pk.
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
  CAST(sqlc.arg(now) AS INTEGER),
  CAST(sqlc.arg(now) AS INTEGER)
FROM paths AS source
WHERE source.storage_pk = sqlc.arg(storage_pk)
  AND source.path = sqlc.arg(from_path)
RETURNING path_pk;

-- name: CopyPathTags :exec
INSERT INTO path_tags (
  path_pk,
  key,
  value
)
SELECT
  sqlc.arg(to_path_pk),
  source.key,
  source.value
FROM path_tags AS source
WHERE source.path_pk = sqlc.arg(from_path_pk);

-- name: CopyPathAttributes :exec
INSERT INTO path_attributes (
  path_pk,
  key,
  kind,
  value,
  numeric_value
)
SELECT
  sqlc.arg(to_path_pk),
  source.key,
  source.kind,
  source.value,
  source.numeric_value
FROM path_attributes AS source
WHERE source.path_pk = sqlc.arg(from_path_pk);
