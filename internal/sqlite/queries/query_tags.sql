-- name: ListFilterAncestorTags :many
SELECT
  p.path,
  t.key,
  t.value
FROM paths AS p
JOIN path_tags AS t
  ON t.path_pk = p.path_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND p.path IN (sqlc.slice('ancestors'))
  AND t.key IN (sqlc.slice('keys'));

-- name: ListFilterDescendantTags :many
SELECT
  p.path,
  t.key,
  t.value
FROM paths AS p
JOIN path_tags AS t
  ON t.path_pk = p.path_pk
WHERE p.storage_pk = sqlc.arg(storage_pk)
  AND p.path > sqlc.arg(lower_path)
  AND p.path < sqlc.arg(upper_path)
  AND t.key IN (sqlc.slice('keys'));

-- name: ListOwnContentsRows :many
SELECT
  p.storage_pk,
  p.path
FROM path_tags AS tags
JOIN paths AS p
  ON p.path_pk = tags.path_pk
JOIN storage_resources AS resources
  ON resources.storage_pk = p.storage_pk
WHERE tags.key = sqlc.arg(key)
  AND resources.resource_kind = 'filesystem';

-- name: ListInventoryInUseStorages :many
SELECT
  h.storage_pk,
  i.inventory_id
FROM inventory_handles AS h
JOIN inventories AS i
  ON i.inventory_pk = h.inventory_pk;
