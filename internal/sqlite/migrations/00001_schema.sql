-- +goose Up

PRAGMA application_id = 1448236593;

CREATE TABLE machines (
  machine_pk INTEGER PRIMARY KEY,
  machine_id BLOB NOT NULL UNIQUE CHECK (typeof(machine_id) = 'blob' AND length(machine_id) = 12),
  name TEXT NOT NULL UNIQUE,
  description TEXT CHECK (length(description) > 0),
  tags TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(tags) AND json_type(tags) = 'object'),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
) STRICT;

CREATE TABLE storage_resources (
  storage_pk INTEGER PRIMARY KEY,
  inventory_id BLOB,
  storage_id BLOB NOT NULL CHECK (typeof(storage_id) = 'blob' AND length(storage_id) = 12),
  slug TEXT NULL,
  resource_kind TEXT NOT NULL CHECK (resource_kind IN ('filesystem', 'bucket')),
  declared_locator TEXT NULL,
  current_locator TEXT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  machine_pk INTEGER REFERENCES machines(machine_pk) ON DELETE RESTRICT,
  live_listing INTEGER NOT NULL DEFAULT 1 CHECK (live_listing IN (0, 1)),
  marker_expected INTEGER NOT NULL DEFAULT 0 CHECK (marker_expected IN (0, 1)),
  boot_volume_group TEXT NULL,
  volume_id_kind TEXT NULL,
  volume_id_value TEXT NULL CHECK (
    (volume_id_kind IS NULL) = (volume_id_value IS NULL)
    AND (volume_id_kind IS NULL OR resource_kind = 'filesystem')
  ),
  inventory_retention TEXT NOT NULL DEFAULT 'two' CHECK (inventory_retention IN ('latest', 'two', 'all')),
  FOREIGN KEY (storage_pk, inventory_id) REFERENCES inventories(storage_pk, id) ON DELETE NO ACTION,
  UNIQUE (storage_id),
  CHECK (slug IS NOT NULL OR resource_kind = 'filesystem'),
  CHECK ((machine_pk IS NOT NULL) = (resource_kind = 'filesystem')),
  CHECK (resource_kind = 'filesystem' OR marker_expected = 0),
  CHECK (
    boot_volume_group IS NULL
    OR (resource_kind = 'filesystem' AND json_valid(boot_volume_group))
  ),
  CHECK (
    (resource_kind = 'filesystem' AND declared_locator IS NOT NULL AND current_locator IS NOT NULL)
    OR (resource_kind = 'bucket' AND declared_locator IS NULL AND current_locator IS NULL)
  )
) STRICT;

CREATE UNIQUE INDEX storage_resources_slug_idx
ON storage_resources(slug);

CREATE UNIQUE INDEX storage_resources_current_locator_idx
ON storage_resources(machine_pk, current_locator)
WHERE current_locator IS NOT NULL;

CREATE UNIQUE INDEX storage_resources_boot_volume_group_idx
ON storage_resources(machine_pk)
WHERE boot_volume_group IS NOT NULL;

-- +goose StatementBegin

CREATE TRIGGER machines_name_insert
BEFORE INSERT ON machines
WHEN EXISTS (SELECT 1 FROM storage_resources WHERE slug = NEW.name)
BEGIN
  SELECT RAISE(ABORT, 'storage slug or machine name already in use');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER machines_name_update
BEFORE UPDATE OF name ON machines
WHEN EXISTS (SELECT 1 FROM storage_resources WHERE slug = NEW.name)
BEGIN
  SELECT RAISE(ABORT, 'storage slug or machine name already in use');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER storage_resources_slug_insert
BEFORE INSERT ON storage_resources
WHEN EXISTS (SELECT 1 FROM machines WHERE name = NEW.slug)
BEGIN
  SELECT RAISE(ABORT, 'storage slug or machine name already in use');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER storage_resources_slug_update
BEFORE UPDATE OF slug ON storage_resources
WHEN EXISTS (SELECT 1 FROM machines WHERE name = NEW.slug)
BEGIN
  SELECT RAISE(ABORT, 'storage slug or machine name already in use');
END;

-- +goose StatementEnd

-- A machine, Filesystem and Bucket ID payload names one of them only.

-- +goose StatementBegin

CREATE TRIGGER machines_id_insert
BEFORE INSERT ON machines
WHEN EXISTS (SELECT 1 FROM storage_resources WHERE storage_id = NEW.machine_id)
BEGIN
  SELECT RAISE(ABORT, 'machine ID already in use by a storage');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER machines_id_update
BEFORE UPDATE OF machine_id ON machines
WHEN EXISTS (SELECT 1 FROM storage_resources WHERE storage_id = NEW.machine_id)
BEGIN
  SELECT RAISE(ABORT, 'machine ID already in use by a storage');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER storage_resources_id_insert
BEFORE INSERT ON storage_resources
WHEN EXISTS (SELECT 1 FROM machines WHERE machine_id = NEW.storage_id)
BEGIN
  SELECT RAISE(ABORT, 'storage ID already in use by a machine');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER storage_resources_id_update
BEFORE UPDATE OF storage_id ON storage_resources
WHEN EXISTS (SELECT 1 FROM machines WHERE machine_id = NEW.storage_id)
BEGIN
  SELECT RAISE(ABORT, 'storage ID already in use by a machine');
END;

-- +goose StatementEnd

CREATE TABLE record_machine (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  machine_pk INTEGER NOT NULL REFERENCES machines(machine_pk) ON DELETE RESTRICT
) STRICT;

CREATE TABLE cloud_accounts (
  cloud_account_pk INTEGER PRIMARY KEY,
  cloud_account_id BLOB NOT NULL UNIQUE CHECK (length(cloud_account_id) = 12),
  slug TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  provider TEXT NOT NULL,
  provider_account_id TEXT NULL,
  description TEXT,
  tags TEXT NOT NULL CHECK (json_valid(tags) AND json_type(tags) = 'object'),
  settings TEXT NOT NULL CHECK (json_valid(settings)),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE (provider, provider_account_id)
) STRICT;

CREATE TABLE bucket_bindings (
  storage_pk INTEGER PRIMARY KEY REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  provider TEXT NOT NULL,
  namespace TEXT NOT NULL,
  bucket_name TEXT NOT NULL,
  cloud_account_pk INTEGER NULL REFERENCES cloud_accounts(cloud_account_pk),
  settings TEXT NOT NULL CHECK (json_valid(settings)),
  UNIQUE (provider, namespace, bucket_name)
) STRICT;

CREATE INDEX bucket_bindings_cloud_account_idx
ON bucket_bindings(cloud_account_pk);

CREATE TABLE paths (
  registration_pk INTEGER PRIMARY KEY AUTOINCREMENT,
  storage_pk INTEGER NOT NULL REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  path TEXT NOT NULL COLLATE BINARY,
  description TEXT NULL CHECK (description IS NULL OR length(description) > 0),
  updated_at TEXT NOT NULL,
  refresh_generation INTEGER NOT NULL DEFAULT 0 CHECK (refresh_generation >= 0),
  kind TEXT NULL CHECK (
    kind IN (
      'absent',
      'file',
      'directory',
      'symlink',
      'other',
      'object',
      'prefix',
      'object_and_prefix'
    )
  ),
  coverage TEXT NULL CHECK (coverage IN ('full', 'truncated')),
  entry_allocated_bytes INTEGER NULL CHECK (entry_allocated_bytes >= 0),
  entry_size_bytes INTEGER NULL CHECK (entry_size_bytes >= 0),
  entry_last_modified_at TEXT NULL,
  subtree_file_count INTEGER NULL CHECK (subtree_file_count >= 0),
  subtree_allocated_bytes INTEGER NULL CHECK (subtree_allocated_bytes >= 0),
  subtree_size_bytes INTEGER NULL CHECK (subtree_size_bytes >= 0),
  subtree_last_modified_at TEXT NULL,
  -- The files of the subtree whose length, and the entries whose space on
  -- disk, the listing does not record; 0 without a subtree.
  subtree_unsized_files INTEGER NOT NULL DEFAULT 0 CHECK (subtree_unsized_files >= 0),
  subtree_unmeasured_entries INTEGER NOT NULL DEFAULT 0 CHECK (subtree_unmeasured_entries >= 0),
  observed_at TEXT NULL,
  permission_denied_count INTEGER NULL CHECK (permission_denied_count >= 0),
  nested_mount_count INTEGER NULL CHECK (nested_mount_count >= 0),
  symlink_count INTEGER NULL CHECK (symlink_count >= 0),
  over_budget_count INTEGER NULL CHECK (over_budget_count >= 0),
  io_error_count INTEGER NULL CHECK (io_error_count >= 0),
  unread_entries_only INTEGER CHECK (unread_entries_only IS NULL OR (unread_entries_only > 0 AND coverage IS 'truncated')),
  registered_at TEXT NOT NULL,
  -- 1 on the varve home's row when Varve registered it; set only by the
  -- transaction that inserts the row, and never sent on the wire.
  varve_home INTEGER NOT NULL DEFAULT 0 CHECK (varve_home IN (0, 1)),
  -- Historical provenance survives deletion of the inventory row.
  observation_inventory_id BLOB CHECK (
    observation_inventory_id IS NULL
    OR (length(observation_inventory_id) = 12 AND observation_source IS 'inventory')
  ),
  observation_source TEXT NULL CHECK (
    observation_source IS NULL
    OR observation_source IN ('live', 'inventory')
    AND observed_at IS NOT NULL
  ),
  observation_run TEXT NULL CHECK (
    observation_run IS NULL
    AND (
      observation_source IS NULL
      OR observation_source = 'live'
    )
    OR observation_run IS NOT NULL
    AND coalesce(observation_source, '') = 'inventory'
    AND length(observation_run) = 64
  ),
  -- The version of an inventory a live observation was written into by a
  -- refresh of a folder or prefix; both or neither. An observation read
  -- from an inventory names its version by observation_inventory_id and
  -- observation_run alone.
  version_inventory_id BLOB NULL CHECK (
    version_inventory_id IS NULL
    OR length(version_inventory_id) = 12
  ),
  version_manifest_sha256 TEXT NULL CHECK (
    version_manifest_sha256 IS NULL
    OR length(version_manifest_sha256) = 64
  ),
  UNIQUE (storage_pk, path),
  CHECK ((version_inventory_id IS NULL) = (version_manifest_sha256 IS NULL)),
  CHECK (version_inventory_id IS NULL OR observed_at IS NOT NULL),
  CHECK (version_inventory_id IS NULL OR observation_source = 'live'),
  CHECK (
    (
      kind IS NULL
      AND coverage IS NULL
      AND entry_size_bytes IS NULL
      AND entry_allocated_bytes IS NULL
      AND entry_last_modified_at IS NULL
      AND subtree_file_count IS NULL
      AND subtree_size_bytes IS NULL
      AND subtree_allocated_bytes IS NULL
      AND subtree_last_modified_at IS NULL
      AND observed_at IS NULL
      AND permission_denied_count IS NULL
      AND nested_mount_count IS NULL
      AND symlink_count IS NULL
      AND over_budget_count IS NULL
      AND io_error_count IS NULL
    )
    OR (
      kind IS NOT NULL
      AND observation_source IS NOT NULL
      AND coverage IS NOT NULL
      AND observed_at IS NOT NULL
      AND permission_denied_count IS NOT NULL
      AND nested_mount_count IS NOT NULL
      AND symlink_count IS NOT NULL
      AND over_budget_count IS NOT NULL
      AND io_error_count IS NOT NULL
    )
  ),
  CHECK (kind IN ('file', 'object', 'object_and_prefix') OR entry_size_bytes IS NULL),
  CHECK (kind = 'file' OR entry_allocated_bytes IS NULL),
  CHECK (kind = 'directory' OR subtree_allocated_bytes IS NULL),
  CHECK (kind <> 'file' OR observation_source = 'inventory' OR entry_size_bytes IS NOT NULL),
  CHECK (kind <> 'directory' OR observation_source = 'inventory' OR subtree_size_bytes IS NOT NULL),
  CHECK (coalesce(entry_size_bytes, entry_allocated_bytes) IS NOT NULL OR entry_last_modified_at IS NULL),
  CHECK (kind IN ('directory', 'prefix', 'object_and_prefix') OR subtree_file_count IS NULL),
  -- A directory read from an inventory may record neither size, and a
  -- subtree records no length where no file it counts has one.
  CHECK (
    (subtree_file_count IS NULL AND subtree_size_bytes IS NULL AND subtree_allocated_bytes IS NULL AND subtree_last_modified_at IS NULL)
    OR (
      subtree_file_count IS NOT NULL
      AND (kind = 'directory' OR coalesce(subtree_size_bytes, subtree_allocated_bytes) IS NOT NULL OR subtree_unsized_files > 0)
    )
  ),
  CHECK (
    subtree_file_count IS NOT NULL
    OR (
      subtree_unsized_files = 0
      AND subtree_unmeasured_entries = 0
    )
  ),
  CHECK (kind <> 'absent' OR coverage = 'full'),
  CHECK (kind <> 'absent' OR (entry_size_bytes IS NULL AND subtree_file_count IS NULL)),
  CHECK (kind NOT IN ('file', 'object') OR coalesce(entry_size_bytes, entry_allocated_bytes) IS NOT NULL),
  CHECK (kind NOT IN ('directory', 'prefix') OR subtree_file_count IS NOT NULL),
  CHECK (kind <> 'object_and_prefix' OR (coalesce(entry_size_bytes, entry_allocated_bytes) IS NOT NULL AND subtree_file_count IS NOT NULL))
) STRICT;

CREATE TABLE path_tags (
  storage_pk INTEGER NOT NULL,
  path TEXT NOT NULL COLLATE BINARY,
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  PRIMARY KEY (storage_pk, path, key),
  FOREIGN KEY (storage_pk, path)
    REFERENCES paths(storage_pk, path) ON DELETE CASCADE,
  CHECK (length(key) > 0 AND length(value) > 0)
) STRICT;

CREATE INDEX path_tags_key_storage_path_idx
ON path_tags(key, storage_pk, path);

CREATE TABLE path_attributes (
  storage_pk INTEGER NOT NULL,
  path TEXT NOT NULL COLLATE BINARY,
  key TEXT NOT NULL CHECK (length(key) > 0),
  value_json TEXT NOT NULL CHECK (
    json_valid(value_json)
    AND json_type(value_json) IN ('text', 'integer', 'real', 'true', 'false')
  ),
  PRIMARY KEY (storage_pk, path, key),
  FOREIGN KEY (storage_pk, path)
    REFERENCES paths(storage_pk, path) ON DELETE CASCADE
) STRICT;

CREATE INDEX path_attributes_inventory_idx
ON path_attributes(value_json, storage_pk, path)
WHERE key = 'varve.inventory_id';

CREATE TABLE inventory_handles (
  storage_pk INTEGER PRIMARY KEY REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  location TEXT NOT NULL CHECK (length(location) > 0),
  published_at TEXT NOT NULL,
  manifest_sha256 TEXT NOT NULL CHECK (length(manifest_sha256) = 64),
  attached_at TEXT NOT NULL,
  snapshot BLOB NOT NULL DEFAULT X'',
  refresh_from TEXT NOT NULL DEFAULT 'inventory' CHECK (refresh_from IN ('inventory', 'live')),
  filesystem_total_bytes INTEGER CHECK (filesystem_total_bytes > 0),
  filesystem_free_bytes INTEGER CHECK (filesystem_free_bytes >= 0),
  filesystem_available_bytes INTEGER CHECK (filesystem_available_bytes >= 0),
  filesystem_measured_at TEXT,
  CHECK (
    (filesystem_total_bytes IS NULL) = (filesystem_free_bytes IS NULL)
    AND (filesystem_total_bytes IS NULL) = (filesystem_available_bytes IS NULL)
    AND (filesystem_total_bytes IS NULL) = (filesystem_measured_at IS NULL)
  )
) STRICT;

CREATE TABLE inventories (
  inventory_pk INTEGER PRIMARY KEY,
  id BLOB NOT NULL UNIQUE CHECK (length(id) = 12),
  storage_pk INTEGER NOT NULL REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  interruption_reason TEXT CHECK (
    interruption_reason IN ('stopped', 'folder_in_use', 'network', 'timeout', 'disk', 'configuration', 'process_lost', 'unknown')
  ),
  status TEXT NOT NULL CHECK (
    status IN (
      'pending',
      'running',
      'cancelling',
      'interrupted',
      'failed',
      'cancelled',
      'completed'
    )
  ),
  -- The existing lister uses these phases within the public statuses.
  engine_phase TEXT CHECK (
    engine_phase IS NULL
    OR (engine_phase IN ('requested', 'starting') AND status = 'pending')
    OR (engine_phase = 'importing' AND status IN ('running', 'cancelling'))
  ),
  engine_status TEXT GENERATED ALWAYS AS (coalesce(engine_phase, status)) VIRTUAL NOT NULL,
  scope_prefix TEXT,
  auth_mode TEXT CHECK (auth_mode IN ('anonymous', 'signed')),
  attempt INTEGER CHECK (attempt >= 1),
  requested_at TEXT,
  imported_at TEXT,
  ownership TEXT NOT NULL CHECK (ownership IN ('managed', 'external')),
  location TEXT,
  snapshot BLOB NOT NULL DEFAULT X'',
  -- How an imported listing was found to be of its storage, when that was
  -- by less than its whole identity; null for every other inventory.
  storage_match TEXT CHECK (
    storage_match IS NULL
    OR (storage_match = 'name_only' AND ownership = 'external')
  ),
  attempt_started_at TEXT,
  settled_at TEXT,
  cancel_requested_at TEXT,
  launch_options TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(launch_options) AND json_type(launch_options) = 'array'),
  resupply TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(resupply) AND json_type(resupply) = 'array'),
  progress_phase TEXT CHECK (progress_phase IN ('listing', 'draining', 'publishing', 'finished')),
  progress_entries_listed INTEGER CHECK (progress_entries_listed >= 0),
  progress_entries_retained INTEGER CHECK (progress_entries_retained >= 0),
  progress_object_bytes_listed INTEGER CHECK (progress_object_bytes_listed >= 0),
  progress_allocated_bytes INTEGER CHECK (
    progress_allocated_bytes IS NULL
    OR (typeof(progress_allocated_bytes) = 'integer' AND progress_allocated_bytes >= 0)
  ),
  progress_as_of TEXT,
  listing_error TEXT CHECK (
    CASE
      WHEN listing_error IS NULL THEN 1
      WHEN json_valid(listing_error) THEN json_type(listing_error) = 'object'
      ELSE 0
    END
  ),
  coverage TEXT CHECK (coverage IN ('full', 'truncated')),
  object_count INTEGER CHECK (object_count >= 0),
  total_bytes INTEGER CHECK (total_bytes >= 0),
  allocated_bytes INTEGER CHECK (
    allocated_bytes IS NULL
    OR (typeof(allocated_bytes) = 'integer' AND allocated_bytes >= 0)
  ),
  -- The files of the result whose length, and the entries whose space on
  -- disk, the listing does not record; 0 without a result.
  unsized_files INTEGER NOT NULL DEFAULT 0 CHECK (unsized_files >= 0),
  unmeasured_entries INTEGER NOT NULL DEFAULT 0 CHECK (unmeasured_entries >= 0),
  observed_from TEXT,
  observed_through TEXT,
  unread_entries_only INTEGER CHECK (unread_entries_only IS NULL OR (unread_entries_only > 0 AND coverage IS 'truncated')),
  manifest_sha256 TEXT CHECK (manifest_sha256 IS NULL OR length(manifest_sha256) = 64),
  volume_id_kind TEXT NULL,
  volume_id_value TEXT NULL CHECK (
    (volume_id_kind IS NULL) = (volume_id_value IS NULL)
    AND (volume_id_kind IS NULL OR (ownership = 'managed' AND coverage IS NOT NULL))
  ),
  dataset_bytes INTEGER CHECK (dataset_bytes IS NULL OR dataset_bytes >= 0),
  artifact_state TEXT CHECK (artifact_state IN ('available', 'archived', 'deleted')),
  use_error TEXT,
  use_error_details TEXT CHECK (
    CASE
      WHEN use_error_details IS NULL THEN 1
      WHEN json_valid(use_error_details) THEN json_type(use_error_details) = 'object'
      ELSE 0
    END
  ),
  UNIQUE (storage_pk, id),
  CHECK (progress_phase IS NULL OR progress_as_of IS NOT NULL),
  CHECK ((progress_as_of IS NULL) = (progress_entries_listed IS NULL)),
  CHECK ((coverage IS NULL) = (observed_through IS NULL)),
  CHECK ((coverage IS NULL) = (manifest_sha256 IS NULL)),
  CHECK (
    coverage IS NOT NULL
    OR (
      unsized_files = 0
      AND unmeasured_entries = 0
    )
  ),
  CHECK (
    imported_at IS NOT NULL
    OR (
      requested_at IS NOT NULL
      AND attempt IS NOT NULL
      AND auth_mode IS NOT NULL
    )
  ),
  CHECK (
    ownership = 'managed'
    OR (
      imported_at IS NOT NULL
      AND location IS NOT NULL
      AND manifest_sha256 IS NOT NULL
    )
  ),
  CHECK (
    ownership = 'external'
    OR length(snapshot) = 0
  )
) STRICT;

CREATE INDEX inventories_storage_idx
ON inventories(storage_pk, inventory_pk);

CREATE UNIQUE INDEX inventories_live_idx
ON inventories(storage_pk)
WHERE status IN (
  'pending',
  'running',
  'cancelling'
);

CREATE UNIQUE INDEX inventories_location_idx
ON inventories(storage_pk, location, manifest_sha256)
WHERE location IS NOT NULL;

CREATE INDEX inventories_created_idx
ON inventories(coalesce(requested_at, imported_at) DESC, id DESC);

CREATE INDEX inventories_storage_created_idx
ON inventories(storage_pk, coalesce(requested_at, imported_at) DESC, id DESC);
