-- +goose Up

-- An inventory can be a report that a store wrote about itself, converted by
-- swath import. report_format names the kind of report, and is null for a
-- listing. A report states one time, which observed_from and observed_through
-- both hold. It can lack recent changes, so what an observation read from one
-- says is current only through an earlier time (storage.CurrentThrough). An
-- observation outlives its inventory, and so says itself that it is a report's.
--
-- Goose applies this migration in one transaction with its version row.
ALTER TABLE inventories ADD COLUMN report_format TEXT CHECK (
  report_format IS NULL
  OR (length(report_format) > 0 AND origin = 'imported' AND observed_from IS observed_through)
);

ALTER TABLE paths ADD COLUMN observation_from_report INTEGER NOT NULL DEFAULT 0 CHECK (
  observation_from_report = 0
  OR (observation_from_report = 1 AND observation_source IS 'inventory')
);
