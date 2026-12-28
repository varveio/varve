-- name: ListStorageResources :many
SELECT
  storage_pk,
  resource_kind,
  storage_id
FROM storage_resources;

-- name: ListFilesystemLocators :many
SELECT CAST(current_locator AS TEXT) AS current_locator
FROM storage_resources
WHERE resource_kind = 'filesystem'
  AND machine_pk = (SELECT machine_pk FROM record_machine)
ORDER BY current_locator;

-- name: GetFilesystemByLocator :one
SELECT
  fs.storage_id,
  in_use.inventory_id,
  fs.slug,
  fs.declared_locator,
  fs.current_locator,
  machines.machine_id,
  machines.name AS machine_name,
  CAST(COALESCE(fs.machine_pk = (SELECT machine_pk FROM record_machine), 0) AS INTEGER) AS on_record_machine,
  rfb.protocol AS remote_protocol,
  rfb.uri AS remote_uri,
  rfb.settings AS remote_settings,
  rfb.reader AS remote_reader,
  fs.live_listing,
  fs.inventory_retention,
  fs.marker_expected,
  fs.boot_volume_group,
  fs.volume_id_kind,
  fs.volume_id_value,
  fs.attributes,
  fs.created_at,
  fs.updated_at
FROM storage_resources AS fs
LEFT JOIN machines ON machines.machine_pk = fs.machine_pk
LEFT JOIN remote_filesystem_bindings AS rfb ON rfb.storage_pk = fs.storage_pk
LEFT JOIN inventory_handles AS h ON h.storage_pk = fs.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE fs.resource_kind = 'filesystem'
  AND fs.machine_pk = (SELECT machine_pk FROM record_machine)
  AND fs.current_locator = CAST(sqlc.arg(current_locator) AS TEXT);

-- name: GetFilesystemByMachineLocator :one
SELECT
  fs.storage_id,
  in_use.inventory_id,
  fs.slug,
  fs.declared_locator,
  fs.current_locator,
  machines.machine_id,
  machines.name AS machine_name,
  CAST(COALESCE(fs.machine_pk = (SELECT machine_pk FROM record_machine), 0) AS INTEGER) AS on_record_machine,
  rfb.protocol AS remote_protocol,
  rfb.uri AS remote_uri,
  rfb.settings AS remote_settings,
  rfb.reader AS remote_reader,
  fs.live_listing,
  fs.inventory_retention,
  fs.marker_expected,
  fs.boot_volume_group,
  fs.volume_id_kind,
  fs.volume_id_value,
  fs.attributes,
  fs.created_at,
  fs.updated_at
FROM storage_resources AS fs
LEFT JOIN machines ON machines.machine_pk = fs.machine_pk
LEFT JOIN remote_filesystem_bindings AS rfb ON rfb.storage_pk = fs.storage_pk
LEFT JOIN inventory_handles AS h ON h.storage_pk = fs.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE fs.resource_kind = 'filesystem'
  AND fs.machine_pk = sqlc.arg(machine_pk)
  AND fs.current_locator = CAST(sqlc.arg(current_locator) AS TEXT);

-- name: GetFilesystemBySlug :one
SELECT
  fs.storage_id,
  in_use.inventory_id,
  fs.slug,
  fs.declared_locator,
  fs.current_locator,
  machines.machine_id,
  machines.name AS machine_name,
  CAST(COALESCE(fs.machine_pk = (SELECT machine_pk FROM record_machine), 0) AS INTEGER) AS on_record_machine,
  rfb.protocol AS remote_protocol,
  rfb.uri AS remote_uri,
  rfb.settings AS remote_settings,
  rfb.reader AS remote_reader,
  fs.live_listing,
  fs.inventory_retention,
  fs.marker_expected,
  fs.boot_volume_group,
  fs.volume_id_kind,
  fs.volume_id_value,
  fs.attributes,
  fs.created_at,
  fs.updated_at
FROM storage_resources AS fs
LEFT JOIN machines ON machines.machine_pk = fs.machine_pk
LEFT JOIN remote_filesystem_bindings AS rfb ON rfb.storage_pk = fs.storage_pk
LEFT JOIN inventory_handles AS h ON h.storage_pk = fs.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE fs.resource_kind = 'filesystem'
  AND fs.slug = ?;

-- name: GetStorageResourceBySlug :one
SELECT
  resource_kind,
  storage_id
FROM storage_resources
WHERE storage_resources.slug = sqlc.arg(slug)
UNION ALL
SELECT
  'machine' AS resource_kind,
  machine_id AS storage_id
FROM machines
WHERE name = sqlc.arg(slug);

-- name: GetFilesystemByID :one
SELECT
  fs.storage_id,
  in_use.inventory_id,
  fs.slug,
  fs.declared_locator,
  fs.current_locator,
  machines.machine_id,
  machines.name AS machine_name,
  CAST(COALESCE(fs.machine_pk = (SELECT machine_pk FROM record_machine), 0) AS INTEGER) AS on_record_machine,
  rfb.protocol AS remote_protocol,
  rfb.uri AS remote_uri,
  rfb.settings AS remote_settings,
  rfb.reader AS remote_reader,
  fs.live_listing,
  fs.inventory_retention,
  fs.marker_expected,
  fs.boot_volume_group,
  fs.volume_id_kind,
  fs.volume_id_value,
  fs.attributes,
  fs.created_at,
  fs.updated_at
FROM storage_resources AS fs
LEFT JOIN machines ON machines.machine_pk = fs.machine_pk
LEFT JOIN remote_filesystem_bindings AS rfb ON rfb.storage_pk = fs.storage_pk
LEFT JOIN inventory_handles AS h ON h.storage_pk = fs.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE fs.resource_kind = 'filesystem'
  AND fs.storage_id = ?;

-- name: GetRemoteFilesystemByIdentity :one
SELECT
  fs.storage_id,
  in_use.inventory_id,
  fs.slug,
  fs.declared_locator,
  fs.current_locator,
  machines.machine_id,
  machines.name AS machine_name,
  CAST(COALESCE(fs.machine_pk = (SELECT machine_pk FROM record_machine), 0) AS INTEGER) AS on_record_machine,
  rfb.protocol AS remote_protocol,
  rfb.uri AS remote_uri,
  rfb.settings AS remote_settings,
  rfb.reader AS remote_reader,
  fs.live_listing,
  fs.inventory_retention,
  fs.marker_expected,
  fs.boot_volume_group,
  fs.volume_id_kind,
  fs.volume_id_value,
  fs.attributes,
  fs.created_at,
  fs.updated_at
FROM storage_resources AS fs
LEFT JOIN remote_filesystem_bindings AS rfb ON rfb.storage_pk = fs.storage_pk
LEFT JOIN machines ON machines.machine_pk = fs.machine_pk
LEFT JOIN inventory_handles AS h ON h.storage_pk = fs.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE fs.resource_kind = 'filesystem'
  AND rfb.protocol = CAST(sqlc.arg(protocol) AS TEXT)
  AND rfb.uri = CAST(sqlc.arg(uri) AS TEXT);

-- name: ListFilesystems :many
SELECT
  fs.storage_id,
  in_use.inventory_id,
  fs.slug,
  fs.declared_locator,
  fs.current_locator,
  machines.machine_id,
  machines.name AS machine_name,
  CAST(COALESCE(fs.machine_pk = (SELECT machine_pk FROM record_machine), 0) AS INTEGER) AS on_record_machine,
  rfb.protocol AS remote_protocol,
  rfb.uri AS remote_uri,
  rfb.settings AS remote_settings,
  rfb.reader AS remote_reader,
  fs.live_listing,
  fs.inventory_retention,
  fs.marker_expected,
  fs.boot_volume_group,
  fs.volume_id_kind,
  fs.volume_id_value,
  fs.attributes,
  fs.created_at,
  fs.updated_at
FROM storage_resources AS fs
LEFT JOIN machines ON machines.machine_pk = fs.machine_pk
LEFT JOIN remote_filesystem_bindings AS rfb ON rfb.storage_pk = fs.storage_pk
LEFT JOIN inventory_handles AS h ON h.storage_pk = fs.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE fs.resource_kind = 'filesystem'
ORDER BY
  fs.slug,
  fs.storage_id;

-- name: InsertRemoteFilesystemResource :execresult
INSERT INTO storage_resources (
  storage_id,
  slug,
  resource_kind,
  declared_locator,
  current_locator,
  machine_pk,
  live_listing,
  inventory_retention,
  marker_expected,
  attributes,
  created_at,
  updated_at
) VALUES (
  sqlc.arg(storage_id),
  sqlc.arg(slug),
  'filesystem',
  NULL,
  NULL,
  NULL,
  sqlc.arg(live_listing),
  sqlc.arg(inventory_retention),
  0,
  sqlc.arg(attributes),
  sqlc.arg(created_at),
  sqlc.arg(updated_at)
);

-- name: InsertRemoteFilesystemBinding :exec
INSERT INTO remote_filesystem_bindings (
  storage_pk,
  protocol,
  uri,
  settings,
  reader
) VALUES (
  sqlc.arg(storage_pk),
  sqlc.arg(protocol),
  sqlc.arg(uri),
  sqlc.arg(settings),
  sqlc.arg(reader)
);

-- name: SetRemoteFilesystemBinding :execrows
UPDATE remote_filesystem_bindings
SET
  settings = sqlc.arg(settings),
  reader = sqlc.arg(reader)
WHERE storage_pk = (
  SELECT storage_pk
  FROM storage_resources
  WHERE resource_kind = 'filesystem'
    AND storage_id = sqlc.arg(storage_id)
);

-- name: TouchFilesystem :exec
UPDATE storage_resources
SET updated_at = sqlc.arg(updated_at)
WHERE resource_kind = 'filesystem'
  AND storage_id = sqlc.arg(storage_id);

-- name: InsertFilesystem :execresult
INSERT INTO storage_resources (
  storage_id,
  slug,
  resource_kind,
  declared_locator,
  current_locator,
  machine_pk,
  live_listing,
  inventory_retention,
  marker_expected,
  boot_volume_group,
  volume_id_kind,
  volume_id_value,
  attributes,
  created_at,
  updated_at
) VALUES (
  sqlc.arg(storage_id),
  sqlc.narg(slug),
  'filesystem',
  sqlc.arg(declared_locator),
  sqlc.arg(current_locator),
  sqlc.arg(machine_pk),
  sqlc.arg(live_listing),
  sqlc.arg(inventory_retention),
  sqlc.arg(marker_expected),
  sqlc.narg(boot_volume_group),
  sqlc.narg(volume_id_kind),
  sqlc.narg(volume_id_value),
  sqlc.arg(attributes),
  sqlc.arg(created_at),
  sqlc.arg(updated_at)
);

-- name: InsertBucketResource :execresult
INSERT INTO storage_resources (
  storage_id,
  slug,
  resource_kind,
  declared_locator,
  current_locator,
  live_listing,
  inventory_retention,
  attributes,
  created_at,
  updated_at
) VALUES (
  sqlc.arg(storage_id),
  sqlc.arg(slug),
  'bucket',
  NULL,
  NULL,
  sqlc.arg(live_listing),
  sqlc.arg(inventory_retention),
  sqlc.arg(attributes),
  sqlc.arg(created_at),
  sqlc.arg(updated_at)
);

-- name: InsertBucketBinding :exec
INSERT INTO bucket_bindings (
  storage_pk,
  provider,
  namespace,
  bucket_name,
  cloud_account_pk,
  settings,
  reader
) VALUES (
  sqlc.arg(storage_pk),
  sqlc.arg(provider),
  sqlc.arg(namespace),
  sqlc.arg(bucket_name),
  sqlc.narg(cloud_account_pk),
  sqlc.arg(settings),
  sqlc.arg(reader)
);

-- name: SetBucketBinding :execrows
UPDATE bucket_bindings
SET
  cloud_account_pk = sqlc.narg(cloud_account_pk),
  settings = sqlc.arg(settings),
  reader = sqlc.arg(reader)
WHERE storage_pk = (
  SELECT storage_pk
  FROM storage_resources
  WHERE resource_kind = 'bucket'
    AND storage_id = sqlc.arg(storage_id)
);

-- name: TouchBucket :exec
UPDATE storage_resources
SET updated_at = sqlc.arg(updated_at)
WHERE resource_kind = 'bucket'
  AND storage_id = sqlc.arg(storage_id);

-- name: GetBucketByIdentity :one
SELECT
  resources.storage_id,
  in_use.inventory_id,
  CAST(resources.slug AS TEXT) AS slug,
  bindings.provider,
  bindings.namespace,
  bindings.bucket_name,
  bindings.settings,
  bindings.reader,
  accounts.cloud_account_id,
  accounts.settings AS cloud_account_settings,
  resources.live_listing,
  resources.inventory_retention,
  resources.attributes,
  resources.created_at,
  resources.updated_at,
  in_use.hierarchical_namespace
FROM storage_resources AS resources
JOIN bucket_bindings AS bindings USING (storage_pk)
LEFT JOIN cloud_accounts AS accounts
  ON accounts.cloud_account_pk = bindings.cloud_account_pk
LEFT JOIN inventory_handles AS h
  ON h.storage_pk = resources.storage_pk
LEFT JOIN inventories AS in_use
  ON in_use.inventory_pk = h.inventory_pk
WHERE resources.resource_kind = 'bucket'
  AND bindings.provider = sqlc.arg(provider)
  AND bindings.namespace = sqlc.arg(namespace)
  AND bindings.bucket_name = sqlc.arg(bucket_name);

-- name: GetBucketBySlug :one
SELECT
  resources.storage_id,
  in_use.inventory_id,
  CAST(resources.slug AS TEXT) AS slug,
  bindings.provider,
  bindings.namespace,
  bindings.bucket_name,
  bindings.settings,
  bindings.reader,
  accounts.cloud_account_id,
  accounts.settings AS cloud_account_settings,
  resources.live_listing,
  resources.inventory_retention,
  resources.attributes,
  resources.created_at,
  resources.updated_at,
  in_use.hierarchical_namespace
FROM storage_resources AS resources
JOIN bucket_bindings AS bindings USING (storage_pk)
LEFT JOIN cloud_accounts AS accounts
  ON accounts.cloud_account_pk = bindings.cloud_account_pk
LEFT JOIN inventory_handles AS h
  ON h.storage_pk = resources.storage_pk
LEFT JOIN inventories AS in_use
  ON in_use.inventory_pk = h.inventory_pk
WHERE resources.resource_kind = 'bucket'
  AND resources.slug = ?;

-- name: GetBucketByID :one
SELECT
  resources.storage_id,
  in_use.inventory_id,
  CAST(resources.slug AS TEXT) AS slug,
  bindings.provider,
  bindings.namespace,
  bindings.bucket_name,
  bindings.settings,
  bindings.reader,
  accounts.cloud_account_id,
  accounts.settings AS cloud_account_settings,
  resources.live_listing,
  resources.inventory_retention,
  resources.attributes,
  resources.created_at,
  resources.updated_at,
  in_use.hierarchical_namespace
FROM storage_resources AS resources
JOIN bucket_bindings AS bindings USING (storage_pk)
LEFT JOIN cloud_accounts AS accounts
  ON accounts.cloud_account_pk = bindings.cloud_account_pk
LEFT JOIN inventory_handles AS h
  ON h.storage_pk = resources.storage_pk
LEFT JOIN inventories AS in_use
  ON in_use.inventory_pk = h.inventory_pk
WHERE resources.resource_kind = 'bucket'
  AND resources.storage_id = ?;

-- name: ListSiblingBucketIDs :many
SELECT resources.storage_id
FROM storage_resources AS resources
JOIN bucket_bindings AS bindings USING (storage_pk)
WHERE bindings.provider = ?
  AND bindings.namespace = ?
  AND resources.storage_id <> ?
ORDER BY bindings.bucket_name;

-- name: ListBuckets :many
SELECT
  resources.storage_id,
  in_use.inventory_id,
  CAST(resources.slug AS TEXT) AS slug,
  bindings.provider,
  bindings.namespace,
  bindings.bucket_name,
  bindings.settings,
  bindings.reader,
  accounts.cloud_account_id,
  accounts.settings AS cloud_account_settings,
  resources.live_listing,
  resources.inventory_retention,
  resources.attributes,
  resources.created_at,
  resources.updated_at,
  in_use.hierarchical_namespace
FROM storage_resources AS resources
JOIN bucket_bindings AS bindings USING (storage_pk)
LEFT JOIN cloud_accounts AS accounts
  ON accounts.cloud_account_pk = bindings.cloud_account_pk
LEFT JOIN inventory_handles AS h
  ON h.storage_pk = resources.storage_pk
LEFT JOIN inventories AS in_use
  ON in_use.inventory_pk = h.inventory_pk
WHERE resources.resource_kind = 'bucket'
ORDER BY resources.slug;

-- name: SetStorageLiveListing :exec
UPDATE storage_resources
SET
  live_listing = sqlc.arg(live_listing),
  updated_at = sqlc.arg(updated_at)
WHERE resource_kind = sqlc.arg(resource_kind)
  AND storage_id = sqlc.arg(storage_id)
  AND live_listing <> sqlc.arg(live_listing);

-- name: SetStorageInventoryRetention :exec
UPDATE storage_resources
SET
  inventory_retention = sqlc.arg(inventory_retention),
  updated_at = sqlc.arg(updated_at)
WHERE resource_kind = sqlc.arg(resource_kind)
  AND storage_id = sqlc.arg(storage_id)
  AND inventory_retention <> sqlc.arg(inventory_retention);

-- name: SetStorageAttributes :exec
UPDATE storage_resources
SET
  attributes = sqlc.arg(attributes),
  updated_at = sqlc.arg(updated_at)
WHERE resource_kind = sqlc.arg(resource_kind)
  AND storage_id = sqlc.arg(storage_id)
  AND attributes <> sqlc.arg(attributes);

-- name: GetStoragePK :one
SELECT storage_pk
FROM storage_resources
WHERE resource_kind = ?
  AND storage_id = ?;

-- name: SetFilesystemPlace :execrows
UPDATE storage_resources
SET
  declared_locator = sqlc.arg(declared_locator),
  current_locator = sqlc.arg(current_locator),
  marker_expected = sqlc.arg(marker_expected),
  boot_volume_group = sqlc.narg(boot_volume_group),
  updated_at = sqlc.arg(updated_at)
WHERE resource_kind = 'filesystem'
  AND storage_id = sqlc.arg(storage_id)
  AND current_locator = sqlc.arg(previous_locator);

-- name: RecordRepeatedFilesystemAdd :execresult
UPDATE storage_resources
SET
  boot_volume_group = sqlc.narg(boot_volume_group),
  marker_expected = MAX(marker_expected, sqlc.arg(marker_expected)),
  updated_at = sqlc.arg(updated_at)
WHERE resource_kind = 'filesystem'
  AND storage_id = sqlc.arg(storage_id)
  AND current_locator = sqlc.arg(current_locator)
  AND (
    boot_volume_group IS NOT sqlc.narg(boot_volume_group)
    OR marker_expected < sqlc.arg(marker_expected)
  );

-- The Filesystems of the machine with the key given, or without one of the
-- record's own machine.
-- name: ListFilesystemPlaces :many
SELECT
  fs.storage_id,
  CAST(fs.current_locator AS TEXT) AS current_locator,
  fs.boot_volume_group
FROM storage_resources AS fs
WHERE fs.resource_kind = 'filesystem'
  AND fs.machine_pk = COALESCE(sqlc.narg(machine_pk), (SELECT record_machine.machine_pk FROM record_machine))
ORDER BY fs.storage_id;

-- name: ListRecordMachineFilesystemPlaces :many
SELECT
  storage_id,
  CAST(current_locator AS TEXT) AS current_locator,
  boot_volume_group
FROM storage_resources
WHERE resource_kind = 'filesystem'
  AND machine_pk = (SELECT machine_pk FROM record_machine);

-- name: ListStorageRoots :many
SELECT
  resources.resource_kind,
  resources.storage_id,
  roots.description,
  roots.updated_at
FROM storage_resources AS resources
JOIN paths AS roots
  ON roots.storage_pk = resources.storage_pk
  AND roots.path = '';

-- name: ListStorageRootTags :many
SELECT
  resources.resource_kind,
  resources.storage_id,
  tags.key,
  tags.value
FROM storage_resources AS resources
JOIN paths AS roots
  ON roots.storage_pk = resources.storage_pk
  AND roots.path = ''
JOIN path_tags AS tags
  ON tags.path_pk = roots.path_pk;

-- name: GetStorageRoot :one
SELECT
  roots.description,
  roots.updated_at
FROM storage_resources AS resources
JOIN paths AS roots
  ON roots.storage_pk = resources.storage_pk
  AND roots.path = ''
WHERE resources.resource_kind = sqlc.arg(resource_kind)
  AND resources.storage_id = sqlc.arg(storage_id);

-- name: ListStorageRootTagsOf :many
SELECT
  tags.key,
  tags.value
FROM storage_resources AS resources
JOIN paths AS roots
  ON roots.storage_pk = resources.storage_pk
  AND roots.path = ''
JOIN path_tags AS tags
  ON tags.path_pk = roots.path_pk
WHERE resources.resource_kind = sqlc.arg(resource_kind)
  AND resources.storage_id = sqlc.arg(storage_id);

-- name: InsertStorageRootTag :exec
INSERT INTO path_tags (
  path_pk,
  key,
  value
) VALUES (
  (SELECT path_pk FROM paths WHERE storage_pk = sqlc.arg(storage_pk) AND path = ''),
  sqlc.arg(key),
  sqlc.arg(value)
);

-- name: RenameStorage :execrows
UPDATE storage_resources
SET
  slug = sqlc.arg(slug),
  updated_at = sqlc.arg(updated_at)
WHERE resource_kind = sqlc.arg(resource_kind)
  AND storage_id = sqlc.arg(storage_id);

-- name: TouchStorageSlugTagPaths :exec
UPDATE paths
SET
  updated_at = sqlc.arg(updated_at)
WHERE EXISTS (
  SELECT 1
  FROM path_tags AS owner
  WHERE owner.path_pk = paths.path_pk
    AND owner.key = 'varve.storage_id'
    AND owner.value = sqlc.arg(storage_id)
)
AND NOT EXISTS (
  SELECT 1
  FROM path_tags AS slug
  WHERE slug.path_pk = paths.path_pk
    AND slug.key = 'varve.storage_slug'
    AND slug.value = sqlc.arg(new_slug)
);

-- name: RewriteStorageSlugTags :exec
INSERT INTO path_tags (
  path_pk,
  key,
  value
)
SELECT
  owner.path_pk,
  'varve.storage_slug',
  sqlc.arg(new_slug)
FROM path_tags AS owner
WHERE owner.key = 'varve.storage_id'
  AND owner.value = sqlc.arg(storage_id)
ON CONFLICT (path_pk, key) DO UPDATE
SET
  value = excluded.value
WHERE path_tags.value <> excluded.value;

-- name: SetStorageRoot :execrows
UPDATE paths
SET
  description = sqlc.narg(description),
  updated_at = sqlc.arg(updated_at)
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path = '';

-- name: SetStorageRootTag :exec
INSERT INTO path_tags (
  path_pk,
  key,
  value
) VALUES (
  (SELECT path_pk FROM paths WHERE storage_pk = sqlc.arg(storage_pk) AND path = ''),
  sqlc.arg(key),
  sqlc.arg(value)
)
ON CONFLICT (path_pk, key) DO UPDATE
SET
  value = excluded.value;

-- name: DeleteStorageRootTag :exec
DELETE FROM path_tags
WHERE path_pk = (SELECT path_pk FROM paths WHERE storage_pk = sqlc.arg(storage_pk) AND path = '')
  AND key = sqlc.arg(key);

-- name: ListStoragePathsWritten :many
-- Every manual registration of a storage but its root, with its description,
-- whether it is the varve home's row Varve registered, and whether a tag
-- or attribute whose key begins reserved, and one whose key does not, is
-- written on it.
SELECT
  paths.path,
  paths.description,
  paths.varve_home,
  CAST(
    EXISTS (
      SELECT 1
      FROM path_tags
      WHERE path_tags.path_pk = paths.path_pk
        AND substr(path_tags.key, 1, length(sqlc.arg(reserved))) = sqlc.arg(reserved)
    )
    OR EXISTS (
      SELECT 1
      FROM path_attributes
      WHERE path_attributes.path_pk = paths.path_pk
        AND substr(path_attributes.key, 1, length(sqlc.arg(reserved))) = sqlc.arg(reserved)
    ) AS INTEGER
  ) AS reserved_keys,
  CAST(
    EXISTS (
      SELECT 1
      FROM path_tags
      WHERE path_tags.path_pk = paths.path_pk
        AND substr(path_tags.key, 1, length(sqlc.arg(reserved))) <> sqlc.arg(reserved)
    )
    OR EXISTS (
      SELECT 1
      FROM path_attributes
      WHERE path_attributes.path_pk = paths.path_pk
        AND substr(path_attributes.key, 1, length(sqlc.arg(reserved))) <> sqlc.arg(reserved)
    ) AS INTEGER
  ) AS other_keys
FROM paths
WHERE paths.storage_pk = sqlc.arg(storage_pk)
  AND paths.path <> ''
  AND paths.registration_method = 'manual'
ORDER BY paths.path;

-- name: ListStorageInventoriesToRemove :many
-- Every inventory of a storage, in the order they were recorded.
SELECT
  inventory_id,
  status,
  ownership,
  location,
  attempt
FROM inventories
WHERE storage_pk = sqlc.arg(storage_pk)
ORDER BY inventory_pk;

-- name: DeleteReservedPathsAtOrUnder :exec
-- The registrations at or under path that carry a tag or attribute whose
-- key begins reserved, which only Varve writes; a person's registration
-- there stays.
DELETE FROM paths
WHERE paths.storage_pk = sqlc.arg(storage_pk)
  AND (
    paths.path = sqlc.arg(path)
    OR (
      paths.path >= sqlc.arg(path) || '/'
      AND paths.path < sqlc.arg(path) || '0'
    )
  )
  AND (
    EXISTS (
      SELECT 1
      FROM path_tags
      WHERE path_tags.path_pk = paths.path_pk
        AND substr(path_tags.key, 1, length(sqlc.arg(reserved))) = sqlc.arg(reserved)
    )
    OR EXISTS (
      SELECT 1
      FROM path_attributes
      WHERE path_attributes.path_pk = paths.path_pk
        AND substr(path_attributes.key, 1, length(sqlc.arg(reserved))) = sqlc.arg(reserved)
    )
  );

-- name: DeleteStorageResource :execrows
-- The storage's paths, with their tags and attributes, its inventories,
-- its inventory handle and a Bucket's binding go with it by their
-- foreign keys.
DELETE FROM storage_resources
WHERE storage_pk = sqlc.arg(storage_pk);
