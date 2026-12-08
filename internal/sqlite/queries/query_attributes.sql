-- name: ListAttributesOfKeys :many
SELECT
  attribute.path,
  attribute.key,
  attribute.value_json
FROM json_each(sqlc.arg(paths)) AS member
CROSS JOIN path_attributes AS attribute
  ON attribute.storage_pk = sqlc.arg(storage_pk)
  AND attribute.path = member.value
WHERE attribute.key IN (sqlc.slice('keys'));

-- name: CountAttributeKeys :many
SELECT
  attribute.key,
  count(*) AS path_count,
  CAST(sum(json_type(attribute.value_json) IN ('integer', 'real')) AS INTEGER) AS number_count,
  CAST(sum(json_type(attribute.value_json) = 'text') AS INTEGER) AS string_count,
  CAST(coalesce(min(CASE WHEN json_type(attribute.value_json) IN ('integer', 'real') THEN json_extract(attribute.value_json, '$') END), 0) AS REAL) AS least,
  CAST(coalesce(max(CASE WHEN json_type(attribute.value_json) IN ('integer', 'real') THEN json_extract(attribute.value_json, '$') END), 0) AS REAL) AS greatest
FROM json_each(sqlc.arg(paths)) AS matched
CROSS JOIN path_attributes AS attribute
  ON attribute.storage_pk = sqlc.arg(storage_pk)
  AND attribute.path = matched.value
GROUP BY attribute.key;

-- name: ListAttributeSortKeys :many
SELECT
  path,
  CASE json_type(value_json)
    WHEN 'true' THEN 'true'
    WHEN 'false' THEN 'false'
    ELSE json_extract(value_json, '$')
  END AS sort_key
FROM path_attributes
WHERE storage_pk = sqlc.arg(storage_pk)
  AND key = sqlc.arg(key);

-- name: ListAttributeSortKeysOfPaths :many
SELECT
  attribute.path,
  CASE json_type(attribute.value_json)
    WHEN 'true' THEN 'true'
    WHEN 'false' THEN 'false'
    ELSE json_extract(attribute.value_json, '$')
  END AS sort_key
FROM json_each(sqlc.arg(paths)) AS matched
CROSS JOIN path_attributes AS attribute
  ON attribute.storage_pk = sqlc.arg(storage_pk)
  AND attribute.path = matched.value
  AND attribute.key = sqlc.arg(key);
