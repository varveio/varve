-- name: GetFiguresStamp :one
-- What stored totals of a storage are counted for and checked against:
-- its registration generation, its inventory in use with that inventory's
-- current manifest on its row and on its handle, the manifest and
-- generation its figures were counted for, and the manifest its profiles
-- are at.
SELECT
  s.registration_generation,
  i.inventory_id,
  i.manifest_sha256 AS inventory_manifest_sha256,
  i.coverage,
  i.scope_prefix,
  i.file_count,
  h.manifest_sha256 AS handle_manifest_sha256,
  h.figures_manifest_sha256,
  h.figures_registration_generation,
  h.profiles_manifest_sha256
FROM storages AS s
LEFT JOIN inventory_selections AS h
  ON h.storage_pk = s.storage_pk
LEFT JOIN inventories AS i
  ON i.inventory_pk = h.inventory_pk
WHERE s.storage_pk = sqlc.arg(storage_pk);

-- name: ClearStorageOwnFigures :exec
UPDATE paths
SET
  own_file_count = NULL,
  own_size_bytes = NULL,
  own_unsized_files = NULL,
  own_last_modified_at = NULL,
  own_newest_files = NULL
WHERE storage_pk = sqlc.arg(storage_pk)
  AND own_file_count IS NOT NULL;

-- name: DeleteStorageClassTotals :exec
DELETE FROM path_storage_class_totals
WHERE path_pk IN (
  SELECT path_pk
  FROM paths
  WHERE storage_pk = sqlc.arg(storage_pk)
);

-- name: DeleteStorageProfiles :exec
DELETE FROM path_profiles
WHERE path_pk IN (
  SELECT path_pk
  FROM paths
  WHERE storage_pk = sqlc.arg(storage_pk)
);

-- name: ClearSelectionFigures :exec
UPDATE inventory_selections
SET
  figures_manifest_sha256 = NULL,
  figures_registration_generation = NULL
WHERE storage_pk = sqlc.arg(storage_pk);

-- name: GetNearestCountedPath :one
-- The longest of paths that is registered and has own totals.
SELECT path
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND own_file_count IS NOT NULL
  AND path IN (sqlc.slice(paths))
ORDER BY length(path) DESC
LIMIT 1;

-- name: GetPathOwnFigures :one
-- One registered path's own totals, null where none are stored.
SELECT
  own_file_count,
  own_size_bytes,
  own_unsized_files,
  own_last_modified_at,
  own_newest_files
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: ListPathStorageClassTotals :many
-- One registered path's class rows.
SELECT
  c.storage_class,
  c.file_count,
  c.size_bytes,
  c.unsized_files,
  c.billable_bytes,
  c.files_at_minimum,
  c.class_minimum_bytes
FROM paths AS p
JOIN path_storage_class_totals AS c
  ON c.path_pk = p.path_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND p.path = sqlc.arg(path);

-- name: DeletePathStorageClassTotals :exec
DELETE FROM path_storage_class_totals
WHERE path_pk = (
  SELECT path_pk
  FROM paths
  WHERE storage_pk = sqlc.arg(storage_pk)
    AND path = sqlc.arg(path)
);

-- name: ClearOwnFiguresAround :exec
-- The own totals of every registered path at, under or above
-- replaced_path, by a Bucket's rule: only a Bucket has stored totals
-- (PublishFigures), so this and the two statements below leave a
-- Filesystem's paths as they are.
UPDATE paths
SET
  own_file_count = NULL,
  own_size_bytes = NULL,
  own_unsized_files = NULL,
  own_last_modified_at = NULL,
  own_newest_files = NULL
WHERE storage_pk = sqlc.arg(storage_pk)
  AND own_file_count IS NOT NULL
  AND (
    path = sqlc.arg(replaced_path)
    OR path = ''
    OR sqlc.arg(replaced_path) = ''
    OR substr(sqlc.arg(replaced_path), -1) = '/'
      AND substr(path, 1, length(sqlc.arg(replaced_path))) = sqlc.arg(replaced_path)
    OR substr(path, -1) = '/'
      AND substr(sqlc.arg(replaced_path), 1, length(path)) = path
  );

-- name: DeleteStorageClassTotalsAround :exec
DELETE FROM path_storage_class_totals
WHERE path_pk IN (
  SELECT path_pk
  FROM paths
  WHERE storage_pk = sqlc.arg(storage_pk)
    AND (
      path = sqlc.arg(replaced_path)
      OR path = ''
      OR sqlc.arg(replaced_path) = ''
      OR substr(sqlc.arg(replaced_path), -1) = '/'
        AND substr(path, 1, length(sqlc.arg(replaced_path))) = sqlc.arg(replaced_path)
      OR substr(path, -1) = '/'
        AND substr(sqlc.arg(replaced_path), 1, length(path)) = path
    )
);

-- name: DeleteProfilesAround :exec
DELETE FROM path_profiles
WHERE path_pk IN (
  SELECT path_pk
  FROM paths
  WHERE storage_pk = sqlc.arg(storage_pk)
    AND (
      path = sqlc.arg(replaced_path)
      OR path = ''
      OR sqlc.arg(replaced_path) = ''
      OR substr(sqlc.arg(replaced_path), -1) = '/'
        AND substr(path, 1, length(sqlc.arg(replaced_path))) = sqlc.arg(replaced_path)
      OR substr(path, -1) = '/'
        AND substr(sqlc.arg(replaced_path), 1, length(path)) = path
    )
);

-- name: CarryProfilesToVersion :execrows
-- The stored profiles at expected_manifest_sha256 that a new version
-- left, which hold none of the keys it replaced, are now at its manifest:
-- one row, however many profiles.
UPDATE inventory_selections
SET
  profiles_manifest_sha256 = sqlc.arg(manifest_sha256)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND profiles_manifest_sha256 = sqlc.arg(expected_manifest_sha256);

-- name: SetSelectionProfiles :exec
-- The manifest whose keys every stored profile of the storage holds, set
-- by a writer that replaces them all, null where it deletes them all.
UPDATE inventory_selections
SET
  profiles_manifest_sha256 = sqlc.arg(profiles_manifest_sha256)
WHERE storage_pk = sqlc.arg(storage_pk);

-- name: SetPathOwnFigures :execrows
UPDATE paths
SET
  own_file_count = sqlc.arg(own_file_count),
  own_size_bytes = sqlc.arg(own_size_bytes),
  own_unsized_files = sqlc.arg(own_unsized_files),
  own_last_modified_at = sqlc.narg(own_last_modified_at),
  own_newest_files = sqlc.arg(own_newest_files)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: InsertPathStorageClassTotal :exec
INSERT INTO path_storage_class_totals (
  path_pk,
  storage_class,
  file_count,
  size_bytes,
  unsized_files,
  billable_bytes,
  files_at_minimum,
  class_minimum_bytes
) VALUES (
  (SELECT path_pk FROM paths WHERE storage_pk = sqlc.arg(storage_pk) AND path = sqlc.arg(path)),
  sqlc.arg(storage_class),
  sqlc.arg(file_count),
  sqlc.arg(size_bytes),
  sqlc.arg(unsized_files),
  sqlc.arg(billable_bytes),
  sqlc.arg(files_at_minimum),
  sqlc.arg(class_minimum_bytes)
);

-- name: InsertPathProfile :execrows
-- One row, or none where the path is not registered.
INSERT INTO path_profiles (
  path_pk,
  profile_version,
  producer,
  profile,
  patterns
)
SELECT
  path_pk,
  CAST(sqlc.arg(profile_version) AS INTEGER),
  CAST(sqlc.arg(producer) AS TEXT),
  CAST(sqlc.arg(profile) AS BLOB),
  sqlc.narg(patterns)
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: GetPathPatterns :one
-- The stored patterns beside the profile of a path, where the storage's
-- profiles hold the keys of its inventory in use at a manifest, null where
-- the build stored none.
SELECT pr.patterns
FROM paths AS p
JOIN path_profiles AS pr
  ON pr.path_pk = p.path_pk
JOIN inventory_selections AS h
  ON h.storage_pk = p.storage_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND p.path = sqlc.arg(path)
  AND h.profiles_manifest_sha256 = sqlc.arg(manifest_sha256);

-- name: ListPatternRules :many
-- Every stored rule set of a storage's paths.
SELECT
  p.path,
  r.rules_format,
  r.rules
FROM paths AS p
JOIN path_pattern_rules AS r
  ON r.path_pk = p.path_pk
WHERE p.storage_pk = sqlc.arg(storage_pk);

-- name: DeleteStoragePatternRules :exec
DELETE FROM path_pattern_rules
WHERE path_pk IN (
  SELECT path_pk
  FROM paths
  WHERE storage_pk = sqlc.arg(storage_pk)
);

-- name: DeletePathPatternRules :exec
DELETE FROM path_pattern_rules
WHERE path_pk = (
  SELECT path_pk
  FROM paths
  WHERE storage_pk = sqlc.arg(storage_pk)
    AND path = sqlc.arg(path)
);

-- name: InsertPatternRules :execrows
-- One row, or none where the path is not registered.
INSERT INTO path_pattern_rules (
  path_pk,
  rules_format,
  rules
)
SELECT
  path_pk,
  CAST(sqlc.arg(rules_format) AS INTEGER),
  CAST(sqlc.arg(rules) AS BLOB)
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = sqlc.arg(path);

-- name: SetSelectionFigures :execrows
UPDATE inventory_selections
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
  file_count = sqlc.arg(file_count),
  size_bytes = sqlc.arg(size_bytes),
  unsized_files = sqlc.arg(unsized_files)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND inventory_id = sqlc.arg(inventory_id)
  AND manifest_sha256 = sqlc.arg(manifest_sha256)
  AND (
    file_count IS NULL
    OR file_count = sqlc.arg(file_count)
  )
  AND size_bytes IS NULL;

-- name: ListPathProfilesAt :many
-- The profiles of paths, where the storage's profiles hold the keys of its
-- inventory in use at a manifest.
SELECT
  p.path,
  pr.profile_version,
  pr.producer,
  pr.profile
FROM paths AS p
JOIN path_profiles AS pr
  ON pr.path_pk = p.path_pk
JOIN inventory_selections AS h
  ON h.storage_pk = p.storage_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND h.profiles_manifest_sha256 = sqlc.arg(manifest_sha256)
  AND p.path IN (sqlc.slice(paths));

-- name: ListOwnFiguresUnder :many
-- The own totals of every registered path from lower_path up to before
-- upper_path, null where none are stored.
SELECT
  path,
  own_file_count,
  own_size_bytes,
  own_unsized_files,
  own_last_modified_at,
  own_newest_files
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path >= sqlc.arg(lower_path)
  AND path < sqlc.arg(upper_path);

-- name: SumOwnFilesUnder :one
-- The objects that the own totals of the registered paths from
-- lower_path up to before upper_path count.
SELECT
  CAST(coalesce(sum(own_file_count), 0) AS INTEGER) AS files
FROM paths
WHERE storage_pk = sqlc.arg(storage_pk)
  AND own_file_count IS NOT NULL
  AND path >= sqlc.arg(lower_path)
  AND path < sqlc.arg(upper_path);

-- name: ListStorageClassTotalsUnder :many
-- The class rows of every registered path from lower_path up to before
-- upper_path.
SELECT
  p.path,
  c.storage_class,
  c.file_count,
  c.size_bytes,
  c.unsized_files,
  c.billable_bytes,
  c.files_at_minimum,
  c.class_minimum_bytes
FROM paths AS p
JOIN path_storage_class_totals AS c
  ON c.path_pk = p.path_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND p.path >= sqlc.arg(lower_path)
  AND p.path < sqlc.arg(upper_path);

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
