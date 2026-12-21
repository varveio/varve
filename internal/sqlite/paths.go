// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/varveio/varve/internal/extid"
	reconcile "github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// GetRegisteredPath returns one sparse path authority row.
func (store *Store) GetRegisteredPath(ctx context.Context, id extid.StorageOrMachineID, path string) (storage.PathRecord, error) {
	if id.Type == extid.Machine {
		state, err := machineRoot(ctx, sqlcgen.New(store.db), id)
		if err != nil {
			return storage.PathRecord{}, err
		}
		if path != "" {
			return storage.PathRecord{}, storage.ErrPathRecordNotFound
		}
		return *state.Registration, nil
	}
	queries := sqlcgen.New(store.db)
	storagePK, err := getOwnerPK(ctx, queries, id)
	if err != nil {
		return storage.PathRecord{}, err
	}

	row, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: path})
	if errors.Is(err, sql.ErrNoRows) {
		return storage.PathRecord{}, storage.ErrPathRecordNotFound
	}
	if err != nil {
		return storage.PathRecord{}, classify(err)
	}

	record, err := pathRecordFromRow(id, path, row)
	if err != nil {
		return storage.PathRecord{}, err
	}
	record.Attributes, err = listAttributes(ctx, queries, storagePK, path)
	if err != nil {
		return storage.PathRecord{}, err
	}
	return record, nil
}

// RegistrationPath returns the path and method of the registration of
// storage id whose key is key, automatic or manual, and
// storage.ErrPathRecordNotFound when id holds none: the path was
// unregistered, or never had that key.
func (store *Store) RegistrationPath(ctx context.Context, id extid.StorageID, key storage.RegistrationKey) (string, storage.RegistrationMethod, error) {
	row, err := sqlcgen.New(store.db).GetRegistrationPath(ctx, sqlcgen.GetRegistrationPathParams{
		RegistrationPk: int64(key),
		ResourceKind:   ownerKind(id.Owner()),
		StorageID:      id.Payload[:],
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", storage.ErrPathRecordNotFound
	}
	if err != nil {
		return "", "", classify(err)
	}

	return row.Path, storage.RegistrationMethod(row.RegistrationMethod), nil
}

// GetMetadataState reads optional path authority and all ancestor direct tags
// from one read-only snapshot.
func (store *Store) GetMetadataState(ctx context.Context, id extid.StorageOrMachineID, path string) (storage.MetadataState, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.MetadataState{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	state, err := metadataState(ctx, sqlcgen.New(tx), id, path)
	if err != nil {
		return storage.MetadataState{}, err
	}
	if err := tx.Commit(); err != nil {
		return storage.MetadataState{}, classify(err)
	}

	return state, nil
}

// metadataState reads a path's registration, attributes and the tags of it
// and its ancestors through the caller's connection or transaction.
func metadataState(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageOrMachineID, path string) (storage.MetadataState, error) {
	if id.Type == extid.Machine {
		state, err := machineRoot(ctx, queries, id)
		if path != "" {
			state.Registration = nil
		}
		return state, err
	}
	storagePK, err := getOwnerPK(ctx, queries, id)
	if err != nil {
		return storage.MetadataState{}, err
	}

	state := storage.MetadataState{}
	row, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: path})
	if err == nil {
		record, recordErr := pathRecordFromRow(id, path, row)
		if recordErr != nil {
			return storage.MetadataState{}, recordErr
		}
		attributes, attributesErr := listAttributes(ctx, queries, storagePK, path)
		if attributesErr != nil {
			return storage.MetadataState{}, attributesErr
		}
		record.Attributes = attributes
		state.Registration = &record
		state.RegistrationKey = storage.RegistrationKey(row.RegistrationPk)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return storage.MetadataState{}, classify(err)
	}

	paths := make([]string, 0)
	ancestors := storage.AncestorsFor(id.Type, path)
	for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
		paths = append(paths, ancestor)
	}
	rows, err := listTagsForPaths(ctx, queries, storagePK, paths)
	if err != nil {
		return storage.MetadataState{}, classify(err)
	}
	state.Tags = make([]storage.TagRecord, 0, len(rows))
	for _, tag := range rows {
		state.Tags = append(state.Tags, storage.TagRecord{Path: tag.Path, Key: tag.Key, Value: tag.Value})
	}

	return state, nil
}

// NearestRegisteredAncestor returns the closest retained ancestor of path
// that a person registered: an automatic registration is passed over, as
// if its folder were not registered. The root is always registered so.
func (store *Store) NearestRegisteredAncestor(ctx context.Context, id extid.StorageOrMachineID, path string) (string, error) {
	if id.Type == extid.Machine {
		_, err := machineRoot(ctx, sqlcgen.New(store.db), id)
		return "", err
	}
	queries := sqlcgen.New(store.db)
	storagePK, err := getOwnerPK(ctx, queries, id)
	if err != nil {
		return "", err
	}

	return nearestRegisteredAncestor(ctx, queries, storagePK, id.Type, path)
}

func nearestRegisteredAncestor(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, resourceType extid.Type, path string) (string, error) {
	ancestors := storage.AncestorsFor(resourceType, path)
	_, _ = ancestors.Next()
	for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
		if row, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: ancestor}); err == nil {
			if row.RegistrationMethod == string(storage.RegisteredManually) {
				return ancestor, nil
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return "", classify(err)
		}
	}

	return "", errors.New("storage root registration is missing")
}

// RegisterPath atomically registers one path and applies optional direct tags.
func (store *Store) RegisterPath(ctx context.Context, id extid.StorageID, path string, tags map[string]string, now time.Time) (bool, error) {
	return store.RegisterPathWithMetadata(ctx, id, path, storage.RegisterPathInput{Tags: tags}, now)
}

// RegisterPathWithMetadata atomically registers one path and applies optional direct metadata.
func (store *Store) RegisterPathWithMetadata(ctx context.Context, id extid.StorageID, path string, input storage.RegisterPathInput, now time.Time) (bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return false, err
	}
	result, err := registerPath(ctx, queries, storagePK, storage.RegistrationWrite{Path: path, Input: input}, now)
	if err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, classify(err)
	}
	return result.Created || result.MetadataChanged, nil
}

// ApplyRegistrations writes a batch of registrations to one storage resource,
// each in its own transaction. A failed write is reported in its result and
// does not affect the others. A receipt whose registration still has its
// key after the whole batch is read again then, so that it holds the tags
// later writes set above it.
func (store *Store) ApplyRegistrations(ctx context.Context, id extid.StorageID, writes []storage.RegistrationWrite, now time.Time) ([]storage.RegistrationWriteResult, error) {
	storagePK, err := getStoragePK(ctx, sqlcgen.New(store.db), id)
	if err != nil {
		return nil, err
	}

	results := make([]storage.RegistrationWriteResult, len(writes))
	for index, write := range writes {
		results[index], err = store.applyRegistration(ctx, id, storagePK, write, now)
		if err != nil {
			results[index].Err = err
		}
	}

	if err := store.readBatchReceipts(ctx, id, writes, results); err != nil {
		return nil, err
	}
	return results, nil
}

func (store *Store) readBatchReceipts(ctx context.Context, id extid.StorageID, writes []storage.RegistrationWrite, results []storage.RegistrationWriteResult) error {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	for index, write := range writes {
		result := &results[index]
		if result.Err != nil {
			continue
		}
		state, err := metadataState(ctx, queries, id.Owner(), write.Path)
		if err != nil {
			return err
		}
		// Keep the committed state if the registration was removed or
		// replaced before the snapshot, so its observation stays fenced.
		// A replacement can have the same registered_at, never the same key.
		if state.RegistrationKey != 0 && state.RegistrationKey == result.State.RegistrationKey {
			result.State = state
		}
	}

	return classify(tx.Commit())
}

func (store *Store) applyRegistration(ctx context.Context, id extid.StorageID, storagePK int64, write storage.RegistrationWrite, now time.Time) (storage.RegistrationWriteResult, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.RegistrationWriteResult{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	result, err := registerPath(ctx, queries, storagePK, write, now)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	if result.State, err = metadataState(ctx, queries, id.Owner(), write.Path); err != nil {
		return storage.RegistrationWriteResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return storage.RegistrationWriteResult{}, classify(err)
	}

	return result, nil
}

// ApplyRegistrationsAtomically writes a batch of registrations to one storage
// resource in one transaction, which also reads each path's state after
// every write, one that wrote nothing included. A write failure rolls back
// every write and returns RegistrationWriteError naming the failed write.
func (store *Store) ApplyRegistrationsAtomically(ctx context.Context, id extid.StorageID, writes []storage.RegistrationWrite, now time.Time) ([]storage.RegistrationWriteResult, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return nil, err
	}
	results := make([]storage.RegistrationWriteResult, len(writes))
	for index, write := range writes {
		results[index], err = registerPath(ctx, queries, storagePK, write, now)
		if err != nil {
			return nil, &storage.RegistrationWriteError{Index: index, Err: err}
		}
	}
	for index, write := range writes {
		if results[index].State, err = metadataState(ctx, queries, id.Owner(), write.Path); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, classify(err)
	}
	return results, nil
}

// registerPath registers one path, unless the write is for a registered
// path only, and applies its direct metadata inside the caller's
// transaction: each field's removals first, then its values. A write for a
// registered path only writes nothing to an automatic registration, which
// it takes as a folder that is not registered.
func registerPath(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, write storage.RegistrationWrite, now time.Time) (storage.RegistrationWriteResult, error) {
	path := write.Path
	input := write.Input
	stamp := formatTime(now)

	created := false
	if input.OnlyIfRegistered {
		row, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: path})
		if errors.Is(err, sql.ErrNoRows) || err == nil && storage.RegistrationMethod(row.RegistrationMethod).Automatic() {
			return storage.RegistrationWriteResult{}, nil
		}
		if err != nil {
			return storage.RegistrationWriteResult{}, classify(err)
		}
	} else {
		var err error
		created, err = ensureRegisteredPath(ctx, queries, storagePK, path, now, write.Figures)
		if err != nil {
			return storage.RegistrationWriteResult{}, err
		}
	}

	tagsChanged, err := writeTags(ctx, queries, storagePK, path, input)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	descriptionChanged, err := writeDescription(ctx, queries, storagePK, path, input, stamp)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	attributesChanged, err := writeAttributes(ctx, queries, storagePK, path, input)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}

	metadataChanged := tagsChanged || descriptionChanged || attributesChanged
	if metadataChanged {
		if err := queries.TouchRegisteredPath(ctx, sqlcgen.TouchRegisteredPathParams{UpdatedAt: stamp, StoragePk: storagePK, Path: path}); err != nil {
			return storage.RegistrationWriteResult{}, classify(err)
		}
	}

	return storage.RegistrationWriteResult{Created: created, MetadataChanged: metadataChanged}, nil
}

// reservedGlob matches every key in Varve's namespace, which a removal of a
// whole field leaves.
var reservedGlob = storage.ReservedKeyPrefix + "*"

// writeTags removes and then sets one path's direct tags as input says, and
// reports whether any row changed.
func writeTags(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, input storage.RegisterPathInput) (bool, error) {
	changed := false
	if input.ClearTags {
		result, err := queries.DeleteWritableTags(ctx, sqlcgen.DeleteWritableTagsParams{StoragePk: storagePK, Path: path, ReservedGlob: reservedGlob})
		if err != nil {
			return false, classify(err)
		}
		if changed, err = rowsChanged(result); err != nil {
			return false, err
		}
	}
	for _, key := range input.RemoveTags {
		result, err := queries.DeleteDirectTag(ctx, sqlcgen.DeleteDirectTagParams{StoragePk: storagePK, Path: path, Key: key})
		if err != nil {
			return false, classify(err)
		}
		removed, err := rowsChanged(result)
		if err != nil {
			return false, err
		}
		changed = changed || removed
	}

	set, err := upsertTags(ctx, queries, storagePK, path, input.Tags)
	if err != nil {
		return false, err
	}

	return changed || set, nil
}

// writeDescription removes or sets one path's description as input says,
// and reports whether it changed.
func writeDescription(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, input storage.RegisterPathInput, stamp string) (bool, error) {
	var result sql.Result
	var err error
	switch {
	case input.Description != nil:
		result, err = queries.SetDescription(ctx, sqlcgen.SetDescriptionParams{
			Description:   *input.Description,
			UpdatedAt:     stamp,
			StoragePk:     storagePK,
			Path:          path,
			Description_2: *input.Description,
		})
	case input.ClearDescription:
		result, err = queries.ClearDescription(ctx, sqlcgen.ClearDescriptionParams{UpdatedAt: stamp, StoragePk: storagePK, Path: path})
	default:
		return false, nil
	}
	if err != nil {
		return false, classify(err)
	}

	return rowsChanged(result)
}

// writeAttributes removes and then sets one path's attributes as input says,
// and reports whether any row changed. The size limit is checked against
// the attributes left after the removals.
func writeAttributes(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, input storage.RegisterPathInput) (bool, error) {
	changed := false
	if input.ClearAttributes {
		result, err := queries.DeleteWritableAttributes(ctx, sqlcgen.DeleteWritableAttributesParams{StoragePk: storagePK, Path: path, ReservedGlob: reservedGlob})
		if err != nil {
			return false, classify(err)
		}
		if changed, err = rowsChanged(result); err != nil {
			return false, err
		}
	}
	for _, key := range input.RemoveAttributes {
		result, err := queries.DeleteDirectAttribute(ctx, sqlcgen.DeleteDirectAttributeParams{StoragePk: storagePK, Path: path, Key: key})
		if err != nil {
			return false, classify(err)
		}
		removed, err := rowsChanged(result)
		if err != nil {
			return false, err
		}
		changed = changed || removed
	}
	if input.Attributes == nil {
		return changed, nil
	}

	set, err := upsertAttributes(ctx, queries, storagePK, path, input.Attributes)
	if err != nil {
		return false, err
	}

	return changed || set, nil
}

// SetDescription atomically registers one path and stores its direct description.
func (store *Store) SetDescription(ctx context.Context, id extid.StorageOrMachineID, path, description string, now time.Time) (storage.RegistrationWriteResult, error) {
	if err := refuseMachinePath(id, path); err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	if id.Type == extid.Machine {
		changed, err := store.setMachineDescription(ctx, id, &description, now)
		return storage.RegistrationWriteResult{MetadataChanged: changed}, err
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.RegistrationWriteResult{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getOwnerPK(ctx, queries, id)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	stamp := formatTime(now)
	created, err := ensureRegisteredPath(ctx, queries, storagePK, path, now, nil)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	result, err := queries.SetDescription(ctx, sqlcgen.SetDescriptionParams{
		Description:   description,
		UpdatedAt:     stamp,
		StoragePk:     storagePK,
		Path:          path,
		Description_2: description,
	})
	if err != nil {
		return storage.RegistrationWriteResult{}, classify(err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return storage.RegistrationWriteResult{}, classify(err)
	}
	if err := tx.Commit(); err != nil {
		return storage.RegistrationWriteResult{}, classify(err)
	}

	return storage.RegistrationWriteResult{Created: created, MetadataChanged: changed != 0}, nil
}

// ClearDescription atomically clears direct prose without changing registration.
func (store *Store) ClearDescription(ctx context.Context, id extid.StorageOrMachineID, path string, now time.Time) (bool, error) {
	if id.Type == extid.Machine {
		if path != "" {
			return false, nil
		}
		return store.setMachineDescription(ctx, id, nil, now)
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getOwnerPK(ctx, queries, id)
	if err != nil {
		return false, err
	}
	result, err := queries.ClearDescription(ctx, sqlcgen.ClearDescriptionParams{UpdatedAt: formatTime(now), StoragePk: storagePK, Path: path})
	if err != nil {
		return false, classify(err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, classify(err)
	}
	if err := tx.Commit(); err != nil {
		return false, classify(err)
	}

	return changed != 0, nil
}

// SetPathAttributes atomically registers a path and stores direct attributes.
func (store *Store) SetPathAttributes(ctx context.Context, id extid.StorageID, path string, attributes map[string]storage.AttributeValue, now time.Time) (storage.RegistrationWriteResult, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.RegistrationWriteResult{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	stamp := formatTime(now)
	created, err := ensureRegisteredPath(ctx, queries, storagePK, path, now, nil)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	changed, err := upsertAttributes(ctx, queries, storagePK, path, attributes)
	if err != nil {
		return storage.RegistrationWriteResult{}, err
	}
	if changed {
		if err := queries.TouchRegisteredPath(ctx, sqlcgen.TouchRegisteredPathParams{UpdatedAt: stamp, StoragePk: storagePK, Path: path}); err != nil {
			return storage.RegistrationWriteResult{}, classify(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return storage.RegistrationWriteResult{}, classify(err)
	}
	return storage.RegistrationWriteResult{Created: created, MetadataChanged: changed}, nil
}

// ensureRegisteredPath registers path when it has no row and reports
// whether it created one. A new row of a Bucket whose stored totals are
// complete keeps them complete and exact, with figures, those read for it,
// or none (registerFigures). A request that registers a path chooses it:
// an automatic registration there, a folder that is not registered to
// every request that does not ask for them, becomes a manual one
// registered at now, which it reports as created, and changes no figure.
func ensureRegisteredPath(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, now time.Time, figures *storage.RegistrationFigures) (created bool, err error) {
	before, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return false, classify(err)
	}
	stamp := formatTime(now)
	result, err := queries.UpsertRegistration(ctx, sqlcgen.UpsertRegistrationParams{
		StoragePk:    storagePK,
		Path:         path,
		RegisteredAt: formatTime(now),
		UpdatedAt:    stamp,
	})
	if err != nil {
		return false, classify(err)
	}
	if created, err = rowsChanged(result); err != nil {
		return false, err
	}
	if !created {
		chosen, err := queries.ChooseRegistration(ctx, sqlcgen.ChooseRegistrationParams{Now: stamp, StoragePk: storagePK, Path: path})
		return chosen == 1, classify(err)
	}
	if !figuresComplete(before) {
		return true, nil
	}
	return true, registerFigures(ctx, queries, storagePK, path, before, figures)
}

func upsertAttributes(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, attributes map[string]storage.AttributeValue) (bool, error) {
	existing, err := listAttributes(ctx, queries, storagePK, path)
	if err != nil {
		return false, err
	}
	encodedValues := make(map[string]string, len(attributes))
	for key, value := range attributes {
		encoded, encodeErr := storage.CanonicalAttributeValue(value)
		if encodeErr != nil {
			return false, encodeErr
		}
		encodedValues[key] = encoded
		existing[key] = value
	}
	if _, err := storage.CanonicalAttributesJSON(existing); err != nil {
		return false, err
	}

	changed := false
	for key, encoded := range encodedValues {
		result, queryErr := queries.UpsertAttribute(ctx, sqlcgen.UpsertAttributeParams{StoragePk: storagePK, Path: path, Key: key, ValueJson: encoded})
		if queryErr != nil {
			return false, classify(queryErr)
		}
		rowChanged, rowsErr := rowsChanged(result)
		if rowsErr != nil {
			return false, rowsErr
		}
		changed = changed || rowChanged
	}

	return changed, nil
}

// RemovePathAttributes atomically removes direct attributes without registration.
func (store *Store) RemovePathAttributes(ctx context.Context, id extid.StorageID, path string, keys []string, now time.Time) (bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return false, err
	}
	changed := false
	for _, key := range keys {
		result, queryErr := queries.DeleteDirectAttribute(ctx, sqlcgen.DeleteDirectAttributeParams{StoragePk: storagePK, Path: path, Key: key})
		if queryErr != nil {
			return false, classify(queryErr)
		}
		rowChanged, rowsErr := rowsChanged(result)
		if rowsErr != nil {
			return false, rowsErr
		}
		changed = changed || rowChanged
	}
	if changed {
		if err := queries.TouchRegisteredPath(ctx, sqlcgen.TouchRegisteredPathParams{UpdatedAt: formatTime(now), StoragePk: storagePK, Path: path}); err != nil {
			return false, classify(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, classify(err)
	}
	return changed, nil
}

func listAttributes(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string) (map[string]storage.AttributeValue, error) {
	rows, err := queries.ListAttributesForPath(ctx, sqlcgen.ListAttributesForPathParams{StoragePk: storagePK, Path: path})
	if err != nil {
		return nil, classify(err)
	}
	attributes := make(map[string]storage.AttributeValue, len(rows))
	for _, row := range rows {
		value, err := parseAttributeValue(row.ValueJson)
		if err != nil {
			return nil, err
		}
		attributes[row.Key] = value
	}
	return attributes, nil
}

func parseAttributeValue(encoded string) (storage.AttributeValue, error) {
	if !utf8.ValidString(encoded) {
		return nil, errors.New("database contains invalid attribute string")
	}

	decoder := json.NewDecoder(strings.NewReader(encoded))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, errors.New("database contains invalid attribute JSON")
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("database contains invalid attribute JSON")
	}
	switch value := value.(type) {
	case string:
		if strings.ContainsRune(value, '\x00') {
			return nil, errors.New("database contains invalid attribute string")
		}
	case bool:
		return value, nil
	case json.Number:
		canonical, err := storage.CanonicalAttributeValue(value)
		if err != nil {
			return nil, errors.New("database contains invalid attribute number")
		}

		return json.Number(canonical), nil
	default:
		return nil, errors.New("database contains non-scalar attribute JSON")
	}
	return value, nil
}

// refuseMachinePath keeps a machine to its one registered path, its root: a
// write that would register another path under a machine is refused.
func refuseMachinePath(id extid.StorageOrMachineID, path string) error {
	if id.Type == extid.Machine && path != "" {
		return errors.New("a machine has no registered path but its root")
	}
	return nil
}

func pathRecordFromRow(id extid.StorageOrMachineID, path string, row sqlcgen.GetRegisteredPathRow) (storage.PathRecord, error) {
	record := storage.PathRecord{StorageID: id, Path: path, RegistrationMethod: storage.RegistrationMethod(row.RegistrationMethod)}

	registeredAt, valid := nullableTime(row.RegisteredAt)
	if !valid {
		return storage.PathRecord{}, errors.New("database contains invalid prefix registration time")
	}
	record.RegisteredAt = registeredAt
	if record.UpdatedAt, valid = nullableTime(row.UpdatedAt); !valid {
		return storage.PathRecord{}, errors.New("database contains invalid prefix update time")
	}
	if description, ok := nullableString(row.Description); ok {
		record.Description = &description
	}
	kind, ok := nullableString(row.Kind)
	if !ok {
		if allNull(row.Coverage, row.EntrySizeBytes, row.EntryAllocatedBytes, row.EntryLastModifiedAt, row.SubtreeFileCount, row.SubtreeSizeBytes, row.SubtreeAllocatedBytes, row.SubtreeLastModifiedAt, row.ObservedAt, row.PermissionDeniedCount, row.NestedMountCount, row.SymlinkCount, row.OverBudgetCount, row.IoErrorCount) && !row.UnreadEntriesOnly.Valid {
			return record, nil
		}
		return storage.PathRecord{}, errors.New("database contains incomplete prefix observation")
	}

	observedAt, observedOK := nullableTime(row.ObservedAt)
	coverage, coverageOK := nullableString(row.Coverage)
	permission, permissionOK := nullableInt64(row.PermissionDeniedCount)
	mount, mountOK := nullableInt64(row.NestedMountCount)
	symlink, symlinkOK := nullableInt64(row.SymlinkCount)
	budget, budgetOK := nullableInt64(row.OverBudgetCount)
	ioError, ioErrorOK := nullableInt64(row.IoErrorCount)

	if !observedOK || !coverageOK || !permissionOK || !mountOK || !symlinkOK || !budgetOK || !ioErrorOK {
		return storage.PathRecord{}, errors.New("database contains incomplete prefix observation")
	}
	observation := storage.ObservationRecord{
		Kind:                  reconcile.Kind(kind),
		Coverage:              reconcile.Coverage(coverage),
		ObservedAt:            observedAt,
		PermissionDeniedCount: permission,
		UnreadEntriesOnly:     int64Pointer(row.UnreadEntriesOnly),
		NestedMountCount:      mount,
		SymlinkCount:          symlink,
		BudgetCount:           budget,
		IOErrorCount:          ioError,
	}
	if row.EntrySizeBytes != nil || row.EntryAllocatedBytes != nil {
		size, allocated, bytes, err := readSizes(row.EntrySizeBytes, row.EntryAllocatedBytes)
		if err != nil {
			return storage.PathRecord{}, err
		}
		observation.Exact = &storage.ExactRecord{SizeBytes: size, AllocatedBytes: allocated, Bytes: bytes}
	}
	if row.EntryLastModifiedAt != nil {
		exactModifiedAt, valid := nullableTime(row.EntryLastModifiedAt)
		if !valid {
			return storage.PathRecord{}, errors.New("database contains invalid exact prefix modification time")
		}
		if observation.Exact == nil {
			return storage.PathRecord{}, errors.New("database contains incomplete exact prefix facts")
		}
		observation.Exact.ModifiedAt = &exactModifiedAt
	}
	if row.SubtreeFileCount != nil || row.SubtreeSizeBytes != nil || row.SubtreeLastModifiedAt != nil {
		statsCount, countOK := nullableInt64(row.SubtreeFileCount)
		size, allocated, statsBytes, err := readSizes(row.SubtreeSizeBytes, row.SubtreeAllocatedBytes)
		if !countOK || err != nil {
			return storage.PathRecord{}, errors.New("database contains incomplete prefix stats")
		}
		stats := storage.StatsRecord{Count: statsCount, Bytes: statsBytes, SizeBytes: size, AllocatedBytes: allocated, LeftOut: storage.LeftOut{UnsizedFiles: row.SubtreeUnsizedFiles, UnmeasuredEntries: row.SubtreeUnmeasuredEntries}}
		if row.SubtreeLastModifiedAt != nil {
			modifiedAt, valid := nullableTime(row.SubtreeLastModifiedAt)
			if !valid {
				return storage.PathRecord{}, errors.New("database contains invalid prefix stats modification time")
			}
			stats.ModifiedAt = &modifiedAt
		}
		observation.Stats = &stats
	}
	inventoryID, err := optionalInventoryID(row.ObservationInventoryID)
	if err != nil {
		return storage.PathRecord{}, err
	}
	observation.InventoryID = inventoryID
	if err := observationProvenance(&observation, row.ObservationSource, row.ObservationRun); err != nil {
		return storage.PathRecord{}, err
	}
	if observation.WrittenInto, err = writtenInto(row.VersionInventoryID, row.VersionManifestSha256); err != nil {
		return storage.PathRecord{}, err
	}
	if err := validatePathObservation(id.Type, observation); err != nil {
		return storage.PathRecord{}, err
	}
	record.Observation = &observation
	return record, nil
}

// readSizes also returns the size displayed by the current CLI. Both may be
// absent only where the schema admits it: an inventory directory's subtree.
func readSizes(rawSize, rawAllocated any) (size, allocated *int64, display int64, err error) {
	if rawSize != nil {
		v, ok := nullableInt64(rawSize)
		if !ok {
			return nil, nil, 0, errors.New("database contains invalid size")
		}
		size, display = &v, v
	}
	if rawAllocated != nil {
		v, ok := nullableInt64(rawAllocated)
		if !ok {
			return nil, nil, 0, errors.New("database contains invalid allocation")
		}
		allocated, display = &v, v
	}
	return size, allocated, display, nil
}

func observationProvenance(observation *storage.ObservationRecord, rawSource, rawRun any) error {
	source, ok := nullableString(rawSource)
	if !ok || source != string(storage.ObservationSourceLive) && source != string(storage.ObservationSourceInventory) {
		return errors.New("database contains invalid observation source")
	}
	observation.Source = storage.ObservationSource(source)
	if rawRun == nil {
		return nil
	}
	run, ok := nullableString(rawRun)
	if !ok {
		return errors.New("database contains invalid observation run")
	}
	observation.Run = run
	return nil
}

// writtenInto is the inventory version an observation's row records it was
// written into, nil when it records none.
func writtenInto(rawInventoryID, rawManifest any) (*storage.InventoryVersion, error) {
	if rawInventoryID == nil && rawManifest == nil {
		return nil, nil
	}
	inventoryID, ok := rawInventoryID.([]byte)
	manifest, manifestOK := nullableString(rawManifest)
	if !ok || !manifestOK || len(inventoryID) != len(extid.Payload{}) || len(manifest) != 64 {
		return nil, errors.New("database contains an invalid inventory version of an observation")
	}
	return &storage.InventoryVersion{InventoryID: extid.Payload(inventoryID), ManifestSHA256: manifest}, nil
}

func allNull(values ...any) bool {
	for _, value := range values {
		if value != nil {
			return false
		}
	}

	return true
}

func validatePathObservation(resourceType extid.Type, observation storage.ObservationRecord) error {
	if !reconcile.KindValidFor(resourceType, observation.Kind) || (observation.Coverage != reconcile.CoverageFull && observation.Coverage != reconcile.CoverageTruncated) {
		return errors.New("database contains invalid prefix observation state")
	}
	if observation.Exact != nil && observation.Exact.Bytes < 0 || observation.Stats != nil && (observation.Stats.Count < 0 || observation.Stats.Bytes < 0) || observation.PermissionDeniedCount < 0 || observation.NestedMountCount < 0 || observation.SymlinkCount < 0 || observation.BudgetCount < 0 || observation.IOErrorCount < 0 {
		return errors.New("database contains negative prefix observation counter")
	}
	if observation.ObservedAt.IsZero() {
		return errors.New("database contains invalid prefix observation window")
	}
	if observation.Kind == reconcile.KindAbsent && (observation.Coverage != reconcile.CoverageFull || observation.Exact != nil || observation.Stats != nil) {
		return errors.New("database contains invalid absent prefix observation")
	}
	switch observation.Kind {
	case reconcile.KindFile, reconcile.KindObject:
		if observation.Exact == nil || observation.Stats != nil {
			return errors.New("database contains invalid exact prefix observation")
		}
	case reconcile.KindDirectory, reconcile.KindPrefix:
		if observation.Exact != nil || observation.Stats == nil {
			return errors.New("database contains invalid aggregate prefix observation")
		}
	case reconcile.KindObjectAndPrefix:
		if observation.Exact == nil || observation.Stats == nil {
			return errors.New("database contains incomplete object-and-prefix observation")
		}
	case reconcile.KindSymlink, reconcile.KindOther:
		if observation.Exact != nil || observation.Stats != nil {
			return errors.New("database contains invalid special-node observation")
		}
	}

	return nil
}
