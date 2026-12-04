-- These declarations expose SQLite-owned runtime tables to sqlc's static
-- catalog. They are generation inputs only and are never applied.

CREATE TABLE goose_db_version (
  id INTEGER PRIMARY KEY,
  version_id INTEGER NOT NULL,
  is_applied INTEGER NOT NULL,
  tstamp TEXT NOT NULL
);

CREATE TABLE sqlite_schema (
  type TEXT NOT NULL,
  name TEXT NOT NULL,
  tbl_name TEXT NOT NULL,
  rootpage INTEGER NOT NULL,
  sql TEXT
);

CREATE TABLE sqlite_sequence (
  name TEXT NOT NULL,
  seq INTEGER NOT NULL
);
