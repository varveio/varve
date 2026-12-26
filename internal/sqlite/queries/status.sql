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
-- Returns, for each storage with an inventory in use, the latest observation
-- time of a counted path that does not name that inventory beside the
-- inventory's own time, once for observations of reports and once for the
-- others, so that Go compares what each is current through
-- (storage.CurrentThrough).
WITH counted_paths AS (
  SELECT
    p.storage_pk,
    p.observed_at,
    p.observation_from_report,
    p.observation_source,
    p.observation_inventory_id,
    p.version_inventory_id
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
  max(p.observed_at) AS latest_observed_at,
  p.observation_from_report,
  i.observed_through,
  i.report_format
FROM storage_resources AS s
JOIN inventories AS i
  ON i.storage_pk = s.storage_pk
  AND i.id = s.inventory_id
JOIN counted_paths AS p
  ON p.storage_pk = s.storage_pk
  AND NOT (
    p.observation_source = 'inventory'
    AND p.observation_inventory_id IS s.inventory_id
  )
  AND p.version_inventory_id IS NOT s.inventory_id
GROUP BY
  s.storage_pk,
  s.resource_kind,
  s.storage_id,
  p.observation_from_report,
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
