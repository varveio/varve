-- +goose Up

PRAGMA application_id = 1448236593;
PRAGMA user_version = 3;

-- A column of type INTEGER whose name ends in _at, _from or _through is a time:
-- the microseconds since the Unix epoch in UTC, in the years 1 to 9999. A
-- column whose name ends in _sha256 or _key and has type BLOB is the 32 bytes
-- of a SHA-256.

CREATE TABLE machines (
  machine_pk INTEGER PRIMARY KEY,
  machine_id BLOB NOT NULL UNIQUE CONSTRAINT machines_machine_id CHECK (typeof(machine_id) = 'blob' AND length(machine_id) = 12),
  name TEXT NOT NULL UNIQUE,
  description TEXT CONSTRAINT machines_description CHECK (length(description) > 0),
  tags TEXT NOT NULL DEFAULT '{}' CONSTRAINT machines_tags CHECK (json_valid(tags) AND json_type(tags) = 'object'),
  created_at INTEGER NOT NULL CONSTRAINT machines_created_at CHECK (created_at BETWEEN -62135596800000000 AND 253402300799999999),
  updated_at INTEGER NOT NULL CONSTRAINT machines_updated_at CHECK (updated_at BETWEEN -62135596800000000 AND 253402300799999999)
) STRICT;

CREATE TABLE storage_resources (
  storage_pk INTEGER PRIMARY KEY,
  storage_id BLOB NOT NULL CONSTRAINT storage_resources_storage_id CHECK (typeof(storage_id) = 'blob' AND length(storage_id) = 12),
  slug TEXT NULL,
  resource_kind TEXT NOT NULL CONSTRAINT storage_resources_resource_kind CHECK (resource_kind IN ('filesystem', 'bucket')),
  declared_locator TEXT NULL,
  current_locator TEXT NULL,
  created_at INTEGER NOT NULL CONSTRAINT storage_resources_created_at CHECK (created_at BETWEEN -62135596800000000 AND 253402300799999999),
  updated_at INTEGER NOT NULL CONSTRAINT storage_resources_updated_at CHECK (updated_at BETWEEN -62135596800000000 AND 253402300799999999),
  machine_pk INTEGER REFERENCES machines(machine_pk) ON DELETE RESTRICT,
  live_listing INTEGER NOT NULL DEFAULT 1 CONSTRAINT storage_resources_live_listing CHECK (live_listing IN (0, 1)),
  marker_expected INTEGER NOT NULL DEFAULT 0 CONSTRAINT storage_resources_marker_expected CHECK (marker_expected IN (0, 1)),
  boot_volume_group TEXT NULL,
  volume_id_kind TEXT NULL,
  volume_id_value TEXT NULL CONSTRAINT storage_resources_volume_id_pair CHECK (
    (volume_id_kind IS NULL) = (volume_id_value IS NULL)
    AND (volume_id_kind IS NULL OR (resource_kind = 'filesystem' AND machine_pk IS NOT NULL))
  ),
  inventory_retention TEXT NOT NULL DEFAULT 'two' CONSTRAINT storage_resources_inventory_retention CHECK (inventory_retention IN ('latest', 'two', 'all')),
  registration_generation INTEGER NOT NULL DEFAULT 0 CONSTRAINT storage_resources_registration_generation CHECK (registration_generation >= 0),
  attributes TEXT NOT NULL DEFAULT '{}' CONSTRAINT storage_resources_attributes CHECK (json_valid(attributes) AND json_type(attributes) = 'object'),
  UNIQUE (storage_id),
  CONSTRAINT storage_resources_slug_required CHECK (slug IS NOT NULL OR (resource_kind = 'filesystem' AND machine_pk IS NOT NULL)),
  CONSTRAINT storage_resources_machine_is_filesystem CHECK (resource_kind = 'filesystem' OR machine_pk IS NULL),
  CONSTRAINT storage_resources_marker_needs_machine CHECK ((resource_kind = 'filesystem' AND machine_pk IS NOT NULL) OR marker_expected = 0),
  CONSTRAINT storage_resources_boot_volume_group CHECK (
    boot_volume_group IS NULL
    OR (resource_kind = 'filesystem' AND machine_pk IS NOT NULL AND json_valid(boot_volume_group))
  ),
  CONSTRAINT storage_resources_locators_by_kind CHECK (
    (resource_kind = 'filesystem' AND machine_pk IS NOT NULL AND declared_locator IS NOT NULL AND current_locator IS NOT NULL)
    OR ((resource_kind = 'bucket' OR (resource_kind = 'filesystem' AND machine_pk IS NULL)) AND declared_locator IS NULL AND current_locator IS NULL)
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
  singleton INTEGER PRIMARY KEY CONSTRAINT record_machine_one_row CHECK (singleton = 1),
  machine_pk INTEGER NOT NULL REFERENCES machines(machine_pk) ON DELETE RESTRICT
) STRICT;

CREATE TABLE cloud_accounts (
  cloud_account_pk INTEGER PRIMARY KEY,
  cloud_account_id BLOB NOT NULL UNIQUE CONSTRAINT cloud_accounts_cloud_account_id CHECK (length(cloud_account_id) = 12),
  slug TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  provider TEXT NOT NULL,
  provider_account_id TEXT NULL,
  description TEXT,
  tags TEXT NOT NULL CONSTRAINT cloud_accounts_tags CHECK (json_valid(tags) AND json_type(tags) = 'object'),
  settings TEXT NOT NULL CONSTRAINT cloud_accounts_settings CHECK (json_valid(settings)),
  created_at INTEGER NOT NULL CONSTRAINT cloud_accounts_created_at CHECK (created_at BETWEEN -62135596800000000 AND 253402300799999999),
  updated_at INTEGER NOT NULL CONSTRAINT cloud_accounts_updated_at CHECK (updated_at BETWEEN -62135596800000000 AND 253402300799999999),
  UNIQUE (provider, provider_account_id)
) STRICT;

CREATE TABLE bucket_bindings (
  storage_pk INTEGER PRIMARY KEY REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  provider TEXT NOT NULL,
  namespace TEXT NOT NULL,
  bucket_name TEXT NOT NULL,
  cloud_account_pk INTEGER NULL REFERENCES cloud_accounts(cloud_account_pk),
  settings TEXT NOT NULL CONSTRAINT bucket_bindings_settings CHECK (json_valid(settings)),
  -- Who reads the Bucket: the server, or the client that runs the
  -- command, with its own credentials, which sends the server what it read.
  reader TEXT NOT NULL DEFAULT 'server' CONSTRAINT bucket_bindings_reader CHECK (reader IN ('client', 'server')),
  UNIQUE (provider, namespace, bucket_name)
) STRICT;

CREATE INDEX bucket_bindings_cloud_account_idx
ON bucket_bindings(cloud_account_pk);

CREATE TABLE remote_filesystem_bindings (
  storage_pk INTEGER PRIMARY KEY REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  protocol TEXT NOT NULL,
  uri TEXT NOT NULL,
  settings TEXT NOT NULL DEFAULT '{}' CONSTRAINT remote_filesystem_bindings_settings CHECK (json_valid(settings) AND json_type(settings) = 'object'),
  -- Who reads a listable remote Filesystem: the server, or the client
  -- that runs the command. Import-only external Filesystems store 'server'.
  reader TEXT NOT NULL DEFAULT 'server' CONSTRAINT remote_filesystem_bindings_reader CHECK (reader IN ('client', 'server')),
  UNIQUE (protocol, uri)
) STRICT;

CREATE TABLE inventories (
  inventory_pk INTEGER PRIMARY KEY,
  inventory_id BLOB NOT NULL UNIQUE CONSTRAINT inventories_inventory_id CHECK (length(inventory_id) = 12),
  storage_pk INTEGER NOT NULL REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  interruption_reason TEXT CONSTRAINT inventories_interruption_reason CHECK (
    interruption_reason IN ('stopped', 'folder_in_use', 'network', 'timeout', 'disk', 'configuration', 'process_lost', 'unknown')
  ),
  status TEXT NOT NULL CONSTRAINT inventories_status CHECK (
    status IN (
      'pending',
      'running',
      'canceling',
      'interrupted',
      'failed',
      'canceled',
      'completed'
    )
  ),
  -- The existing lister uses these phases within the public statuses.
  engine_phase TEXT CONSTRAINT inventories_engine_phase CHECK (
    engine_phase IS NULL
    OR (engine_phase IN ('requested', 'starting') AND status = 'pending')
    OR (engine_phase = 'importing' AND status IN ('running', 'canceling'))
  ),
  engine_status TEXT GENERATED ALWAYS AS (coalesce(engine_phase, status)) VIRTUAL NOT NULL,
  scope_prefix TEXT,
  auth_mode TEXT CONSTRAINT inventories_auth_mode CHECK (auth_mode IN ('anonymous', 'signed')),
  attempt INTEGER CONSTRAINT inventories_attempt CHECK (attempt >= 1),
  requested_at INTEGER CONSTRAINT inventories_requested_at CHECK (requested_at BETWEEN -62135596800000000 AND 253402300799999999),
  imported_at INTEGER CONSTRAINT inventories_imported_at CHECK (imported_at BETWEEN -62135596800000000 AND 253402300799999999),
  ownership TEXT NOT NULL CONSTRAINT inventories_ownership CHECK (ownership IN ('managed', 'external', 'received')),
  location TEXT,
  snapshot BLOB NOT NULL DEFAULT X'',
  -- How an imported listing or managed report was found to be of its storage,
  -- when that was by less than its whole identity; null for every other inventory.
  storage_match TEXT CONSTRAINT inventories_storage_match CHECK (
    storage_match IS NULL
    OR (storage_match = 'name_only' AND (ownership IN ('external', 'received') OR report_format IS NOT NULL))
  ),
  attempt_started_at INTEGER CONSTRAINT inventories_attempt_started_at CHECK (attempt_started_at BETWEEN -62135596800000000 AND 253402300799999999),
  settled_at INTEGER CONSTRAINT inventories_settled_at CHECK (settled_at BETWEEN -62135596800000000 AND 253402300799999999),
  cancel_requested_at INTEGER CONSTRAINT inventories_cancel_requested_at CHECK (cancel_requested_at BETWEEN -62135596800000000 AND 253402300799999999),
  launch_options TEXT NOT NULL DEFAULT '[]' CONSTRAINT inventories_launch_options CHECK (json_valid(launch_options) AND json_type(launch_options) = 'array'),
  resupply TEXT NOT NULL DEFAULT '[]' CONSTRAINT inventories_resupply CHECK (json_valid(resupply) AND json_type(resupply) = 'array'),
  listing_error TEXT CONSTRAINT inventories_listing_error CHECK (
    CASE
      WHEN listing_error IS NULL THEN 1
      WHEN json_valid(listing_error) THEN json_type(listing_error) = 'object'
      ELSE 0
    END
  ),
  coverage TEXT CONSTRAINT inventories_coverage CHECK (coverage IN ('full', 'truncated')),
  object_count INTEGER CONSTRAINT inventories_object_count CHECK (object_count >= 0),
  total_bytes INTEGER CONSTRAINT inventories_total_bytes CHECK (total_bytes >= 0),
  allocated_bytes INTEGER CONSTRAINT inventories_allocated_bytes CHECK (
    allocated_bytes IS NULL
    OR (typeof(allocated_bytes) = 'integer' AND allocated_bytes >= 0)
  ),
  -- The files of the result whose length, and the entries whose space on
  -- disk, the listing does not record; 0 without a result.
  unsized_files INTEGER NOT NULL DEFAULT 0 CONSTRAINT inventories_unsized_files CHECK (unsized_files >= 0),
  unmeasured_entries INTEGER NOT NULL DEFAULT 0 CONSTRAINT inventories_unmeasured_entries CHECK (unmeasured_entries >= 0),
  observed_from INTEGER CONSTRAINT inventories_observed_from CHECK (observed_from BETWEEN -62135596800000000 AND 253402300799999999),
  observed_through INTEGER CONSTRAINT inventories_observed_through CHECK (observed_through BETWEEN -62135596800000000 AND 253402300799999999),
  unread_entries_only INTEGER CONSTRAINT inventories_unread_entries_only CHECK (unread_entries_only IS NULL OR (unread_entries_only > 0 AND coverage IS 'truncated')),
  manifest_sha256 BLOB CONSTRAINT inventories_manifest_sha256 CHECK (manifest_sha256 IS NULL OR length(manifest_sha256) = 32),
  volume_id_kind TEXT NULL,
  volume_id_value TEXT NULL CONSTRAINT inventories_volume_id_pair CHECK (
    (volume_id_kind IS NULL) = (volume_id_value IS NULL)
    AND (volume_id_kind IS NULL OR (ownership = 'managed' AND coverage IS NOT NULL))
  ),
  artifact_state TEXT CONSTRAINT inventories_artifact_state CHECK (artifact_state IN ('available', 'archived', 'deleted')),
  use_error TEXT,
  use_error_details TEXT CONSTRAINT inventories_use_error_details CHECK (
    CASE
      WHEN use_error_details IS NULL THEN 1
      WHEN json_valid(use_error_details) THEN json_type(use_error_details) = 'object'
      ELSE 0
    END
  ),
  -- Who made the listing (Inventory.origin). It never changes. ownership
  -- says whose its files are.
  origin TEXT NOT NULL DEFAULT 'server' CONSTRAINT inventories_origin CHECK (origin IN ('server', 'client', 'imported')),
  -- What names the commit that recorded a listing Varve copied, one for
  -- each of a storage's; null for every other inventory.
  commit_key BLOB CONSTRAINT inventories_commit_key CHECK (commit_key IS NULL OR length(commit_key) = 32),
  -- The manifest digest the listing was committed with, which stays when a
  -- refresh changes manifest_sha256; null for one the server made.
  committed_manifest_sha256 BLOB CONSTRAINT inventories_committed_manifest_sha256 CHECK (
    committed_manifest_sha256 IS NULL
    OR length(committed_manifest_sha256) = 32
  ),
  -- Where an imported listing was before Varve copied it, as the client
  -- said; null when it did not say, and for every other inventory.
  imported_from TEXT CONSTRAINT inventories_imported_from CHECK (imported_from IS NULL OR origin = 'imported'),
  -- Kind of store report converted by swath import; null for a listing.
  report_format TEXT CONSTRAINT inventories_report_format CHECK (
    report_format IS NULL
    OR (
      length(report_format) > 0
      AND origin IN ('server', 'imported')
      AND (observed_through IS NULL OR observed_from IS observed_through)
    )
  ),
  -- Canonical SHA-256 key of a pinned managed report conversion request
  -- while active; null for live listings, unpinned reports, and settled rows.
  report_request_key BLOB CONSTRAINT inventories_report_request_key CHECK (
    report_request_key IS NULL
    OR (
      length(report_request_key) = 32
      AND report_format IS NOT NULL
      AND origin = 'server'
      AND status IN ('pending', 'running', 'canceling')
    )
  ),
  -- Whether an Azure storage account has a hierarchical namespace; 1/0 or null.
  hierarchical_namespace INTEGER CONSTRAINT inventories_hierarchical_namespace CHECK (
    hierarchical_namespace IS NULL OR hierarchical_namespace IN (0, 1)
  ),
  UNIQUE (storage_pk, inventory_pk),
  UNIQUE (storage_pk, inventory_id),
  CONSTRAINT inventories_coverage_with_observed_through CHECK ((coverage IS NULL) = (observed_through IS NULL)),
  CONSTRAINT inventories_coverage_with_manifest CHECK ((coverage IS NULL) = (manifest_sha256 IS NULL)),
  CONSTRAINT inventories_counts_need_result CHECK (
    coverage IS NOT NULL
    OR (
      unsized_files = 0
      AND unmeasured_entries = 0
    )
  ),
  CONSTRAINT inventories_imported_or_attempted CHECK (
    imported_at IS NOT NULL
    OR (
      requested_at IS NOT NULL
      AND attempt IS NOT NULL
      AND auth_mode IS NOT NULL
    )
  ),
  -- An external inventory records where its listing is. A received one's
  -- files are in its folder of the home, which its IDs name, as a managed
  -- one's are.
  CONSTRAINT inventories_kept_elsewhere CHECK (
    ownership = 'managed'
    OR (
      imported_at IS NOT NULL
      AND manifest_sha256 IS NOT NULL
      AND (location IS NOT NULL) = (ownership = 'external')
    )
  ),
  CONSTRAINT inventories_snapshot_external CHECK (
    ownership = 'external'
    OR length(snapshot) = 0
  )
) STRICT;

CREATE UNIQUE INDEX inventories_live_idx
ON inventories(storage_pk)
WHERE status IN (
  'pending',
  'running',
  'canceling'
);

CREATE UNIQUE INDEX inventories_location_idx
ON inventories(storage_pk, location, manifest_sha256)
WHERE location IS NOT NULL;

CREATE INDEX inventories_created_idx
ON inventories(coalesce(requested_at, imported_at) DESC, inventory_id DESC);

CREATE INDEX inventories_storage_created_idx
ON inventories(storage_pk, coalesce(requested_at, imported_at) DESC, inventory_id DESC);

CREATE UNIQUE INDEX inventories_commit_key_idx
ON inventories(storage_pk, commit_key)
WHERE commit_key IS NOT NULL;

CREATE TABLE inventory_handles (
  storage_pk INTEGER PRIMARY KEY REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  inventory_pk INTEGER NOT NULL UNIQUE,
  location TEXT NOT NULL CONSTRAINT inventory_handles_location CHECK (length(location) > 0),
  published_at INTEGER NOT NULL CONSTRAINT inventory_handles_published_at CHECK (published_at BETWEEN -62135596800000000 AND 253402300799999999),
  manifest_sha256 BLOB NOT NULL CONSTRAINT inventory_handles_manifest_sha256 CHECK (length(manifest_sha256) = 32),
  attached_at INTEGER NOT NULL CONSTRAINT inventory_handles_attached_at CHECK (attached_at BETWEEN -62135596800000000 AND 253402300799999999),
  snapshot BLOB NOT NULL DEFAULT X'',
  filesystem_total_bytes INTEGER CONSTRAINT inventory_handles_filesystem_total_bytes CHECK (filesystem_total_bytes > 0),
  filesystem_free_bytes INTEGER CONSTRAINT inventory_handles_filesystem_free_bytes CHECK (filesystem_free_bytes >= 0),
  filesystem_available_bytes INTEGER CONSTRAINT inventory_handles_filesystem_available_bytes CHECK (filesystem_available_bytes >= 0),
  filesystem_measured_at INTEGER CONSTRAINT inventory_handles_filesystem_measured_at CHECK (filesystem_measured_at BETWEEN -62135596800000000 AND 253402300799999999),
  -- The manifest and registration generation the stored totals of the
  -- storage were counted for; both or neither.
  figures_manifest_sha256 BLOB CONSTRAINT inventory_handles_figures_manifest_sha256 CHECK (
    figures_manifest_sha256 IS NULL
    OR length(figures_manifest_sha256) = 32
  ),
  figures_registration_generation INTEGER CONSTRAINT inventory_handles_figures_stamp CHECK (
    (figures_registration_generation IS NULL) = (figures_manifest_sha256 IS NULL)
    AND (figures_registration_generation IS NULL OR figures_registration_generation >= 0)
  ),
  -- The manifest of the inventory in use whose keys the stored profiles hold.
  profiles_manifest_sha256 BLOB CONSTRAINT inventory_handles_profiles_manifest_sha256 CHECK (
    profiles_manifest_sha256 IS NULL
    OR length(profiles_manifest_sha256) = 32
  ),
  -- The manifest stamp written on path observations belonging to the current
  -- version of the storage's inventory in use.
  observation_lineage_sha256 BLOB CONSTRAINT inventory_handles_observation_lineage_sha256 CHECK (
    observation_lineage_sha256 IS NULL
    OR length(observation_lineage_sha256) = 32
  ),
  FOREIGN KEY (storage_pk, inventory_pk) REFERENCES inventories(storage_pk, inventory_pk) ON DELETE NO ACTION,
  CONSTRAINT inventory_handles_filesystem_space CHECK (
    (filesystem_total_bytes IS NULL) = (filesystem_free_bytes IS NULL)
    AND (filesystem_total_bytes IS NULL) = (filesystem_available_bytes IS NULL)
    AND (filesystem_total_bytes IS NULL) = (filesystem_measured_at IS NULL)
  )
) STRICT;

CREATE TABLE paths (
  path_pk INTEGER PRIMARY KEY AUTOINCREMENT,
  storage_pk INTEGER NOT NULL REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  path TEXT NOT NULL COLLATE BINARY,
  description TEXT NULL CONSTRAINT paths_description CHECK (description IS NULL OR length(description) > 0),
  registration_method TEXT NOT NULL DEFAULT 'manual' CONSTRAINT paths_registration_method CHECK (
    registration_method IN ('manual', 'object_count', 'parent')
  ),
  registered_at INTEGER NOT NULL CONSTRAINT paths_registered_at CHECK (registered_at BETWEEN -62135596800000000 AND 253402300799999999),
  updated_at INTEGER NOT NULL CONSTRAINT paths_updated_at CHECK (updated_at BETWEEN -62135596800000000 AND 253402300799999999),
  refresh_generation INTEGER NOT NULL DEFAULT 0 CONSTRAINT paths_refresh_generation CHECK (refresh_generation >= 0),
  -- 1 on the varve home's row when Varve registered it; set only by the
  -- transaction that inserts the row, and never sent on the wire.
  varve_home INTEGER NOT NULL DEFAULT 0 CONSTRAINT paths_varve_home CHECK (varve_home IN (0, 1)),
  -- Inline own-object stored totals (present together when own_coverage is set).
  own_file_count INTEGER CONSTRAINT paths_own_file_count CHECK (own_file_count >= 0),
  own_size_bytes INTEGER CONSTRAINT paths_own_size_bytes CHECK (own_size_bytes >= 0),
  own_unsized_files INTEGER CONSTRAINT paths_own_unsized_files CHECK (own_unsized_files >= 0),
  own_last_modified_at INTEGER CONSTRAINT paths_own_last_modified_at CHECK (own_last_modified_at BETWEEN -62135596800000000 AND 253402300799999999),
  own_newest_files INTEGER CONSTRAINT paths_own_newest_files CHECK (own_newest_files >= 0),
  own_coverage TEXT CONSTRAINT paths_own_figures_whole CHECK (
    (
      own_coverage IS NULL
      AND own_file_count IS NULL
      AND own_size_bytes IS NULL
      AND own_unsized_files IS NULL
      AND own_last_modified_at IS NULL
      AND own_newest_files IS NULL
    )
    OR (
      own_coverage IS NOT NULL
      AND own_coverage IN ('full', 'truncated')
      AND own_file_count IS NOT NULL
      AND own_size_bytes IS NOT NULL
      AND own_unsized_files IS NOT NULL
      AND own_unsized_files <= own_file_count
      AND own_newest_files IS NOT NULL
      AND own_newest_files <= own_file_count
      AND (own_newest_files > 0) = (own_last_modified_at IS NOT NULL)
    )
  ),
  -- Inline current observation (16 columns).
  observed_kind TEXT NULL CONSTRAINT paths_observed_kind CHECK (
    observed_kind IN (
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
  observation_coverage TEXT NULL CONSTRAINT paths_observation_coverage CHECK (observation_coverage IN ('full', 'truncated')),
  entry_size_bytes INTEGER NULL CONSTRAINT paths_entry_size_bytes CHECK (entry_size_bytes >= 0),
  entry_allocated_bytes INTEGER NULL CONSTRAINT paths_entry_allocated_bytes CHECK (entry_allocated_bytes >= 0),
  entry_modified_at INTEGER CONSTRAINT paths_entry_modified_at CHECK (entry_modified_at BETWEEN -62135596800000000 AND 253402300799999999),
  subtree_file_count INTEGER NULL CONSTRAINT paths_subtree_file_count CHECK (subtree_file_count >= 0),
  subtree_size_bytes INTEGER NULL CONSTRAINT paths_subtree_size_bytes CHECK (subtree_size_bytes >= 0),
  subtree_allocated_bytes INTEGER NULL CONSTRAINT paths_subtree_allocated_bytes CHECK (subtree_allocated_bytes >= 0),
  subtree_newest_modified_at INTEGER CONSTRAINT paths_subtree_newest_modified_at CHECK (subtree_newest_modified_at BETWEEN -62135596800000000 AND 253402300799999999),
  evidence_started_at INTEGER CONSTRAINT paths_evidence_started_at CHECK (evidence_started_at BETWEEN -62135596800000000 AND 253402300799999999),
  observed_at INTEGER CONSTRAINT paths_observed_at CHECK (observed_at BETWEEN -62135596800000000 AND 253402300799999999),
  current_through INTEGER CONSTRAINT paths_current_through CHECK (current_through BETWEEN -62135596800000000 AND 253402300799999999),
  observation_source TEXT NULL CONSTRAINT paths_observation_source CHECK (observation_source IN ('live', 'inventory')),
  -- Historical provenance survives deletion of the inventory row.
  observation_inventory_id BLOB NULL CONSTRAINT paths_observation_inventory_id CHECK (
    observation_inventory_id IS NULL
    OR length(observation_inventory_id) = 12
  ),
  observation_version_stamp_sha256 BLOB CONSTRAINT paths_observation_version_stamp_sha256 CHECK (
    observation_version_stamp_sha256 IS NULL
    OR length(observation_version_stamp_sha256) = 32
  ),
  observation_details TEXT NULL CONSTRAINT paths_observation_details CHECK (
    observation_details IS NULL
    OR (json_valid(observation_details) AND json_type(observation_details) = 'object')
  ),
  UNIQUE (storage_pk, path),
  CONSTRAINT paths_observation_whole CHECK (
    (
      observed_at IS NULL
      AND observed_kind IS NULL
      AND observation_coverage IS NULL
      AND observation_source IS NULL
      AND current_through IS NULL
      AND evidence_started_at IS NULL
      AND entry_size_bytes IS NULL
      AND entry_allocated_bytes IS NULL
      AND entry_modified_at IS NULL
      AND subtree_file_count IS NULL
      AND subtree_size_bytes IS NULL
      AND subtree_allocated_bytes IS NULL
      AND subtree_newest_modified_at IS NULL
      AND observation_inventory_id IS NULL
      AND observation_version_stamp_sha256 IS NULL
      AND observation_details IS NULL
    )
    OR (
      observed_at IS NOT NULL
      AND observed_kind IS NOT NULL
      AND observation_coverage IS NOT NULL
      AND observation_source IS NOT NULL
      AND current_through IS NOT NULL
    )
  ),
  -- Asymmetric lineage nullability: inventory observations always carry a
  -- manifest stamp and may omit inventory_id; live observations carry both
  -- (when written into an inventory version) or neither.
  CONSTRAINT paths_observation_lineage CHECK (
    observation_source IS NULL
    OR (
      observation_source = 'inventory'
      AND observation_version_stamp_sha256 IS NOT NULL
    )
    OR (
      observation_source = 'live'
      AND (observation_inventory_id IS NULL) = (observation_version_stamp_sha256 IS NULL)
    )
  ),
  CONSTRAINT paths_entry_size_kind CHECK (observed_kind IN ('file', 'object', 'object_and_prefix') OR entry_size_bytes IS NULL),
  CONSTRAINT paths_entry_allocated_kind CHECK (observed_kind = 'file' OR entry_allocated_bytes IS NULL),
  CONSTRAINT paths_subtree_allocated_kind CHECK (observed_kind = 'directory' OR subtree_allocated_bytes IS NULL),
  CONSTRAINT paths_live_file_size CHECK (observed_kind <> 'file' OR observation_source = 'inventory' OR entry_size_bytes IS NOT NULL),
  CONSTRAINT paths_live_directory_size CHECK (observed_kind <> 'directory' OR observation_source = 'inventory' OR subtree_size_bytes IS NOT NULL),
  CONSTRAINT paths_entry_modified_needs_size CHECK (coalesce(entry_size_bytes, entry_allocated_bytes) IS NOT NULL OR entry_modified_at IS NULL),
  CONSTRAINT paths_subtree_kind CHECK (observed_kind IN ('directory', 'prefix', 'object_and_prefix') OR subtree_file_count IS NULL),
  -- A directory read from an inventory may record neither size, and a
  -- subtree records no length where no file it counts has one.
  CONSTRAINT paths_subtree_whole CHECK (
    (subtree_file_count IS NULL AND subtree_size_bytes IS NULL AND subtree_allocated_bytes IS NULL AND subtree_newest_modified_at IS NULL)
    OR (
      subtree_file_count IS NOT NULL
      AND (
        observed_kind = 'directory'
        OR coalesce(subtree_size_bytes, subtree_allocated_bytes) IS NOT NULL
        OR coalesce(json_extract(observation_details, '$.subtree_unsized_file_count'), 0) > 0
      )
    )
  ),
  CONSTRAINT paths_absent_is_full CHECK (observed_kind <> 'absent' OR observation_coverage = 'full'),
  CONSTRAINT paths_absent_has_no_sizes CHECK (observed_kind <> 'absent' OR (entry_size_bytes IS NULL AND subtree_file_count IS NULL)),
  CONSTRAINT paths_entry_measured CHECK (observed_kind NOT IN ('file', 'object') OR coalesce(entry_size_bytes, entry_allocated_bytes) IS NOT NULL),
  CONSTRAINT paths_folder_counted CHECK (observed_kind NOT IN ('directory', 'prefix') OR subtree_file_count IS NOT NULL),
  CONSTRAINT paths_object_and_prefix_measured CHECK (observed_kind <> 'object_and_prefix' OR (coalesce(entry_size_bytes, entry_allocated_bytes) IS NOT NULL AND subtree_file_count IS NOT NULL))
) STRICT;

-- +goose StatementBegin

CREATE TRIGGER paths_registration_insert
AFTER INSERT ON paths
BEGIN
  UPDATE storage_resources
  SET
    registration_generation = registration_generation + 1
  WHERE storage_pk = NEW.storage_pk;
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER paths_registration_delete
AFTER DELETE ON paths
BEGIN
  UPDATE storage_resources
  SET
    registration_generation = registration_generation + 1
  WHERE storage_pk = OLD.storage_pk;
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER paths_promote_description
AFTER UPDATE OF description ON paths
WHEN NEW.registration_method <> 'manual'
  AND NEW.description IS NOT NULL
BEGIN
  UPDATE paths
  SET
    registration_method = 'manual'
  WHERE path_pk = NEW.path_pk;
END;

-- +goose StatementEnd

CREATE TABLE path_tags (
  path_pk INTEGER NOT NULL REFERENCES paths(path_pk) ON DELETE CASCADE,
  key TEXT NOT NULL CONSTRAINT path_tags_key CHECK (length(key) > 0 AND octet_length(key) <= 128),
  value TEXT NOT NULL CONSTRAINT path_tags_value CHECK (length(value) > 0),
  PRIMARY KEY (path_pk, key)
) STRICT, WITHOUT ROWID;

CREATE INDEX path_tags_key_path_idx
ON path_tags(key, path_pk);

-- +goose StatementBegin

CREATE TRIGGER path_tags_promote
AFTER INSERT ON path_tags
WHEN NEW.key NOT GLOB 'varve.*'
BEGIN
  UPDATE paths
  SET
    registration_method = 'manual'
  WHERE path_pk = NEW.path_pk
    AND registration_method <> 'manual';
END;

-- +goose StatementEnd

CREATE TABLE path_attributes (
  path_pk INTEGER NOT NULL REFERENCES paths(path_pk) ON DELETE CASCADE,
  key TEXT NOT NULL CONSTRAINT path_attributes_key CHECK (length(key) > 0 AND octet_length(key) <= 128),
  kind TEXT NOT NULL CONSTRAINT path_attributes_kind CHECK (kind IN ('s', 'n', 'b', 'm')),
  value TEXT NOT NULL,
  num REAL NULL,
  PRIMARY KEY (path_pk, key, value),
  CONSTRAINT path_attributes_num_kind CHECK ((kind = 'n') = (num IS NOT NULL)),
  CONSTRAINT path_attributes_boolean CHECK (kind <> 'b' OR value IN ('true', 'false')),
  CONSTRAINT path_attributes_member CHECK (kind <> 'm' OR (value <> '' AND octet_length(value) <= 1024))
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX path_attributes_scalar_key_idx
ON path_attributes(path_pk, key)
WHERE kind <> 'm';

CREATE INDEX path_attributes_key_value_idx
ON path_attributes(key, value, kind);

CREATE INDEX path_attributes_key_num_idx
ON path_attributes(key, num)
WHERE num IS NOT NULL;

-- +goose StatementBegin

CREATE TRIGGER path_attributes_promote
AFTER INSERT ON path_attributes
WHEN NEW.key NOT GLOB 'varve.*'
BEGIN
  UPDATE paths
  SET
    registration_method = 'manual'
  WHERE path_pk = NEW.path_pk
    AND registration_method <> 'manual';
END;

-- +goose StatementEnd

CREATE TABLE path_own_classes (
  path_pk INTEGER NOT NULL REFERENCES paths(path_pk) ON DELETE CASCADE,
  storage_class TEXT NOT NULL,
  object_count INTEGER NOT NULL CONSTRAINT path_own_classes_object_count CHECK (object_count > 0),
  size_bytes INTEGER NOT NULL CONSTRAINT path_own_classes_size_bytes CHECK (size_bytes >= 0),
  unsized_objects INTEGER NOT NULL CONSTRAINT path_own_classes_unsized_objects CHECK (unsized_objects >= 0 AND unsized_objects <= object_count),
  billable_bytes INTEGER NOT NULL CONSTRAINT path_own_classes_billable_bytes CHECK (billable_bytes >= size_bytes),
  objects_at_minimum INTEGER NOT NULL CONSTRAINT path_own_classes_objects_at_minimum CHECK (objects_at_minimum >= 0 AND objects_at_minimum <= object_count - unsized_objects),
  minimum_bytes INTEGER NOT NULL CONSTRAINT path_own_classes_minimum_bytes CHECK (minimum_bytes >= 0),
  PRIMARY KEY (path_pk, storage_class)
) STRICT, WITHOUT ROWID;

CREATE TABLE path_profiles (
  path_pk INTEGER PRIMARY KEY REFERENCES paths(path_pk) ON DELETE CASCADE,
  inventory_id BLOB NOT NULL CONSTRAINT path_profiles_inventory_id CHECK (length(inventory_id) = 12),
  profile_version INTEGER NOT NULL CONSTRAINT path_profiles_profile_version CHECK (profile_version >= 1),
  producer TEXT NOT NULL CONSTRAINT path_profiles_producer CHECK (length(producer) > 0),
  profile BLOB NOT NULL CONSTRAINT path_profiles_profile CHECK (
    length(profile) >= 2
    AND substr(profile, 1, 1) IN (X'00', X'01')
  ),
  patterns BLOB CONSTRAINT path_profiles_patterns CHECK (
    patterns IS NULL
    OR (
      length(patterns) >= 2
      AND substr(patterns, 1, 1) IN (X'00', X'01')
    )
  )
) STRICT;

CREATE TABLE path_pattern_rules (
  path_pk INTEGER PRIMARY KEY REFERENCES paths(path_pk) ON DELETE CASCADE,
  rules_format INTEGER NOT NULL CONSTRAINT path_pattern_rules_rules_format CHECK (rules_format >= 1),
  rules BLOB NOT NULL CONSTRAINT path_pattern_rules_rules CHECK (
    length(rules) >= 2
    AND substr(rules, 1, 1) IN (X'00', X'01')
  )
) STRICT;
