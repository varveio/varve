// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/sqlite/childsqlc"
	_ "modernc.org/sqlite"
)

// Store owns one SQLite connection pool. listingHome is the home a managed
// listing in use is read in (SetListingHome).
type Store struct {
	db          *sql.DB
	children    *childsqlc.Queries
	listingHome string
	// cleanupDir is a private temporary folder holding a read-only copy of
	// a record whose own folder could not be written; Close removes it.
	cleanupDir string

	// readOnly is set for a store OpenReadOnly opened, whose pool keeps a
	// connection for DataVersion.
	readOnly bool
	// version is the connection DataVersion asks on, held from its first
	// ask until Close: data_version compares only the reads of one
	// connection. versionMu guards it.
	versionMu sync.Mutex
	version   *sql.Conn

	// upgradedFrom is the schema version the open found the record at
	// before it upgraded it in place, 0 when it upgraded none (Upgraded).
	upgradedFrom int64
}

// Open creates the private application directory and opens the database,
// creating its schema when it has none and upgrading in place one at an
// older schema version, under the migration lock. A database at a newer
// schema version is refused. Upgraded reports an upgrade.
func Open(ctx context.Context, path string) (*Store, error) {
	store, err := openWritable(ctx, path)
	return store, classifyRecordError(err, path)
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
	version, err := requireValidatedRecord(ctx, db, path, validated)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if version == 0 {
		if err := enableIncrementalVacuum(ctx, db); err != nil {
			return nil, errors.Join(err, db.Close())
		}
	}
	if err := enableWAL(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	db, err = migrateOpenedDatabase(ctx, db)
	if err != nil {
		return nil, err
	}

	return migratedStore(ctx, db, version)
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
// reads, unless it is one validation would accept at the path anyway. It
// returns the schema version db reads.
func requireValidatedRecord(ctx context.Context, db *sql.DB, path string, validated os.FileInfo) (int64, error) {
	if err := requireSameRecord(path, validated); err != nil {
		return 0, err
	}
	return validateSchemaVersion(ctx, db, path)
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
// none, or upgrading one at an older schema version, under the migration
// lock before serving reads, as Open does. A missing database is not
// created. Upgraded reports an upgrade.
//
// When the record's folder cannot be written to create -wal or -shm
// sidecars, OpenRead copies a cleanly checkpointed current-schema record
// (no -wal file and no hot rollback journal) into a private temporary
// folder and opens that copy normally, removing the temporary folder on
// Close. The copy is of one committed state (copyCheckpointedRecord): a
// record that another process opens or changes during it is refused as busy.
// A record with a -wal file it cannot read or a hot journal, at an older
// schema that would need migration, or, on Linux, mounted without its folder
// is refused too.
func OpenRead(ctx context.Context, path string) (*Store, bool, error) {
	store, exists, err := openRead(ctx, path)
	var refusal *apierr.Error
	if errors.As(err, &refusal) {
		// It names its reason already, and may wrap the folder's
		// permission error, which would be classified in its place.
		return store, exists, err
	}
	return store, exists, classifyRecordError(err, path)
}

func openRead(ctx context.Context, path string) (*Store, bool, error) {
	unwritable, known := folderWriteRefusal(filepath.Dir(path))
	db, exists, version, err := openValidatedRead(ctx, path)
	if err != nil {
		if ctx.Err() != nil {
			return nil, exists, ctx.Err()
		}
		if exists && folderRefusal(err) && (unwritable != nil || !known) {
			return openReadFromSnapshotCopy(ctx, path, errors.Join(err, unwritable))
		}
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
	if unwritable != nil {
		return nil, true, readOnlySchemaError(path, version, unwritable)
	}

	lock, err := lockMigrations(ctx, path)
	if err != nil {
		if folderRefusal(err) {
			return nil, true, readOnlySchemaError(path, version, err)
		}
		return nil, true, err
	}
	defer func() { _ = lock.Unlock() }()

	return openReadAfterMigrationLock(ctx, path)
}

// readOnlySchemaError refuses a record that needs an upgrade its folder
// does not allow. It keeps cause, by whose system error the CLI advises
// another record folder.
func readOnlySchemaError(path string, version int64, cause error) error {
	if version == 0 {
		message := fmt.Sprintf("database %s holds no record yet and its folder cannot be written. Open it once where its folder is writable", path)
		return apierr.Wrap(apierr.CodeUnavailable, message, nil, apierr.RecordFailure(cause))
	}
	message := fmt.Sprintf("database %s was written by an earlier Varve, at schema version %d, and its folder cannot be written to upgrade it. Run varve status once where its folder is writable", path, version)
	return apierr.Wrap(apierr.CodeUnavailable, message, nil, apierr.RecordFailure(cause))
}

// openReadFromSnapshotCopy copies a cleanly checkpointed record whose
// folder cannot be written into a private temporary folder and opens the
// copy with normal SQLite read-only locking (never immutable=1). It holds
// openRecords while reading the raw file descriptor so closing it never
// drops POSIX locks held by other connections in this process, nor one of
// theirs the copy's own (copyCheckpointedRecord).
func openReadFromSnapshotCopy(ctx context.Context, path string, originalErr error) (*Store, bool, error) {
	if ctx.Err() != nil {
		return nil, true, ctx.Err()
	}

	tmpDir, copyPath, err := copyCheckpointedRecord(ctx, path)
	if err != nil {
		if errors.Is(err, errSnapshotNotCheckpointed) {
			return nil, true, originalErr
		}
		return nil, true, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	db, err := openDatabase(ctx, readDataSourceName(copyPath), "database copy for read-only access")
	if err != nil {
		if ctx.Err() != nil {
			return nil, true, ctx.Err()
		}
		return nil, true, temporaryFolderRefusal(err)
	}

	version, err := validateSchemaVersion(ctx, db, path)
	if err != nil {
		_ = db.Close()
		if ctx.Err() != nil {
			return nil, true, ctx.Err()
		}
		return nil, true, err
	}
	if version < latestSchemaVersion {
		return nil, true, errors.Join(readOnlySchemaError(path, version, originalErr), db.Close())
	}

	store, err := newStore(ctx, db)
	if err != nil {
		return nil, true, err
	}
	store.cleanupDir = tmpDir
	cleanup = false
	return store, true, nil
}

var errSnapshotNotCheckpointed = errors.New("record has uncheckpointed sidecars")

// errRecordLocked reports that another process holds the record's
// EXCLUSIVE lock.
var errRecordLocked = errors.New("another process holds the record locked")

// sqliteSharedFirst and sqliteSharedSize are the bytes of the database file
// that SQLite's default locking uses, on Unix and on Windows, as the driver
// (modernc.org/sqlite) does: a connection's SHARED lock is a read lock of
// them, and its EXCLUSIVE lock a write lock.
const (
	sqliteSharedFirst = 0x40000000 + 2
	sqliteSharedSize  = 510
)

// copyCheckpointedRecord copies the record at path, which must hold every
// committed page, into a new private folder, and returns that folder and
// the copy's path.
//
// SQLite cannot make this copy safely: a WAL database with no -wal file, in
// a folder where none can be created, opens only as immutable. Such a source
// can feed SQLite's backup, but it takes no lock, so a concurrent writer can
// change the pages under it. So the copy holds SQLite's SHARED lock on the
// file itself, and takes a missing -wal file, before and after, as proof
// that no page changed:
//
//   - A writer in rollback-journal mode, a change of journal mode, and the
//     checkpoint of the last connection to close each need the EXCLUSIVE
//     lock, which the SHARED lock withholds.
//   - A writer in WAL mode creates the -wal file before it writes, and
//     removing that file needs the EXCLUSIVE lock too. One that checkpoints
//     during the copy therefore leaves it there, if only empty.
//
// This holds for processes that follow SQLite's locking, on a filesystem
// that carries it, and that open the record in this folder. A database file
// mounted without its folder hides the -wal file, and is refused where the
// system shows it (mountedAlone).
func copyCheckpointedRecord(ctx context.Context, path string) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}

	key, err := keyOfRecord(path)
	if err != nil {
		return "", "", err
	}
	open, release := openRecords.hold(key)
	defer release()
	if open {
		return "", "", errSnapshotNotCheckpointed
	}
	if mountedAlone(path) {
		message := fmt.Sprintf("database %s is mounted without its folder, so any changes still in %s-wal beside the original cannot be seen. Mount the folder that holds the record, not the file alone", path, filepath.Base(path))
		return "", "", apierr.New(apierr.CodeUnavailable, message, nil)
	}

	src, ok, err := openRecordFile(path)
	if err != nil {
		return "", "", err
	}
	if !ok {
		return "", "", errSnapshotNotCheckpointed
	}
	defer func() { _ = src.Close() }()
	beforeStat, err := src.Stat()
	if err != nil {
		return "", "", fmt.Errorf("inspect database before snapshot copy: %w", err)
	}
	// The lock lasts until src is closed.
	if err := lockRecordShared(src); errors.Is(err, errRecordLocked) {
		return "", "", busyRecordError(err)
	} else if err != nil {
		return "", "", fmt.Errorf("lock database for snapshot copy: %w", err)
	}
	if atRest, err := recordAtRest(path); err != nil {
		return "", "", err
	} else if !atRest {
		return "", "", errSnapshotNotCheckpointed
	}

	dir, err := os.MkdirTemp("", "varve-ro-*")
	if err != nil {
		return "", "", temporaryFolderRefusal(fmt.Errorf("create read-only snapshot folder: %w", err))
	}
	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.RemoveAll(dir)
		}
	}()
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", "", temporaryFolderRefusal(fmt.Errorf("set read-only snapshot folder mode: %w", err))
	}

	copyPath := filepath.Join(dir, filepath.Base(path))
	dst, err := os.OpenFile(copyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", "", temporaryFolderRefusal(fmt.Errorf("create read-only snapshot file: %w", err))
	}
	copyErr := copyFileWithContext(ctx, dst, src)
	closeErr := dst.Close()
	if copyErr != nil {
		return "", "", copyErr
	}
	if closeErr != nil {
		return "", "", temporaryFolderRefusal(closeErr)
	}

	if atRest, err := recordAtRest(path); err != nil {
		return "", "", err
	} else if !atRest {
		return "", "", busyRecordError(errors.New("another process opened the record while it was copied"))
	}
	// A program that replaces or overwrites the file takes no lock; this
	// sees the ones that leave a trace.
	afterStat, err := os.Lstat(path)
	if err != nil {
		return "", "", fmt.Errorf("inspect database after snapshot copy: %w", err)
	}
	if !os.SameFile(beforeStat, afterStat) ||
		beforeStat.Size() != afterStat.Size() ||
		!beforeStat.ModTime().Equal(afterStat.ModTime()) {
		return "", "", replacedRecordError(path)
	}

	keepTmp = true
	return dir, copyPath, nil
}

// recordAtRest reports whether no -wal file, empty or not, and no nonempty
// -journal file is beside the record, so that the database file holds every
// committed page and no other. An empty -wal file is what a checkpoint that
// has just changed the database can leave.
func recordAtRest(path string) (bool, error) {
	wal, _, err := statSidecar(path + "-wal")
	if err != nil {
		return false, err
	}
	_, journalSize, err := statSidecar(path + "-journal")
	if err != nil {
		return false, err
	}

	return !wal && journalSize == 0, nil
}

// busyRecordError is the refusal of a record that another process is
// changing, as SQLite's own busy errors are refused (classifyRecordError).
func busyRecordError(cause error) error {
	return apierr.Wrap(apierr.CodeUnavailable, "store is busy", nil, apierr.RecordFailure(cause))
}

// temporaryFolderRefusal is the refusal of a copy that the system's temporary
// folder cannot take, which no change to the record's folder would fix.
func temporaryFolderRefusal(cause error) error {
	message := fmt.Sprintf("check that the temporary folder %s is writable and has room for a copy of the record", os.TempDir())
	return apierr.Wrap(apierr.CodeUnavailable, message, nil, temporaryFolderError{cause})
}

// temporaryFolderError marks a failure in the temporary folder.
type temporaryFolderError struct {
	error
}

func (e temporaryFolderError) Unwrap() error {
	return e.error
}

// TemporaryFolder reports that the failure is not in the record's home, to
// the CLI, which then does not advise another VARVE_HOME.
func (temporaryFolderError) TemporaryFolder() bool {
	return true
}

// recordCopying, when set, runs after each part of the record that
// copyCheckpointedRecord has copied. Tests set it.
var recordCopying func()

func copyFileWithContext(ctx context.Context, dst io.Writer, src io.Reader) error {
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return temporaryFolderRefusal(werr)
			}
			if recordCopying != nil {
				recordCopying()
			}
		}
		if errors.Is(rerr, io.EOF) {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

// OpenReadOnly opens an existing database for reading only, as a
// read-only server reads it. Unlike OpenRead, it takes no migration lock,
// repairs no file mode and applies no migration: a database at any schema
// version but the one this binary writes, an empty one included, is
// refused and left as it is. A missing database is not created. SQLite can
// still create an empty write-ahead log and its index beside a database
// that has none, as any read of the database can; in a folder it cannot
// write, a database without them is refused, saying so.
func OpenReadOnly(ctx context.Context, path string) (*Store, bool, error) {
	store, exists, err := openReadOnly(ctx, path)
	if folderRefusal(err) && missingSidecar(path) {
		message := fmt.Sprintf("the record %s cannot be opened read-only: a read of it needs %s-wal and %s-shm beside it, and its folder holds neither and cannot be written to create them. Create both files there, or open the record once where its folder is writable", path, filepath.Base(path), filepath.Base(path))
		return nil, exists, apierr.Wrap(apierr.CodeUnavailable, message, nil, apierr.RecordFailure(err))
	}
	return store, exists, classifyRecordError(err, path)
}

// missingSidecar reports whether the write-ahead log or its index is not
// beside the database at path.
func missingSidecar(path string) bool {
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(path + suffix); errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

func openReadOnly(ctx context.Context, path string) (*Store, bool, error) {
	db, exists, version, err := openValidatedRead(ctx, path)
	if err != nil || !exists {
		return nil, exists, err
	}
	if version == 0 {
		message := fmt.Sprintf("database %s holds no record yet: no open has finished it, and a read-only server finishes none. Open it once without --read-only", path)
		return nil, true, errors.Join(apierr.New(apierr.CodeUnavailable, message, nil), db.Close())
	}
	if version < latestSchemaVersion {
		message := fmt.Sprintf("database %s was written by an earlier Varve, at schema version %d, and a read-only server upgrades no record. Run varve status once, or varve serve without --read-only, to upgrade it", path, version)
		return nil, true, errors.Join(apierr.New(apierr.CodeUnavailable, message, nil), db.Close())
	}

	// A writer serializes on one connection; reads need not, so one slow
	// read does not hold every other.
	db.SetMaxOpenConns(readOnlyConnections + 1)
	db.SetMaxIdleConns(readOnlyConnections + 1)

	store, err := newStore(ctx, db)
	if store != nil {
		store.readOnly = true
	}
	return store, true, err
}

// readOnlyConnections is the most connections a read-only server reads its
// record with at once, besides the one DataVersion holds.
const readOnlyConnections = 4

// Close releases the database connection and removes any private temporary
// snapshot folder created for a read-only folder open.
func (store *Store) Close() error {
	store.versionMu.Lock()
	var version error
	if store.version != nil {
		version = store.version.Close()
		store.version = nil
	}
	store.versionMu.Unlock()
	var err error
	if store.children == nil {
		err = errors.Join(version, store.db.Close())
	} else {
		err = errors.Join(version, store.children.Close(), store.db.Close())
	}
	if store.cleanupDir != "" {
		err = errors.Join(err, os.RemoveAll(store.cleanupDir))
		store.cleanupDir = ""
	}
	return err
}

var errNoDataVersion = errors.New("only a store opened read-only reads its data_version")

// DataVersion is SQLite's data_version of the record, as one connection
// held for it reads it: it changes whenever another connection, of this
// process or another, commits to the record, and at no other time. Only a
// store OpenReadOnly opened, whose pool keeps a connection free for it,
// reads it; any other answers errNoDataVersion, since holding its one
// connection would stop every other read.
func (store *Store) DataVersion(ctx context.Context) (int64, error) {
	if !store.readOnly {
		return 0, errNoDataVersion
	}
	store.versionMu.Lock()
	defer store.versionMu.Unlock()
	if store.version == nil {
		conn, err := store.db.Conn(ctx)
		if err != nil {
			return 0, err
		}
		store.version = conn
	}

	var version int64
	// Inline: sqlc cannot express a PRAGMA.
	err := store.version.QueryRowContext(ctx, "PRAGMA data_version").Scan(&version)
	return version, err
}

// Upgraded reports the schema version the open found the record at and
// the version it upgraded the record to in place. ok is false when the
// open upgraded no record: it created the record, or found it at the
// latest version.
func (store *Store) Upgraded() (from, to int64, ok bool) {
	if store.upgradedFrom == 0 {
		return 0, 0, false
	}
	return store.upgradedFrom, latestSchemaVersion, true
}

func newStore(ctx context.Context, db *sql.DB) (*Store, error) {
	children, err := childsqlc.Prepare(ctx, db)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("prepare children queries: %w", err)
	}

	return &Store{db: db, children: children}, nil
}

// migratedStore is newStore for a record an open has migrated, having read
// it at schema version from: one older than the latest, but not 0, which
// a new record reads, is an upgrade (Upgraded).
func migratedStore(ctx context.Context, db *sql.DB, from int64) (*Store, error) {
	store, err := newStore(ctx, db)
	if err == nil && from != 0 && from < latestSchemaVersion {
		store.upgradedFrom = from
	}
	return store, err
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

	var migrated int64
	db, exists, migrated, err = openValidatedRead(ctx, path)
	if err != nil {
		return nil, exists, err
	}
	if !exists {
		return nil, false, nil
	}
	if migrated != latestSchemaVersion {
		return nil, true, errors.Join(replacedRecordError(path), db.Close())
	}

	store, err := migratedStore(ctx, db, version)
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
