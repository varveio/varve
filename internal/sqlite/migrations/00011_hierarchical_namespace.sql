-- +goose Up

-- Whether the Azure storage account an inventory lists has a hierarchical
-- namespace, which Azure prices apart from a flat one: 1 or 0 as the account
-- told the listing, and null when it did not, for a listing made before Swath
-- recorded it, and for any other storage.
--
-- Goose applies this migration in one transaction with its version row.
ALTER TABLE inventories ADD COLUMN hierarchical_namespace INTEGER CHECK (
  hierarchical_namespace IS NULL OR hierarchical_namespace IN (0, 1)
);
