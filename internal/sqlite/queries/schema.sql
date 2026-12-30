-- name: ReadSchemaVersion :one
SELECT COALESCE(MAX(version_id), 0) AS version
FROM goose_db_version
WHERE is_applied = 1;

-- name: ListCatalogObjects :many
SELECT
  CAST(type = 'table' AND name = sqlc.arg(version_table) COLLATE NOCASE AS INTEGER) AS is_version_table,
  CAST(type = 'table' AND name = 'sqlite_sequence' AS INTEGER) AS is_sequence_table
FROM main.sqlite_schema;

-- name: ListSequenceRows :many
SELECT
  CAST(name = sqlc.arg(version_table) COLLATE NOCASE AND seq IS 1 AS INTEGER) AS is_zero_version_row
FROM main.sqlite_sequence;

-- name: ListSchemaStatements :many
SELECT sql
FROM main.sqlite_schema
WHERE sql IS NOT NULL
  AND substr(name, 1, 7) <> 'sqlite_'
  AND lower(name) <> sqlc.arg(version_table)
ORDER BY
  type,
  name;
