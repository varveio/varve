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
// usage report of path in a Bucket from its stored figures
// (storage.StoredFigures): the inventory in use and the manifest of its
// handle, whether the figures are complete, the profiles of the path and
// the paths above it counted from that inventory at that manifest, the
// registered paths a usage report reads (those at or under path, or every
// one with everyRegistration), and, when complete, the own figures of
// every registered path at or under path that has them. A Filesystem has
// none of them but the inventory's.
func (store *Store) StoredFigures(ctx context.Context, id extid.StorageID, path string, everyRegistration bool) (storage.StoredFigures, error) {
	tx, queries, storagePK, err := store.readStorage(ctx, id)
	if err != nil {
		return storage.StoredFigures{}, err
	}
	defer func() { _ = tx.Rollback() }()
	stamp, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return storage.StoredFigures{}, classify(err)
	}
	var figures storage.StoredFigures
	if stamp.ObjectCount.Valid {
		figures.InventoryFiles = &stamp.ObjectCount.Int64
	}
	if figures.InventoryID, err = optionalInventoryID(stamp.InventoryID); err != nil {
		return storage.StoredFigures{}, err
	}
	if stamp.HandleManifestSha256.Valid {
		figures.ManifestSHA256 = stamp.HandleManifestSha256.String
	}
	prefix := path
	if everyRegistration {
		prefix = ""
	}
	if figures.Registrations, err = usageRegistrations(ctx, queries, storagePK, prefix); err != nil {
		return storage.StoredFigures{}, err
	}
	if id.Type != extid.Bucket || figures.InventoryID == nil || !stamp.HandleManifestSha256.Valid {
		return figures, nil
	}
	manifest := stamp.HandleManifestSha256.String
	figures.Complete = figuresComplete(stamp)

	var above []string
	ancestors := storage.AncestorsFor(extid.Bucket, path)
	for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
		above = append(above, ancestor)
	}
	var rows []sqlcgen.ListPathProfilesAtRow
	for start := 0; start < len(above); start += pathReadBatchSize {
		batch, err := queries.ListPathProfilesAt(ctx, sqlcgen.ListPathProfilesAtParams{
			StoragePk:      storagePK,
			InventoryID:    stamp.InventoryID,
			ManifestSha256: manifest,
			Paths:          above[start:min(start+pathReadBatchSize, len(above))],
		})
		if err != nil {
			return storage.StoredFigures{}, classify(err)
		}
		rows = append(rows, batch...)
	}
	figures.Profiles = map[string]usage.Profile{}
	for _, row := range rows {
		if row.ProfileVersion != usage.ProfileVersion || row.Producer != usage.ProfileProducer {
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
		// figures has none: a report of a scope that holds it is not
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

// ownFigures are the stored own figures of rows, the registered paths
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

// storedOwn is own figures, without their classes, from the columns that
// store them.
func storedOwn(objects, bytes, unsized, newestFiles sql.NullInt64, newest sql.NullString) (usage.OwnFigures, error) {
	own := usage.OwnFigures{Measure: usage.Measure{Objects: objects.Int64, Bytes: bytes.Int64, Unsized: unsized.Int64}, NewestFiles: newestFiles.Int64}
	var err error
	own.Newest, err = parseNullTime(newest)
	return own, err
}

// storedClass is one class of own figures from the row that stores it.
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

	stamp, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return storage.LevelFigures{}, classify(err)
	}
	if id.Type != extid.Bucket || !figuresComplete(stamp) {
		return level, nil
	}
	manifest := stamp.HandleManifestSha256.String
	inventory, err := optionalInventoryID(stamp.InventoryID)
	if err != nil {
		return storage.LevelFigures{}, err
	}
	rows, err := queries.ListPathProfilesAt(ctx, sqlcgen.ListPathProfilesAtParams{
		StoragePk:      storagePK,
		InventoryID:    stamp.InventoryID,
		ManifestSha256: manifest,
		Paths:          []string{path},
	})
	if err != nil {
		return storage.LevelFigures{}, classify(err)
	}
	for _, row := range rows {
		if row.Path != path || row.ProfileVersion != usage.ProfileVersion || row.Producer != usage.ProfileProducer {
			continue
		}
		profile, err := decodeProfile(row.Profile)
		if err != nil {
			return storage.LevelFigures{}, err
		}
		level.Profile = &profile
		level.Version = storage.InventoryVersion{InventoryID: *inventory, ManifestSHA256: manifest}
	}
	return level, nil
}

// StoredLayouts reads, in one read snapshot, the stored layouts of path in
// a Bucket and what tells them current (storage.StoredLayouts): the
// inventory in use, the manifest of its handle, whether the storage's
// figures are complete, and the summary beside the path's profile counted
// from that inventory at that manifest.
func (store *Store) StoredLayouts(ctx context.Context, id extid.StorageID, path string) (storage.StoredLayouts, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.StoredLayouts{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.StoredLayouts{}, err
	}
	stamp, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return storage.StoredLayouts{}, classify(err)
	}
	var layouts storage.StoredLayouts
	if layouts.InventoryID, err = optionalInventoryID(stamp.InventoryID); err != nil {
		return storage.StoredLayouts{}, err
	}
	if id.Type != extid.Bucket || layouts.InventoryID == nil || !stamp.HandleManifestSha256.Valid {
		return layouts, nil
	}
	manifest := stamp.HandleManifestSha256.String
	layouts.ManifestSHA256 = manifest
	layouts.Complete = figuresComplete(stamp)
	summary, err := queries.GetPathLayouts(ctx, sqlcgen.GetPathLayoutsParams{
		StoragePk:      storagePK,
		Path:           path,
		InventoryID:    stamp.InventoryID,
		ManifestSha256: manifest,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return layouts, nil
	}
	if err != nil {
		return storage.StoredLayouts{}, classify(err)
	}
	if layouts.Summary, err = decodeStoredJSON("layouts summary", summary); err != nil {
		return storage.StoredLayouts{}, err
	}
	return layouts, nil
}

// LayoutRules reads every rule set stored for a storage's paths, by path.
func (store *Store) LayoutRules(ctx context.Context, id extid.StorageID) (map[string]storage.LayoutRules, error) {
	queries := sqlcgen.New(store.db)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return nil, err
	}
	rows, err := queries.ListLayoutRules(ctx, storagePK)
	if err != nil {
		return nil, classify(err)
	}
	rules := make(map[string]storage.LayoutRules, len(rows))
	for _, row := range rows {
		text, err := decodeStoredJSON("rule set", row.Rules)
		if err != nil {
			return nil, err
		}
		rules[row.Path] = storage.LayoutRules{Format: int(row.RulesFormat), Rules: text}
	}
	return rules, nil
}
