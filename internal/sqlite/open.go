// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/varveio/varve/internal/sqlite/childsqlc"
	_ "modernc.org/sqlite"
)

// Store owns one SQLite connection pool. listingHome is the home a managed
// listing in use is read in (SetListingHome).
type Store struct {
	db          *sql.DB
	children    *childsqlc.Queries
	listingHome string
}

// Open creates the private application directory and opens the database,
// creating its schema when it has none. A database at another schema version
// is refused.
func Open(ctx context.Context, path string) (*Store, error) {
	store, err := openWritable(ctx, path)
	return store, classifyRecordError(err, filepath.Dir(path))
}

func openWritable(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("database path is required")
	}

	if err := prepareApplicationDirectory(path); err != nil {
		return nil, err
	}

	lock, err := lockMigrations(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Unlock() }()

	if err := createRecord(path); err != nil {
		return nil, err
	}
	validated, err := validateReadAndClose(ctx, path)
	if err != nil {
		return nil, err
	}
	if recordValidated != nil {
		recordValidated(path)
	}
	if err := repairRecordFileModes(path, validated); err != nil {
		return nil, err
	}

	db, err := openDatabase(ctx, writableDataSourceName(path, "rw"), "database")
	if err != nil {
		return nil, err
	}
	if err := requireValidatedRecord(ctx, db, path, validated); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if err := enableWAL(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	db, err = migrateOpenedDatabase(ctx, db)
	if err != nil {
		return nil, err
	}

	return newStore(ctx, db)
}

// validateReadAndClose validates the record at path and closes that
// connection, and returns the record's file as it found it before the
// validation, by which the mode repair and the writable open that follow
// recognize the file validated (requireSameRecord). A record missing then
// is refused.
func validateReadAndClose(ctx context.Context, path string) (os.FileInfo, error) {
	validated, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, replacedRecordError(path)
	}
	if err != nil {
		return nil, fmt.Errorf("inspect database: %w", err)
	}

	db, exists, _, err := openValidatedRead(ctx, path)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, replacedRecordError(path)
	}
	if err := db.Close(); err != nil {
		return nil, fmt.Errorf("close schema validation connection: %w", err)
	}

	return validated, nil
}

// recordValidated, when set, runs in openWritable after the record is
// validated and before its mode is repaired. Tests set it.
var recordValidated func(path string)

// requireValidatedRecord refuses the writable connection db unless, once
// it is open, the file at path is still the one validated and the schema
// db itself reads passes validateSchemaVersion, so that a database another
// process puts at the path after the validation is refused before anything
// writes through db. A database moved in just before the open, with the
// validated file moved back just after it, is still refused by what db
// reads, unless it is one validation would accept at the path anyway.
func requireValidatedRecord(ctx context.Context, db *sql.DB, path string, validated os.FileInfo) error {
	if err := requireSameRecord(path, validated); err != nil {
		return err
	}
	_, err := validateSchemaVersion(ctx, db, path)
	return err
}

// requireSameRecord refuses the record at path unless it is the file
// validated.
func requireSameRecord(path string, validated os.FileInfo) error {
	current, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect database: %w", err)
	}
	if err != nil || !os.SameFile(current, validated) {
		return replacedRecordError(path)
	}
	return nil
}

func replacedRecordError(path string) error {
	return fmt.Errorf("database %s was moved or replaced while varve opened it, and varve leaves what is there unchanged; open the record again", path)
}

func enableWAL(ctx context.Context, db *sql.DB) error {
	var mode string
	// Inline: sqlc cannot express a PRAGMA.
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		return fmt.Errorf("set database journal mode: %w", err)
	}
	if mode != "wal" {
		return fmt.Errorf("set database journal mode: got %q, want WAL", mode)
	}
	return nil
}

// OpenRead opens an existing database, creating the schema of one that has
// none before serving reads. A missing database is not created.
func OpenRead(ctx context.Context, path string) (*Store, bool, error) {
	store, exists, err := openRead(ctx, path)
	return store, exists, classifyRecordError(err, filepath.Dir(path))
}

func openRead(ctx context.Context, path string) (*Store, bool, error) {
	db, exists, version, err := openValidatedRead(ctx, path)
	if err != nil {
		return nil, exists, err
	}
	if !exists {
		return nil, false, nil
	}
	if version == latestSchemaVersion {
		store, err := newStore(ctx, db)
		return store, true, err
	}
	if err := db.Close(); err != nil {
		return nil, true, fmt.Errorf("close schema validation connection: %w", err)
	}

	lock, err := lockMigrations(ctx, path)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = lock.Unlock() }()

	return openReadAfterMigrationLock(ctx, path)
}

// Close releases the database connection.
func (store *Store) Close() error {
	if store.children == nil {
		return store.db.Close()
	}
	return errors.Join(store.children.Close(), store.db.Close())
}

func newStore(ctx context.Context, db *sql.DB) (*Store, error) {
	children, err := childsqlc.Prepare(ctx, db)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("prepare children queries: %w", err)
	}

	return &Store{db: db, children: children}, nil
}

// openReadAfterMigrationLock checks again after the caller has acquired the
// migration lock, creating the schema only when it is still missing.
func openReadAfterMigrationLock(ctx context.Context, path string) (*Store, bool, error) {
	db, exists, version, err := openValidatedRead(ctx, path)
	if err != nil {
		return nil, exists, err
	}
	if !exists {
		return nil, false, nil
	}
	if version == latestSchemaVersion {
		store, err := newStore(ctx, db)
		return store, true, err
	}
	if err := db.Close(); err != nil {
		return nil, true, fmt.Errorf("close schema validation connection: %w", err)
	}
	if err := prepareApplicationDirectory(path); err != nil {
		return nil, true, err
	}
	if err := repairRecordFileModes(path, nil); err != nil {
		return nil, true, err
	}

	migrationDB, err := migrateExistingDatabase(ctx, path)
	if err != nil {
		return nil, true, err
	}
	if err := migrationDB.Close(); err != nil {
		return nil, true, fmt.Errorf("close migrated database: %w", err)
	}

	db, exists, _, err = openValidatedRead(ctx, path)
	if err != nil {
		return nil, exists, err
	}
	if !exists {
		return nil, false, nil
	}

	store, err := newStore(ctx, db)
	return store, true, err
}

func openDatabase(ctx context.Context, dataSource, purpose string) (*sql.DB, error) {
	connector, err := newRecordConnector(dataSource, nativeRecordPathFlavor)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", purpose, err)
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping %s: %w", purpose, err)
	}

	return db, nil
}

// openRecords counts the SQLite connections this process has open on each
// record. SQLite locks the record and its -shm file with POSIX advisory
// locks, which the system releases, for the whole process, when the process
// closes any descriptor of the file; SQLite shares one descriptor per file
// among its own connections for that reason, but a descriptor varve opens
// itself is outside it. The mode repair (repairRecordModes) opens and
// closes one, so it runs only while the count of the record is zero, and
// holds the count's lock until it has closed it, so that no connection
// opens on the record in between; the record's creation (createRecord)
// holds the lock the same way.
var openRecords = recordConnections{open: map[recordKey]int{}}

// registeredDriver is the SQLite driver registered as "sqlite".
var registeredDriver = sync.OnceValues(func() (driver.Driver, error) {
	db, err := sql.Open("sqlite", "")
	if err != nil {
		return nil, err
	}
	defer db.Close()

	return db.Driver(), nil
})

// recordEntrySuffixes name, after the record's path, the entries kept
// beside the record: the migration lock and SQLite's rollback journal,
// write-ahead log and shared-memory index.
var recordEntrySuffixes = []string{".migrate.lock", "-journal", "-wal", "-shm"}

// gooseVersionColumns are the columns the pinned goose's SQLite dialect
// declares for its version table, in order.
var gooseVersionColumns = []versionColumn{
	{name: "id", declaredType: "INTEGER", primaryKey: true},
	{name: "version_id", declaredType: "INTEGER", notNull: true},
	{name: "is_applied", declaredType: "INTEGER", notNull: true},
	{name: "tstamp", declaredType: "TIMESTAMP", defaultValue: sql.NullString{String: "datetime('now')", Valid: true}},
}
