-- name: SearchableTextHasNUL :one
SELECT CAST(
  EXISTS (
    SELECT 1
    FROM paths
    WHERE description IS NOT NULL
      AND instr(CAST(description AS BLOB), x'00') > 0
  )
  OR EXISTS (
    SELECT 1
    FROM path_tags
    WHERE instr(CAST(value AS BLOB), x'00') > 0
  )
  OR EXISTS (
    SELECT 1
    FROM path_attributes
    WHERE instr(CAST(key AS BLOB), x'00') > 0
      OR (json_valid(value_json) = 1
        AND json_type(value_json) = 'text'
        AND instr(CAST(json_extract(value_json, '$') AS BLOB), x'00') > 0)
  )
  AS INTEGER
) AS contains_nul;

-- name: SearchPathCandidates :many
WITH terms AS (
  SELECT CAST(value AS TEXT) AS pattern
  FROM json_each(CAST(sqlc.arg(patterns_json) AS TEXT))
),
filter_pairs AS (
  SELECT
    CAST(json_extract(value, '$.key') AS TEXT) AS filter_key,
    CAST(json_extract(value, '$.value') AS TEXT) AS filter_value
  FROM json_each(CAST(sqlc.arg(filters_json) AS TEXT))
),
filter_keys AS (
  SELECT DISTINCT filter_key
  FROM filter_pairs
),
term_matches AS (
  SELECT
    p.storage_pk,
    s.resource_kind,
    s.storage_id,
    s.slug,
    p.path,
    MAX(p.path LIKE terms.pattern ESCAPE char(92)) AS path_matched,
    MAX(COALESCE(p.description LIKE terms.pattern ESCAPE char(92), 0)) AS description_matched,
    MAX(COALESCE(searched_tags.value LIKE terms.pattern ESCAPE char(92), 0)) AS tag_matched,
    MAX(COALESCE(
      searched_attributes.key LIKE terms.pattern ESCAPE char(92)
      OR (
        json_valid(searched_attributes.value_json) = 1
        AND json_type(searched_attributes.value_json) = 'text'
        AND like(terms.pattern, CAST(json_extract(searched_attributes.value_json, '$') AS TEXT), char(92))
      ),
      0
    )) AS attribute_matched
  FROM paths AS p
  JOIN storage_resources AS s ON s.storage_pk = p.storage_pk
  CROSS JOIN terms
  LEFT JOIN path_tags AS searched_tags ON searched_tags.storage_pk = p.storage_pk
    AND searched_tags.path = p.path
  LEFT JOIN path_attributes AS searched_attributes ON searched_attributes.storage_pk = p.storage_pk
    AND searched_attributes.path = p.path
  GROUP BY
    p.storage_pk,
    s.resource_kind,
    s.storage_id,
    s.slug,
    p.path,
    terms.pattern
),
matched_paths AS (
  SELECT
    storage_pk,
    resource_kind,
    storage_id,
    slug,
    path,
    MAX(path_matched) AS path_matched,
    MAX(description_matched) AS description_matched,
    MAX(tag_matched) AS tag_matched,
    MAX(attribute_matched) AS attribute_matched,
    MIN(path_matched OR description_matched OR tag_matched OR attribute_matched) AS all_terms_matched
  FROM term_matches
  GROUP BY
    storage_pk,
    resource_kind,
    storage_id,
    slug,
    path
),
effective_matches AS (
  SELECT matched_paths.*
  FROM matched_paths
  WHERE all_terms_matched = 1
    AND NOT EXISTS (
      SELECT 1
      FROM filter_keys
      WHERE NOT EXISTS (
        SELECT 1
        FROM filter_pairs
        WHERE filter_pairs.filter_key = filter_keys.filter_key
          AND filter_pairs.filter_value = (
            SELECT nearest.value
            FROM path_tags AS nearest
            WHERE nearest.storage_pk = matched_paths.storage_pk
              AND nearest.key = filter_keys.filter_key
              -- Filesystem ancestry is component-wise; Bucket ancestry retains literal delimiter spelling.
              AND (
                nearest.path = ''
                OR nearest.path = matched_paths.path
                OR (
                  matched_paths.resource_kind = 'filesystem'
                  AND nearest.path <> ''
                  AND matched_paths.path >= nearest.path || '/'
                  AND matched_paths.path < nearest.path || '0'
                )
                OR (
                  matched_paths.resource_kind = 'bucket'
                  AND substr(nearest.path, -1) = '/'
                  AND substr(matched_paths.path, 1, length(nearest.path)) = nearest.path
                )
              )
            ORDER BY length(nearest.path) DESC
            LIMIT 1
          )
      )
    )
)
SELECT
  storage_pk,
  slug,
  path,
  CAST(path_matched AS INTEGER) AS path_matched,
  CAST(description_matched AS INTEGER) AS description_matched,
  CAST(tag_matched AS INTEGER) AS tag_matched,
  CAST(attribute_matched AS INTEGER) AS attribute_matched,
  COUNT(*) OVER () AS total
FROM effective_matches
ORDER BY
  slug COLLATE BINARY,
  storage_id,
  path COLLATE BINARY
LIMIT CAST(sqlc.arg(result_limit) AS INTEGER);
