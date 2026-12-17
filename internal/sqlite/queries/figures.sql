-- name: GetFiguresStamp :one
-- What stored figures of a storage are counted for and checked against:
-- its registration generation, its inventory in use with that inventory's
-- current manifest on its row and on its handle, and the manifest and
-- generation its figures were counted for.
SELECT
  s.registration_generation,
  s.inventory_id,
  i.manifest_sha256 AS inventory_manifest_sha256,
  i.coverage,
  i.scope_prefix,
  i.object_count,
  h.manifest_sha256 AS handle_manifest_sha256,
  h.figures_manifest_sha256,
  h.figures_registration_generation
FROM storage_resources AS s
LEFT JOIN inventories AS i
  ON i.storage_pk = s.storage_pk
  AND i.id = s.inventory_id
LEFT JOIN inventory_handles AS h
  ON h.storage_pk = s.storage_pk
WHERE s.storage_pk = sqlc.arg(storage_pk);

-- name: ClearStorageOwnFigures :exec
UPDATE paths
SET
  own_file_count = NULL,
  own_size_bytes = NULL,
  own_unsized_files = NULL,
  own_last_modified_at = NULL,
  own_newest_files = NULL,
  own_coverage = NULL
WHERE storage_pk = sqlc.arg(storage_pk)
  AND own_coverage IS NOT NULL;

-- name: DeleteStorageOwnClasses :exec
DELETE FROM path_own_classes
WHERE storage_pk = sqlc.arg(storage_pk);

-- name: DeleteStorageProfiles :exec
DELETE FROM path_profiles
WHERE storage_pk = sqlc.arg(storage_pk);

-- name: ClearHandleFigures :exec
UPDATE inventory_handles
SET
  figures_manifest_sha256 = NULL,
  figures_registration_generation = NULL
WHERE storage_pk = sqlc.arg(storage_pk);

-- name: GetNearestCountedPath :one
-- The longest of paths that is registered and has own figures.
SELECT path
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND own_coverage IS NOT NULL
  AND path IN (sqlc.slice(paths))
ORDER BY length(path) DESC
LIMIT 1;

-- name: GetPathOwnFigures :one
-- One registered path's own figures, null where none are stored.
SELECT
  own_file_count,
  own_size_bytes,
  own_unsized_files,
  own_last_modified_at,
  own_newest_files,
  own_coverage
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: ListPathOwnClasses :many
-- One registered path's class rows.
SELECT
  storage_class,
  object_count,
  size_bytes,
  unsized_objects,
  billable_bytes,
  objects_at_minimum,
  minimum_bytes
FROM path_own_classes
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: DeletePathOwnClasses :exec
DELETE FROM path_own_classes
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: ClearOwnFiguresAround :exec
-- The own figures of every registered path at, under or above
-- replaced_path, by the rule of the storage's kind.
UPDATE paths
SET
  own_file_count = NULL,
  own_size_bytes = NULL,
  own_unsized_files = NULL,
  own_last_modified_at = NULL,
  own_newest_files = NULL,
  own_coverage = NULL
WHERE storage_pk = sqlc.arg(storage_pk)
  AND own_coverage IS NOT NULL
  AND (
    path = sqlc.arg(replaced_path)
    OR path = ''
    OR sqlc.arg(replaced_path) = ''
    OR sqlc.arg(resource_kind) = 'filesystem'
      AND (
        path >= sqlc.arg(replaced_path) || '/'
          AND path < sqlc.arg(replaced_path) || '0'
        OR sqlc.arg(replaced_path) >= path || '/'
          AND sqlc.arg(replaced_path) < path || '0'
      )
    OR sqlc.arg(resource_kind) = 'bucket'
      AND (
        substr(sqlc.arg(replaced_path), -1) = '/'
          AND substr(path, 1, length(sqlc.arg(replaced_path))) = sqlc.arg(replaced_path)
        OR substr(path, -1) = '/'
          AND substr(sqlc.arg(replaced_path), 1, length(path)) = path
      )
  );

-- name: DeleteOwnClassesAround :exec
DELETE FROM path_own_classes
WHERE storage_pk = sqlc.arg(storage_pk)
  AND (
    path = sqlc.arg(replaced_path)
    OR path = ''
    OR sqlc.arg(replaced_path) = ''
    OR sqlc.arg(resource_kind) = 'filesystem'
      AND (
        path >= sqlc.arg(replaced_path) || '/'
          AND path < sqlc.arg(replaced_path) || '0'
        OR sqlc.arg(replaced_path) >= path || '/'
          AND sqlc.arg(replaced_path) < path || '0'
      )
    OR sqlc.arg(resource_kind) = 'bucket'
      AND (
        substr(sqlc.arg(replaced_path), -1) = '/'
          AND substr(path, 1, length(sqlc.arg(replaced_path))) = sqlc.arg(replaced_path)
        OR substr(path, -1) = '/'
          AND substr(sqlc.arg(replaced_path), 1, length(path)) = path
      )
  );

-- name: DeleteProfilesAround :exec
DELETE FROM path_profiles
WHERE storage_pk = sqlc.arg(storage_pk)
  AND (
    path = sqlc.arg(replaced_path)
    OR path = ''
    OR sqlc.arg(replaced_path) = ''
    OR sqlc.arg(resource_kind) = 'filesystem'
      AND (
        path >= sqlc.arg(replaced_path) || '/'
          AND path < sqlc.arg(replaced_path) || '0'
        OR sqlc.arg(replaced_path) >= path || '/'
          AND sqlc.arg(replaced_path) < path || '0'
      )
    OR sqlc.arg(resource_kind) = 'bucket'
      AND (
        substr(sqlc.arg(replaced_path), -1) = '/'
          AND substr(path, 1, length(sqlc.arg(replaced_path))) = sqlc.arg(replaced_path)
        OR substr(path, -1) = '/'
          AND substr(sqlc.arg(replaced_path), 1, length(path)) = path
      )
  );

-- name: CarryProfilesToVersion :exec
-- The profiles of the inventory at expected_manifest_sha256 that a new
-- version left, which hold none of the keys it replaced, now name it.
UPDATE path_profiles
SET
  manifest_sha256 = sqlc.arg(manifest_sha256)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND inventory_id = sqlc.arg(inventory_id)
  AND manifest_sha256 = sqlc.arg(expected_manifest_sha256);

-- name: SetPathOwnFigures :execrows
UPDATE paths
SET
  own_file_count = sqlc.arg(own_file_count),
  own_size_bytes = sqlc.arg(own_size_bytes),
  own_unsized_files = sqlc.arg(own_unsized_files),
  own_last_modified_at = sqlc.narg(own_last_modified_at),
  own_newest_files = sqlc.arg(own_newest_files),
  own_coverage = sqlc.arg(own_coverage)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: InsertPathOwnClass :exec
INSERT INTO path_own_classes (
  storage_pk,
  path,
  storage_class,
  object_count,
  size_bytes,
  unsized_objects,
  billable_bytes,
  objects_at_minimum,
  minimum_bytes
) VALUES (
  ?,
  ?,
  ?,
  ?,
  ?,
  ?,
  ?,
  ?,
  ?
);

-- name: InsertPathProfile :exec
INSERT INTO path_profiles (
  storage_pk,
  path,
  inventory_id,
  manifest_sha256,
  coverage,
  profile_version,
  producer,
  profile,
  layouts
) VALUES (
  ?,
  ?,
  ?,
  ?,
  ?,
  ?,
  ?,
  ?,
  ?
);

-- name: GetPathLayouts :one
-- The stored layouts beside the profile of a path counted from an
-- inventory at a manifest, null where the build stored none.
SELECT layouts
FROM path_profiles
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path)
  AND inventory_id = sqlc.arg(inventory_id)
  AND manifest_sha256 = sqlc.arg(manifest_sha256);

-- name: ListLayoutRules :many
-- Every stored rule set of a storage's paths.
SELECT
  path,
  rules_format,
  rules
FROM path_layout_rules
WHERE storage_pk = sqlc.arg(storage_pk);

-- name: DeleteStorageLayoutRules :exec
DELETE FROM path_layout_rules
WHERE storage_pk = sqlc.arg(storage_pk);

-- name: DeletePathLayoutRules :exec
DELETE FROM path_layout_rules
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: InsertLayoutRules :exec
INSERT INTO path_layout_rules (
  storage_pk,
  path,
  rules_format,
  rules,
  inventory_id,
  manifest_sha256
) VALUES (
  ?,
  ?,
  ?,
  ?,
  ?,
  ?
);

-- name: SetHandleFigures :execrows
UPDATE inventory_handles
SET
  figures_manifest_sha256 = sqlc.arg(figures_manifest_sha256),
  figures_registration_generation = sqlc.arg(figures_registration_generation)
WHERE storage_pk = sqlc.arg(storage_pk);

-- name: FillInventoryTotals :exec
-- The totals of an inventory that has no sum of lengths, from a count of
-- every object of its listing at the manifest it holds: an import that
-- counted the objects without summing them, or counted neither. A count
-- of objects it holds already is kept where it is another.
UPDATE inventories
SET
  object_count = sqlc.arg(object_count),
  total_bytes = sqlc.arg(total_bytes),
  unsized_files = sqlc.arg(unsized_files)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND id = sqlc.arg(id)
  AND manifest_sha256 = sqlc.arg(manifest_sha256)
  AND (
    object_count IS NULL
    OR object_count = sqlc.arg(object_count)
  )
  AND total_bytes IS NULL;

-- name: ListPathProfilesAt :many
-- The profiles of paths counted from an inventory at a manifest.
SELECT
  path,
  profile_version,
  producer,
  profile
FROM path_profiles
WHERE storage_pk = sqlc.arg(storage_pk)
  AND inventory_id = sqlc.arg(inventory_id)
  AND manifest_sha256 = sqlc.arg(manifest_sha256)
  AND path IN (sqlc.slice(paths));

-- name: ListOwnFiguresUnder :many
-- The own figures of every registered path whose bytes begin with prefix,
-- null where none are stored.
SELECT
  path,
  own_file_count,
  own_size_bytes,
  own_unsized_files,
  own_last_modified_at,
  own_newest_files,
  own_coverage
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND substr(path, 1, length(sqlc.arg(prefix))) = sqlc.arg(prefix);

-- name: SumOwnFilesUnder :one
-- The objects that the own figures of the registered paths whose bytes
-- begin with prefix count.
SELECT
  CAST(coalesce(sum(own_file_count), 0) AS INTEGER) AS files
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND own_coverage IS NOT NULL
  AND substr(path, 1, length(sqlc.arg(prefix))) = sqlc.arg(prefix);

-- name: ListOwnClassesUnder :many
-- The class rows of every registered path whose bytes begin with prefix.
SELECT
  path,
  storage_class,
  object_count,
  size_bytes,
  unsized_objects,
  billable_bytes,
  objects_at_minimum,
  minimum_bytes
FROM path_own_classes
WHERE storage_pk = sqlc.arg(storage_pk)
  AND substr(path, 1, length(sqlc.arg(prefix))) = sqlc.arg(prefix);
-- name: ListAutomaticPaths :many
-- The automatic registrations, those a build registered
-- (paths.registration_method other than 'manual'), with how, in path
-- order.
SELECT
  path,
  registration_method
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND registration_method <> 'manual'
ORDER BY path;

-- name: InsertAutomaticPath :execrows
-- Registers a folder automatically, by registration_method, unless it is
-- registered.
INSERT INTO paths (
  storage_pk,
  path,
  registered_at,
  updated_at,
  registration_method
) VALUES (
  sqlc.arg(storage_pk),
  sqlc.arg(path),
  sqlc.arg(registered_at),
  sqlc.arg(registered_at),
  sqlc.arg(registration_method)
)
ON CONFLICT(storage_pk, path) DO NOTHING;

-- name: SetAutomaticMethod :execrows
-- Moves an automatic registration to another automatic method, unless it
-- is no longer registered by the method the build planned against.
UPDATE paths
SET
  registration_method = sqlc.arg(registration_method)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path)
  AND registration_method = sqlc.arg(planned);

-- name: GetRegistrationMethod :one
-- How a registered path came to be registered.
SELECT registration_method
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: DeleteAutomaticPath :execrows
-- Unregisters an automatic registration, unless it is no longer
-- registered by the method the build planned against.
DELETE FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path)
  AND registration_method = sqlc.arg(planned)
  AND registration_method <> 'manual';
