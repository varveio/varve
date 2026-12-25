-- name: InsertMachine :execresult
INSERT INTO machines (
  machine_id,
  name,
  description,
  tags,
  created_at,
  updated_at
) VALUES (
  sqlc.arg(machine_id),
  sqlc.arg(name),
  sqlc.narg(description),
  sqlc.arg(tags),
  sqlc.arg(created_at),
  sqlc.arg(updated_at)
);

-- name: GetMachineByID :one
SELECT
  machines.machine_id,
  machines.name,
  machines.description,
  machines.tags,
  machines.created_at,
  machines.updated_at,
  (
    SELECT count(*)
    FROM storage_resources AS fs
    WHERE fs.machine_pk = machines.machine_pk
  ) AS filesystem_count
FROM machines
WHERE machines.machine_id = ?;

-- name: ListMachines :many
SELECT
  machines.machine_id,
  machines.name,
  machines.description,
  machines.tags,
  machines.created_at,
  machines.updated_at,
  (
    SELECT count(*)
    FROM storage_resources AS fs
    WHERE fs.machine_pk = machines.machine_pk
  ) AS filesystem_count
FROM machines
ORDER BY machines.name;

-- name: RenameMachine :exec
UPDATE machines
SET
  name = sqlc.arg(name),
  updated_at = sqlc.arg(updated_at)
WHERE machine_pk = sqlc.arg(machine_pk);

-- name: ListMachineScopeFilesystems :many
SELECT
  fs.storage_pk,
  fs.storage_id,
  CAST(fs.current_locator AS TEXT) AS current_locator,
  fs.boot_volume_group
FROM storage_resources AS fs
JOIN machines ON machines.machine_pk = fs.machine_pk
WHERE fs.resource_kind = 'filesystem'
  AND machines.machine_id = ?;

-- name: GetRecordMachine :one
SELECT
  machines.machine_pk,
  machines.machine_id,
  machines.name
FROM record_machine
JOIN machines ON machines.machine_pk = record_machine.machine_pk
WHERE record_machine.singleton = 1;

-- name: SetRecordMachine :exec
INSERT INTO record_machine (
  singleton,
  machine_pk
) VALUES (
  1,
  ?
);

-- name: SetMachineDescription :execrows
UPDATE machines
SET
  description = sqlc.narg(description),
  updated_at = sqlc.arg(updated_at)
WHERE machine_id = sqlc.arg(machine_id)
  AND description IS NOT sqlc.narg(description);

-- name: PatchMachineTags :execrows
UPDATE machines
SET
  tags = json_patch(tags, CAST(sqlc.arg(patch) AS TEXT)),
  updated_at = sqlc.arg(updated_at)
WHERE machine_id = sqlc.arg(machine_id)
  AND tags <> json_patch(tags, CAST(sqlc.arg(patch) AS TEXT));

-- name: GetMachineBySlug :one
SELECT
  machines.machine_id,
  machines.name,
  machines.description,
  machines.tags,
  machines.created_at,
  machines.updated_at,
  (
    SELECT count(*)
    FROM storage_resources AS fs
    WHERE fs.machine_pk = machines.machine_pk
  ) AS filesystem_count
FROM machines
WHERE machines.name = ?;

-- name: GetMachineKey :one
SELECT
  machines.machine_pk,
  machines.machine_id,
  machines.name
FROM machines
WHERE machines.machine_id = ?;

-- name: TouchMachineSlugTagPaths :exec
UPDATE paths
SET
  updated_at = sqlc.arg(updated_at)
WHERE EXISTS (
  SELECT 1
  FROM path_tags
  WHERE path_tags.storage_pk = paths.storage_pk
    AND path_tags.path = paths.path
    AND path_tags.key = 'varve.machine_slug'
    AND path_tags.value = sqlc.arg(old_slug)
);

-- name: RewriteMachineSlugTags :exec
UPDATE path_tags
SET
  value = sqlc.arg(new_slug)
WHERE key = 'varve.machine_slug'
  AND value = sqlc.arg(old_slug);
