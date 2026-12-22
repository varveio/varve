// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// StoredFigures reads, in one read snapshot, what the record holds for a
// usage report of path in a Bucket from its stored totals
// (storage.StoredFigures): the inventory in use and the manifest of its
// handle, whether the figures are complete, the profiles of the path and
// the paths above it counted from that inventory at that manifest, the
// registered paths a usage report reads (those at or under path, or every
// one with everyRegistration), and, when complete, the own totals of
// every registered path at or under path that has them. A Filesystem has
// none of them but the inventory's.
func (store *Store) StoredFigures(ctx context.Context, id extid.StorageID, path string, everyRegistration bool) (storage.StoredFigures, error) {
	tx, queries, storagePK, err := store.readStorage(ctx, id)
	if err != nil {
		return storage.StoredFigures{}, err
	}
	defer func() { _ = tx.Rollback() }()
	stampRow, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return storage.StoredFigures{}, classify(err)
	}
	stamp, err := figuresStamp(stampRow)
	if err != nil {
		return storage.StoredFigures{}, err
	}
	figures := storage.StoredFigures{InventoryID: stamp.InventoryID, ManifestSHA256: stamp.HandleManifestSHA256}
	if stampRow.ObjectCount.Valid {
		figures.InventoryFiles = &stampRow.ObjectCount.Int64
	}
	prefix := path
	if everyRegistration {
		prefix = ""
	}
	if figures.Registrations, err = usageRegistrations(ctx, queries, storagePK, prefix); err != nil {
		return storage.StoredFigures{}, err
	}
	// Profiles are served from the version the handle names, complete
	// or not: a profile's count of files is a hint (StoredFigures.files).
	version, served := stamp.HandleVersion()
	if id.Type != extid.Bucket || !served {
		return figures, nil
	}
	figures.Complete = stamp.Complete()

	var above []string
	ancestors := storage.AncestorsFor(extid.Bucket, path)
	for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
		above = append(above, ancestor)
	}
	var rows []sqlcgen.ListPathProfilesAtRow
	for start := 0; start < len(above); start += pathReadBatchSize {
		batch, err := queries.ListPathProfilesAt(ctx, sqlcgen.ListPathProfilesAtParams{
			StoragePk:      storagePK,
			InventoryID:    version.InventoryID[:],
			ManifestSha256: nullString(version.ManifestSHA256),
			Paths:          above[start:min(start+pathReadBatchSize, len(above))],
		})
		if err != nil {
			return storage.StoredFigures{}, classify(err)
		}
		rows = append(rows, batch...)
	}
	figures.Profiles = map[string]usage.Profile{}
	for _, row := range rows {
		if !usage.CurrentProfileFormat(row.ProfileVersion, row.Producer) {
			continue
		}
		profile, err := decodeProfile(row.Profile)
		if err != nil {
			return storage.StoredFigures{}, err
		}
		figures.Profiles[row.Path] = profile
	}

	lower, upper := prefixRange(path)
	owns, err := queries.ListOwnFiguresUnder(ctx, sqlcgen.ListOwnFiguresUnderParams{StoragePk: storagePK, LowerPath: lower, UpperPath: upper})
	if err != nil {
		return storage.StoredFigures{}, classify(err)
	}
	for _, own := range owns {
		figures.Registered = figures.Registered || own.Path == path
	}
	if figures.Complete {
		// A registered path whose registration could not count its own
		// totals has none: a report of a scope that holds it is not
		// answered from them (usage.FromStored).
		figures.Own, err = ownFigures(ctx, queries, storagePK, path, owns)
		if err != nil {
			return storage.StoredFigures{}, err
		}
	}
	return figures, nil
}

// readStorage begins a read snapshot of the record and reads in it the
// key of storage id. The caller rolls the transaction back; it is rolled
// back already where an error is returned.
func (store *Store) readStorage(ctx context.Context, id extid.StorageID) (*sql.Tx, *sqlcgen.Queries, int64, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, 0, classify(err)
	}
	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		_ = tx.Rollback()
		return nil, nil, 0, err
	}
	return tx, queries, storagePK, nil
}

// decodeProfile is the profile of a stored profile column.
func decodeProfile(stored []byte) (usage.Profile, error) {
	text, err := decodeStoredJSON("profile", stored)
	if err != nil {
		return usage.Profile{}, err
	}
	var profile usage.Profile
	if err := json.Unmarshal(text, &profile); err != nil {
		return usage.Profile{}, errors.Join(errors.New("sqlite: decoding a stored profile"), err)
	}
	return profile, nil
}

// ownFigures are the stored own totals of rows, the registered paths
// whose bytes begin with prefix, with their class rows, by path; a path
// with none stored is left out.
func ownFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, prefix string, rows []sqlcgen.ListOwnFiguresUnderRow) (map[string]usage.OwnFigures, error) {
	owns := make(map[string]usage.OwnFigures, len(rows))
	for _, row := range rows {
		if !row.OwnCoverage.Valid {
			continue
		}
		own, err := storedOwn(row.OwnFileCount, row.OwnSizeBytes, row.OwnUnsizedFiles, row.OwnNewestFiles, row.OwnLastModifiedAt)
		if err != nil {
			return nil, err
		}
		owns[row.Path] = own
	}

	lower, upper := prefixRange(prefix)
	classes, err := queries.ListOwnClassesUnder(ctx, sqlcgen.ListOwnClassesUnderParams{StoragePk: storagePK, LowerPath: lower, UpperPath: upper})
	if err != nil {
		return nil, classify(err)
	}
	for _, class := range classes {
		own, ok := owns[class.Path]
		if !ok {
			continue
		}
		own.Classes = append(own.Classes, storedClass(class.StorageClass, class.ObjectCount, class.SizeBytes, class.UnsizedObjects, class.BillableBytes, class.ObjectsAtMinimum, class.MinimumBytes))
		owns[class.Path] = own
	}
	return owns, nil
}

// storedOwn is own totals, without their classes, from the columns that
// store them.
func storedOwn(objects, bytes, unsized, newestFiles sql.NullInt64, newest sql.NullString) (usage.OwnFigures, error) {
	own := usage.OwnFigures{Measure: usage.Measure{Objects: objects.Int64, Bytes: bytes.Int64, Unsized: unsized.Int64}, NewestFiles: newestFiles.Int64}
	var err error
	own.Newest, err = parseNullTime(newest)
	return own, err
}

// storedClass is one class of own totals from the row that stores it.
func storedClass(label string, objects, bytes, unsized, billable, atMinimum, minimum int64) usage.OwnClass {
	return usage.OwnClass{
		ClassGroup: usage.ClassGroup{
			Group:     usage.Group{Label: label, Measure: usage.Measure{Objects: objects, Bytes: bytes, Unsized: unsized}},
			Billable:  billable,
			AtMinimum: atMinimum,
		},
		Minimum: minimum,
	}
}

// LevelFigures reads, in one read snapshot, what the record holds to size
// the child prefixes of one page of a level of a Bucket
// (storage.LevelFigures): the registrations of children, the paths asked
// for that are registered, and the level's own stored profile when the
// storage's figures are counted for its inventory in use at its manifest
// and for the paths registered now, with the version they were counted
// for.
func (store *Store) LevelFigures(ctx context.Context, id extid.StorageID, path string, children []string) (storage.LevelFigures, error) {
	tx, queries, storagePK, err := store.readStorage(ctx, id)
	if err != nil {
		return storage.LevelFigures{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var level storage.LevelFigures
	for start := 0; start < len(children); start += pathReadBatchSize {
		encoded, err := json.Marshal(children[start:min(start+pathReadBatchSize, len(children))])
		if err != nil {
			return storage.LevelFigures{}, err
		}
		batch, err := readPathBatch(ctx, store.children.WithTx(tx), id, storagePK, string(encoded))
		if err != nil {
			return storage.LevelFigures{}, err
		}
		level.Registrations = append(level.Registrations, batch...)
	}

	stamp, err := readFiguresStamp(ctx, queries, storagePK)
	if err != nil {
		return storage.LevelFigures{}, err
	}
	// Unlike StoredFigures, which serves profiles from the version the
	// handle names whether or not the figures are complete, a level's
	// profile is served only while they are (storage.LevelFigures).
	if id.Type != extid.Bucket || !stamp.Complete() {
		return level, nil
	}
	version, _ := stamp.HandleVersion()
	rows, err := queries.ListPathProfilesAt(ctx, sqlcgen.ListPathProfilesAtParams{
		StoragePk:      storagePK,
		InventoryID:    version.InventoryID[:],
		ManifestSha256: nullString(version.ManifestSHA256),
		Paths:          []string{path},
	})
	if err != nil {
		return storage.LevelFigures{}, classify(err)
	}
	for _, row := range rows {
		if row.Path != path || !usage.CurrentProfileFormat(row.ProfileVersion, row.Producer) {
			continue
		}
		profile, err := decodeProfile(row.Profile)
		if err != nil {
			return storage.LevelFigures{}, err
		}
		level.Profile = &profile
		level.Version = version
	}
	return level, nil
}

// StoredPatterns reads, in one read snapshot, the stored patterns of path in
// a Bucket and what tells them current (storage.StoredPatterns): the
// inventory in use, the manifest of its handle, whether the storage's
// figures are complete, and the summary beside the path's profile counted
// from that inventory at that manifest.
func (store *Store) StoredPatterns(ctx context.Context, id extid.StorageID, path string) (storage.StoredPatterns, error) {
	tx, queries, storagePK, err := store.readStorage(ctx, id)
	if err != nil {
		return storage.StoredPatterns{}, err
	}
	defer func() { _ = tx.Rollback() }()
	stamp, err := readFiguresStamp(ctx, queries, storagePK)
	if err != nil {
		return storage.StoredPatterns{}, err
	}
	layouts := storage.StoredPatterns{InventoryID: stamp.InventoryID}
	version, served := stamp.HandleVersion()
	if id.Type != extid.Bucket || !served {
		return layouts, nil
	}
	layouts.ManifestSHA256 = version.ManifestSHA256
	layouts.Complete = stamp.Complete()
	// The summary carries its own format, which its reader checks
	// (storage.DecodeStoredPatterns), not the profile's beside it.
	summary, err := queries.GetPathPatterns(ctx, sqlcgen.GetPathPatternsParams{
		StoragePk:      storagePK,
		Path:           path,
		InventoryID:    version.InventoryID[:],
		ManifestSha256: nullString(version.ManifestSHA256),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return layouts, nil
	}
	if err != nil {
		return storage.StoredPatterns{}, classify(err)
	}
	if layouts.Summary, err = decodeStoredJSON("patterns summary", summary); err != nil {
		return storage.StoredPatterns{}, err
	}
	return layouts, nil
}

// PatternRules reads every rule set stored for a storage's paths, by path.
func (store *Store) PatternRules(ctx context.Context, id extid.StorageID) (map[string]storage.PatternRules, error) {
	queries := sqlcgen.New(store.db)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return nil, err
	}
	rows, err := queries.ListPatternRules(ctx, storagePK)
	if err != nil {
		return nil, classify(err)
	}
	rules := make(map[string]storage.PatternRules, len(rows))
	for _, row := range rows {
		text, err := decodeStoredJSON("rule set", row.Rules)
		if err != nil {
			return nil, err
		}
		rules[row.Path] = storage.PatternRules{Format: int(row.RulesFormat), Rules: text}
	}
	return rules, nil
}
