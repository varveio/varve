-- name: GetStorageSelection :one
SELECT
  inventory_id
FROM storage_resources
WHERE storage_pk = ?;

-- name: DeleteInventoryHandle :exec
DELETE FROM inventory_handles
WHERE storage_pk = ?;

-- name: ListManagedInventoryIDs :many
SELECT
  id
FROM inventories
WHERE storage_pk = ?
  AND ownership = 'managed';

-- name: ListInventoryFolders :many
-- Every folder row that names an inventory, in whichever Filesystem holds
-- the record's home.
SELECT
  storage_pk,
  path,
  value_json
FROM path_attributes
WHERE key = 'varve.inventory_id';

-- name: SetInventoryFolderInUse :exec
INSERT INTO path_tags (
  storage_pk,
  path,
  key,
  value
) VALUES (
  sqlc.arg(storage_pk),
  sqlc.arg(path),
  'varve.in_use',
  sqlc.arg(value)
)
ON CONFLICT(storage_pk, path, key) DO UPDATE SET
  value = excluded.value;

-- name: SetInventoryUseRefusal :exec
-- A refusal read before another transaction put the inventory in use is
-- not written on it.
UPDATE inventories
SET
  use_error = sqlc.arg(use_error),
  use_error_details = sqlc.arg(use_error_details)
WHERE id = sqlc.arg(id)
  AND status = 'completed'
  AND NOT EXISTS (
    SELECT
      1
    FROM storage_resources
    WHERE storage_resources.storage_pk = inventories.storage_pk
      AND storage_resources.inventory_id = inventories.id
  );

-- name: ClearInventoryUseRefusal :exec
UPDATE inventories
SET
  use_error = NULL,
  use_error_details = NULL
WHERE id = sqlc.arg(id);
