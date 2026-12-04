-- name: ListFilterAncestorTags :many
SELECT
  path,
  key,
  value
FROM path_tags
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path IN (sqlc.slice('ancestors'))
  AND key IN (sqlc.slice('keys'));

-- name: ListFilterDescendantTags :many
SELECT
  path,
  key,
  value
FROM path_tags
WHERE storage_pk = sqlc.arg(storage_pk)
  AND path > sqlc.arg(lower_path)
  AND path < sqlc.arg(upper_path)
  AND key IN (sqlc.slice('keys'));

-- name: ListOwnContentsRows :many
SELECT
  tags.storage_pk,
  tags.path
FROM path_tags AS tags
JOIN storage_resources AS resources
  ON resources.storage_pk = tags.storage_pk
WHERE tags.key = sqlc.arg(key)
  AND resources.resource_kind = 'filesystem';

-- name: ListInventoryInUseStorages :many
SELECT
  storage_pk,
  inventory_id
FROM storage_resources
WHERE inventory_id IS NOT NULL;
