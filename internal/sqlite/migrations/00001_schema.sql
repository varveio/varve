-- +goose Up

PRAGMA application_id = 1448236593;
PRAGMA user_version = 3;

-- A column of type INTEGER whose name ends in _at, _from or _through is a time:
-- the microseconds since the Unix epoch in UTC, in the years 1 to 9999. A
-- column whose name ends in _sha256 or _key and has type BLOB is the 32 bytes
-- of a SHA-256.
--
-- A JSON object that names settings, tags or attributes holds no null and no
-- key twice: merged into an empty object (json_patch) it is itself.
--
-- A description or tag value holds no control character but a tab and a line
-- break (the GLOB classes below: U+0001 to U+0008, U+000B to U+001F, U+007F to
-- U+009F). U+0000 is checked in the bytes, as SQLite reads a text up to it. The
-- code checks the values within the tags of a machine or cloud account.

CREATE TABLE machines (
  machine_pk INTEGER PRIMARY KEY,
  machine_id BLOB NOT NULL UNIQUE CONSTRAINT machines_id_len CHECK (length(machine_id) = 12),
  slug TEXT NOT NULL UNIQUE CONSTRAINT machines_slug_nonempty CHECK (length(slug) > 0),
  description TEXT CONSTRAINT machines_description CHECK (
    octet_length(description) BETWEEN 1 AND 4096
    AND instr(CAST(description AS BLOB), X'00') = 0
    AND description NOT GLOB '*[' || char(1, 45, 8, 11, 45, 31, 127, 45, 159) || ']*'
  ),
  tags TEXT NOT NULL DEFAULT '{}' CONSTRAINT machines_tags_object CHECK (json_valid(tags) AND json_type(tags) = 'object' AND json_patch('{}', tags) = json(tags)),
  created_at INTEGER NOT NULL CONSTRAINT machines_created_at CHECK (created_at BETWEEN -62135596800000000 AND 253402300799999999),
  updated_at INTEGER NOT NULL CONSTRAINT machines_updated_at CHECK (updated_at BETWEEN -62135596800000000 AND 253402300799999999)
) STRICT;

CREATE TABLE record_machine (
  singleton INTEGER PRIMARY KEY CONSTRAINT record_machine_one_row CHECK (singleton = 1),
  machine_pk INTEGER NOT NULL REFERENCES machines(machine_pk) ON DELETE RESTRICT
) STRICT;

CREATE TABLE cloud_accounts (
  cloud_account_pk INTEGER PRIMARY KEY,
  cloud_account_id BLOB NOT NULL UNIQUE CONSTRAINT cloud_accounts_id_len CHECK (length(cloud_account_id) = 12),
  slug TEXT NOT NULL UNIQUE CONSTRAINT cloud_accounts_slug_nonempty CHECK (length(slug) > 0),
  display_name TEXT NOT NULL CONSTRAINT cloud_accounts_display_name_nonempty CHECK (length(display_name) > 0),
  cloud_provider TEXT NOT NULL CONSTRAINT cloud_accounts_provider_nonempty CHECK (length(cloud_provider) > 0), -- aws, gcp, azure, ...
  provider_account_id TEXT CONSTRAINT cloud_accounts_provider_account_id_nonempty CHECK (length(provider_account_id) > 0),
  description TEXT CONSTRAINT cloud_accounts_description CHECK (
    octet_length(description) BETWEEN 1 AND 4096
    AND instr(CAST(description AS BLOB), X'00') = 0
    AND description NOT GLOB '*[' || char(1, 45, 8, 11, 45, 31, 127, 45, 159) || ']*'
  ),
  tags TEXT NOT NULL DEFAULT '{}' CONSTRAINT cloud_accounts_tags_object CHECK (json_valid(tags) AND json_type(tags) = 'object' AND json_patch('{}', tags) = json(tags)),
  account_settings TEXT NOT NULL DEFAULT '{}' CONSTRAINT cloud_accounts_settings_object CHECK (json_valid(account_settings) AND json_type(account_settings) = 'object' AND json_patch('{}', account_settings) = json(account_settings)),
  created_at INTEGER NOT NULL CONSTRAINT cloud_accounts_created_at CHECK (created_at BETWEEN -62135596800000000 AND 253402300799999999),
  updated_at INTEGER NOT NULL CONSTRAINT cloud_accounts_updated_at CHECK (updated_at BETWEEN -62135596800000000 AND 253402300799999999),
  UNIQUE (cloud_provider, provider_account_id)
) STRICT;

-- A storage: a Filesystem of a machine, one reached over a protocol, or a
-- Bucket. The database enforces what a storage is, which columns its kind has
-- and that it stays the same storage. What a provider allows is the code's to
-- check, because it changes: URI normalization, which account fits which
-- protocol, partition names, and the names and values of options.
CREATE TABLE storages (
  storage_pk INTEGER PRIMARY KEY,
  storage_id BLOB NOT NULL UNIQUE CONSTRAINT storages_id_len CHECK (length(storage_id) = 12),
  slug TEXT CONSTRAINT storages_slug_nonempty CHECK (slug IS NULL OR length(slug) > 0),
  kind TEXT NOT NULL CONSTRAINT storages_kind CHECK (kind IN ('machine_filesystem', 'remote_filesystem', 'bucket')),
  -- the public two-valued kind (ids fs_/bk_, API resource kind) derived, not stored
  resource_kind TEXT GENERATED ALWAYS AS (CASE kind WHEN 'bucket' THEN 'bucket' WHEN 'machine_filesystem' THEN 'filesystem' WHEN 'remote_filesystem' THEN 'filesystem' END) VIRTUAL NOT NULL,
  created_at INTEGER NOT NULL CONSTRAINT storages_created_at CHECK (created_at BETWEEN -62135596800000000 AND 253402300799999999),
  updated_at INTEGER NOT NULL CONSTRAINT storages_updated_at CHECK (updated_at BETWEEN -62135596800000000 AND 253402300799999999),
  live_listing INTEGER NOT NULL DEFAULT 1 CONSTRAINT storages_live_listing_bool CHECK (live_listing IN (0, 1)),
  inventory_retention TEXT NOT NULL DEFAULT 'two' CONSTRAINT storages_retention CHECK (inventory_retention IN ('latest', 'two', 'all')),
  registration_generation INTEGER NOT NULL DEFAULT 0 CONSTRAINT storages_generation_nonneg CHECK (registration_generation >= 0),
  attributes TEXT NOT NULL DEFAULT '{}' CONSTRAINT storages_attributes_object CHECK (json_valid(attributes) AND json_type(attributes) = 'object' AND json_patch('{}', attributes) = json(attributes)),

  -- filesystems (both kinds): where it is. file:// URI for a machine filesystem, e.g. hdfs://nn/path for a remote one
  filesystem_uri TEXT,

  -- machine filesystems only
  machine_pk INTEGER REFERENCES machines(machine_pk) ON DELETE RESTRICT,
  display_mount_uri TEXT,                    -- only when the spelling to show differs (Windows share letter case)
  marker_required INTEGER CONSTRAINT storages_marker_bool CHECK (marker_required IN (0, 1)),
  -- {"root": "/", "firmlinks": [...]} and nothing else; the code checks each firmlink
  boot_volume_group TEXT CONSTRAINT storages_boot_group_shape CHECK (boot_volume_group IS NULL OR (
    json_valid(boot_volume_group)
    AND json_extract(boot_volume_group, '$.root') IS '/'
    AND json_type(boot_volume_group, '$.firmlinks') IS 'array'
    AND json_remove(boot_volume_group, '$.root', '$.firmlinks') = '{}'
  )),
  registered_volume_id_kind TEXT,
  registered_volume_id_value TEXT,

  -- reached over a protocol (remote filesystems and buckets)
  protocol TEXT,                             -- s3, gcs, azure_blob, vercel_blob, hdfs, external, ... (open vocabulary; r2 and b2 are spellings of s3)
  options TEXT CONSTRAINT storages_options_object CHECK (options IS NULL OR (json_valid(options) AND json_type(options) = 'object' AND json_patch('{}', options) = json(options))),
  reader TEXT CONSTRAINT storages_reader CHECK (reader IN ('client', 'server')),

  -- buckets only
  bucket_namespace TEXT,                     -- S3 partition or custom endpoint, Azure storage account, ...
  bucket_name TEXT,
  anonymous INTEGER CONSTRAINT storages_anonymous_bool CHECK (anonymous IN (0, 1)),
  cloud_account_pk INTEGER REFERENCES cloud_accounts(cloud_account_pk) ON DELETE RESTRICT,
  pricing_settings TEXT CONSTRAINT storages_pricing_object CHECK (pricing_settings IS NULL OR (json_valid(pricing_settings) AND json_type(pricing_settings) = 'object' AND json_patch('{}', pricing_settings) = json(pricing_settings))),

  -- each column is set exactly when its kind says so
  CONSTRAINT storages_slug_required CHECK (kind = 'machine_filesystem' OR slug IS NOT NULL),
  CONSTRAINT storages_fs_uri_iff_filesystem CHECK ((filesystem_uri IS NOT NULL) = (kind <> 'bucket')),
  CONSTRAINT storages_machine_iff_machine_fs CHECK ((machine_pk IS NOT NULL) = (kind = 'machine_filesystem')),
  CONSTRAINT storages_marker_iff_machine_fs CHECK ((marker_required IS NOT NULL) = (kind = 'machine_filesystem')),
  CONSTRAINT storages_machine_only_columns CHECK (kind = 'machine_filesystem' OR (display_mount_uri IS NULL AND boot_volume_group IS NULL AND registered_volume_id_kind IS NULL AND registered_volume_id_value IS NULL)),
  CONSTRAINT storages_volume_id_pair CHECK ((registered_volume_id_kind IS NULL) = (registered_volume_id_value IS NULL)),
  CONSTRAINT storages_protocol_iff_not_machine_fs CHECK ((protocol IS NOT NULL) = (kind <> 'machine_filesystem')),
  CONSTRAINT storages_options_iff_protocol CHECK ((options IS NOT NULL) = (protocol IS NOT NULL)),
  -- an import-only ("external") filesystem has no reader and no options; every other remote filesystem and every bucket has a reader
  CONSTRAINT storages_reader_rule CHECK ((reader IS NULL) = (kind = 'machine_filesystem' OR protocol IS 'external')),
  CONSTRAINT storages_external_rule CHECK (protocol IS NOT 'external' OR (kind = 'remote_filesystem' AND json(options) = '{}')),
  CONSTRAINT storages_bucket_identity_iff_bucket CHECK ((bucket_namespace IS NOT NULL) = (kind = 'bucket') AND (bucket_name IS NOT NULL) = (kind = 'bucket')),
  CONSTRAINT storages_anonymous_iff_bucket CHECK ((anonymous IS NOT NULL) = (kind = 'bucket')),
  CONSTRAINT storages_bucket_only_columns CHECK (kind = 'bucket' OR (cloud_account_pk IS NULL AND pricing_settings IS NULL)),
  CONSTRAINT storages_anonymous_has_no_account CHECK (anonymous IS NOT 1 OR cloud_account_pk IS NULL),
  CONSTRAINT storages_texts_nonempty CHECK ('' NOT IN (coalesce(filesystem_uri,'x'), coalesce(display_mount_uri,'x'), coalesce(protocol,'x'), coalesce(bucket_namespace,'x'), coalesce(bucket_name,'x'), coalesce(registered_volume_id_kind,'x'), coalesce(registered_volume_id_value,'x'))),
  -- a machine filesystem's address is a file: URI and nothing else's is
  CONSTRAINT storages_file_uri_iff_machine_fs CHECK (kind = 'bucket' OR (kind = 'machine_filesystem') = (lower(filesystem_uri) GLOB 'file://*')),
  CONSTRAINT storages_display_uri_differs CHECK (display_mount_uri IS NULL OR (lower(display_mount_uri) GLOB 'file://*' AND display_mount_uri <> filesystem_uri)),
  -- a custom endpoint is the bucket's namespace, and such a bucket belongs to no cloud account
  CONSTRAINT storages_endpoint_is_namespace CHECK (json_extract(options, '$.endpoint_url') IS NULL OR (cloud_account_pk IS NULL AND (kind <> 'bucket' OR bucket_namespace = json_extract(options, '$.endpoint_url'))))
) STRICT;

-- Identity: one unique index per kind. An index, unlike a UNIQUE constraint of the table, can be dropped and made again without a rebuild.
CREATE UNIQUE INDEX storages_slug_idx ON storages(slug) WHERE slug IS NOT NULL;
CREATE UNIQUE INDEX storages_machine_place_idx ON storages(machine_pk, filesystem_uri) WHERE kind = 'machine_filesystem';
CREATE UNIQUE INDEX storages_remote_place_idx ON storages(filesystem_uri) WHERE kind = 'remote_filesystem';
CREATE UNIQUE INDEX storages_bucket_idx ON storages(protocol, bucket_namespace, bucket_name) WHERE kind = 'bucket';
-- at most one root per machine: a boot volume group or file:///, never both
CREATE UNIQUE INDEX storages_machine_root_idx ON storages(machine_pk) WHERE boot_volume_group IS NOT NULL OR filesystem_uri = 'file:///';
CREATE INDEX storages_cloud_account_idx ON storages(cloud_account_pk) WHERE cloud_account_pk IS NOT NULL;

-- What a storage is never changes: its id, kind, protocol and bucket identity; a slug or a required marker is never taken away.

-- +goose StatementBegin

CREATE TRIGGER storages_identity_fixed
BEFORE UPDATE ON storages
WHEN NEW.storage_pk IS NOT OLD.storage_pk OR NEW.storage_id IS NOT OLD.storage_id OR NEW.kind IS NOT OLD.kind
  OR NEW.protocol IS NOT OLD.protocol OR NEW.bucket_namespace IS NOT OLD.bucket_namespace OR NEW.bucket_name IS NOT OLD.bucket_name
  OR (OLD.kind = 'remote_filesystem' AND NEW.filesystem_uri IS NOT OLD.filesystem_uri)
  OR (OLD.slug IS NOT NULL AND NEW.slug IS NULL) OR (OLD.marker_required = 1 AND NEW.marker_required IS NOT 1)
BEGIN
  SELECT RAISE(ABORT, 'a storage never changes its id, kind or identity');
END;

-- +goose StatementEnd

-- A write may never replace another storage (INSERT OR REPLACE / UPDATE OR REPLACE would delete it and cascade to its paths).

-- +goose StatementBegin

CREATE TRIGGER storages_never_replaced_insert
BEFORE INSERT ON storages
WHEN EXISTS (SELECT 1 FROM storages WHERE storage_pk = NEW.storage_pk OR storage_id = NEW.storage_id OR slug = NEW.slug
  OR (kind = 'machine_filesystem' AND machine_pk = NEW.machine_pk AND filesystem_uri = NEW.filesystem_uri)
  OR (kind = 'remote_filesystem' AND NEW.kind = 'remote_filesystem' AND filesystem_uri = NEW.filesystem_uri)
  OR (kind = 'bucket' AND protocol = NEW.protocol AND bucket_namespace = NEW.bucket_namespace AND bucket_name = NEW.bucket_name))
BEGIN
  SELECT RAISE(ABORT, 'storage already present');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER storages_never_replaced_update
BEFORE UPDATE OF slug, filesystem_uri, machine_pk ON storages
WHEN EXISTS (SELECT 1 FROM storages WHERE storage_pk <> OLD.storage_pk AND (slug = NEW.slug
  OR (kind = 'machine_filesystem' AND machine_pk = NEW.machine_pk AND filesystem_uri = NEW.filesystem_uri)))
BEGIN
  SELECT RAISE(ABORT, 'another storage has this slug or place');
END;

-- +goose StatementEnd

-- The record's own machine is set once.

-- +goose StatementBegin

CREATE TRIGGER record_machine_fixed
BEFORE UPDATE ON record_machine
WHEN NEW.machine_pk IS NOT OLD.machine_pk
BEGIN
  SELECT RAISE(ABORT, 'the record machine cannot change');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER record_machine_kept
BEFORE DELETE ON record_machine
BEGIN
  SELECT RAISE(ABORT, 'the record machine cannot be cleared');
END;

-- +goose StatementEnd

-- Machines and storages share one namespace of slugs and of ids.

-- +goose StatementBegin

CREATE TRIGGER machines_shared_names_insert
BEFORE INSERT ON machines
WHEN EXISTS (SELECT 1 FROM storages WHERE slug = NEW.slug OR storage_id = NEW.machine_id)
BEGIN
  SELECT RAISE(ABORT, 'slug or id already in use by a storage');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER machines_shared_names_update
BEFORE UPDATE OF slug, machine_id ON machines
WHEN NEW.machine_id IS NOT OLD.machine_id OR EXISTS (SELECT 1 FROM storages WHERE slug = NEW.slug)
BEGIN
  SELECT RAISE(ABORT, 'slug already in use by a storage, or the machine id changed');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER storages_shared_names_insert
BEFORE INSERT ON storages
WHEN EXISTS (SELECT 1 FROM machines WHERE slug = NEW.slug OR machine_id = NEW.storage_id)
BEGIN
  SELECT RAISE(ABORT, 'slug or id already in use by a machine');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER storages_shared_names_update
BEFORE UPDATE OF slug ON storages
WHEN EXISTS (SELECT 1 FROM machines WHERE slug = NEW.slug)
BEGIN
  SELECT RAISE(ABORT, 'slug already in use by a machine');
END;

-- +goose StatementEnd

CREATE TABLE inventories (
  inventory_pk INTEGER PRIMARY KEY,
  inventory_id BLOB NOT NULL UNIQUE CONSTRAINT inventories_inventory_id CHECK (length(inventory_id) = 12),
  storage_pk INTEGER NOT NULL REFERENCES storages(storage_pk) ON DELETE CASCADE,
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
  -- A step within the status that a reader is shown: the lister of a pending
  -- attempt is starting.
  engine_phase TEXT CONSTRAINT inventories_engine_phase CHECK (
    engine_phase IS NULL
    OR (engine_phase = 'starting' AND status = 'pending')
  ),
  scope_prefix TEXT,
  auth_mode TEXT CONSTRAINT inventories_auth_mode CHECK (auth_mode IN ('anonymous', 'signed')),
  attempt INTEGER CONSTRAINT inventories_attempt CHECK (attempt >= 1),
  -- When the listing was requested or, of an imported one, recorded.
  created_at INTEGER NOT NULL CONSTRAINT inventories_created_at CHECK (created_at BETWEEN -62135596800000000 AND 253402300799999999),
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
  finished_at INTEGER CONSTRAINT inventories_finished_at CHECK (finished_at BETWEEN -62135596800000000 AND 253402300799999999),
  cancel_requested_at INTEGER CONSTRAINT inventories_cancel_requested_at CHECK (cancel_requested_at BETWEEN -62135596800000000 AND 253402300799999999),
  listing_error TEXT CONSTRAINT inventories_listing_error CHECK (
    CASE
      WHEN listing_error IS NULL THEN 1
      WHEN json_valid(listing_error) THEN json_type(listing_error) = 'object'
      ELSE 0
    END
  ),
  coverage TEXT CONSTRAINT inventories_coverage CHECK (coverage IN ('full', 'truncated')),
  file_count INTEGER CONSTRAINT inventories_file_count CHECK (file_count >= 0),
  size_bytes INTEGER CONSTRAINT inventories_size_bytes CHECK (size_bytes >= 0),
  allocated_bytes INTEGER CONSTRAINT inventories_allocated_bytes CHECK (
    allocated_bytes IS NULL
    OR (typeof(allocated_bytes) = 'integer' AND allocated_bytes >= 0)
  ),
  -- The files of the result whose length, and the entries whose space on
  -- disk, the listing does not record; 0 without a result.
  unsized_files INTEGER NOT NULL DEFAULT 0 CONSTRAINT inventories_unsized_files CHECK (unsized_files >= 0),
  unmeasured_entries INTEGER NOT NULL DEFAULT 0 CONSTRAINT inventories_unmeasured_entries CHECK (unmeasured_entries >= 0),
  observed_from INTEGER CONSTRAINT inventories_observed_from CHECK (observed_from BETWEEN -62135596800000000 AND 253402300799999999),
  observed_at INTEGER CONSTRAINT inventories_observed_at CHECK (observed_at BETWEEN -62135596800000000 AND 253402300799999999),
  unread_entries_only INTEGER CONSTRAINT inventories_unread_entries_only CHECK (unread_entries_only IS NULL OR (unread_entries_only > 0 AND coverage IS 'truncated')),
  manifest_sha256 BLOB CONSTRAINT inventories_manifest_sha256 CHECK (manifest_sha256 IS NULL OR length(manifest_sha256) = 32),
  volume_id_kind TEXT,
  volume_id_value TEXT CONSTRAINT inventories_volume_id_pair CHECK (
    (volume_id_kind IS NULL) = (volume_id_value IS NULL)
    AND (volume_id_kind IS NULL OR (ownership = 'managed' AND coverage IS NOT NULL))
  ),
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
      AND (observed_at IS NULL OR observed_from IS observed_at)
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
  -- When the manifest was published, and the space of the filesystem that
  -- holds the root as the listing measured it: read from the listing when
  -- the inventory is put in use, and null until then.
  published_at INTEGER CONSTRAINT inventories_published_at CHECK (published_at BETWEEN -62135596800000000 AND 253402300799999999),
  filesystem_total_bytes INTEGER CONSTRAINT inventories_filesystem_total_bytes CHECK (filesystem_total_bytes > 0),
  filesystem_free_bytes INTEGER CONSTRAINT inventories_filesystem_free_bytes CHECK (filesystem_free_bytes >= 0),
  filesystem_available_bytes INTEGER CONSTRAINT inventories_filesystem_available_bytes CHECK (filesystem_available_bytes >= 0),
  filesystem_measured_at INTEGER CONSTRAINT inventories_filesystem_measured_at CHECK (filesystem_measured_at BETWEEN -62135596800000000 AND 253402300799999999),
  -- What inventory_selections refers to: it can name no other version than the
  -- one here, nor an inventory without a manifest, one not completed.
  UNIQUE (storage_pk, inventory_pk, manifest_sha256),
  -- A completed inventory has a result, and no other has any part of one.
  CONSTRAINT inventories_completed_has_result CHECK (
    (status = 'completed') = (coverage IS NOT NULL)
    AND (status = 'completed') = (manifest_sha256 IS NOT NULL)
    AND (status = 'completed') = (observed_at IS NOT NULL)
  ),
  CONSTRAINT inventories_result_when_completed CHECK (
    status = 'completed'
    OR (
      file_count IS NULL
      AND size_bytes IS NULL
      AND allocated_bytes IS NULL
      AND unsized_files = 0
      AND unmeasured_entries = 0
      AND hierarchical_namespace IS NULL
      AND published_at IS NULL
      AND filesystem_total_bytes IS NULL
      AND use_error IS NULL
    )
  ),
  CONSTRAINT inventories_use_error_details_need_error CHECK (use_error_details IS NULL OR use_error IS NOT NULL),
  CONSTRAINT inventories_interruption CHECK (interruption_reason IS NULL OR status = 'interrupted'),
  CONSTRAINT inventories_failure CHECK ((status = 'failed') = (listing_error IS NOT NULL)),
  CONSTRAINT inventories_finished CHECK (
    (status IN ('pending', 'running', 'canceling')) = (finished_at IS NULL)
  ),
  CONSTRAINT inventories_attempt_started CHECK (
    (status <> 'pending' OR attempt_started_at IS NULL)
    AND (status <> 'running' OR attempt_started_at IS NOT NULL)
  ),
  CONSTRAINT inventories_cancel_requested CHECK (
    (status NOT IN ('pending', 'running') OR cancel_requested_at IS NULL)
    AND (status <> 'canceling' OR cancel_requested_at IS NOT NULL)
  ),
  CONSTRAINT inventories_filesystem_space CHECK (
    (filesystem_total_bytes IS NULL) = (filesystem_free_bytes IS NULL)
    AND (filesystem_total_bytes IS NULL) = (filesystem_available_bytes IS NULL)
    AND (filesystem_total_bytes IS NULL) = (filesystem_measured_at IS NULL)
  ),
  -- Varve lists by attempts; an inventory without one was imported, complete.
  CONSTRAINT inventories_imported_or_attempted CHECK (
    (attempt IS NULL) = (auth_mode IS NULL)
    AND (attempt IS NOT NULL OR status = 'completed')
  ),
  -- An external inventory records where its listing is. A received one's
  -- files are in its folder of the home, which its IDs name, as a managed
  -- one's are.
  CONSTRAINT inventories_kept_elsewhere CHECK (
    ownership = 'managed'
    OR (
      attempt IS NULL
      AND status = 'completed'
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
ON inventories(created_at DESC, inventory_id DESC);

CREATE INDEX inventories_storage_created_idx
ON inventories(storage_pk, created_at DESC, inventory_id DESC);

CREATE UNIQUE INDEX inventories_commit_key_idx
ON inventories(storage_pk, commit_key)
WHERE commit_key IS NOT NULL;

-- The inventory a storage has in use, at most one: a completed one of its own,
-- at the manifest the inventory has, which a new version changes in both.
CREATE TABLE inventory_selections (
  storage_pk INTEGER PRIMARY KEY REFERENCES storages(storage_pk) ON DELETE CASCADE,
  inventory_pk INTEGER NOT NULL,
  manifest_sha256 BLOB NOT NULL CONSTRAINT inventory_selections_manifest_sha256 CHECK (length(manifest_sha256) = 32),
  put_in_use_at INTEGER NOT NULL CONSTRAINT inventory_selections_put_in_use_at CHECK (put_in_use_at BETWEEN -62135596800000000 AND 253402300799999999),
  -- The manifest and registration generation the stored totals of the
  -- storage were counted for; both or neither.
  figures_manifest_sha256 BLOB CONSTRAINT inventory_selections_figures_manifest_sha256 CHECK (
    figures_manifest_sha256 IS NULL
    OR length(figures_manifest_sha256) = 32
  ),
  figures_registration_generation INTEGER CONSTRAINT inventory_selections_figures_stamp CHECK (
    (figures_registration_generation IS NULL) = (figures_manifest_sha256 IS NULL)
    AND (figures_registration_generation IS NULL OR figures_registration_generation >= 0)
  ),
  -- The manifest of the inventory in use whose keys the stored profiles hold.
  profiles_manifest_sha256 BLOB CONSTRAINT inventory_selections_profiles_manifest_sha256 CHECK (
    profiles_manifest_sha256 IS NULL
    OR length(profiles_manifest_sha256) = 32
  ),
  -- The manifest stamp written on path observations belonging to the current
  -- version of the storage's inventory in use.
  observation_lineage_sha256 BLOB CONSTRAINT inventory_selections_observation_lineage_sha256 CHECK (
    observation_lineage_sha256 IS NULL
    OR length(observation_lineage_sha256) = 32
  ),
  FOREIGN KEY (storage_pk, inventory_pk, manifest_sha256)
    REFERENCES inventories(storage_pk, inventory_pk, manifest_sha256) ON DELETE NO ACTION ON UPDATE CASCADE
) STRICT;

CREATE TABLE paths (
  path_pk INTEGER PRIMARY KEY AUTOINCREMENT,
  storage_pk INTEGER NOT NULL REFERENCES storages(storage_pk) ON DELETE CASCADE,
  path TEXT NOT NULL COLLATE BINARY CONSTRAINT paths_path CHECK (instr(CAST(path AS BLOB), X'00') = 0),
  description TEXT NULL CONSTRAINT paths_description CHECK (
    octet_length(description) BETWEEN 1 AND 4096
    AND instr(CAST(description AS BLOB), X'00') = 0
    AND description NOT GLOB '*[' || char(1, 45, 8, 11, 45, 31, 127, 45, 159) || ']*'
  ),
  registration_method TEXT NOT NULL DEFAULT 'manual' CONSTRAINT paths_registration_method CHECK (
    registration_method IN ('manual', 'object_count', 'parent')
  ),
  registered_at INTEGER NOT NULL CONSTRAINT paths_registered_at CHECK (registered_at BETWEEN -62135596800000000 AND 253402300799999999),
  updated_at INTEGER NOT NULL CONSTRAINT paths_updated_at CHECK (updated_at BETWEEN -62135596800000000 AND 253402300799999999),
  refresh_generation INTEGER NOT NULL DEFAULT 0 CONSTRAINT paths_refresh_generation CHECK (refresh_generation >= 0),
  -- 1 on the varve home's row when Varve registered it; set only by the
  -- transaction that inserts the row, and never sent on the wire.
  varve_home INTEGER NOT NULL DEFAULT 0 CONSTRAINT paths_varve_home CHECK (varve_home IN (0, 1)),
  -- The totals of the path's own objects, present together.
  own_file_count INTEGER CONSTRAINT paths_own_file_count CHECK (own_file_count >= 0),
  own_size_bytes INTEGER CONSTRAINT paths_own_size_bytes CHECK (own_size_bytes >= 0),
  own_unsized_files INTEGER CONSTRAINT paths_own_unsized_files CHECK (own_unsized_files >= 0),
  own_last_modified_at INTEGER CONSTRAINT paths_own_last_modified_at CHECK (own_last_modified_at BETWEEN -62135596800000000 AND 253402300799999999),
  own_newest_files INTEGER CONSTRAINT paths_own_newest_files CHECK (own_newest_files >= 0),
  -- The current observation: every column null, or those its kind has.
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
  observed_from INTEGER CONSTRAINT paths_observed_from CHECK (observed_from BETWEEN -62135596800000000 AND 253402300799999999),
  observed_at INTEGER CONSTRAINT paths_observed_at CHECK (observed_at BETWEEN -62135596800000000 AND 253402300799999999),
  current_through_at INTEGER CONSTRAINT paths_current_through_at CHECK (current_through_at BETWEEN -62135596800000000 AND 253402300799999999),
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
  CONSTRAINT paths_own_figures_whole CHECK (
    (
      own_file_count IS NULL
      AND own_size_bytes IS NULL
      AND own_unsized_files IS NULL
      AND own_last_modified_at IS NULL
      AND own_newest_files IS NULL
    )
    OR (
      own_file_count IS NOT NULL
      AND own_size_bytes IS NOT NULL
      AND own_unsized_files IS NOT NULL
      AND own_unsized_files <= own_file_count
      AND own_newest_files IS NOT NULL
      AND own_newest_files <= own_file_count
      AND (own_newest_files > 0) = (own_last_modified_at IS NOT NULL)
    )
  ),
  CONSTRAINT paths_observation_whole CHECK (
    (
      observed_at IS NULL
      AND observed_kind IS NULL
      AND observation_coverage IS NULL
      AND observation_source IS NULL
      AND current_through_at IS NULL
      AND observed_from IS NULL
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
      AND current_through_at IS NOT NULL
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

CREATE INDEX paths_automatic_idx
ON paths(storage_pk, path, registration_method)
WHERE registration_method <> 'manual';

-- +goose StatementBegin

CREATE TRIGGER paths_registration_insert
AFTER INSERT ON paths
BEGIN
  UPDATE storages
  SET
    registration_generation = registration_generation + 1
  WHERE storage_pk = NEW.storage_pk;
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER paths_registration_delete
AFTER DELETE ON paths
BEGIN
  UPDATE storages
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

-- +goose StatementBegin

-- A registration names one path of one storage as long as it exists. What
-- belongs to it, by path_pk, belongs to that path.
CREATE TRIGGER paths_identity_fixed
BEFORE UPDATE OF path_pk, storage_pk, path ON paths
WHEN NEW.path_pk <> OLD.path_pk
  OR NEW.storage_pk <> OLD.storage_pk
  OR NEW.path <> OLD.path
BEGIN
  SELECT RAISE(ABORT, 'a registration keeps its storage and path');
END;

-- +goose StatementEnd

-- Nor does a write replace it: INSERT OR REPLACE would delete the row and
-- what belongs to it.

-- +goose StatementBegin

CREATE TRIGGER paths_never_replaced
BEFORE INSERT ON paths
WHEN EXISTS (SELECT 1 FROM paths WHERE storage_pk = NEW.storage_pk AND path = NEW.path)
  OR EXISTS (SELECT 1 FROM paths WHERE path_pk = NEW.path_pk)
BEGIN
  SELECT RAISE(ABORT, 'path already registered');
END;

-- +goose StatementEnd

CREATE TABLE path_tags (
  path_pk INTEGER NOT NULL REFERENCES paths(path_pk) ON DELETE CASCADE,
  key TEXT NOT NULL CONSTRAINT path_tags_key CHECK (
    octet_length(key) BETWEEN 1 AND 128
    AND instr(CAST(key AS BLOB), X'00') = 0
  ),
  value TEXT NOT NULL CONSTRAINT path_tags_value CHECK (
    octet_length(value) BETWEEN 1 AND 2048
    AND instr(CAST(value AS BLOB), X'00') = 0
    AND value NOT GLOB '*[' || char(1, 45, 8, 11, 45, 31, 127, 45, 159) || ']*'
  ),
  PRIMARY KEY (path_pk, key)
) STRICT, WITHOUT ROWID;

CREATE INDEX path_tags_key_value_idx
ON path_tags(key, value, path_pk);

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
  key TEXT NOT NULL CONSTRAINT path_attributes_key CHECK (
    octet_length(key) BETWEEN 1 AND 128
    AND instr(CAST(key AS BLOB), X'00') = 0
  ),
  kind TEXT NOT NULL CONSTRAINT path_attributes_kind CHECK (kind IN ('s', 'n', 'b', 'm')),
  value TEXT NOT NULL CONSTRAINT path_attributes_value CHECK (
    octet_length(value) <= 2048
    AND instr(CAST(value AS BLOB), X'00') = 0
  ),
  numeric_value REAL NULL CONSTRAINT path_attributes_numeric_value_finite CHECK (numeric_value IS NULL OR abs(numeric_value) <= 1.7976931348623157e308),
  PRIMARY KEY (path_pk, key, value),
  CONSTRAINT path_attributes_numeric_value_kind CHECK ((kind = 'n') = (numeric_value IS NOT NULL)),
  CONSTRAINT path_attributes_boolean CHECK (kind <> 'b' OR value IN ('true', 'false')),
  CONSTRAINT path_attributes_member CHECK (kind <> 'm' OR (value <> '' AND octet_length(value) <= 1024))
) STRICT, WITHOUT ROWID;

-- +goose StatementBegin

-- A key of a path holds one scalar or the members of one set.
CREATE TRIGGER path_attributes_one_value
BEFORE INSERT ON path_attributes
WHEN EXISTS (
  SELECT 1
  FROM path_attributes AS other
  WHERE other.path_pk = NEW.path_pk
    AND other.key = NEW.key
    AND (NEW.kind <> 'm' OR other.kind <> 'm')
)
BEGIN
  SELECT RAISE(ABORT, 'an attribute key holds one scalar or one set');
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER path_attributes_one_value_changed
BEFORE UPDATE OF path_pk, key, kind ON path_attributes
WHEN EXISTS (
  SELECT 1
  FROM path_attributes AS other
  WHERE other.path_pk = NEW.path_pk
    AND other.key = NEW.key
    AND (NEW.kind <> 'm' OR other.kind <> 'm')
    AND NOT (other.path_pk = OLD.path_pk AND other.key = OLD.key AND other.value = OLD.value)
)
BEGIN
  SELECT RAISE(ABORT, 'an attribute key holds one scalar or one set');
END;

-- +goose StatementEnd

CREATE INDEX path_attributes_key_value_idx
ON path_attributes(key, value, kind);

CREATE INDEX path_attributes_key_numeric_idx
ON path_attributes(key, numeric_value)
WHERE kind = 'n';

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

CREATE TABLE path_storage_class_totals (
  path_pk INTEGER NOT NULL REFERENCES paths(path_pk) ON DELETE CASCADE,
  storage_class TEXT NOT NULL CONSTRAINT path_storage_class_totals_storage_class CHECK (
    octet_length(storage_class) <= 256
    AND instr(CAST(storage_class AS BLOB), X'00') = 0
  ),
  file_count INTEGER NOT NULL CONSTRAINT path_storage_class_totals_file_count CHECK (file_count > 0),
  size_bytes INTEGER NOT NULL CONSTRAINT path_storage_class_totals_size_bytes CHECK (size_bytes >= 0),
  unsized_files INTEGER NOT NULL CONSTRAINT path_storage_class_totals_unsized_files CHECK (unsized_files >= 0 AND unsized_files <= file_count),
  billable_bytes INTEGER NOT NULL CONSTRAINT path_storage_class_totals_billable_bytes CHECK (billable_bytes >= size_bytes),
  files_at_minimum INTEGER NOT NULL CONSTRAINT path_storage_class_totals_files_at_minimum CHECK (files_at_minimum >= 0 AND files_at_minimum <= file_count - unsized_files),
  class_minimum_bytes INTEGER NOT NULL CONSTRAINT path_storage_class_totals_class_minimum_bytes CHECK (class_minimum_bytes >= 0),
  PRIMARY KEY (path_pk, storage_class)
) STRICT, WITHOUT ROWID;

-- The profiles of the inventory in use, at the manifest that
-- inventory_selections.profiles_manifest_sha256 names.
CREATE TABLE path_profiles (
  path_pk INTEGER PRIMARY KEY REFERENCES paths(path_pk) ON DELETE CASCADE,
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
