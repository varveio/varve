-- name: GetOwnStorageFacts :one
-- What Varve writes on a storage's own folder in its record, and the
-- inventory the storage has in use: its ID, slug and kind, a Bucket's
-- provider and a Filesystem's machine or remote protocol.
SELECT
  storage_resources.resource_kind,
  storage_resources.storage_id,
  CAST(coalesce(storage_resources.slug, '') AS TEXT) AS slug,
  in_use.inventory_id,
  bucket_bindings.provider,
  remote_filesystem_bindings.protocol AS remote_protocol,
  machines.name AS machine_slug
FROM storage_resources
LEFT JOIN inventory_handles AS h
  ON h.storage_pk = storage_resources.storage_pk
LEFT JOIN inventories AS in_use
  ON in_use.inventory_pk = h.inventory_pk
LEFT JOIN bucket_bindings
  ON bucket_bindings.storage_pk = storage_resources.storage_pk
LEFT JOIN remote_filesystem_bindings
  ON remote_filesystem_bindings.storage_pk = storage_resources.storage_pk
LEFT JOIN machines
  ON machines.machine_pk = storage_resources.machine_pk
WHERE storage_resources.storage_pk = sqlc.arg(storage_pk);

-- name: ListEndedManagedInventories :many
-- Every managed inventory of the record that the lister made, in its run
-- folder, and that has ended, with its storage: those whose folders are
-- due when a Filesystem that holds the home is added. An adopted import
-- has a location and is not one of them.
SELECT
  inventories.inventory_id,
  inventories.storage_pk,
  inventories.status
FROM inventories
WHERE inventories.ownership = 'managed'
  AND inventories.location IS NULL
  AND inventories.status IN ('completed', 'failed', 'canceled', 'interrupted')
ORDER BY
  inventories.storage_pk,
  inventories.inventory_pk;

-- name: DeleteRetiredInventories :many
-- Retention: of the storage's listings of the scope of the one put in use (the
-- whole storage when scope_prefix is NULL), it deletes those that have ended.
-- They are the managed ones that the lister made, in their run folders, and
-- those a client listed, in their folders. The one put in use and the one the
-- storage has in use stay. A listing a client made, put in use, retires those
-- of clients alone (client_only), never one the server made. An imported one
-- is never deleted here. The two policy also keeps
-- the replaced inventory. The all policy skips deletion. An adopted import
-- has a location and is never deleted here. Each deleted inventory
-- returns with its ownership and attempt, which name the files Varve
-- wrote.
DELETE FROM inventories
WHERE inventories.storage_pk = sqlc.arg(storage_pk)
  AND inventories.origin IN ('server', 'client')
  AND (
    inventories.origin = 'client'
    OR CAST(sqlc.arg(client_only) AS INTEGER) = 0
  )
  AND inventories.location IS NULL
  AND inventories.status IN ('completed', 'failed', 'canceled', 'interrupted')
  AND inventories.scope_prefix IS sqlc.narg(scope_prefix)
  AND inventories.inventory_id <> sqlc.arg(completed_id)
  AND NOT EXISTS (
    SELECT 1
    FROM inventory_handles AS h
    WHERE h.storage_pk = inventories.storage_pk
      AND h.inventory_pk = inventories.inventory_pk
  )
  AND NOT EXISTS (
    SELECT 1
    FROM storage_resources
    WHERE storage_resources.storage_pk = inventories.storage_pk
      AND (
        storage_resources.inventory_retention = 'all'
        OR (
          storage_resources.inventory_retention = 'two'
          AND inventories.inventory_id IS sqlc.narg(kept_id)
        )
      )
  )
RETURNING
  inventories.inventory_id,
  inventories.ownership,
  inventories.attempt;

-- name: DeleteSurplusReceivedInventories :many
-- What a commit keeps of the received inventories of the storage that are not
-- in use. It is the newest sqlc.arg(kept) of each origin, by the order they
-- were recorded in. The others are deleted. Each deleted inventory returns
-- with its ownership and attempt, which name the files Varve wrote.
DELETE FROM inventories
WHERE inventories.inventory_pk IN (
  SELECT
    unused.inventory_pk
  FROM (
    SELECT
      copies.inventory_pk,
      row_number() OVER (
        PARTITION BY copies.origin
        ORDER BY copies.inventory_pk DESC
      ) AS age
    FROM inventories AS copies
    WHERE copies.storage_pk = sqlc.arg(storage_pk)
      AND copies.ownership = 'received'
      AND NOT EXISTS (
        SELECT 1
        FROM inventory_handles AS h
        WHERE h.storage_pk = copies.storage_pk
          AND h.inventory_pk = copies.inventory_pk
      )
  ) AS unused
  WHERE unused.age > CAST(sqlc.arg(kept) AS INTEGER)
)
RETURNING
  inventories.inventory_id,
  inventories.ownership,
  inventories.attempt;
