// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// RelinkSources reads, in one snapshot, the registered path and every
// registered path under it but the automatic ones, which a relink drops,
// in path order, each with the first key of Varve's own it carries. A storage that is not recorded, or whose slug no
// longer is the one named, is storage.ErrStorageNotFound; the root is
// storage.ErrPathIsRoot; a path with no row, or an automatic registration,
// which is taken as a folder that is not registered, is
// storage.ErrPathRecordNotFound.
func (store *Store) RelinkSources(ctx context.Context, named storage.NamedStorage, path string) ([]storage.RelinkSource, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	_, sources, err := relinkSources(ctx, sqlcgen.New(tx), named, path)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, classify(err)
	}
	return sources, nil
}

// RelinkPath writes each move in one write transaction. It reads the
// sources again as RelinkSources does and calls check with them; an error
// from check rolls back and is returned unwrapped. Then, when the target
// of the first move or a registered path under it has a row, it refuses
// with *storage.PathAlreadyRegisteredError naming the first: the
// automatic registrations under the path, and at or under the target,
// are unregistered first, as the next build of stored totals rebuilds
// them. Otherwise every move gets a new row at its target, a manual
// registration, made at now with no
// observation and the description, tags and attributes of its source,
// whose row is then deleted. The answer is each moved path's state as the
// transaction left it, in the order of moves.
func (store *Store) RelinkPath(ctx context.Context, named storage.NamedStorage, moves []storage.RelinkMove, now time.Time, check func([]storage.RelinkSource) error) ([]storage.RelinkedPath, error) {
	if len(moves) == 0 {
		return nil, fmt.Errorf("sqlite: a relink has no path to move")
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, sources, err := relinkSources(ctx, queries, named, moves[0].From)
	if err != nil {
		return nil, err
	}
	if err := check(sources); err != nil {
		return nil, err
	}
	figures, err := readRelinkFigures(ctx, queries, storagePK, moves[0].From, moves[0].To)
	if err != nil {
		return nil, err
	}
	if err := dropAutomatic(ctx, queries, storagePK, moves[0].From, moves[0].From, figures); err != nil {
		return nil, err
	}
	if err := dropAutomatic(ctx, queries, storagePK, moves[0].To, "", figures); err != nil {
		return nil, err
	}
	if err := refuseRegisteredTarget(ctx, queries, storagePK, named, moves[0].To); err != nil {
		return nil, err
	}

	if err := writeRelink(ctx, queries, storagePK, moves, formatTime(now), figures); err != nil {
		return nil, err
	}
	if err := figures.finish(ctx, queries, storagePK); err != nil {
		return nil, err
	}

	moved := make([]storage.RelinkedPath, 0, len(moves))
	for _, move := range moves {
		state, err := metadataState(ctx, queries, named.ID.Owner(), move.To)
		if err != nil {
			return nil, err
		}
		moved = append(moved, storage.RelinkedPath{From: move.From, State: state})
	}

	if err := tx.Commit(); err != nil {
		return nil, classify(err)
	}
	return moved, nil
}

// relinkSources resolves the storage named and reads the registered path
// and those under it, as RelinkSources describes.
func relinkSources(ctx context.Context, queries *sqlcgen.Queries, named storage.NamedStorage, path string) (int64, []storage.RelinkSource, error) {
	storagePK, err := namedStoragePK(ctx, queries, named)
	if err != nil {
		return 0, nil, err
	}
	if path == "" {
		return 0, nil, storage.ErrPathIsRoot
	}

	rows, err := queries.ListRefreshTargetPaths(ctx, sqlcgen.ListRefreshTargetPathsParams{
		StoragePk:    storagePK,
		Path:         path,
		ResourceKind: resourceKind(named.ID),
	})
	if err != nil {
		return 0, nil, classify(err)
	}
	// A relink moves manual registrations and drops automatic ones (pathcond.RegistrationMethod).
	if len(rows) == 0 || rows[0].Path != path || storage.RegistrationMethod(rows[0].RegistrationMethod).Automatic() {
		return 0, nil, storage.ErrPathRecordNotFound
	}

	sources := make([]storage.RelinkSource, 0, len(rows))
	for index, row := range rows {
		if index > 0 && storage.RegistrationMethod(row.RegistrationMethod).Automatic() {
			continue
		}
		key, err := queries.GetFirstReservedKey(ctx, sqlcgen.GetFirstReservedKeyParams{
			StoragePk:    storagePK,
			Path:         row.Path,
			ReservedGlob: reservedGlob,
		})
		if err != nil {
			return 0, nil, classify(err)
		}
		sources = append(sources, storage.RelinkSource{Path: row.Path, ReservedKey: key})
	}

	return storagePK, sources, nil
}

// dropAutomatic unregisters the automatic registrations at or under
// path but keep, each giving its own objects back to the nearest
// registered path above it that has own totals (relinkFigures).
func dropAutomatic(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path, keep string, figures *relinkFigures) error {
	dropped, err := queries.DeleteAutomaticAtOrUnder(ctx, sqlcgen.DeleteAutomaticAtOrUnderParams{StoragePk: storagePK, Keep: keep, Path: path})
	if err != nil {
		return classify(err)
	}
	for _, path := range dropped {
		if err := figures.unregistered(ctx, queries, storagePK, path); err != nil {
			return err
		}
	}
	return nil
}

// refuseRegisteredTarget refuses a relink to toPath when it, or a
// registered path under it, has a row.
func refuseRegisteredTarget(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, named storage.NamedStorage, toPath string) error {
	rows, err := queries.ListRefreshTargetPaths(ctx, sqlcgen.ListRefreshTargetPathsParams{
		StoragePk:    storagePK,
		Path:         toPath,
		ResourceKind: resourceKind(named.ID),
	})
	if err != nil {
		return classify(err)
	}
	if len(rows) > 0 {
		return &storage.PathAlreadyRegisteredError{Path: rows[0].Path, ToPath: toPath}
	}

	return nil
}

// writeRelink copies each source row, with its tags and attributes, to its
// target, then deletes the source rows, whose tags and attributes go with
// them by the schema's cascade. No target is a source: a relink's target
// is neither above nor under its path, and has no row. A target has no
// stored totals, its objects staying with the path above that holds
// them, and each source gives its own to that path (relinkFigures).
func writeRelink(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, moves []storage.RelinkMove, now string, figures *relinkFigures) error {
	for _, move := range moves {
		copied, err := queries.CopyRegisteredPath(ctx, sqlcgen.CopyRegisteredPathParams{
			ToPath:    move.To,
			Now:       now,
			StoragePk: storagePK,
			FromPath:  move.From,
		})
		if err != nil {
			return classify(err)
		}
		if copied != 1 {
			return fmt.Errorf("sqlite: relinking a path copied %d rows", copied)
		}

		if err := queries.CopyPathTags(ctx, sqlcgen.CopyPathTagsParams{ToPath: move.To, StoragePk: storagePK, FromPath: move.From}); err != nil {
			return classify(err)
		}
		if err := queries.CopyPathAttributes(ctx, sqlcgen.CopyPathAttributesParams{ToPath: move.To, StoragePk: storagePK, FromPath: move.From}); err != nil {
			return classify(err)
		}
	}

	for _, move := range moves {
		if err := figures.unregistering(ctx, queries, storagePK, move.From); err != nil {
			return err
		}
		deleted, err := queries.DeleteRegisteredPath(ctx, sqlcgen.DeleteRegisteredPathParams{StoragePk: storagePK, Path: move.From})
		if err != nil {
			return classify(err)
		}
		if deleted != 1 {
			return fmt.Errorf("sqlite: relinking a path deleted %d rows", deleted)
		}
		if err := figures.unregistered(ctx, queries, storagePK, move.From); err != nil {
			return err
		}
	}

	return nil
}
