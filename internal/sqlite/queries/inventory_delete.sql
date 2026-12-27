-- name: DeleteInventoryRow :exec
-- Deletes one inventory's row. Its storage's handle names it through a
-- foreign key, so the deleting transaction refuses the inventory in use
-- before it gets here; observations keep the ID they were read from.
DELETE FROM inventories
WHERE inventory_id = sqlc.arg(inventory_id);
