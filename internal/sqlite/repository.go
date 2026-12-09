// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"syscall"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	sqliteDriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// nullableText stores an empty provenance value as NULL.
func nullableText(value string) any {
	if value == "" {
		return nil
	}

	return value
}

// slugConflict reports the machine, Filesystem or Bucket that owns slug,
// for classifying a unique-constraint failure on a write of a name.
func slugConflict(ctx context.Context, queries *sqlcgen.Queries, slug string) (*storage.SlugConflictError, bool) {
	row, err := queries.GetStorageResourceBySlug(ctx, slug)
	if err != nil {
		return nil, false
	}
	owner, err := ownerID(row.ResourceKind, row.StorageID)
	if err != nil {
		return nil, false
	}

	return &storage.SlugConflictError{Slug: slug, Owner: owner.ID}, true
}

// getStoragePK resolves the storage key of a Filesystem or a Bucket. Any other
// kind, a machine's ID wrapped as a storage ID included, is INVALID_ID, so no
// storage-only operation reaches a machine's row.
func getStoragePK(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID) (int64, error) {
	if id.Type != extid.Filesystem && id.Type != extid.Bucket {
		return 0, apierr.New(apierr.CodeInvalidID, "expected a Filesystem or Bucket ID", map[string]any{"storage_id": id.String()})
	}
	return getOwnerPK(ctx, queries, id.Owner())
}

// getOwnerPK resolves a path's storage key. Machine metadata is read from machines.
func getOwnerPK(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageOrMachineID) (int64, error) {
	storagePK, err := queries.GetStoragePK(ctx, sqlcgen.GetStoragePKParams{ResourceKind: ownerKind(id), StorageID: id.Payload[:]})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, storage.ErrStorageNotFound
	}
	return storagePK, classify(err)
}

func nullableString(value any) (string, bool) {
	switch value := value.(type) {
	case string:
		return value, true
	case []byte:
		return string(value), true
	default:
		return "", false
	}
}

func nullableInt64(value any) (int64, bool) {
	switch value := value.(type) {
	case int64:
		return value, true
	case int:
		return int64(value), true
	default:
		return 0, false
	}
}

func nullableInt64Value(value *int64) any {
	if value == nil {
		return nil
	}

	return *value
}

// nullableFormattedTime is value as the record's RFC 3339 text, or NULL when
// value is nil or outside the years 1 to 9999, which RFC 3339 cannot carry:
// the record keeps such a time as unknown.
func nullableFormattedTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	if year := value.UTC().Year(); year < 1 || year > 9999 {
		return nil
	}

	return formatTime(*value)
}

func nullableTime(value any) (time.Time, bool) {
	raw, ok := nullableString(value)
	if !ok {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || formatTime(parsed) != raw {
		return time.Time{}, false
	}
	return parsed, true
}

// ownerID qualifies a stored payload by its resource kind, a machine
// included.
func ownerID(kind string, payload []byte) (extid.StorageOrMachineID, error) {
	if kind == "machine" {
		if len(payload) != len(extid.Payload{}) {
			return extid.StorageOrMachineID{}, errors.New("database contains invalid machine ID")
		}
		var value extid.Payload
		copy(value[:], payload)
		return extid.NewMachineID(value).Owner(), nil
	}
	id, err := storageID(kind, payload)
	if err != nil {
		return extid.StorageOrMachineID{}, err
	}
	return id.Owner(), nil
}

func storageID(kind string, payload []byte) (extid.StorageID, error) {
	if len(payload) != len(extid.Payload{}) {
		return extid.StorageID{}, errors.New("database contains invalid storage ID")
	}
	typeCode := extid.Filesystem
	if kind == "bucket" {
		typeCode = extid.Bucket
	} else if kind != "filesystem" {
		return extid.StorageID{}, errors.New("database contains invalid storage kind")
	}
	var value extid.Payload
	copy(value[:], payload)
	return extid.StorageID{ID: extid.ID{Type: typeCode, Payload: value}}, nil
}

// resourceKind is the resource_kind of a storage ID; any other kind matches
// no row.
func resourceKind(id extid.StorageID) string {
	switch id.Type {
	case extid.Filesystem:
		return "filesystem"
	case extid.Bucket:
		return "bucket"
	default:
		return ""
	}
}

// ownerKind is the resource_kind of a registered path's owner.
func ownerKind(id extid.StorageOrMachineID) string {
	switch id.Type {
	case extid.Bucket:
		return "bucket"
	case extid.Machine:
		return "machine"
	default:
		return "filesystem"
	}
}

func formatTime(value time.Time) string {
	return value.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func rowsChanged(result sql.Result) (bool, error) {
	count, err := result.RowsAffected()
	if err != nil {
		return false, classify(err)
	}
	return count > 0, nil
}

func classify(err error) error {
	return classifyRecordError(err, "")
}

func classifyRecordError(err error, path string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var sqliteError *sqliteDriver.Error
	var primary int
	if errors.As(err, &sqliteError) {
		primary = sqliteError.Code() & 0xff
	}

	var message string
	switch {
	case path != "" && primary == sqlite3.SQLITE_CORRUPT:
		message = path + " may be damaged. To restore the record from a backup, see https://varve.io/docs/guide/restore"
	case path != "" && primary == sqlite3.SQLITE_NOTADB:
		message = path + " is not a readable Varve record; set VARVE_HOME to another record folder"
	case primary == sqlite3.SQLITE_BUSY || primary == sqlite3.SQLITE_LOCKED:
		message = "store is busy"
	case primary == sqlite3.SQLITE_FULL || errors.Is(err, syscall.ENOSPC):
		message = "the disk holding the record is full"
	case primary == sqlite3.SQLITE_IOERR || errors.Is(err, syscall.EIO):
		message = "the disk holding the record may be full or failing"
	case primary == sqlite3.SQLITE_READONLY && path == "":
		// SQLite reports a write through a store opened only for reading
		// and one through a read-only database file with the same code.
		message = "the record cannot be written: it was opened only for reading, or its file is read-only"
	case folderRefusal(err):
		message = "check that the record folder"
		if path != "" {
			message += " " + filepath.Dir(path)
		}
		message += " is accessible and writable"
	default:
		return err
	}
	return apierr.Wrap(apierr.CodeUnavailable, message, nil, recordFailure{err})
}

// folderRefusal reports whether err is a refusal to open or write the
// record's files, as when its folder cannot be written.
func folderRefusal(err error) bool {
	if err == nil {
		return false
	}
	var sqliteError *sqliteDriver.Error
	var primary int
	if errors.As(err, &sqliteError) {
		primary = sqliteError.Code() & 0xff
	}
	return primary == sqlite3.SQLITE_READONLY || primary == sqlite3.SQLITE_CANTOPEN ||
		errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS)
}

// recordFailure marks a cause that classifyRecordError found to be a
// failure of the record itself. It reads and unwraps as the cause.
type recordFailure struct {
	error
}

func (failure recordFailure) Unwrap() error {
	return failure.error
}

// IsRecordFailure reports whether err is a failure of the record itself:
// its store busy, its disk full or failing, or its folder or file not
// writable.
func IsRecordFailure(err error) bool {
	var failure recordFailure
	return errors.As(err, &failure)
}

func isConstraint(err error) bool {
	var sqliteError *sqliteDriver.Error
	return errors.As(err, &sqliteError) && sqliteError.Code()&0xff == sqlite3.SQLITE_CONSTRAINT
}
