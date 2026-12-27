-- name: GetStorageSelection :one
SELECT
  i.inventory_id
FROM storage_resources AS s
LEFT JOIN inventory_handles AS h
  ON h.storage_pk = s.storage_pk
LEFT JOIN inventories AS i
  ON i.inventory_pk = h.inventory_pk
WHERE s.storage_pk = ?;

-- name: DeleteInventoryHandle :exec
DELETE FROM inventory_handles
WHERE storage_pk = ?;

-- name: ListManagedInventoryIDs :many
SELECT
  inventory_id
FROM inventories
WHERE storage_pk = ?
  AND ownership = 'managed';

-- name: ListInventoryFolders :many
-- Every folder row that names an inventory, in whichever Filesystem holds
-- the record's home.
SELECT
  path_pk,
  value
FROM path_attributes
WHERE key = 'varve.inventory_id'
  AND kind = 's';

-- name: SetInventoryFolderInUse :exec
INSERT INTO path_tags (
  path_pk,
  key,
  value
) VALUES (
  sqlc.arg(path_pk),
  'varve.in_use',
  sqlc.arg(value)
)
ON CONFLICT(path_pk, key) DO UPDATE SET
  value = excluded.value;

-- name: SetInventoryUseRefusal :exec
UPDATE inventories
SET
  use_error = sqlc.arg(use_error),
  use_error_details = sqlc.arg(use_error_details)
WHERE inventory_id = sqlc.arg(inventory_id)
  AND status = 'completed';

-- name: ClearInventoryUseRefusal :exec
UPDATE inventories
SET
  use_error = NULL,
  use_error_details = NULL
WHERE inventory_id = sqlc.arg(inventory_id);
