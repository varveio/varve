// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"fmt"
)

const (
	// reclaimPages is the fewest free pages worth giving back: 1 MiB of
	// SQLite's 4 KiB pages. Later writes use the pages that stay.
	reclaimPages = 256

	// reclaimShare is the part of the record, one in this many pages, that
	// must be free besides.
	reclaimShare = 10

	// reclaimStep is how many pages one transaction gives back, so that no
	// other writer waits for the whole of a large removal.
	reclaimStep = 4096
)

// enableIncrementalVacuum makes a record that has no table yet one whose
// free pages can be given back to the file system. SQLite ignores it for a
// record that has tables, and takes it only before the journal mode is set,
// which writes the first page.
func enableIncrementalVacuum(ctx context.Context, db *sql.DB) error {
	// Inline: sqlc cannot express a PRAGMA.
	if _, err := db.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL"); err != nil {
		return fmt.Errorf("set database vacuum mode: %w", err)
	}
	return nil
}

// reclaimSpace gives the pages that a large delete freed back to the file
// system. It is called after the delete is committed, which stands whether
// or not the space is reclaimed: a record that another process holds keeps
// its free pages until the next large delete.
func (store *Store) reclaimSpace(ctx context.Context) {
	free, pages, err := store.freePages(ctx)
	if err != nil || free < reclaimPages || free < pages/reclaimShare {
		return
	}
	for free > 0 {
		if _, err := store.db.ExecContext(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", reclaimStep)); err != nil {
			return
		}
		left, _, err := store.freePages(ctx)
		if err != nil || left >= free {
			return
		}
		free = left
	}
}

// freePages counts the record's free pages and all its pages.
func (store *Store) freePages(ctx context.Context) (free, pages int64, err error) {
	// Inline: sqlc cannot read a PRAGMA's table-valued function.
	err = store.db.QueryRowContext(ctx, `
SELECT freelist_count, page_count
FROM pragma_freelist_count, pragma_page_count`).Scan(&free, &pages)

	return free, pages, err
}
