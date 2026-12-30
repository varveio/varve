-- name: InsertCloudAccount :exec
INSERT INTO cloud_accounts (
  cloud_account_id,
  slug,
  display_name,
  cloud_provider,
  provider_account_id,
  description,
  tags,
  account_settings,
  created_at,
  updated_at
) VALUES (
  sqlc.arg(cloud_account_id),
  sqlc.arg(slug),
  sqlc.arg(display_name),
  sqlc.arg(cloud_provider),
  sqlc.narg(provider_account_id),
  sqlc.narg(description),
  sqlc.arg(tags),
  sqlc.arg(account_settings),
  sqlc.arg(created_at),
  sqlc.arg(updated_at)
);

-- name: GetCloudAccountByID :one
SELECT
  sqlc.embed(cloud_accounts),
  (
    SELECT COUNT(*)
    FROM storages
    WHERE storages.cloud_account_pk = cloud_accounts.cloud_account_pk
  ) AS bucket_count
FROM cloud_accounts
WHERE cloud_account_id = ?;

-- name: GetCloudAccountBySlug :one
SELECT
  sqlc.embed(cloud_accounts),
  (
    SELECT COUNT(*)
    FROM storages
    WHERE storages.cloud_account_pk = cloud_accounts.cloud_account_pk
  ) AS bucket_count
FROM cloud_accounts
WHERE cloud_accounts.slug = ?;

-- name: ListCloudAccounts :many
SELECT
  sqlc.embed(cloud_accounts),
  (
    SELECT COUNT(*)
    FROM storages
    WHERE storages.cloud_account_pk = cloud_accounts.cloud_account_pk
  ) AS bucket_count
FROM cloud_accounts
ORDER BY cloud_accounts.slug;

-- name: SetCloudAccount :execrows
UPDATE cloud_accounts
SET
  slug = sqlc.arg(slug),
  display_name = sqlc.arg(display_name),
  description = sqlc.narg(description),
  tags = sqlc.arg(tags),
  provider_account_id = sqlc.narg(provider_account_id),
  account_settings = sqlc.arg(account_settings),
  updated_at = sqlc.arg(updated_at)
WHERE cloud_account_id = sqlc.arg(cloud_account_id);

-- name: DeleteCloudAccount :execrows
DELETE FROM cloud_accounts
WHERE cloud_account_id = ?;
