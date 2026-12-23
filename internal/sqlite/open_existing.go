// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/varveio/varve/internal/apierr"
)

// OpenExisting opens for writing the database at path when it is there and
// holds the schema this binary writes. It creates nothing, takes no
// migration lock, applies no migration and changes no permission or
// journal mode: a database that is not there, or that another process
// removes while it is opened, is an error, and one at another schema
// version is refused.
func OpenExisting(ctx context.Context, path string) (*Store, error) {
	store, err := openExisting(ctx, path, newStore)
	return store, classifyRecordError(err, path)
}

// openExisting refuses the record through a read-only connection before it
// opens one for writing, then builds the Store with build. A writable
// connection rebuilds the -shm index on open and, closing as the record's
// last connection, checkpoints the -wal frames into the database and
// removes both files. So a read connection held open across the writable
// open keeps a failed open from being that last connection: the database
// and -wal stay as they were, frames another process committed during the
// open included. That read connection creates the -shm index when the
// record has none, and the -wal file when the record has none; being
// read-only, it removes neither when it closes, so a failed open of a
// record with no -wal file leaves one, empty or holding only frames
// another process committed.
func openExisting(ctx context.Context, path string, build func(context.Context, *sql.DB) (*Store, error)) (*Store, error) {
	exists, err := databaseExists(path)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("open database %s: %w", path, fs.ErrNotExist)
	}

	sidecars, err := inspectSidecars(path)
	if err != nil {
		return nil, err
	}
	if err := refuseBeforeWriting(ctx, path, sidecars); err != nil {
		return nil, err
	}

	guard, err := openDatabase(ctx, readDataSourceName(path), "database to hold its write-ahead log")
	if err != nil {
		return nil, err
	}
	// The read takes the shared lock the guard holds until it closes.
	if err := requireLatestSchema(ctx, guard, path); err != nil {
		return nil, errors.Join(err, guard.Close())
	}

	store, err := openExistingForWriting(ctx, path, build)
	if err != nil {
		return nil, errors.Join(err, guard.Close())
	}
	if err := guard.Close(); err != nil {
		return nil, errors.Join(fmt.Errorf("close write-ahead log guard: %w", err), store.Close())
	}

	return store, nil
}

// recordSidecars records what the database's -wal, -shm and -journal
// files held before OpenExisting opened anything.
type recordSidecars struct {
	walFrames  bool
	shm        bool
	hotJournal bool
}

func inspectSidecars(path string) (recordSidecars, error) {
	_, walSize, err := statSidecar(path + "-wal")
	if err != nil {
		return recordSidecars{}, err
	}
	shm, _, err := statSidecar(path + "-shm")
	if err != nil {
		return recordSidecars{}, err
	}
	_, journalSize, err := statSidecar(path + "-journal")
	if err != nil {
		return recordSidecars{}, err
	}

	return recordSidecars{
		walFrames:  walSize > 0,
		shm:        shm,
		hotJournal: journalSize > 0,
	}, nil
}

// statSidecar reports whether the sidecar at path is there, and its size.
// One that is being deleted (sidecarDeleted) is not.
func statSidecar(path string) (bool, int64, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || sidecarDeleted(path, err) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, fmt.Errorf("inspect database sidecar: %w", err)
	}

	return true, info.Size(), nil
}

// refuseBeforeWriting reads the schema version through a read-only
// connection that changes none of the record's files where SQLite can
// (checkDataSourceName), and refuses a version this binary does not write.
func refuseBeforeWriting(ctx context.Context, path string, sidecars recordSidecars) error {
	db, err := openDatabase(ctx, checkDataSourceName(path, sidecars), "database for schema validation")
	if err != nil {
		return err
	}
	return errors.Join(requireLatestSchema(ctx, db, path), db.Close())
}

// checkDataSourceName returns the read-only data source through which a
// check reads the database at path before an open that may write its files.
// With frames in the -wal file, the read maps an existing -shm file
// read-only (readonly_shm): when no other process holds the index, SQLite
// reads the frames into its own memory. With no -shm file, readonly_shm
// cannot open the database, so the read creates the index and changes
// neither the database nor -wal. A -wal file with no frames, or none,
// leaves every committed page in the database file, so the read opens that
// file alone (immutable) and creates no sidecar; frames another process
// writes after the check are read by the checks that follow it. A
// nonempty -journal needs a read that checks it and refuses it when hot.
// The ordinary read checks it. For an unstamped WAL database with frames
// and -shm, readonly_shm also checks it without changing the index.
func checkDataSourceName(path string, sidecars recordSidecars) string {
	dataSource := readDataSourceName(path)
	if sidecars.hotJournal {
		if sidecars.walFrames && sidecars.shm {
			id, walMode, read, err := committedApplicationID(path)
			if err == nil && read && walMode && id == 0 {
				return dataSource + "&readonly_shm=1"
			}
		}
		return dataSource
	}

	switch {
	case sidecars.walFrames && sidecars.shm:
		dataSource += "&readonly_shm=1"
	case !sidecars.walFrames:
		dataSource += "&immutable=1"
	}

	return dataSource
}

// openExistingForWriting opens the database for writing, checks its schema
// again against a process that changed it after the read-only check, and
// builds the Store.
func openExistingForWriting(ctx context.Context, path string, build func(context.Context, *sql.DB) (*Store, error)) (*Store, error) {
	db, err := openDatabase(ctx, writableDataSourceName(path, "rw"), "database")
	if err != nil {
		return nil, err
	}
	if err := requireLatestSchema(ctx, db, path); err != nil {
		return nil, errors.Join(err, db.Close())
	}

	return build(ctx, db)
}

// requireLatestSchema refuses a database whose schema is not the one this
// binary writes, an empty one included.
func requireLatestSchema(ctx context.Context, db *sql.DB, path string) error {
	version, err := validateSchemaVersion(ctx, db, path)
	if err != nil {
		return err
	}
	if version != latestSchemaVersion {
		message := fmt.Sprintf("database %s holds no record this binary can settle in place", path)
		return apierr.New(apierr.CodeUnavailable, message, nil)
	}

	return nil
}

func writableDataSourceName(path, mode string) string {
	u := recordFileURL(path)
	u.RawQuery = "mode=" + mode + "&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)&_txlock=immediate"

	return u.String()
}
