-- +goose Up
-- +goose NO TRANSACTION

-- A client can list a storage and send the listing to the record
-- (commitInventory). An inventory can so be received: Varve keeps its files
-- in its folder of the home, as it keeps a managed one's. Its row has no
-- location, and the commit that recorded it is named by its key. An
-- inventory has an origin, who made the listing, and a Bucket has a reader,
-- who reads it. Every Bucket recorded before this migration is read by the
-- server, as it was.
--
-- SQLite cannot change a CHECK constraint in place, so inventories is
-- rebuilt as migration 2 rebuilt it: created anew, filled from the old
-- table, which is dropped, and renamed. Dropping a table that others refer
-- to needs foreign keys off, and that pragma does nothing inside a
-- transaction: hence NO TRANSACTION, and one transaction of the
-- migration's own. The copies keep every row and key.
--
-- The migration is safe to apply again. Goose writes the version row only
-- after the COMMIT, so a process that stops between the two leaves the
-- record changed but at version 6. The next open applies the migration
-- once more, to the same rows. bucket_bindings is rebuilt too for that
-- reason: a column added in place could not be added again.

PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE inventories_new (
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
      'canceling',
      'interrupted',
      'failed',
      'canceled',
      'completed'
    )
  ),
  -- The existing lister uses these phases within the public statuses.
  engine_phase TEXT CHECK (
    engine_phase IS NULL
    OR (engine_phase IN ('requested', 'starting') AND status = 'pending')
    OR (engine_phase = 'importing' AND status IN ('running', 'canceling'))
  ),
  engine_status TEXT GENERATED ALWAYS AS (coalesce(engine_phase, status)) VIRTUAL NOT NULL,
  scope_prefix TEXT,
  auth_mode TEXT CHECK (auth_mode IN ('anonymous', 'signed')),
  attempt INTEGER CHECK (attempt >= 1),
  requested_at TEXT,
  imported_at TEXT,
  ownership TEXT NOT NULL CHECK (ownership IN ('managed', 'external', 'received')),
  location TEXT,
  snapshot BLOB NOT NULL DEFAULT X'',
  -- How an imported listing was found to be of its storage, when that was
  -- by less than its whole identity; null for every other inventory.
  storage_match TEXT CHECK (
    storage_match IS NULL
    OR (storage_match = 'name_only' AND ownership IN ('external', 'received'))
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
  -- Who made the listing (Inventory.origin). It never changes. ownership
  -- says whose its files are.
  origin TEXT NOT NULL DEFAULT 'server' CHECK (origin IN ('server', 'client', 'imported')),
  -- What names the commit that recorded a listing Varve copied, one for
  -- each of a storage's; null for every other inventory.
  commit_key TEXT CHECK (commit_key IS NULL OR length(commit_key) = 64),
  -- The manifest digest the listing was committed with, which stays when a
  -- refresh changes manifest_sha256; null for one the server made.
  committed_manifest_sha256 TEXT CHECK (
    committed_manifest_sha256 IS NULL
    OR length(committed_manifest_sha256) = 64
  ),
  -- Where an imported listing was before Varve copied it, as the client
  -- said; null when it did not say, and for every other inventory.
  imported_from TEXT CHECK (imported_from IS NULL OR origin = 'imported'),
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
  -- An external inventory records where its listing is. A received one's
  -- files are in its folder of the home, which its IDs name, as a managed
  -- one's are.
  CHECK (
    ownership = 'managed'
    OR (
      imported_at IS NOT NULL
      AND manifest_sha256 IS NOT NULL
      AND (location IS NOT NULL) = (ownership = 'external')
    )
  ),
  CHECK (
    ownership = 'external'
    OR length(snapshot) = 0
  )
) STRICT;

INSERT INTO inventories_new (
  inventory_pk,
  id,
  storage_pk,
  interruption_reason,
  status,
  engine_phase,
  scope_prefix,
  auth_mode,
  attempt,
  requested_at,
  imported_at,
  ownership,
  location,
  snapshot,
  storage_match,
  attempt_started_at,
  settled_at,
  cancel_requested_at,
  launch_options,
  resupply,
  progress_phase,
  progress_entries_listed,
  progress_entries_retained,
  progress_object_bytes_listed,
  progress_allocated_bytes,
  progress_as_of,
  listing_error,
  coverage,
  object_count,
  total_bytes,
  allocated_bytes,
  unsized_files,
  unmeasured_entries,
  observed_from,
  observed_through,
  unread_entries_only,
  manifest_sha256,
  volume_id_kind,
  volume_id_value,
  dataset_bytes,
  artifact_state,
  use_error,
  use_error_details,
  origin,
  committed_manifest_sha256
)
SELECT
  inventory_pk,
  id,
  storage_pk,
  interruption_reason,
  status,
  engine_phase,
  scope_prefix,
  auth_mode,
  attempt,
  requested_at,
  imported_at,
  ownership,
  location,
  snapshot,
  storage_match,
  attempt_started_at,
  settled_at,
  cancel_requested_at,
  launch_options,
  resupply,
  progress_phase,
  progress_entries_listed,
  progress_entries_retained,
  progress_object_bytes_listed,
  progress_allocated_bytes,
  progress_as_of,
  listing_error,
  coverage,
  object_count,
  total_bytes,
  allocated_bytes,
  unsized_files,
  unmeasured_entries,
  observed_from,
  observed_through,
  unread_entries_only,
  manifest_sha256,
  volume_id_kind,
  volume_id_value,
  dataset_bytes,
  artifact_state,
  use_error,
  use_error_details,
  CASE ownership
    WHEN 'external' THEN 'imported'
    ELSE 'server'
  END,
  CASE ownership
    WHEN 'external' THEN manifest_sha256
  END
FROM inventories;

DROP TABLE inventories;

ALTER TABLE inventories_new RENAME TO inventories;

CREATE INDEX inventories_storage_idx
ON inventories(storage_pk, inventory_pk);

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
ON inventories(coalesce(requested_at, imported_at) DESC, id DESC);

CREATE INDEX inventories_storage_created_idx
ON inventories(storage_pk, coalesce(requested_at, imported_at) DESC, id DESC);

CREATE UNIQUE INDEX inventories_commit_key_idx
ON inventories(storage_pk, commit_key)
WHERE commit_key IS NOT NULL;

CREATE TABLE bucket_bindings_new (
  storage_pk INTEGER PRIMARY KEY REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  provider TEXT NOT NULL,
  namespace TEXT NOT NULL,
  bucket_name TEXT NOT NULL,
  cloud_account_pk INTEGER NULL REFERENCES cloud_accounts(cloud_account_pk),
  settings TEXT NOT NULL CHECK (json_valid(settings)),
  -- Who reads the Bucket: the server, or the client that runs the
  -- command, with its own credentials, which sends the server what it read.
  reader TEXT NOT NULL DEFAULT 'server' CHECK (reader IN ('client', 'server')),
  UNIQUE (provider, namespace, bucket_name)
) STRICT;

INSERT INTO bucket_bindings_new (
  storage_pk,
  provider,
  namespace,
  bucket_name,
  cloud_account_pk,
  settings
)
SELECT
  storage_pk,
  provider,
  namespace,
  bucket_name,
  cloud_account_pk,
  settings
FROM bucket_bindings;

DROP TABLE bucket_bindings;

ALTER TABLE bucket_bindings_new RENAME TO bucket_bindings;

CREATE INDEX bucket_bindings_cloud_account_idx
ON bucket_bindings(cloud_account_pk);

COMMIT;

PRAGMA foreign_keys = ON;
