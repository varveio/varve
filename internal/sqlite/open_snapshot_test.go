// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"path/filepath"
	"strings"
	"testing"

	sqliteDriver "modernc.org/sqlite"
)

// TestSchemaVersionReadsOneSnapshot commits migration 1 from another
// connection after the version read and before the history read of a
// record at version 0, as a concurrent first open can. The reader still
// sees version 0 and is not refused, so it goes on to the lock and the
// recheck.
func TestSchemaVersionReadsOneSnapshot(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "varve.db")
	leaveVersionTableOnly(t, path)

	var migrateErr error
	migrated := false
	connector := &interleavingConnector{
		dsn:    readDataSourceName(path),
		inner:  &sqliteDriver.Driver{},
		before: "ORDER BY id DESC",
		run: func() {
			migrated = true
			db, err := migrateExistingDatabase(ctx, path)
			if err == nil {
				err = db.Close()
			}
			migrateErr = err
		},
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	db.SetMaxOpenConns(1)

	version, err := validateSchemaVersion(ctx, db, path)
	if !migrated {
		t.Fatal("the history read did not run")
	}
	if migrateErr != nil {
		t.Fatalf("migrate between reads: %v", migrateErr)
	}
	if err != nil || version != 0 {
		t.Fatalf("validateSchemaVersion = (%d, %v), want (0, nil)", version, err)
	}
	assertSchemaVersion(t, path, latestSchemaVersion)
}

// interleavingConnector opens connections that call run once, before the
// first query whose text contains before.
type interleavingConnector struct {
	dsn    string
	inner  driver.Driver
	before string
	run    func()
	ran    bool
}

func (c *interleavingConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.inner.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &interleavingConn{Conn: conn, connector: c}, nil
}

func (c *interleavingConnector) Driver() driver.Driver {
	return c.inner
}

type interleavingConn struct {
	driver.Conn
	connector *interleavingConnector
}

func (c *interleavingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *interleavingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !c.connector.ran && strings.Contains(query, c.connector.before) {
		c.connector.ran = true
		c.connector.run()
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}
