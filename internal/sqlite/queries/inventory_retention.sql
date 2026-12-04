-- name: GetOwnStorageFacts :one
-- What Varve writes on a storage's own folder in its record, and the
-- inventory the storage has in use: its ID, slug and kind, a Bucket's
-- provider and a Filesystem's machine.
SELECT
  storage_resources.resource_kind,
  storage_resources.storage_id,
  CAST(coalesce(storage_resources.slug, '') AS TEXT) AS slug,
  storage_resources.inventory_id,
  bucket_bindings.provider,
  machines.name AS machine_slug
FROM storage_resources
LEFT JOIN bucket_bindings
  ON bucket_bindings.storage_pk = storage_resources.storage_pk
LEFT JOIN machines
  ON machines.machine_pk = storage_resources.machine_pk
WHERE storage_resources.storage_pk = sqlc.arg(storage_pk);

-- name: ListEndedManagedInventories :many
-- Every managed inventory of the record that the lister made, in its run
-- folder, and that has ended, with its storage: those whose folders are
-- due when a Filesystem that holds the home is added. An adopted import
-- has a location and is not one of them.
SELECT
  inventories.id,
  inventories.storage_pk,
  inventories.status
FROM inventories
WHERE inventories.ownership = 'managed'
  AND inventories.location IS NULL
  AND inventories.status IN ('completed', 'failed', 'cancelled', 'interrupted')
ORDER BY
  inventories.storage_pk,
  inventories.inventory_pk;

-- name: DeleteRetiredInventories :many
-- Retention: every managed inventory of the storage that the lister made,
-- in its run folder, that lists the same scope as the one that completed
-- (the whole storage when scope_prefix is NULL) and has ended, except that
-- one and the one the storage has in use. The two policy also keeps the
-- replaced inventory. The all policy skips deletion. An adopted import
-- has a location and is never deleted here. Each deleted inventory returns
-- with its attempt, which names the files its lister wrote.
DELETE FROM inventories
WHERE inventories.storage_pk = sqlc.arg(storage_pk)
  AND inventories.ownership = 'managed'
  AND inventories.location IS NULL
  AND inventories.status IN ('completed', 'failed', 'cancelled', 'interrupted')
  AND inventories.scope_prefix IS sqlc.narg(scope_prefix)
  AND inventories.id <> sqlc.arg(completed_id)
  AND NOT EXISTS (
    SELECT 1
    FROM storage_resources
    WHERE storage_resources.storage_pk = inventories.storage_pk
      AND (
        storage_resources.inventory_id = inventories.id
        OR storage_resources.inventory_retention = 'all'
        OR (
          storage_resources.inventory_retention = 'two'
          AND inventories.id IS sqlc.narg(kept_id)
        )
      )
  )
RETURNING
  inventories.id,
  inventories.attempt;
