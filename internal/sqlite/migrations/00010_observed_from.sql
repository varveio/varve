-- +goose Up

-- The earliest read start contributing to a path's current observation.
-- Null for an unobserved path, or for an inventory observation whose
-- covering listing range had no recorded start time (which sorts oldest).
-- For a store's own report (observation_from_report = 1), observed_from is
-- its current_through (48 hours before observed_at).
--
-- Goose applies this migration in one transaction with its version row,
-- so a record is either at version 9 or wholly at version 10, and it is
-- never applied twice.
ALTER TABLE paths ADD COLUMN observed_from TEXT NULL;

UPDATE paths
SET
  observed_from = CASE
    WHEN observation_from_report = 1 THEN strftime('%Y-%m-%dT%H:%M:%S', substr(observed_at, 1, 19), '-48 hours') || substr(observed_at, 20)
    ELSE observed_at
  END
WHERE observed_at IS NOT NULL;
