// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// GetRecordMachine returns the record's own machine, or nil before it exists.
func (store *Store) GetRecordMachine(ctx context.Context) (*storage.MachineRecord, error) {
	queries := sqlcgen.New(store.db)
	row, err := queries.GetRecordMachine(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, classify(err)
	}

	machine, err := machineByID(ctx, queries, row.MachineID)
	if err != nil {
		return nil, err
	}
	return &machine, nil
}

// ListMachines returns every machine in name order.
func (store *Store) ListMachines(ctx context.Context) ([]storage.MachineRecord, error) {
	rows, err := sqlcgen.New(store.db).ListMachines(ctx)
	if err != nil {
		return nil, classify(err)
	}

	result := make([]storage.MachineRecord, 0, len(rows))
	for _, row := range rows {
		machine, err := machineRecord(sqlcgen.GetMachineByIDRow(row))
		if err != nil {
			return nil, err
		}
		result = append(result, machine)
	}
	return result, nil
}

// GetMachineByID finds one machine by its 12-byte ID payload.
func (store *Store) GetMachineByID(ctx context.Context, id extid.Payload) (storage.MachineRecord, error) {
	return machineByID(ctx, sqlcgen.New(store.db), id[:])
}

// ensureRecordMachine returns the key of the record's own machine,
// creating it from own when the record has none. A name the
// write's alias also takes is refused before anything is inserted, so the
// caller is asked to name the machine instead of told of an owner that
// never existed.
func ensureRecordMachine(ctx context.Context, queries *sqlcgen.Queries, own storage.OwnMachine, alias *string, now time.Time) (int64, error) {
	current, err := queries.GetRecordMachine(ctx)
	if err == nil {
		return current.MachinePk, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, classify(err)
	}

	if own.Name == "" {
		return 0, &storage.MachineNameRequiredError{}
	}
	if alias != nil && *alias == own.Name {
		name := own.Name
		return 0, &storage.MachineNameRequiredError{Name: &name}
	}
	machinePK, err := insertRecordMachine(ctx, queries, own, now)
	var conflict *storage.SlugConflictError
	if errors.As(err, &conflict) {
		name := own.Name
		return 0, &storage.MachineNameRequiredError{Name: &name}
	}
	return machinePK, err
}

// insertRecordMachine adds the record's own machine.
func insertRecordMachine(ctx context.Context, queries *sqlcgen.Queries, own storage.OwnMachine, now time.Time) (int64, error) {
	machinePK, err := insertMachine(ctx, queries, storage.MachineRecord{ID: own.ID, Name: own.Name, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		return 0, err
	}

	if err := queries.SetRecordMachine(ctx, machinePK); err != nil {
		return 0, classify(err)
	}
	return machinePK, nil
}

// insertMachine writes a machine row and returns its key. It does not make the
// machine the record's own. A name in use is *storage.SlugConflictError.
func insertMachine(ctx context.Context, queries *sqlcgen.Queries, record storage.MachineRecord) (int64, error) {
	tags := record.Tags
	if tags == nil {
		tags = map[string]string{}
	}
	encoded, err := json.Marshal(tags)
	if err != nil {
		return 0, err
	}
	params := sqlcgen.InsertMachineParams{
		MachineID: record.ID[:],
		Slug:      record.Name,
		Tags:      string(encoded),
		CreatedAt: storedTime(record.CreatedAt),
		UpdatedAt: storedTime(record.UpdatedAt),
	}
	if record.Description != nil {
		params.Description = sql.NullString{String: *record.Description, Valid: true}
	}

	result, err := queries.InsertMachine(ctx, params)
	if err != nil {
		return 0, nameConflict(ctx, queries, record.Name, err)
	}
	machinePK, err := result.LastInsertId()
	if err != nil {
		return 0, classify(err)
	}

	return machinePK, nil
}

// AddMachine finds the machine named record.Name or adds it, as
// storage.MachineRepository says.
func (store *Store) AddMachine(ctx context.Context, record storage.MachineRecord, compare func(storage.MachineRecord) error) (storage.MachineRecord, bool, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.MachineRecord{}, false, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	row, err := queries.GetMachineBySlug(ctx, record.Name)
	if err == nil {
		recorded, err := machineRecord(sqlcgen.GetMachineByIDRow(row))
		if err != nil {
			return storage.MachineRecord{}, false, err
		}
		if err := compare(recorded); err != nil {
			return storage.MachineRecord{}, false, err
		}
		return recorded, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return storage.MachineRecord{}, false, classify(err)
	}

	if conflict, ok := slugConflict(ctx, queries, record.Name); ok {
		return storage.MachineRecord{}, false, conflict
	}
	if _, err := insertMachine(ctx, queries, record); err != nil {
		return storage.MachineRecord{}, false, err
	}
	added, err := machineByID(ctx, queries, record.ID[:])
	if err != nil {
		return storage.MachineRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return storage.MachineRecord{}, false, classify(err)
	}

	return added, true, nil
}

// renameMachine renames a machine. No Filesystem, row or tag changes.
func renameMachine(ctx context.Context, queries *sqlcgen.Queries, current sqlcgen.GetRecordMachineRow, name string, now time.Time) error {
	err := queries.RenameMachine(ctx, sqlcgen.RenameMachineParams{Slug: name, UpdatedAt: storedTime(now), MachinePk: current.MachinePk})
	if err != nil {
		return nameConflict(ctx, queries, name, err)
	}
	return nil
}

// nameConflict classifies a failed write of a name: a name another storage
// already holds is *storage.SlugConflictError.
func nameConflict(ctx context.Context, queries *sqlcgen.Queries, name string, cause error) error {
	if isConstraint(cause) {
		if conflict, ok := slugConflict(ctx, queries, name); ok {
			return conflict
		}
	}
	return classify(cause)
}

func machineByID(ctx context.Context, queries *sqlcgen.Queries, payload []byte) (storage.MachineRecord, error) {
	row, err := queries.GetMachineByID(ctx, payload)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.MachineRecord{}, storage.ErrMachineNotFound
	}
	if err != nil {
		return storage.MachineRecord{}, classify(err)
	}
	return machineRecord(row)
}

func machineRecord(row sqlcgen.GetMachineByIDRow) (storage.MachineRecord, error) {
	if len(row.MachineID) != len(extid.Payload{}) {
		return storage.MachineRecord{}, errors.New("database contains invalid machine ID")
	}
	var id extid.Payload
	copy(id[:], row.MachineID)
	updatedAt := timeOf(row.UpdatedAt)

	var tags map[string]string
	if err := json.Unmarshal([]byte(row.Tags), &tags); err != nil {
		return storage.MachineRecord{}, fmt.Errorf("decode machine tags: %w", err)
	}
	var description *string
	if row.Description.Valid {
		description = &row.Description.String
	}

	return storage.MachineRecord{
		Description:     description,
		Tags:            tags,
		ID:              id,
		Name:            row.Slug,
		FilesystemCount: row.FilesystemCount,
		CreatedAt:       timeOf(row.CreatedAt),
		UpdatedAt:       updatedAt,
	}, nil
}

// optionalText is a nullable TEXT argument.
func optionalText(value *string) sql.NullString {
	if value == nil {
		return sql.NullString{}
	}
	return storedText(*value)
}

// storedText is a nullable TEXT argument that has a value.
func storedText(value string) sql.NullString {
	return sql.NullString{String: value, Valid: true}
}

// storedInt is a nullable INTEGER argument that has a value.
func storedInt(value int64) sql.NullInt64 {
	return sql.NullInt64{Int64: value, Valid: true}
}

// GetMachineBySlug finds one machine by its slug; none is
// storage.ErrMachineNotFound.
func (store *Store) GetMachineBySlug(ctx context.Context, slug string) (storage.MachineRecord, error) {
	row, err := sqlcgen.New(store.db).GetMachineBySlug(ctx, slug)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.MachineRecord{}, storage.ErrMachineNotFound
	}
	if err != nil {
		return storage.MachineRecord{}, classify(err)
	}

	return machineRecord(sqlcgen.GetMachineByIDRow(row))
}

// UpdateMachine applies update to the machine id in one transaction: its
// slug, with the varve.machine_slug tags that carry the old one, its
// description and its tags. updated_at moves only with a change.
func (store *Store) UpdateMachine(ctx context.Context, id extid.Payload, update storage.MachineUpdate, now time.Time) (storage.MachineRecord, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.MachineRecord{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	key, err := queries.GetMachineKey(ctx, id[:])
	if errors.Is(err, sql.ErrNoRows) {
		return storage.MachineRecord{}, storage.ErrMachineNotFound
	}
	if err != nil {
		return storage.MachineRecord{}, classify(err)
	}

	return commitMachineUpdate(ctx, tx, queries, key, update, now)
}

// UpdateRecordMachine is UpdateMachine on the record's own machine. A
// record with none gets own first, in the same transaction; own without a
// name is *storage.MachineNameRequiredError and creates nothing.
func (store *Store) UpdateRecordMachine(ctx context.Context, own storage.OwnMachine, update storage.MachineUpdate, now time.Time) (storage.MachineRecord, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.MachineRecord{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	current, err := queries.GetRecordMachine(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		if own.Name == "" {
			return storage.MachineRecord{}, &storage.MachineNameRequiredError{}
		}
		if _, err := insertRecordMachine(ctx, queries, own, now); err != nil {
			return storage.MachineRecord{}, err
		}
		current, err = queries.GetRecordMachine(ctx)
	}
	if err != nil {
		return storage.MachineRecord{}, classify(err)
	}

	return commitMachineUpdate(ctx, tx, queries, sqlcgen.GetMachineKeyRow(current), update, now)
}

// commitMachineUpdate writes update on the machine key inside tx, reads
// the machine back and commits.
func commitMachineUpdate(ctx context.Context, tx *sql.Tx, queries *sqlcgen.Queries, key sqlcgen.GetMachineKeyRow, update storage.MachineUpdate, now time.Time) (storage.MachineRecord, error) {
	if err := writeMachineUpdate(ctx, queries, key, update, now); err != nil {
		return storage.MachineRecord{}, err
	}

	machine, err := machineByID(ctx, queries, key.MachineID)
	if err != nil {
		return storage.MachineRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return storage.MachineRecord{}, classify(err)
	}

	return machine, nil
}

func writeMachineUpdate(ctx context.Context, queries *sqlcgen.Queries, key sqlcgen.GetMachineKeyRow, update storage.MachineUpdate, now time.Time) error {
	stamp := storedTime(now)
	if update.Slug != nil && *update.Slug != key.Slug {
		if err := renameMachine(ctx, queries, sqlcgen.GetRecordMachineRow(key), *update.Slug, now); err != nil {
			return err
		}
		if err := rewriteMachineSlugTags(ctx, queries, key.Slug, *update.Slug, stamp); err != nil {
			return err
		}
	}

	if update.SetDescription {
		params := sqlcgen.SetMachineDescriptionParams{MachineID: key.MachineID, UpdatedAt: stamp}
		if update.Description != nil {
			params.Description = sql.NullString{String: *update.Description, Valid: true}
		}
		if _, err := queries.SetMachineDescription(ctx, params); err != nil {
			return classify(err)
		}
	}

	patch, err := machineTagPatch(ctx, queries, key, update)
	if err != nil || patch == "" {
		return err
	}
	_, err = queries.PatchMachineTags(ctx, sqlcgen.PatchMachineTagsParams{MachineID: key.MachineID, UpdatedAt: stamp, Patch: patch})
	return classify(err)
}

// rewriteMachineSlugTags gives every folder whose varve.machine_slug is the
// old slug the new one, moving its updated_at, so that no reader sees the
// old slug beside the new.
func rewriteMachineSlugTags(ctx context.Context, queries *sqlcgen.Queries, old, slug string, stamp int64) error {
	if err := queries.TouchMachineSlugTagPaths(ctx, sqlcgen.TouchMachineSlugTagPathsParams{UpdatedAt: stamp, OldSlug: old}); err != nil {
		return classify(err)
	}

	return classify(queries.RewriteMachineSlugTags(ctx, sqlcgen.RewriteMachineSlugTagsParams{NewSlug: slug, OldSlug: old}))
}

// machineTagPatch is the JSON Merge Patch that makes machines.tags what
// storage.EditedTags says of update, "" when it changes no tag.
func machineTagPatch(ctx context.Context, queries *sqlcgen.Queries, key sqlcgen.GetMachineKeyRow, update storage.MachineUpdate) (string, error) {
	if !update.ClearTags && len(update.Tags) == 0 {
		return "", nil
	}
	machine, err := machineByID(ctx, queries, key.MachineID)
	if err != nil {
		return "", err
	}

	edited := storage.EditedTags(machine.Tags, update.ClearTags, update.Tags)
	patch := map[string]*string{}
	for name := range machine.Tags {
		if _, kept := edited[name]; !kept {
			patch[name] = nil
		}
	}
	for name, value := range edited {
		if current, ok := machine.Tags[name]; !ok || current != value {
			patch[name] = &value
		}
	}
	if len(patch) == 0 {
		return "", nil
	}

	encoded, err := json.Marshal(patch)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
