-- name: RequestListingCancel :execrows
-- A pending or running managed inventory is asked to stop: it becomes
-- canceling, with the time of the first request, which a later request
-- never moves.
UPDATE inventories
SET
  status = 'canceling',
  engine_phase = CASE WHEN status = 'pending' THEN NULL ELSE engine_phase END,
  cancel_requested_at = sqlc.arg(cancel_requested_at)
WHERE inventory_id = sqlc.arg(inventory_id)
  AND ownership = 'managed'
  AND status IN ('pending', 'running');

-- name: GetListingAttemptState :one
-- What the process that carries an attempt reads of it while it runs:
-- its status, whether a cancel was asked for, and the beginning of the
-- earliest attempt whose listing it carries on (observed_from, null when
-- it began anew).
SELECT
  status,
  cancel_requested_at,
  observed_from
FROM inventories
WHERE inventory_id = sqlc.arg(inventory_id)
  AND attempt = CAST(sqlc.arg(attempt) AS INTEGER);

-- name: ResumeListing :execrows
-- An interrupted managed inventory starts its next attempt, pending. When
-- the attempt carries on from the checkpoint, observed_from keeps the
-- beginning of the earliest attempt the listing keeps anything of;
-- otherwise the listing begins anew and keeps nothing of the earlier ones.
UPDATE inventories
SET
  status = 'pending',
  attempt = attempt + 1,
  attempt_started_at = NULL,
  cancel_requested_at = NULL,
  finished_at = NULL,
  interruption_reason = NULL,
  listing_error = NULL,
  observed_from = CASE
    WHEN CAST(sqlc.arg(carries_on) AS INTEGER) = 1 THEN coalesce(observed_from, attempt_started_at)
    ELSE NULL
  END
WHERE inventory_id = sqlc.arg(inventory_id)
  AND attempt = CAST(sqlc.arg(attempt) AS INTEGER)
  AND ownership = 'managed'
  AND status = 'interrupted';

-- name: SetInventoryFolderStatus :exec
-- The registered folder whose direct varve.inventory_id names the
-- inventory gets its status as varve.inventory_status; an inventory with
-- no registered folder has nothing written.
INSERT INTO path_tags (
  path_pk,
  key,
  value
)
SELECT
  path_pk,
  'varve.inventory_status',
  CAST(sqlc.arg(status) AS TEXT)
FROM path_attributes
WHERE key = 'varve.inventory_id'
  AND kind = 's'
  AND value = CAST(sqlc.arg(inventory_id) AS TEXT)
ON CONFLICT(path_pk, key) DO UPDATE SET
  value = excluded.value;
