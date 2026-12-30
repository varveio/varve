// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/sqlite/migrations"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
)

const latestSchemaVersion = 1

// varveUserVersion is the SQLite PRAGMA user_version the baseline schema
// writes: the format that the numbered migrations start from. Records of the
// releases before a baseline carry application_id = VRV1 and user_version = 0,
// and those of development builds from before this one 1 or 2.
const varveUserVersion = 3

// schemaFingerprints is, for each schema version, the fingerprint of the
// tables, indexes and triggers that the migrations up to it leave
// (schemaFingerprint). An open refuses a record whose own differs. Each new
// migration adds one, and none ever changes once a release has written it.
var schemaFingerprints = map[int64]string{
	1: "7e7961e03160d89c83cf8402a5f8c3a2595b839e36205086c9d9e39f1251b4a6",
}

// firstConvertibleVersion is the lowest schema version from before the
// baseline that scripts/migrate-v04-to-v05.py converts. Release candidates
// of 0.4 wrote it, and 0.3.0 and earlier wrote lower ones.
const firstConvertibleVersion = 6

// versionTable is the table in which goose records the applied schema
// versions.
const versionTable = "goose_db_version"

// varveApplicationID is the application ID the schema stamps in a record's
// file header: VRV1 in big-endian order.
const varveApplicationID = 0x56525631

// migrate applies the migrations the database has not applied, each on
// the one connection goose holds for the run, so the pragmas, BEGIN and
// COMMIT of a NO TRANSACTION migration share a connection. Goose writes a
// migration's version row in the transaction that applies it, except for
// a NO TRANSACTION migration, which commits its own transaction before
// goose writes the row: such a migration must be safe to apply again. The
// caller closes db when migrate fails.
func migrate(ctx context.Context, db *sql.DB) error {
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations.Files)
	if err != nil {
		return fmt.Errorf("create migration provider: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	return nil
}

func migrateExistingDatabase(ctx context.Context, path string) (*sql.DB, error) {
	db, err := openDatabase(ctx, writableDataSourceName(path, "rw"), "database")
	if err != nil {
		return nil, err
	}
	if err := errors.Join(enableIncrementalVacuum(ctx, db), enableWAL(ctx, db)); err != nil {
		return nil, errors.Join(err, db.Close())
	}

	return migrateOpenedDatabase(ctx, db)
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

	var userVersion int64
	// Inline: sqlc cannot express a PRAGMA.
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&userVersion); err != nil {
		return 0, fmt.Errorf("read database user version: %w", err)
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

	if applicationID == varveApplicationID {
		if userVersion > varveUserVersion {
			message := fmt.Sprintf("%s: record format version %d is newer than supported version %d. Use the newer Varve that wrote this record or set VARVE_HOME to another record folder", path, userVersion, varveUserVersion)
			return 0, apierr.New(apierr.CodeUnavailable, message, nil)
		}
		if userVersion == 0 && version.Int64 > 0 {
			message := fmt.Sprintf("%s: Varve 0.3.0 or earlier wrote this record (schema version %d), and it cannot be converted. Set VARVE_HOME to another folder and create a new record: see https://varve.io/docs/guide/upgrade-a-record", path, version.Int64)
			if version.Int64 >= firstConvertibleVersion {
				message = fmt.Sprintf("%s: a Varve 0.4 release candidate wrote this record (schema version %d). Convert it before you open it with this release, or set VARVE_HOME to another folder for a new record: see https://varve.io/docs/guide/upgrade-a-record", path, version.Int64)
			}
			return 0, apierr.New(apierr.CodeUnavailable, message, nil)
		}
		if version.Int64 > 0 && userVersion != varveUserVersion {
			message := fmt.Sprintf("%s: a development build of Varve wrote this record, before its format was final, and this release cannot open or convert it. Set VARVE_HOME to another folder for a new record", path)
			return 0, apierr.New(apierr.CodeUnavailable, message, nil)
		}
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
	if version.Int64 > 0 {
		fingerprint, err := schemaFingerprint(ctx, tx)
		if err != nil {
			return 0, fmt.Errorf("read database schema: %w", err)
		}
		if fingerprint != schemaFingerprints[version.Int64] {
			message := fmt.Sprintf("%s: the tables of this record are not the ones Varve makes at schema version %d: a development build wrote it, or something else changed it. Set VARVE_HOME to another folder for a new record, or restore the record from a backup: see https://varve.io/docs/guide/restore", path, version.Int64)
			return 0, apierr.New(apierr.CodeUnavailable, message, nil)
		}
	}
	return version.Int64, nil
}

// quotedOrComment matches a quoted text or name, or a comment to the end of
// its line.
var quotedOrComment = regexp.MustCompile(`'[^']*'|"[^"]*"|--[^\n]*`)

// schemaFingerprint is the SHA-256 of the statements that made the tables,
// indexes and triggers of the database, by type and name, without their
// comments and with each run of white space as one space. The tables of
// goose and of SQLite itself are not part of it, nor is a PRAGMA.
func schemaFingerprint(ctx context.Context, tx *sql.Tx) (string, error) {
	statements, err := sqlcgen.New(tx).ListSchemaStatements(ctx, versionTable)
	if err != nil {
		return "", err
	}

	digest := sha256.New()
	for _, statement := range statements {
		uncommented := quotedOrComment.ReplaceAllStringFunc(statement.String, func(match string) string {
			if strings.HasPrefix(match, "--") {
				return " "
			}
			return match
		})
		for _, word := range strings.Fields(uncommented) {
			digest.Write([]byte(word + " "))
		}
		digest.Write([]byte{0})
	}

	return hex.EncodeToString(digest.Sum(nil)), nil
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
