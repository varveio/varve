-- +goose Up

-- The version of stored profiles: the manifest whose keys the stored
-- profiles of a storage hold is named once, on its inventory handle,
-- rather than on each profile, so that carrying them to a new version
-- writes one row however many there are.
--
-- Goose applies this migration in one transaction with its version row,
-- so a record is either at version 5 or wholly at version 6, and it is
-- never applied twice.

-- The manifest of the inventory in use whose keys the stored profiles of
-- the storage hold, each of the subtree of its path. A profile is valid
-- while it exists, names the inventory in use, and this equals the
-- handle's manifest_sha256. Every profile is written at the handle's
-- manifest; a new version that keeps the keys of the profiles it leaves
-- moves this with manifest_sha256, in the transaction that publishes it,
-- and every other change of the inventory in use or of its version
-- deletes the profiles and sets this to null. Only a writer that replaces
-- every profile of the storage sets it otherwise.
ALTER TABLE inventory_handles ADD COLUMN profiles_manifest_sha256 TEXT CHECK (
  profiles_manifest_sha256 IS NULL
  OR length(profiles_manifest_sha256) = 64
);

-- A profile that a reader at version 5 takes as valid names the inventory
-- in use and the manifest of its handle. Those stay valid, at the
-- handle's manifest. No other profile can be valid again: it is deleted.
DELETE FROM path_profiles
WHERE NOT EXISTS (
  SELECT 1
  FROM storage_resources AS s
  JOIN inventory_handles AS h
    ON h.storage_pk = s.storage_pk
  WHERE s.storage_pk = path_profiles.storage_pk
    AND s.inventory_id = path_profiles.inventory_id
    AND h.manifest_sha256 = path_profiles.manifest_sha256
);

UPDATE inventory_handles
SET
  profiles_manifest_sha256 = manifest_sha256;

ALTER TABLE path_profiles DROP COLUMN manifest_sha256;
