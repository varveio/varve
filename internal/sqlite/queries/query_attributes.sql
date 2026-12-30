-- name: ListAttributesOfKeys :many
SELECT
  p.path,
  attribute.key,
  attribute.kind,
  attribute.value,
  attribute.numeric_value
FROM json_each(sqlc.arg(paths)) AS member
CROSS JOIN paths AS p
  ON p.storage_pk = sqlc.arg(storage_pk)
  AND p.path = member.value
CROSS JOIN path_attributes AS attribute
  ON attribute.path_pk = p.path_pk
WHERE attribute.key IN (sqlc.slice('keys'))
ORDER BY
  p.path,
  attribute.key,
  attribute.value;

-- name: CountAttributeKeys :many
SELECT
  attribute.key,
  count(DISTINCT attribute.path_pk) AS path_count,
  CAST(count(DISTINCT CASE WHEN attribute.kind = 'n' THEN attribute.path_pk END) AS INTEGER) AS number_count,
  CAST(count(DISTINCT CASE WHEN attribute.kind = 's' THEN attribute.path_pk END) AS INTEGER) AS string_count,
  CAST(count(DISTINCT CASE WHEN attribute.kind = 'm' THEN attribute.path_pk END) AS INTEGER) AS array_count,
  CAST(coalesce(min(CASE WHEN attribute.kind = 'n' THEN attribute.numeric_value END), 0) AS REAL) AS least,
  CAST(coalesce(max(CASE WHEN attribute.kind = 'n' THEN attribute.numeric_value END), 0) AS REAL) AS greatest
FROM json_each(sqlc.arg(paths)) AS matched
CROSS JOIN paths AS p
  ON p.storage_pk = sqlc.arg(storage_pk)
  AND p.path = matched.value
CROSS JOIN path_attributes AS attribute
  ON attribute.path_pk = p.path_pk
GROUP BY attribute.key;

-- name: CountAttributeFacets :many
SELECT
  attribute.key,
  CAST(CASE WHEN attribute.kind = 'm' THEN 's' ELSE attribute.kind END AS TEXT) AS bucket_kind,
  attribute.value,
  count(*) AS path_count
FROM json_each(sqlc.arg(paths)) AS matched
CROSS JOIN paths AS p
  ON p.storage_pk = sqlc.arg(storage_pk)
  AND p.path = matched.value
CROSS JOIN path_attributes AS attribute
  ON attribute.path_pk = p.path_pk
WHERE attribute.key IN (sqlc.slice('keys'))
GROUP BY
  attribute.key,
  bucket_kind,
  attribute.value;

-- name: ListAttributeSortKeys :many
SELECT
  p.path,
  CASE min(attribute.kind)
    WHEN 'n' THEN min(attribute.numeric_value)
    ELSE min(attribute.value)
  END AS sort_key
FROM paths AS p
CROSS JOIN path_attributes AS attribute
  ON attribute.path_pk = p.path_pk
  AND attribute.key = sqlc.arg(key)
WHERE p.storage_pk = sqlc.arg(storage_pk)
GROUP BY p.path, p.path_pk;

-- name: ListAttributeSortKeysOfPaths :many
SELECT
  p.path,
  CASE min(attribute.kind)
    WHEN 'n' THEN min(attribute.numeric_value)
    ELSE min(attribute.value)
  END AS sort_key
FROM json_each(sqlc.arg(paths)) AS matched
CROSS JOIN paths AS p
  ON p.storage_pk = sqlc.arg(storage_pk)
  AND p.path = matched.value
CROSS JOIN path_attributes AS attribute
  ON attribute.path_pk = p.path_pk
  AND attribute.key = sqlc.arg(key)
GROUP BY p.path_pk, p.path;
