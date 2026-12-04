// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql/driver"
	"errors"
	"net/url"
	"sync"
)

// recordConnections counts open connections by recordKey.
type recordConnections struct {
	mu   sync.Mutex
	open map[recordKey]int
}

// add counts a connection that is opening on the record at key.
func (connections *recordConnections) add(key recordKey) {
	connections.mu.Lock()
	defer connections.mu.Unlock()

	connections.open[key]++
}

// remove stops counting a connection of the record at key that has closed
// or failed to open.
func (connections *recordConnections) remove(key recordKey) {
	connections.mu.Lock()
	defer connections.mu.Unlock()

	connections.open[key]--
	if connections.open[key] == 0 {
		delete(connections.open, key)
	}
}

// hold locks the counts and reports whether this process has a connection
// open on the record at key. No connection opens or closes until the
// caller calls release.
func (connections *recordConnections) hold(key recordKey) (open bool, release func()) {
	connections.mu.Lock()

	return connections.open[key] > 0, connections.mu.Unlock
}

// recordKey names a record in openRecords. On Unix it is the device and
// inode of the record's folder and the record's base name, so every
// spelling of the record's path, through a linked ancestor folder too,
// names one key (keyOfRecord).
type recordKey struct {
	device uint64
	inode  uint64
	name   string
}

// recordConnector opens the connections of one pool on a record and counts
// each in openRecords from before the driver opens it until its Close has
// returned (countedConn), so a connection a pool still has checked out
// after DB.Close stays counted.
type recordConnector struct {
	driver     driver.Driver
	dataSource string
	path       string
}

// newRecordConnector opens connections to the record that dataSource
// names. The data source names of this package carry the record's path as
// a file URL with a leading slash before a Windows drive letter.
func newRecordConnector(dataSource string, flavor recordPathFlavor) (*recordConnector, error) {
	sqliteDriver, err := registeredDriver()
	if err != nil {
		return nil, err
	}
	location, err := url.Parse(dataSource)
	if err != nil {
		return nil, err
	}

	path, err := flavor.pathFromURL(location)
	if err != nil {
		return nil, err
	}

	return &recordConnector{
		driver:     sqliteDriver,
		dataSource: dataSource,
		path:       path,
	}, nil
}

// Connect counts a connection on the record, then opens it as sql.Open's
// connector does. A failed open stops counting it.
func (connector *recordConnector) Connect(context.Context) (driver.Conn, error) {
	key, err := keyOfRecord(connector.path)
	if err != nil {
		return nil, err
	}

	openRecords.add(key)
	conn, err := connector.driver.Open(connector.dataSource)
	if err != nil {
		openRecords.remove(key)
		return nil, err
	}
	counted, ok := conn.(sqliteConn)
	if !ok {
		_ = conn.Close()
		openRecords.remove(key)
		return nil, errors.New("the SQLite driver's connection lacks a method database/sql uses")
	}

	return &countedConn{conn: counted, key: key}, nil
}

// Driver returns the SQLite driver.
func (connector *recordConnector) Driver() driver.Driver {
	return connector.driver
}

// sqliteConn is what database/sql uses of a SQLite connection.
type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

// countedConn is a SQLite connection counted in openRecords until its
// Close has returned. database/sql closes a connection once.
type countedConn struct {
	conn sqliteConn
	key  recordKey
}

// Close closes the connection, then stops counting it.
func (conn *countedConn) Close() error {
	err := conn.conn.Close()
	openRecords.remove(conn.key)

	return err
}

// Prepare forwards to the connection.
func (conn *countedConn) Prepare(query string) (driver.Stmt, error) {
	return conn.conn.Prepare(query)
}

// Begin begins a transaction with the default options, as the
// connection's Begin does.
func (conn *countedConn) Begin() (driver.Tx, error) {
	return conn.conn.BeginTx(context.Background(), driver.TxOptions{})
}

// BeginTx forwards to the connection.
func (conn *countedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return conn.conn.BeginTx(ctx, opts)
}

// PrepareContext forwards to the connection.
func (conn *countedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return conn.conn.PrepareContext(ctx, query)
}

// ExecContext forwards to the connection.
func (conn *countedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return conn.conn.ExecContext(ctx, query, args)
}

// QueryContext forwards to the connection.
func (conn *countedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return conn.conn.QueryContext(ctx, query, args)
}

// Ping forwards to the connection.
func (conn *countedConn) Ping(ctx context.Context) error {
	return conn.conn.Ping(ctx)
}

// ResetSession forwards to the connection.
func (conn *countedConn) ResetSession(ctx context.Context) error {
	return conn.conn.ResetSession(ctx)
}

// IsValid forwards to the connection.
func (conn *countedConn) IsValid() bool {
	return conn.conn.IsValid()
}
