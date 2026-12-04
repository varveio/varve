-- name: DeleteInventoryRow :exec
-- Deletes one inventory's row. Its storage's selection names it through a
-- foreign key, so the deleting transaction refuses the inventory in use
-- before it gets here; observations keep the ID they were read from.
DELETE FROM inventories
WHERE id = sqlc.arg(id);
