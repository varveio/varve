// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// StatusPlace identifies a path inside one storage.
type StatusPlace struct {
	StorageID extid.StorageID
	Path      string
}

// StatusRequest specifies which placement facts the status snapshot should read.
type StatusRequest struct {
	Place          *StatusPlace
	Machine        *storage.MachineScope
	OwnMachinePath string
	Examples       *storage.PathFilter
	ExampleTags    map[string][]string
}

// StatusSnapshot holds the record's status facts from a single read transaction.
type StatusSnapshot struct {
	OwnMachine        *storage.MachineRecord
	Counts            sqlcgen.ReadStatusCountsRow
	Activity          sqlcgen.ReadStatusActivityRow
	ExampleStorage    *extid.StorageID
	Place             *StatusPlace
	Nearest           *StatusPlace
	NearestTags       []storage.TagRecord
	StorageSlug       *string
	PlaceAddress      *string
	NearestAddress    *string
	Examples          []storage.PathRecord
	ExampleTags       map[string][]storage.TagRecord
	LocalExampleCount int
	MoreExamples      bool
	ExamplesError     error
}

// ReadStatus reads only retained record data and leaves inventory state alone.
func (store *Store) ReadStatus(ctx context.Context, request StatusRequest) (_ StatusSnapshot, err error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return StatusSnapshot{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	own, err := readStatusOwnMachine(ctx, queries)
	if err != nil {
		return StatusSnapshot{}, err
	}
	folders, err := ownFolders(ctx, queries)
	if err != nil {
		return StatusSnapshot{}, err
	}

	result := StatusSnapshot{OwnMachine: own}
	result.Counts, err = queries.ReadStatusCounts(ctx, jsonArgument(folders))
	if err != nil {
		return StatusSnapshot{}, classify(err)
	}
	if result.Counts.NewerObservationStorageCount > 0 {
		id, err := storageID(result.Counts.ExampleStorageKind, result.Counts.ExampleStorageID)
		if err != nil {
			return StatusSnapshot{}, err
		}
		result.ExampleStorage = &id
	}
	result.Activity, err = queries.ReadStatusActivity(ctx)
	if err != nil {
		return StatusSnapshot{}, classify(err)
	}

	if err := readStatusPlace(ctx, queries, request, &result); err != nil {
		return StatusSnapshot{}, err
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

func readStatusPlace(ctx context.Context, queries *sqlcgen.Queries, request StatusRequest, result *StatusSnapshot) error {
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
		result.Nearest = &StatusPlace{StorageID: place.StorageID, Path: path}
		result.NearestTags = state.Tags
		break
	}

	return readStatusAddresses(ctx, queries, result)
}

func readStatusAddresses(ctx context.Context, queries *sqlcgen.Queries, result *StatusSnapshot) error {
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
		result.PlaceAddress = statusMachineAddress(machine, index, fs, result.Place.Path)
		if result.Nearest != nil {
			result.NearestAddress = statusMachineAddress(machine, index, fs, result.Nearest.Path)
		}
		break
	}

	return nil
}

// statusMachineAddress is the machine address of path in fs, or nil when
// no spelling of it is valid UTF-8 and resolves back to it: an answer in
// JSON would replace the invalid bytes and name another path.
func statusMachineAddress(machine storagepath.Machine, index int, fs *storage.FilesystemRecord, path string) *string {
	if path == "" {
		if root, ok := storagepath.LocatorMachinePath(fs.CurrentLocator); ok && utf8.ValidString(root) {
			return new(fs.Machine.Name + ":" + root)
		}
	}
	for _, spelling := range machine.Spellings(index, path) {
		if !utf8.ValidString(spelling) {
			continue
		}
		if placed, relative, ok := machine.Resolve(spelling); ok && placed == index && relative == path {
			return new(fs.Machine.Name + ":" + spelling)
		}
	}

	return nil
}

func statusMachinePlace(ctx context.Context, queries *sqlcgen.Queries, scope storage.MachineScope) (*StatusPlace, error) {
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
	id, err := storageID("filesystem", rows[index].StorageID)
	if err != nil {
		return nil, err
	}

	return &StatusPlace{StorageID: id, Path: relative}, nil
}

func statusMachineFilesystems(ctx context.Context, queries *sqlcgen.Queries, id extid.Payload) (storagepath.Machine, []sqlcgen.ListMachineScopeFilesystemsRow, error) {
	rows, err := queries.ListMachineScopeFilesystems(ctx, id[:])
	if err != nil {
		return storagepath.Machine{}, nil, classify(err)
	}
	windows, err := windowsMachinePaths(ctx, queries, id)
	if err != nil {
		return storagepath.Machine{}, nil, err
	}

	filesystems := make([]storagepath.MachineFilesystem, len(rows))
	for index, row := range rows {
		group, err := decodeBootVolumeGroup(row.BootVolumeGroup)
		if err != nil {
			return storagepath.Machine{}, nil, err
		}
		filesystems[index] = storage.MachineFilesystemFromLocator(row.CurrentLocator, windows, group)
	}

	return storagepath.NewMachine(filesystems), rows, nil
}

const statusCandidateLimit = 6

func readStatusExamples(ctx context.Context, tx *sql.Tx, request StatusRequest, result *StatusSnapshot) error {
	filter := *request.Examples
	var pairs []pathPair
	explicitScope := len(filter.StorageIDs) > 0 || filter.Machine != nil
	if nearest := result.Nearest; nearest != nil && !explicitScope {
		local := filter
		local.StorageIDs = []extid.StorageID{nearest.StorageID}
		local.Path = &nearest.Path
		var err error
		pairs, err = selectStatusExamples(ctx, tx, local, request.ExampleTags, nil, statusCandidateLimit)
		if err != nil {
			return err
		}
		result.LocalExampleCount = len(pairs)
		if len(pairs) < statusCandidateLimit && len(pairs) > 0 && len(request.ExampleTags) > 0 {
			shared, err := selectStatusExamples(ctx, tx, filter, request.ExampleTags, nearest, 2)
			if err != nil {
				return err
			}
			pairs = append(pairs, shared[:min(len(shared), 1)]...)
			result.MoreExamples = len(shared) > 1
		}
	}
	if result.LocalExampleCount == 0 {
		var err error
		pairs, err = selectStatusExamples(ctx, tx, filter, request.ExampleTags, nil, statusCandidateLimit)
		if err != nil {
			return err
		}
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

func selectStatusExamples(ctx context.Context, tx *sql.Tx, filter storage.PathFilter, tags map[string][]string, outside *StatusPlace, limit int) ([]pathPair, error) {
	resources, err := selectedStorages(ctx, tx, filter)
	if err != nil {
		return nil, err
	}

	var pairs []pathPair
	for _, described := range []bool{true, false} {
		if !described && len(tags) == 0 {
			break
		}
		for _, resource := range resources {
			paths, err := statusCandidatePaths(ctx, tx, resource, filter, tags, outside, described, limit-len(pairs))
			if err != nil {
				return nil, err
			}
			for _, path := range paths {
				pairs = append(pairs, pathPair{StoragePK: resource.StoragePK, Path: path})
			}
			if len(pairs) == limit {
				return pairs, nil
			}
		}
	}
	return pairs, nil
}

func statusCandidatePaths(ctx context.Context, tx *sql.Tx, resource selectedStorage, filter storage.PathFilter, tags map[string][]string, outside *StatusPlace, described bool, limit int) ([]string, error) {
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
