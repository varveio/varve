-- name: ListStorages :many
SELECT
  storage_pk,
  kind,
  CAST(resource_kind AS TEXT) AS resource_kind,
  storage_id
FROM storages;

-- name: ListFilesystemURIs :many
-- Where each Filesystem of the record's own machine is.
SELECT CAST(filesystem_uri AS TEXT) AS filesystem_uri
FROM storages
WHERE kind = 'machine_filesystem'
  AND machine_pk = (SELECT machine_pk FROM record_machine)
ORDER BY filesystem_uri;

-- name: GetFilesystemAtPlace :one
-- The Filesystem at a place of the machine with the key given, or without
-- one of the record's own machine.
SELECT
  sqlc.embed(storages),
  in_use.inventory_id,
  machines.machine_id,
  machines.slug AS machine_slug,
  CAST(COALESCE(storages.machine_pk = (SELECT machine_pk FROM record_machine), 0) AS INTEGER) AS on_record_machine
FROM storages
LEFT JOIN machines ON machines.machine_pk = storages.machine_pk
LEFT JOIN inventory_selections AS h ON h.storage_pk = storages.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE storages.kind = 'machine_filesystem'
  AND storages.machine_pk = COALESCE(sqlc.narg(machine_pk), (SELECT record_machine.machine_pk FROM record_machine))
  AND storages.filesystem_uri = CAST(sqlc.arg(filesystem_uri) AS TEXT);

-- name: GetFilesystemBySlug :one
SELECT
  sqlc.embed(storages),
  in_use.inventory_id,
  machines.machine_id,
  machines.slug AS machine_slug,
  CAST(COALESCE(storages.machine_pk = (SELECT machine_pk FROM record_machine), 0) AS INTEGER) AS on_record_machine
FROM storages
LEFT JOIN machines ON machines.machine_pk = storages.machine_pk
LEFT JOIN inventory_selections AS h ON h.storage_pk = storages.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE storages.kind <> 'bucket'
  AND storages.slug = CAST(sqlc.arg(slug) AS TEXT);

-- name: GetFilesystemByID :one
SELECT
  sqlc.embed(storages),
  in_use.inventory_id,
  machines.machine_id,
  machines.slug AS machine_slug,
  CAST(COALESCE(storages.machine_pk = (SELECT machine_pk FROM record_machine), 0) AS INTEGER) AS on_record_machine
FROM storages
LEFT JOIN machines ON machines.machine_pk = storages.machine_pk
LEFT JOIN inventory_selections AS h ON h.storage_pk = storages.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE storages.kind <> 'bucket'
  AND storages.storage_id = sqlc.arg(storage_id);

-- name: GetRemoteFilesystemAtPlace :one
SELECT
  sqlc.embed(storages),
  in_use.inventory_id,
  machines.machine_id,
  machines.slug AS machine_slug,
  CAST(COALESCE(storages.machine_pk = (SELECT machine_pk FROM record_machine), 0) AS INTEGER) AS on_record_machine
FROM storages
LEFT JOIN machines ON machines.machine_pk = storages.machine_pk
LEFT JOIN inventory_selections AS h ON h.storage_pk = storages.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE storages.kind = 'remote_filesystem'
  AND storages.filesystem_uri = CAST(sqlc.arg(filesystem_uri) AS TEXT);

-- name: ListFilesystems :many
SELECT
  sqlc.embed(storages),
  in_use.inventory_id,
  machines.machine_id,
  machines.slug AS machine_slug,
  CAST(COALESCE(storages.machine_pk = (SELECT machine_pk FROM record_machine), 0) AS INTEGER) AS on_record_machine
FROM storages
LEFT JOIN machines ON machines.machine_pk = storages.machine_pk
LEFT JOIN inventory_selections AS h ON h.storage_pk = storages.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE storages.kind <> 'bucket'
ORDER BY
  storages.slug,
  storages.storage_id;

-- name: GetStorageOrMachineBySlug :one
SELECT
  CAST(resource_kind AS TEXT) AS resource_kind,
  storage_id
FROM storages
WHERE storages.slug = CAST(sqlc.arg(slug) AS TEXT)
UNION ALL
SELECT
  'machine' AS resource_kind,
  machine_id AS storage_id
FROM machines
WHERE machines.slug = CAST(sqlc.arg(slug) AS TEXT);

-- name: InsertStorage :execresult
-- A new storage. Which columns a kind has, the storages table says.
INSERT INTO storages (
  storage_id,
  slug,
  kind,
  created_at,
  updated_at,
  live_listing,
  inventory_retention,
  attributes,
  filesystem_uri,
  machine_pk,
  display_mount_uri,
  marker_required,
  boot_volume_group,
  registered_volume_id_kind,
  registered_volume_id_value,
  protocol,
  options,
  reader,
  bucket_namespace,
  bucket_name,
  anonymous,
  cloud_account_pk,
  pricing_settings
) VALUES (
  sqlc.arg(storage_id),
  sqlc.arg(slug),
  sqlc.arg(kind),
  sqlc.arg(created_at),
  sqlc.arg(updated_at),
  sqlc.arg(live_listing),
  sqlc.arg(inventory_retention),
  sqlc.arg(attributes),
  sqlc.arg(filesystem_uri),
  sqlc.arg(machine_pk),
  sqlc.arg(display_mount_uri),
  sqlc.arg(marker_required),
  sqlc.arg(boot_volume_group),
  sqlc.arg(registered_volume_id_kind),
  sqlc.arg(registered_volume_id_value),
  sqlc.arg(protocol),
  sqlc.arg(options),
  sqlc.arg(reader),
  sqlc.arg(bucket_namespace),
  sqlc.arg(bucket_name),
  sqlc.arg(anonymous),
  sqlc.arg(cloud_account_pk),
  sqlc.arg(pricing_settings)
);

-- name: SetRemoteFilesystemOptions :execrows
UPDATE storages
SET
  options = sqlc.arg(options),
  reader = sqlc.arg(reader),
  updated_at = sqlc.arg(updated_at)
WHERE kind = 'remote_filesystem'
  AND storage_id = sqlc.arg(storage_id);

-- name: SetBucketSettings :execrows
UPDATE storages
SET
  cloud_account_pk = sqlc.arg(cloud_account_pk),
  options = sqlc.arg(options),
  pricing_settings = sqlc.arg(pricing_settings),
  anonymous = sqlc.arg(anonymous),
  reader = sqlc.arg(reader),
  updated_at = sqlc.arg(updated_at)
WHERE kind = 'bucket'
  AND storage_id = sqlc.arg(storage_id);

-- name: GetBucketByIdentity :one
SELECT
  sqlc.embed(storages),
  in_use.inventory_id,
  in_use.hierarchical_namespace,
  accounts.cloud_account_id,
  accounts.account_settings
FROM storages
LEFT JOIN cloud_accounts AS accounts ON accounts.cloud_account_pk = storages.cloud_account_pk
LEFT JOIN inventory_selections AS h ON h.storage_pk = storages.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE storages.kind = 'bucket'
  AND storages.protocol = CAST(sqlc.arg(protocol) AS TEXT)
  AND storages.bucket_namespace = CAST(sqlc.arg(bucket_namespace) AS TEXT)
  AND storages.bucket_name = CAST(sqlc.arg(bucket_name) AS TEXT);

-- name: GetBucketBySlug :one
SELECT
  sqlc.embed(storages),
  in_use.inventory_id,
  in_use.hierarchical_namespace,
  accounts.cloud_account_id,
  accounts.account_settings
FROM storages
LEFT JOIN cloud_accounts AS accounts ON accounts.cloud_account_pk = storages.cloud_account_pk
LEFT JOIN inventory_selections AS h ON h.storage_pk = storages.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE storages.kind = 'bucket'
  AND storages.slug = CAST(sqlc.arg(slug) AS TEXT);

-- name: GetBucketByID :one
SELECT
  sqlc.embed(storages),
  in_use.inventory_id,
  in_use.hierarchical_namespace,
  accounts.cloud_account_id,
  accounts.account_settings
FROM storages
LEFT JOIN cloud_accounts AS accounts ON accounts.cloud_account_pk = storages.cloud_account_pk
LEFT JOIN inventory_selections AS h ON h.storage_pk = storages.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE storages.kind = 'bucket'
  AND storages.storage_id = sqlc.arg(storage_id);

-- name: ListSiblingBucketIDs :many
-- The other Buckets of a protocol in one namespace.
SELECT storage_id
FROM storages
WHERE kind = 'bucket'
  AND protocol = CAST(sqlc.arg(protocol) AS TEXT)
  AND bucket_namespace = CAST(sqlc.arg(bucket_namespace) AS TEXT)
  AND storage_id <> sqlc.arg(storage_id)
ORDER BY bucket_name;

-- name: ListBuckets :many
SELECT
  sqlc.embed(storages),
  in_use.inventory_id,
  in_use.hierarchical_namespace,
  accounts.cloud_account_id,
  accounts.account_settings
FROM storages
LEFT JOIN cloud_accounts AS accounts ON accounts.cloud_account_pk = storages.cloud_account_pk
LEFT JOIN inventory_selections AS h ON h.storage_pk = storages.storage_pk
LEFT JOIN inventories AS in_use ON in_use.inventory_pk = h.inventory_pk
WHERE storages.kind = 'bucket'
ORDER BY storages.slug;

-- name: SetStorageLiveListing :exec
UPDATE storages
SET
  live_listing = sqlc.arg(live_listing),
  updated_at = sqlc.arg(updated_at)
WHERE resource_kind = sqlc.arg(resource_kind)
  AND storage_id = sqlc.arg(storage_id)
  AND live_listing <> sqlc.arg(live_listing);

-- name: SetStorageInventoryRetention :exec
UPDATE storages
SET
  inventory_retention = sqlc.arg(inventory_retention),
  updated_at = sqlc.arg(updated_at)
WHERE resource_kind = sqlc.arg(resource_kind)
  AND storage_id = sqlc.arg(storage_id)
  AND inventory_retention <> sqlc.arg(inventory_retention);

-- name: SetStorageAttributes :exec
UPDATE storages
SET
  attributes = sqlc.arg(attributes),
  updated_at = sqlc.arg(updated_at)
WHERE resource_kind = sqlc.arg(resource_kind)
  AND storage_id = sqlc.arg(storage_id)
  AND attributes <> sqlc.arg(attributes);

-- name: GetStoragePK :one
SELECT storage_pk
FROM storages
WHERE resource_kind = ?
  AND storage_id = ?;

-- name: SetFilesystemPlace :execrows
UPDATE storages
SET
  filesystem_uri = CAST(sqlc.arg(filesystem_uri) AS TEXT),
  display_mount_uri = sqlc.arg(display_mount_uri),
  marker_required = sqlc.arg(marker_required),
  boot_volume_group = sqlc.arg(boot_volume_group),
  registered_volume_id_kind = sqlc.arg(registered_volume_id_kind),
  registered_volume_id_value = sqlc.arg(registered_volume_id_value),
  updated_at = sqlc.arg(updated_at)
WHERE kind = 'machine_filesystem'
  AND storage_id = sqlc.arg(storage_id)
  AND filesystem_uri = CAST(sqlc.arg(previous_uri) AS TEXT);

-- name: RecordRepeatedFilesystemAdd :execresult
UPDATE storages
SET
  boot_volume_group = sqlc.arg(boot_volume_group),
  marker_required = MAX(marker_required, CAST(sqlc.arg(marker_required) AS INTEGER)),
  registered_volume_id_kind = sqlc.arg(registered_volume_id_kind),
  registered_volume_id_value = sqlc.arg(registered_volume_id_value),
  updated_at = sqlc.arg(updated_at)
WHERE kind = 'machine_filesystem'
  AND storage_id = sqlc.arg(storage_id)
  AND filesystem_uri = CAST(sqlc.arg(filesystem_uri) AS TEXT)
  AND (
    boot_volume_group IS NOT sqlc.arg(boot_volume_group)
    OR marker_required < CAST(sqlc.arg(marker_required) AS INTEGER)
    OR registered_volume_id_kind IS NOT sqlc.arg(registered_volume_id_kind)
    OR registered_volume_id_value IS NOT sqlc.arg(registered_volume_id_value)
  );

-- name: ListFilesystemPlaces :many
-- The Filesystems of the machine with the key given, or without one of the
-- record's own machine.
SELECT
  storages.storage_id,
  CAST(storages.filesystem_uri AS TEXT) AS filesystem_uri,
  storages.boot_volume_group
FROM storages
WHERE storages.kind = 'machine_filesystem'
  AND storages.machine_pk = COALESCE(sqlc.narg(machine_pk), (SELECT record_machine.machine_pk FROM record_machine))
ORDER BY storages.storage_id;

-- name: ListStorageRoots :many
SELECT
  CAST(resources.resource_kind AS TEXT) AS resource_kind,
  resources.storage_id,
  roots.description,
  roots.updated_at
FROM storages AS resources
JOIN paths AS roots
  ON roots.storage_pk = resources.storage_pk
  AND roots.path = '';

-- name: ListStorageRootTags :many
SELECT
  CAST(resources.resource_kind AS TEXT) AS resource_kind,
  resources.storage_id,
  tags.key,
  tags.value
FROM storages AS resources
JOIN paths AS roots
  ON roots.storage_pk = resources.storage_pk
  AND roots.path = ''
JOIN path_tags AS tags
  ON tags.path_pk = roots.path_pk;

-- name: GetStorageRoot :one
SELECT
  roots.description,
  roots.updated_at
FROM storages AS resources
JOIN paths AS roots
  ON roots.storage_pk = resources.storage_pk
  AND roots.path = ''
WHERE resources.resource_kind = sqlc.arg(resource_kind)
  AND resources.storage_id = sqlc.arg(storage_id);

-- name: ListStorageRootTagsOf :many
SELECT
  tags.key,
  tags.value
FROM storages AS resources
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
UPDATE storages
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

-- name: DeleteStorage :execrows
-- The storage's paths, with their tags and attributes, its inventories and
-- its inventory handle go with it by their foreign keys.
DELETE FROM storages
WHERE storage_pk = sqlc.arg(storage_pk);
