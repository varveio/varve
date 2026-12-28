-- +goose NO TRANSACTION
-- +goose Up

PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE storage_resources_v2 (
  storage_pk INTEGER PRIMARY KEY,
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
    AND (volume_id_kind IS NULL OR (resource_kind = 'filesystem' AND machine_pk IS NOT NULL))
  ),
  inventory_retention TEXT NOT NULL DEFAULT 'two' CHECK (inventory_retention IN ('latest', 'two', 'all')),
  registration_generation INTEGER NOT NULL DEFAULT 0 CHECK (registration_generation >= 0),
  attributes TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(attributes) AND json_type(attributes) = 'object'),
  UNIQUE (storage_id),
  CHECK (slug IS NOT NULL OR (resource_kind = 'filesystem' AND machine_pk IS NOT NULL)),
  CHECK (resource_kind = 'filesystem' OR machine_pk IS NULL),
  CHECK ((resource_kind = 'filesystem' AND machine_pk IS NOT NULL) OR marker_expected = 0),
  CHECK (
    boot_volume_group IS NULL
    OR (resource_kind = 'filesystem' AND machine_pk IS NOT NULL AND json_valid(boot_volume_group))
  ),
  CHECK (
    (resource_kind = 'filesystem' AND machine_pk IS NOT NULL AND declared_locator IS NOT NULL AND current_locator IS NOT NULL)
    OR ((resource_kind = 'bucket' OR (resource_kind = 'filesystem' AND machine_pk IS NULL)) AND declared_locator IS NULL AND current_locator IS NULL)
  )
) STRICT;

INSERT INTO storage_resources_v2 (
  storage_pk,
  storage_id,
  slug,
  resource_kind,
  declared_locator,
  current_locator,
  created_at,
  updated_at,
  machine_pk,
  live_listing,
  marker_expected,
  boot_volume_group,
  volume_id_kind,
  volume_id_value,
  inventory_retention,
  registration_generation,
  attributes
)
SELECT
  storage_pk,
  storage_id,
  slug,
  resource_kind,
  declared_locator,
  current_locator,
  created_at,
  updated_at,
  machine_pk,
  live_listing,
  marker_expected,
  boot_volume_group,
  volume_id_kind,
  volume_id_value,
  inventory_retention,
  registration_generation,
  attributes
FROM storage_resources;

DROP TRIGGER IF EXISTS machines_name_insert;
DROP TRIGGER IF EXISTS machines_name_update;
DROP TRIGGER IF EXISTS machines_id_insert;
DROP TRIGGER IF EXISTS machines_id_update;
DROP TRIGGER IF EXISTS paths_registration_insert;
DROP TRIGGER IF EXISTS paths_registration_delete;

DROP TABLE storage_resources;

ALTER TABLE storage_resources_v2 RENAME TO storage_resources;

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

CREATE TABLE IF NOT EXISTS remote_filesystem_bindings (
  storage_pk INTEGER PRIMARY KEY REFERENCES storage_resources(storage_pk) ON DELETE CASCADE,
  protocol TEXT NOT NULL,
  uri TEXT NOT NULL,
  settings TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(settings) AND json_type(settings) = 'object'),
  reader TEXT NOT NULL DEFAULT 'server' CHECK (reader IN ('client', 'server')),
  UNIQUE (protocol, uri)
) STRICT;

COMMIT;

PRAGMA foreign_keys = ON;
