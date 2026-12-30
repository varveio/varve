// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
)

// preparedTx is a transaction that compiles each statement once, for a write
// of many rows: SQLite compiles an INSERT with every CHECK and trigger of its
// table, which takes longer than to run it for one row. The statements end
// with the transaction, so there is nothing to close.
type preparedTx struct {
	*sql.Tx
	statements map[string]*sql.Stmt
}

func newPreparedTx(tx *sql.Tx) *preparedTx {
	return &preparedTx{Tx: tx, statements: map[string]*sql.Stmt{}}
}

// PrepareContext returns the statement of query, compiled the first time.
func (tx *preparedTx) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	if statement := tx.statements[query]; statement != nil {
		return statement, nil
	}
	statement, err := tx.Tx.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	tx.statements[query] = statement
	return statement, nil
}

// ExecContext runs query, compiled once.
func (tx *preparedTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	statement, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return statement.ExecContext(ctx, args...)
}

// QueryContext reads the rows of query, compiled once.
func (tx *preparedTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	statement, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return statement.QueryContext(ctx, args...)
}

// QueryRowContext reads the first row of query, compiled once.
func (tx *preparedTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	statement, err := tx.PrepareContext(ctx, query)
	if err != nil {
		// The row reports what refuses the query.
		return tx.Tx.QueryRowContext(ctx, query, args...)
	}
	return statement.QueryRowContext(ctx, args...)
}
