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
