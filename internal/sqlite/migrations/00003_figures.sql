-- +goose Up

-- Stored figures: each registered path's own figures and their split by
-- storage class, and the profile of its whole subtree, counted from the
-- inventory in use (storage.Service.BuildFigures). A path's own objects
-- are those it is the nearest registered path of; the root, path '', owns
-- those under no other. Every figure is known or null: zero is a measured
-- zero, and null is not counted, or no longer valid.
--
-- A stored row is valid while it exists: a change of the inventory in
-- use, of its version or of the registered paths deletes or clears what
-- it changes in the same transaction. A profile names the inventory and
-- manifest it holds the keys of, which a new version that leaves its keys
-- as they were carries to its own manifest. The figures of a storage are
-- complete when its inventory handle names the manifest and the
-- registration generation they were counted for, and both are still the
-- current ones. Inserting or deleting a path increments the generation,
-- in the same transaction (the triggers below); a registration or a
-- removal that keeps the figures exact stamps the handle with the
-- generation it leaves, in that transaction too.
--
-- Goose applies this migration in one transaction with its version row,
-- so a record is either at version 2 or wholly at version 3, and it is
-- never applied twice.

ALTER TABLE paths ADD COLUMN own_file_count INTEGER CHECK (own_file_count >= 0);

ALTER TABLE paths ADD COLUMN own_size_bytes INTEGER CHECK (own_size_bytes >= 0);

-- The own files whose length the listing does not record, which add
-- nothing to own_size_bytes.
ALTER TABLE paths ADD COLUMN own_unsized_files INTEGER CHECK (own_unsized_files >= 0);

-- Null also when an own file has no modification time.
ALTER TABLE paths ADD COLUMN own_last_modified_at TEXT;

-- The own files modified at own_last_modified_at, 0 when it is null:
-- with it, taking some own files away from a path tells whether its
-- newest time stays (usage.SubtractOwn).
ALTER TABLE paths ADD COLUMN own_newest_files INTEGER CHECK (own_newest_files >= 0);

-- Present exactly when the own figures are, which are present together.
-- A registered path without them while the figures of its storage are
-- complete is one whose registration could not count them: its own files
-- are counted as those of the nearest registered path above it that has
-- them.
ALTER TABLE paths ADD COLUMN own_coverage TEXT CHECK (
  own_coverage IS NULL
  AND own_file_count IS NULL
  AND own_size_bytes IS NULL
  AND own_unsized_files IS NULL
  AND own_last_modified_at IS NULL
  AND own_newest_files IS NULL
  OR own_coverage IS NOT NULL
  AND own_coverage IN ('full', 'truncated')
  AND own_file_count IS NOT NULL
  AND own_size_bytes IS NOT NULL
  AND own_unsized_files IS NOT NULL
  AND own_unsized_files <= own_file_count
  AND own_newest_files IS NOT NULL
  AND own_newest_files <= own_file_count
  AND (own_newest_files > 0) = (own_last_modified_at IS NOT NULL)
);

-- How the path came to be registered: 'manual', by a request, or by a
-- description, tag or attribute a request wrote on it; or automatically,
-- by a build of stored figures (storage.Service.BuildFigures), which a
-- later build may unregister: 'object_count', a folder of a Bucket of at
-- least a number of objects, and 'parent', a folder above a manual
-- registration. Writing a description, a tag or an attribute on an
-- automatic registration makes it 'manual', in that transaction (the
-- promotion triggers below), and nothing makes a manual one automatic.
ALTER TABLE paths ADD COLUMN registration_method TEXT NOT NULL DEFAULT 'manual' CHECK (
  registration_method IN ('manual', 'object_count', 'parent')
);

-- One row per storage class of a path's own objects, '' for objects the
-- listing names no class for. A path with own figures and no row of a
-- class owns no object of it. billable_bytes counts each object of known
-- length as at least minimum_bytes, the least the provider bills for one
-- object of the class when it was counted; a price at another minimum
-- does not apply to it.
CREATE TABLE path_own_classes (
  storage_pk INTEGER NOT NULL,
  path TEXT NOT NULL COLLATE BINARY,
  storage_class TEXT NOT NULL,
  object_count INTEGER NOT NULL CHECK (object_count > 0),
  size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
  unsized_objects INTEGER NOT NULL CHECK (unsized_objects >= 0 AND unsized_objects <= object_count),
  billable_bytes INTEGER NOT NULL CHECK (billable_bytes >= size_bytes),
  objects_at_minimum INTEGER NOT NULL CHECK (objects_at_minimum >= 0 AND objects_at_minimum <= object_count - unsized_objects),
  minimum_bytes INTEGER NOT NULL CHECK (minimum_bytes >= 0),
  PRIMARY KEY (storage_pk, path, storage_class),
  FOREIGN KEY (storage_pk, path)
    REFERENCES paths(storage_pk, path) ON DELETE CASCADE
) STRICT;

-- The profile of a path's whole subtree, its registered paths below
-- included, as one JSON object of the version and producer named beside
-- it, of the keys of the inventory at the manifest named beside it. It
-- holds no name of a file.
--
-- layouts is the summary of the name layouts of the same subtree, kept in
-- the profile's row so that every change that deletes a profile, or
-- carries it to a new version of the inventory, does the same to the
-- summary. It is a JSON object in the format and of the algorithm it
-- names, null when the build stored none.
--
-- profile, layouts and path_layout_rules.rules hold a JSON object as one
-- format byte followed by the JSON: X'00' for the JSON as it is, X'01'
-- for the JSON compressed as one zstd frame (stored_json.go). SQLite
-- checks only that framing; Varve checks the JSON before it writes it.
CREATE TABLE path_profiles (
  storage_pk INTEGER NOT NULL,
  path TEXT NOT NULL COLLATE BINARY,
  inventory_id BLOB NOT NULL CHECK (length(inventory_id) = 12),
  manifest_sha256 TEXT NOT NULL CHECK (length(manifest_sha256) = 64),
  coverage TEXT NOT NULL CHECK (coverage IN ('full', 'truncated')),
  profile_version INTEGER NOT NULL CHECK (profile_version >= 1),
  producer TEXT NOT NULL CHECK (length(producer) > 0),
  profile BLOB NOT NULL CHECK (
    length(profile) >= 2
    AND substr(profile, 1, 1) IN (X'00', X'01')
  ),
  layouts BLOB CHECK (
    layouts IS NULL
    OR length(layouts) >= 2
    AND substr(layouts, 1, 1) IN (X'00', X'01')
  ),
  PRIMARY KEY (storage_pk, path),
  FOREIGN KEY (storage_pk, path)
    REFERENCES paths(storage_pk, path) ON DELETE CASCADE
) STRICT;

-- The rules a later build reads to count the files of a path exactly.
-- They are neither summed nor displayed. They belong to the path, not to
-- an inventory: counting against them is exact whatever listing they were
-- learned from, so a change of the inventory in use leaves them, and only
-- unregistering the path, or a build that learns others, removes them.
CREATE TABLE path_layout_rules (
  storage_pk INTEGER NOT NULL,
  path TEXT NOT NULL COLLATE BINARY,
  rules_format INTEGER NOT NULL CHECK (rules_format >= 1),
  rules BLOB NOT NULL CHECK (
    length(rules) >= 2
    AND substr(rules, 1, 1) IN (X'00', X'01')
  ),
  inventory_id BLOB NOT NULL CHECK (length(inventory_id) = 12),
  manifest_sha256 TEXT NOT NULL CHECK (length(manifest_sha256) = 64),
  PRIMARY KEY (storage_pk, path),
  FOREIGN KEY (storage_pk, path)
    REFERENCES paths(storage_pk, path) ON DELETE CASCADE
) STRICT;

ALTER TABLE storage_resources ADD COLUMN registration_generation INTEGER NOT NULL DEFAULT 0 CHECK (registration_generation >= 0);

-- The manifest and registration generation the stored figures of the
-- storage were counted for; both or neither.
ALTER TABLE inventory_handles ADD COLUMN figures_manifest_sha256 TEXT CHECK (
  figures_manifest_sha256 IS NULL
  OR length(figures_manifest_sha256) = 64
);

ALTER TABLE inventory_handles ADD COLUMN figures_registration_generation INTEGER CHECK (
  (figures_registration_generation IS NULL) = (figures_manifest_sha256 IS NULL)
  AND (figures_registration_generation IS NULL OR figures_registration_generation >= 0)
);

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

-- A description, tag or attribute a request writes on an automatic
-- registration makes it a manual one. Removing them does not undo it, and
-- Varve's own keys, which no request writes, do not count.

-- +goose StatementBegin

CREATE TRIGGER paths_promote_description
AFTER UPDATE OF description ON paths
WHEN NEW.registration_method <> 'manual'
  AND NEW.description IS NOT NULL
BEGIN
  UPDATE paths
  SET
    registration_method = 'manual'
  WHERE registration_pk = NEW.registration_pk;
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER path_tags_promote
AFTER INSERT ON path_tags
WHEN NEW.key NOT GLOB 'varve.*'
BEGIN
  UPDATE paths
  SET
    registration_method = 'manual'
  WHERE storage_pk = NEW.storage_pk
    AND path = NEW.path
    AND registration_method <> 'manual';
END;

-- +goose StatementEnd

-- +goose StatementBegin

CREATE TRIGGER path_attributes_promote
AFTER INSERT ON path_attributes
WHEN NEW.key NOT GLOB 'varve.*'
BEGIN
  UPDATE paths
  SET
    registration_method = 'manual'
  WHERE storage_pk = NEW.storage_pk
    AND path = NEW.path
    AND registration_method <> 'manual';
END;

-- +goose StatementEnd
