-- +goose Up

-- Observation lineage: the manifest stamp written on path observations
-- belonging to the current version of a storage's inventory in use.
--
-- A version update that leaves paths outside its replaced range unchanged
-- (storage.InventoryVersionUpdate.KeepsOthers) advances manifest_sha256
-- on the handle while leaving observation_lineage_sha256 unchanged, and
-- stamps the paths it writes with observation_lineage_sha256. Readers
-- translate an observation of the inventory in use whose stored stamp
-- equals observation_lineage_sha256 to manifest_sha256, so carrying
-- unaffected observations forward updates only the handle row. When a
-- non-carrying update, handle replacement, or detach retires a carried
-- lineage (observation_lineage_sha256 <> manifest_sha256), the writer
-- first materializes manifest_sha256 onto rows still carrying
-- observation_lineage_sha256 so they retain their true historical version,
-- then advances both handle columns (or removes the handle).
--
-- Goose applies this migration in one transaction with its version row,
-- so a record is either at version 10 or wholly at version 11, and it is
-- never applied twice.

ALTER TABLE inventory_handles ADD COLUMN observation_lineage_sha256 TEXT CHECK (
  observation_lineage_sha256 IS NULL
  OR length(observation_lineage_sha256) = 64
);

UPDATE inventory_handles
SET
  observation_lineage_sha256 = manifest_sha256
WHERE observation_lineage_sha256 IS NULL;
