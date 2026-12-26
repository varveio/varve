// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// ReadStatus reads only retained record data and leaves inventory state alone.
func (store *Store) ReadStatus(ctx context.Context, request storage.StatusRequest) (_ storage.StatusSnapshot, err error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.StatusSnapshot{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	own, err := readStatusOwnMachine(ctx, queries)
	if err != nil {
		return storage.StatusSnapshot{}, err
	}
	folders, err := ownFolders(ctx, queries)
	if err != nil {
		return storage.StatusSnapshot{}, err
	}

	result := storage.StatusSnapshot{OwnMachine: own}
	ownFoldersArg := jsonArgument(folders)
	counts, err := queries.ReadStatusCounts(ctx, ownFoldersArg)
	if err != nil {
		return storage.StatusSnapshot{}, classify(err)
	}
	result.Counts = storage.StatusCounts{
		FilesystemCount:         counts.FilesystemCount,
		BucketCount:             counts.BucketCount,
		RegisteredPathCount:     counts.RegisteredPathCount,
		NeverRefreshedPathCount: counts.NeverRefreshedPathCount,
	}
	observations, err := queries.ListStatusLatestOtherObservations(ctx, ownFoldersArg)
	if err != nil {
		return storage.StatusSnapshot{}, classify(err)
	}
	var counted []byte
	for _, row := range observations {
		// The rows of one storage, of reports and of the rest, follow each other.
		if bytes.Equal(row.StorageID, counted) {
			continue
		}
		latest, err := parseStoredTime(row.LatestObservedAt)
		if err != nil {
			return storage.StatusSnapshot{}, fmt.Errorf("parse status observation time: %w", err)
		}
		listed, err := parseNullTime(row.ObservedThrough)
		if err != nil {
			return storage.StatusSnapshot{}, fmt.Errorf("parse status inventory time: %w", err)
		}
		latest = storage.CurrentThroughPtr(latest, row.ObservationFromReport != 0)
		listed = storage.CurrentThroughPtr(listed, row.ReportFormat.Valid)
		if storage.CompareTimes(latest, listed) != storage.TimeLater {
			continue
		}
		counted = row.StorageID
		result.Counts.NewerObservationStorageCount++
		if result.ExampleStorage == nil {
			id, err := storage.StorageIDOfKind(row.ResourceKind, row.StorageID)
			if err != nil {
				return storage.StatusSnapshot{}, err
			}
			result.ExampleStorage = &id
		}
	}
	activity, err := queries.ReadStatusActivity(ctx)
	if err != nil {
		return storage.StatusSnapshot{}, classify(err)
	}
	result.Activity = storage.StatusActivity{
		PendingCount:     activity.PendingCount,
		RunningCount:     activity.RunningCount,
		CancelingCount:   activity.CancelingCount,
		InterruptedCount: activity.InterruptedCount,
	}

	if err := readStatusPlace(ctx, queries, request, &result); err != nil {
		return storage.StatusSnapshot{}, err
	}
	if request.Examples != nil {
		result.ExamplesError = readStatusExamples(ctx, tx, request, &result)
	}

	return result, classify(tx.Commit())
}

func readStatusOwnMachine(ctx context.Context, queries *sqlcgen.Queries) (*storage.MachineRecord, error) {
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

func readStatusPlace(ctx context.Context, queries *sqlcgen.Queries, request storage.StatusRequest, result *storage.StatusSnapshot) error {
	place := request.Place
	scope := request.Machine
	if request.OwnMachinePath != "" && result.OwnMachine != nil {
		scope = &storage.MachineScope{ID: extid.NewMachineID(result.OwnMachine.ID), Path: request.OwnMachinePath}
	}
	if scope != nil {
		var err error
		place, err = statusMachinePlace(ctx, queries, *scope)
		if err != nil {
			return err
		}
	}
	result.Place = place
	if place == nil {
		return nil
	}

	pk, err := getStoragePK(ctx, queries, place.StorageID)
	if err != nil {
		return err
	}
	ancestors := storage.AncestorsFor(place.StorageID.Type, place.Path)
	for path, ok := ancestors.Next(); ok; path, ok = ancestors.Next() {
		row, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: pk, Path: path})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return classify(err)
		}
		if storage.RegistrationMethod(row.RegistrationMethod).Automatic() {
			// An automatic registration is a folder that is not registered.
			continue
		}

		state, err := metadataState(ctx, queries, place.StorageID.Owner(), path)
		if err != nil {
			return err
		}
		result.Nearest = &storage.StatusPlace{StorageID: place.StorageID, Path: path}
		result.NearestTags = state.Tags
		break
	}

	return readStatusAddresses(ctx, queries, result)
}

func readStatusAddresses(ctx context.Context, queries *sqlcgen.Queries, result *storage.StatusSnapshot) error {
	resource, err := getResource(ctx, queries, result.Place.StorageID)
	if err != nil {
		return err
	}
	if slug, ok := resource.Slug(); ok {
		result.StorageSlug = &slug
		return nil
	}

	fs := resource.Filesystem
	machine, rows, err := statusMachineFilesystems(ctx, queries, fs.Machine.ID)
	if err != nil {
		return err
	}
	for index, row := range rows {
		if !bytes.Equal(row.StorageID, fs.ID[:]) {
			continue
		}
		result.PlaceAddress = storage.MachineAddress(machine, index, fs, result.Place.Path)
		if result.Nearest != nil {
			result.NearestAddress = storage.MachineAddress(machine, index, fs, result.Nearest.Path)
		}
		break
	}

	return nil
}

func statusMachinePlace(ctx context.Context, queries *sqlcgen.Queries, scope storage.MachineScope) (*storage.StatusPlace, error) {
	if _, err := machineByID(ctx, queries, scope.ID.Payload[:]); err != nil {
		return nil, err
	}

	machine, rows, err := statusMachineFilesystems(ctx, queries, scope.ID.Payload)
	if err != nil {
		return nil, err
	}
	index, relative, ok := machine.Resolve(scope.Path)
	if !ok {
		return nil, nil
	}
	id, err := storage.StorageIDOfKind("filesystem", rows[index].StorageID)
	if err != nil {
		return nil, err
	}

	return &storage.StatusPlace{StorageID: id, Path: relative}, nil
}

func statusMachineFilesystems(ctx context.Context, queries *sqlcgen.Queries, id extid.Payload) (storagepath.Machine, []sqlcgen.ListMachineScopeFilesystemsRow, error) {
	rows, err := queries.ListMachineScopeFilesystems(ctx, id[:])
	if err != nil {
		return storagepath.Machine{}, nil, classify(err)
	}

	own, err := isRecordMachine(ctx, queries, id)
	if err != nil {
		return storagepath.Machine{}, nil, err
	}

	filesystems := make([]storagepath.MachineFilesystem, len(rows))
	for index, row := range rows {
		group, err := decodeBootVolumeGroup(row.BootVolumeGroup)
		if err != nil {
			return storagepath.Machine{}, nil, err
		}
		filesystems[index] = storage.MachineFilesystemFromLocator(row.CurrentLocator, own, group)
	}

	return storagepath.NewMachine(filesystems), rows, nil
}

// readStatusExamples reads the examples storage.StatusExamples chooses into
// result, with the tags of them and of the paths above them.
func readStatusExamples(ctx context.Context, tx *sql.Tx, request storage.StatusRequest, result *storage.StatusSnapshot) error {
	pairs, err := storage.StatusExamples(request, result, func(read storage.StatusExampleRead) ([]pathPair, error) {
		return selectStatusExamples(ctx, tx, read, request.ExampleTags)
	})
	if err != nil {
		return err
	}
	if len(pairs) == 0 {
		return nil
	}

	records, err := pathRecordsForPairs(ctx, tx, pairs)
	if err != nil {
		return err
	}
	result.ExampleTags, err = pageAncestorTags(ctx, tx, records)
	if err != nil {
		return err
	}

	byPair := make(map[pathPair]storage.PathRecord, len(records))
	for _, record := range records {
		byPair[pathPair{StoragePK: record.StoragePK, Path: record.Record.Path}] = record.Record
	}
	for _, pair := range pairs {
		result.Examples = append(result.Examples, byPair[pair])
	}
	return nil
}

func selectStatusExamples(ctx context.Context, tx *sql.Tx, read storage.StatusExampleRead, tags map[string][]string) ([]pathPair, error) {
	resources, err := selectedStorages(ctx, tx, read.Filter)
	if err != nil {
		return nil, err
	}

	var pairs []pathPair
	for _, described := range read.Described {
		for _, resource := range resources {
			paths, err := statusCandidatePaths(ctx, tx, resource, read.Filter, tags, read.Outside, described, read.Limit-len(pairs))
			if err != nil {
				return nil, err
			}
			for _, path := range paths {
				pairs = append(pairs, pathPair{StoragePK: resource.StoragePK, Path: path})
			}
			if len(pairs) == read.Limit {
				return pairs, nil
			}
		}
	}
	return pairs, nil
}

func statusCandidatePaths(ctx context.Context, tx *sql.Tx, resource selectedStorage, filter storage.PathFilter, tags map[string][]string, outside *storage.StatusPlace, described bool, limit int) ([]string, error) {
	// sqlc cannot compose the resource scope and effective tag predicates.
	var statement strings.Builder
	statement.WriteString(`SELECT path FROM paths WHERE storage_pk = ?
  AND (kind IN ('directory', 'prefix', 'object_and_prefix') OR kind IS NULL)`)
	args := []any{resource.StoragePK}
	if described {
		statement.WriteString(" AND description IS NOT NULL")
	} else {
		statement.WriteString(" AND description IS NULL")
	}
	appendCandidateConditions(&statement, &args, resource, filter)
	if outside != nil && outside.StorageID == resource.ID {
		statement.WriteString(" AND NOT (1=1")
		appendResourceConditions(&statement, &args, selectedStorage{ID: resource.ID}, storage.PathFilter{Path: &outside.Path})
		statement.WriteByte(')')
	}
	if len(tags) > 0 {
		// A matching tagged registration remains a candidate when its tags
		// come entirely from an ancestor and it has no description.
		appendEffectiveTagCondition(&statement, &args, resource.ID.Type, tags)
	}
	statement.WriteString(" ORDER BY ")
	if filter.Path != nil {
		statement.WriteString("length(path) - length(replace(path, '/', '')), ")
	}
	statement.WriteString("path COLLATE BINARY LIMIT ?")
	args = append(args, limit)

	rows, err := tx.QueryContext(ctx, statement.String(), args...)
	if err != nil {
		return nil, classify(err)
	}
	defer rows.Close()

	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, classify(err)
		}
		paths = append(paths, path)
	}
	return paths, classify(rows.Err())
}
