// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"errors"
	"strings"

	sqliteDriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func nullString(value string) sql.NullString {
	return sql.NullString{String: value, Valid: value != ""}
}

func nullInt64(value *int64) sql.NullInt64 {
	if value == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *value, Valid: true}
}

// nullBool stores value as 1 or 0, and nil as null.
func nullBool(value *bool) sql.NullInt64 {
	if value == nil {
		return sql.NullInt64{}
	}
	stored := sql.NullInt64{Valid: true}
	if *value {
		stored.Int64 = 1
	}
	return stored
}

// boolOf reads what nullBool stored.
func boolOf(value sql.NullInt64) *bool {
	if !value.Valid {
		return nil
	}
	return new(value.Int64 == 1)
}

func int64Pointer(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	return &value.Int64
}

// isRecordedInventory reports whether a write was refused because another
// inventory has what is one's alone: the live attempt of its storage, its commit
// key, or its location and manifest. A trigger of the schema refuses it before
// the unique index does.
func isRecordedInventory(err error) bool {
	var sqliteError *sqliteDriver.Error
	return errors.As(err, &sqliteError) && (sqliteError.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE ||
		sqliteError.Code() == sqlite3.SQLITE_CONSTRAINT_TRIGGER && strings.Contains(err.Error(), "inventory already present"))
}
