-- +goose Up

-- Stored layouts: the summary of the name layouts of each stored profile's
-- subtree, and the rules a later build counts the files of a path by.
--
-- Goose applies this migration in one transaction with its version row,
-- so a record is either at version 4 or wholly at version 5, and it is
-- never applied twice.

-- The summary of the name layouts of the subtree of the profile, kept in
-- the profile's row so that every change that deletes a profile, or
-- carries it to a new version of the inventory, does the same to the
-- summary. It is a JSON object in the format and of the algorithm it
-- names, null when the build stored none, framed as the profile is: one
-- format byte, X'00' or X'01', followed by the JSON.
ALTER TABLE path_profiles ADD COLUMN layouts BLOB CHECK (
  layouts IS NULL
  OR length(layouts) >= 2
  AND substr(layouts, 1, 1) IN (X'00', X'01')
);

-- The rules a later build reads to count the files of a path exactly.
-- They are neither summed nor displayed. They belong to the path, not to
-- an inventory: counting against them is exact whatever listing they were
-- learned from, so a change of the inventory in use leaves them, and only
-- unregistering the path, or a build that learns others, removes them.
-- rules is framed as the profile is.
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
