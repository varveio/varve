-- name: ReadStatusCounts :one
-- A build's registrations change no status count (pathcond.RegistrationMethod).
WITH counted_paths AS (
  SELECT
    p.storage_pk,
    p.observed_at
  FROM paths AS p
  WHERE p.registration_method = 'manual'
    AND NOT EXISTS (
      SELECT 1
      FROM json_each(sqlc.arg(own_folders), '$."' || p.storage_pk || '"') AS own
      WHERE own.value = ''
        OR p.path = own.value
        OR (p.path >= own.value || '/' AND p.path < own.value || '0')
    )
)
SELECT
  (SELECT count(*) FROM storage_resources WHERE resource_kind = 'filesystem') AS filesystem_count,
  (SELECT count(*) FROM storage_resources WHERE resource_kind = 'bucket') AS bucket_count,
  (SELECT count(*) FROM counted_paths) AS registered_path_count,
  (SELECT count(*) FROM counted_paths WHERE observed_at IS NULL) AS never_refreshed_path_count;

-- name: ListStatusLatestOtherObservations :many
-- Returns, for each storage with an inventory in use, the latest
-- current_through time of a counted path that does not name that inventory
-- beside the inventory's own time.
WITH counted_paths AS (
  SELECT
    p.storage_pk,
    p.current_through,
    p.observation_inventory_id
  FROM paths AS p
  WHERE p.registration_method = 'manual'
    AND p.observed_at IS NOT NULL
    AND NOT EXISTS (
      SELECT 1
      FROM json_each(sqlc.arg(own_folders), '$."' || p.storage_pk || '"') AS own
      WHERE own.value = ''
        OR p.path = own.value
        OR (p.path >= own.value || '/' AND p.path < own.value || '0')
    )
)
SELECT
  s.resource_kind,
  s.storage_id,
  CAST(max(p.current_through) AS INTEGER) AS latest_current_through,
  i.observed_through,
  i.report_format
FROM storage_resources AS s
JOIN inventory_handles AS h
  ON h.storage_pk = s.storage_pk
JOIN inventories AS i
  ON i.inventory_pk = h.inventory_pk
JOIN counted_paths AS p
  ON p.storage_pk = s.storage_pk
  AND p.observation_inventory_id IS NOT i.inventory_id
GROUP BY
  s.storage_pk,
  s.resource_kind,
  s.storage_id,
  i.observed_through,
  i.report_format
ORDER BY
  s.resource_kind,
  s.storage_id;

-- name: ReadStatusActivity :one
SELECT
  count(*) FILTER (WHERE i.status = 'pending') AS pending_count,
  count(*) FILTER (WHERE i.status = 'running') AS running_count,
  count(*) FILTER (WHERE i.status = 'canceling') AS canceling_count,
  count(*) FILTER (WHERE i.status = 'interrupted' AND NOT EXISTS (
    SELECT 1
    FROM inventories AS later
    WHERE later.storage_pk = i.storage_pk
      AND later.scope_prefix IS i.scope_prefix
      AND later.status = 'completed'
      AND coalesce(later.requested_at, later.imported_at) > coalesce(i.requested_at, i.imported_at)
  )) AS interrupted_count
FROM inventories AS i
WHERE i.status IN ('pending', 'running', 'canceling', 'interrupted');
