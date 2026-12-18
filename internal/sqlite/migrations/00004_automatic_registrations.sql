-- +goose Up

-- Automatic registrations: how each path came to be registered, and the
-- triggers that make an automatic registration a manual one.
--
-- Goose applies this migration in one transaction with its version row,
-- so a record is either at version 3 or wholly at version 4, and it is
-- never applied twice.

-- How the path came to be registered: 'manual', by a request, or by a
-- description, tag or attribute a request wrote on it; or automatically,
-- by a build of stored totals (storage.Service.AnalyzeInventory), which a
-- later build may unregister: 'object_count', a folder of a Bucket of at
-- least a number of objects, and 'parent', a folder above a manual
-- registration. Writing a description, a tag or an attribute on an
-- automatic registration makes it 'manual', in that transaction (the
-- promotion triggers below), and nothing makes a manual one automatic.
ALTER TABLE paths ADD COLUMN registration_method TEXT NOT NULL DEFAULT 'manual' CHECK (
  registration_method IN ('manual', 'object_count', 'parent')
);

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
