-- name: InsertCloudAccount :exec
INSERT INTO cloud_accounts (
  cloud_account_id,
  slug,
  name,
  provider,
  provider_account_id,
  description,
  tags,
  settings,
  created_at,
  updated_at
) VALUES (
  sqlc.arg(cloud_account_id),
  sqlc.arg(slug),
  sqlc.arg(name),
  sqlc.arg(provider),
  sqlc.narg(provider_account_id),
  sqlc.narg(description),
  sqlc.arg(tags),
  sqlc.arg(settings),
  sqlc.arg(created_at),
  sqlc.arg(updated_at)
);

-- name: GetCloudAccountByID :one
SELECT
  sqlc.embed(cloud_accounts),
  (
    SELECT COUNT(*)
    FROM bucket_bindings AS bindings
    WHERE bindings.cloud_account_pk = cloud_accounts.cloud_account_pk
  ) AS bucket_count
FROM cloud_accounts
WHERE cloud_account_id = ?;

-- name: GetCloudAccountBySlug :one
SELECT
  sqlc.embed(cloud_accounts),
  (
    SELECT COUNT(*)
    FROM bucket_bindings AS bindings
    WHERE bindings.cloud_account_pk = cloud_accounts.cloud_account_pk
  ) AS bucket_count
FROM cloud_accounts
WHERE slug = ?;

-- name: ListCloudAccounts :many
SELECT
  sqlc.embed(cloud_accounts),
  (
    SELECT COUNT(*)
    FROM bucket_bindings AS bindings
    WHERE bindings.cloud_account_pk = cloud_accounts.cloud_account_pk
  ) AS bucket_count
FROM cloud_accounts
ORDER BY slug;

-- name: SetCloudAccount :execrows
UPDATE cloud_accounts
SET
  slug = sqlc.arg(slug),
  name = sqlc.arg(name),
  description = sqlc.narg(description),
  tags = sqlc.arg(tags),
  provider_account_id = sqlc.narg(provider_account_id),
  settings = sqlc.arg(settings),
  updated_at = sqlc.arg(updated_at)
WHERE cloud_account_id = sqlc.arg(cloud_account_id);

-- name: DeleteCloudAccount :execrows
DELETE FROM cloud_accounts
WHERE cloud_account_id = ?;
