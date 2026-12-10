// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"slices"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
)

//go:embed migrations/*.sql
var migrations embed.FS

const latestSchemaVersion = 2

// versionTable is the table in which goose records the applied schema
// versions.
const versionTable = "goose_db_version"

// varveApplicationID is the application ID the schema stamps in a record's
// file header: VRV1 in big-endian order.
const varveApplicationID = 0x56525631

// RecordUpgraded, when set, is called once a record at an older schema
// version has been upgraded in place, with the version it was at and the
// version it is at now. It is not called for a record an open creates. The
// command sets it to say so on standard error.
var RecordUpgraded func(from, to int64)

// migrate applies the migrations the database has not applied, each in
// its own transaction, and reports an upgrade of an existing record
// (RecordUpgraded).
func migrate(ctx context.Context, db *sql.DB) error {
	migrationFiles, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("open embedded migrations: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrationFiles)
	if err != nil {
		return fmt.Errorf("create migration provider: %w", err)
	}
	applied, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}

	if len(applied) > 0 && applied[0].Source.Version > 1 && RecordUpgraded != nil {
		RecordUpgraded(applied[0].Source.Version-1, applied[len(applied)-1].Source.Version)
	}
	return nil
}

func migrateExistingDatabase(ctx context.Context, path string) (*sql.DB, error) {
	db, err := openExistingMigrationDatabase(ctx, path)
	if err != nil {
		return nil, err
	}

	return migrateOpenedDatabase(ctx, db)
}

func openExistingMigrationDatabase(ctx context.Context, path string) (*sql.DB, error) {
	return openDatabase(ctx, existingDataSourceName(path), "database")
}

func migrateOpenedDatabase(ctx context.Context, db *sql.DB) (*sql.DB, error) {
	if err := migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}

	return db, nil
}

func openValidatedRead(ctx context.Context, path string) (*sql.DB, bool, int64, error) {
	exists, err := databaseExists(path)
	if err != nil || !exists {
		return nil, exists, 0, err
	}
	if err := validateUnstampedWAL(ctx, path); err != nil {
		return nil, true, 0, err
	}

	db, err := openDatabase(ctx, readDataSourceName(path), "database for schema validation")
	if err != nil {
		return nil, true, 0, err
	}
	version, err := validateSchemaVersion(ctx, db, path)
	if err != nil {
		_ = db.Close()
		return nil, true, 0, err
	}

	return db, true, version, nil
}

// validateSchemaVersion returns the schema version of the database at path.
// A database that holds no stored object, or only goose's version table as a
// first open cut short leaves it, is version 0, which an open completes. Any
// other database with no applied version is refused before a writable
// connection opens, as is a version newer than this binary writes. An older
// version is returned, for an open to upgrade or refuse. A database whose
// header carries another application's ID, or a database at an applied
// version without varve's, is refused before an open changes it. It reads in
// one read transaction, so a first open that another process commits between
// two reads cannot make a valid record look foreign. It reads the application
// ID first, so another application's version table cannot hide its stamp.
func validateSchemaVersion(ctx context.Context, db *sql.DB, path string) (int64, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, fmt.Errorf("read database schema version: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var applicationID int64
	// Inline: sqlc cannot express a PRAGMA.
	if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&applicationID); err != nil {
		return 0, fmt.Errorf("read database application ID: %w", err)
	}
	if applicationID != 0 && applicationID != varveApplicationID {
		return 0, foreignApplicationIDError(path, applicationID)
	}

	objects, err := readCatalog(ctx, tx)
	if err != nil {
		return 0, fmt.Errorf("read database schema version: %w", err)
	}

	// An unstamped database may use goose's table name for unrelated columns.
	if applicationID == 0 && objects.versioned {
		matches, err := hasGooseColumns(ctx, tx)
		if err != nil {
			return 0, fmt.Errorf("read database schema version: %w", err)
		}
		if !matches {
			return 0, foreignApplicationIDError(path, applicationID)
		}
	}

	var version sql.NullInt64
	if objects.versioned {
		value, err := sqlcgen.New(tx).ReadSchemaVersion(ctx)
		if err != nil {
			return 0, fmt.Errorf("read database schema version: %w", err)
		}
		if err := version.Scan(value); err != nil {
			return 0, fmt.Errorf("read database schema version: %w", err)
		}
	}

	if version.Int64 != 0 && applicationID != varveApplicationID {
		return 0, foreignApplicationIDError(path, applicationID)
	}

	if version.Int64 == 0 {
		recoverable, err := leftByFirstOpen(ctx, tx, objects)
		if err != nil {
			return 0, fmt.Errorf("read database schema version: %w", err)
		}
		if !recoverable {
			message := fmt.Sprintf("database %s holds tables and no schema version, so it is not a record this binary can open. Set VARVE_HOME to another record folder", path)
			return 0, apierr.New(apierr.CodeUnavailable, message, nil)
		}
	}
	if version.Int64 > latestSchemaVersion {
		message := fmt.Sprintf("%s: schema version %d is newer than supported version %d. Use the newer Varve that wrote this record or set VARVE_HOME to another record folder", path, version.Int64, latestSchemaVersion)
		return 0, apierr.New(apierr.CodeUnavailable, message, nil)
	}

	return version.Int64, nil
}

// catalog is what readCatalog finds among the stored objects of the main
// schema.
type catalog struct {
	// versioned is goose's version table, named as SQLite resolves names.
	versioned bool
	// sequenced is the sequence table that an AUTOINCREMENT key keeps.
	sequenced bool
	// foreign is any other object.
	foreign bool
}

// readCatalog reads the stored objects of the main schema.
func readCatalog(ctx context.Context, tx *sql.Tx) (catalog, error) {
	rows, err := sqlcgen.New(tx).ListCatalogObjects(ctx, versionTable)
	if err != nil {
		return catalog{}, err
	}

	var objects catalog
	for _, row := range rows {
		switch {
		case row.IsVersionTable != 0:
			objects.versioned = true
		case row.IsSequenceTable != 0:
			objects.sequenced = true
		default:
			objects.foreign = true
		}
	}

	return objects, nil
}

// leftByFirstOpen reports whether a database at version 0 holds only what a
// first open cut short can leave: no stored object, or what the pinned goose
// commits in the one transaction that creates its version table and inserts
// the applied zero row. That is the table with goose's columns and that one
// row, and the sequence table, which the AUTOINCREMENT key creates with the
// table, holding one row: the table's name and 1, the zero row's id.
func leftByFirstOpen(ctx context.Context, tx *sql.Tx, objects catalog) (bool, error) {
	if objects.foreign || objects.versioned != objects.sequenced {
		return false, nil
	}
	if !objects.versioned {
		return true, nil
	}

	checks := []func(context.Context, *sql.Tx) (bool, error){
		hasGooseColumns,
		holdsOnlyZeroVersion,
		holdsOnlyZeroSequence,
	}
	for _, check := range checks {
		left, err := check(ctx, tx)
		if err != nil || !left {
			return false, err
		}
	}

	return true, nil
}

// versionColumn is one column of goose's version table as SQLite reports it.
type versionColumn struct {
	name         string
	declaredType string
	notNull      bool
	defaultValue sql.NullString
	primaryKey   bool
	hidden       int
}

// hasGooseColumns reports whether the version table has exactly the columns
// goose declares, hidden and generated columns included.
func hasGooseColumns(ctx context.Context, tx *sql.Tx) (bool, error) {
	// Inline: a PRAGMA table function, which sqlc cannot express.
	rows, err := tx.QueryContext(ctx, `SELECT
	name,
	type,
	"notnull",
	dflt_value,
	pk,
	hidden
FROM pragma_table_xinfo(?)
ORDER BY cid`, versionTable)
	if err != nil {
		return false, err
	}
	defer rows.Close()

	var columns []versionColumn
	for rows.Next() {
		var column versionColumn
		var primaryKey int
		if err := rows.Scan(&column.name, &column.declaredType, &column.notNull, &column.defaultValue, &primaryKey, &column.hidden); err != nil {
			return false, err
		}
		column.primaryKey = primaryKey != 0
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}

	return slices.Equal(columns, gooseVersionColumns), nil
}

// holdsOnlyZeroVersion reports whether goose's version table holds exactly
// the applied zero row. It reads the rows as goose does when it chooses the
// migrations to apply.
func holdsOnlyZeroVersion(ctx context.Context, tx *sql.Tx) (bool, error) {
	store, err := database.NewStore(database.DialectSQLite3, versionTable)
	if err != nil {
		return false, err
	}
	versions, err := store.ListMigrations(ctx, tx)
	if err != nil {
		return false, err
	}

	return len(versions) == 1 && versions[0].Version == 0 && versions[0].IsApplied, nil
}

// holdsOnlyZeroSequence reports whether the sequence table holds exactly the
// row that inserting the zero row leaves: the version table's name with 1.
func holdsOnlyZeroSequence(ctx context.Context, tx *sql.Tx) (bool, error) {
	rows, err := sqlcgen.New(tx).ListSequenceRows(ctx, versionTable)
	if err != nil {
		return false, err
	}

	return len(rows) == 1 && rows[0] != 0, nil
}
