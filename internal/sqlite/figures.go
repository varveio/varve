// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// FiguresSource reads, in one read snapshot, what a build of the stored
// figures of storage id counts from (storage.FiguresSource). A storage
// with no inventory in use has a handle with no inventory ID. Of a
// Filesystem, which has no stored figures, it reads only that it exists.
func (store *Store) FiguresSource(ctx context.Context, id extid.StorageID) (storage.FiguresSource, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.FiguresSource{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil || id.Type != extid.Bucket {
		return storage.FiguresSource{}, err
	}
	stamp, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return storage.FiguresSource{}, classify(err)
	}
	paths, err := queries.ListStoragePaths(ctx, storagePK)
	if err != nil {
		return storage.FiguresSource{}, classify(err)
	}
	source := storage.FiguresSource{
		Paths:      paths,
		Generation: stamp.RegistrationGeneration,
		Coverage:   storage.InventoryCoverage(stamp.Coverage.String),
	}
	if stamp.ScopePrefix.Valid {
		source.ScopePrefix = &stamp.ScopePrefix.String
	}

	row, err := queries.GetInventoryHandle(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return source, nil
	}
	if err != nil {
		return storage.FiguresSource{}, classify(err)
	}
	if source.Handle, err = inventoryHandleRecord(ctx, queries, row, id, store.listingHome); err != nil {
		return storage.FiguresSource{}, err
	}
	if source.Binding, err = inventoryRefreshTarget(ctx, queries, id); err != nil {
		return storage.FiguresSource{}, classify(err)
	}
	bucketRead, err := queries.GetBucketByID(ctx, id.Payload[:])
	if err != nil {
		return storage.FiguresSource{}, bucketRecordError(err)
	}
	bucket, err := bucketRecord(bucketRow(bucketRead))
	if err != nil {
		return storage.FiguresSource{}, err
	}
	source.Bucket = &bucket
	return source, nil
}

// figuresComplete reports whether the stored figures of a storage are
// complete by its stamp: counted for its inventory in use at the manifest
// of its handle, and at its registration generation (record.md).
func figuresComplete(stamp sqlcgen.GetFiguresStampRow) bool {
	manifest := stamp.HandleManifestSha256
	return stamp.InventoryID != nil && manifest.Valid &&
		stamp.InventoryManifestSha256.Valid && stamp.InventoryManifestSha256.String == manifest.String &&
		stamp.FiguresManifestSha256.Valid && stamp.FiguresManifestSha256.String == manifest.String &&
		stamp.FiguresRegistrationGeneration.Valid && stamp.FiguresRegistrationGeneration.Int64 == stamp.RegistrationGeneration
}

// PublishFigures writes a build's figures in one transaction, as
// storage.FiguresRecord says: when the storage's inventory in use is still
// the publication's, at its manifest on the inventory's row and on its
// handle, and its registration generation is still the publication's, it
// replaces every path's own figures, class rows and profile, stamps the
// handle with the manifest and the generation, gives the inventory the
// root's totals when it has no sum of lengths and no other count of
// objects, and writes the observations of the publication's read as a
// refresh's publication settles them. Otherwise it writes nothing and
// returns a storage.FiguresChangedError. It refuses, writing nothing,
// figures of a storage that is not a Bucket, or that are not of every
// registered path of it, the root included.
func (store *Store) PublishFigures(ctx context.Context, publication storage.FiguresPublication) error {
	if publication.StorageID.Type != extid.Bucket {
		return errors.New("sqlite: stored figures are a Bucket's")
	}
	// Encoding and compressing happen before the write transaction
	// opens, which then only checks, binds and inserts.
	profiles, err := encodeProfiles(publication)
	if err != nil {
		return err
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, publication.StorageID)
	if err != nil {
		return err
	}
	stamp, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return classify(err)
	}
	if err := checkFiguresStamp(stamp, publication); err != nil {
		return err
	}
	paths, err := queries.ListStoragePaths(ctx, storagePK)
	if err != nil {
		return classify(err)
	}
	for _, path := range paths {
		if _, ok := publication.Figures.Paths[path]; !ok || len(paths) != len(publication.Figures.Paths) {
			return fmt.Errorf("sqlite: stored figures of %d paths, and the storage has %d", len(publication.Figures.Paths), len(paths))
		}
	}

	if err := clearStorageFigures(ctx, queries, storagePK); err != nil {
		return err
	}
	for _, path := range slices.Sorted(maps.Keys(publication.Figures.Paths)) {
		if err := writePathFigures(ctx, queries, storagePK, path, publication, profiles[path]); err != nil {
			return err
		}
	}
	stamped, err := queries.SetHandleFigures(ctx, sqlcgen.SetHandleFiguresParams{
		FiguresManifestSha256:         nullString(publication.ManifestSHA256),
		FiguresRegistrationGeneration: sql.NullInt64{Int64: publication.Generation, Valid: true},
		StoragePk:                     storagePK,
	})
	if err != nil {
		return classify(err)
	}
	if stamped != 1 {
		return fmt.Errorf("sqlite: stamping stored figures changed %d handles", stamped)
	}

	root := publication.Figures.Paths[""].Profile.Total
	err = queries.FillInventoryTotals(ctx, sqlcgen.FillInventoryTotalsParams{
		ObjectCount:    sql.NullInt64{Int64: root.Files, Valid: true},
		TotalBytes:     sql.NullInt64{Int64: root.Bytes, Valid: root.UnsizedFiles == 0 || root.UnsizedFiles < root.Files},
		UnsizedFiles:   root.UnsizedFiles,
		StoragePk:      storagePK,
		ID:             publication.InventoryID[:],
		ManifestSha256: nullString(publication.ManifestSHA256),
	})
	if err != nil {
		return classify(err)
	}
	if _, err := writePathRead(ctx, queries, publication.StorageID, publication.Read, true); err != nil {
		return err
	}

	return classify(tx.Commit())
}

// checkFiguresStamp refuses a publication whose inventory, manifest or
// registration generation is not the storage's current one.
func checkFiguresStamp(stamp sqlcgen.GetFiguresStampRow, publication storage.FiguresPublication) error {
	current, err := optionalInventoryID(stamp.InventoryID)
	if err != nil {
		return err
	}
	manifest := publication.ManifestSHA256
	switch {
	case current == nil || *current != publication.InventoryID,
		stamp.InventoryManifestSha256.String != manifest,
		stamp.HandleManifestSha256.String != manifest:
		return &storage.FiguresChangedError{Change: storage.FiguresInventoryChanged, Current: current}
	case stamp.RegistrationGeneration != publication.Generation:
		return &storage.FiguresChangedError{Change: storage.FiguresRegistrationsChanged, Current: current}
	}
	return nil
}

// encodeProfiles is the stored form of a publication's profiles, by path
// (encodeStoredJSON).
func encodeProfiles(publication storage.FiguresPublication) (map[string][]byte, error) {
	profiles := make(map[string][]byte, len(publication.Figures.Paths))
	for path, figures := range publication.Figures.Paths {
		var err error
		if profiles[path], err = encodeProfile(figures.Profile); err != nil {
			return nil, err
		}
	}
	return profiles, nil
}

// encodeProfile is the stored form of a path's profile (encodeStoredJSON).
func encodeProfile(profile usage.Profile) ([]byte, error) {
	encoded, err := json.Marshal(profile)
	if err != nil {
		return nil, err
	}
	return encodeStoredJSON("profile", encoded)
}

// writePathFigures writes one path's own figures, its class rows and its
// profile, encoded.
func writePathFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, publication storage.FiguresPublication, profile []byte) error {
	if err := writeOwnFigures(ctx, queries, storagePK, path, publication.Figures.Paths[path].Own, publication.Coverage); err != nil {
		return err
	}
	return insertEncodedProfile(ctx, queries, storagePK, path, publication.InventoryID, publication.ManifestSHA256, publication.Coverage, profile)
}

// insertEncodedProfile stores a path's profile, encoded, of the inventory
// at manifest.
func insertEncodedProfile(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, inventory extid.Payload, manifest string, coverage storage.InventoryCoverage, profile []byte) error {
	err := queries.InsertPathProfile(ctx, sqlcgen.InsertPathProfileParams{
		StoragePk:      storagePK,
		Path:           path,
		InventoryID:    inventory[:],
		ManifestSha256: manifest,
		Coverage:       string(coverage),
		ProfileVersion: usage.ProfileVersion,
		Producer:       usage.ProfileProducer,
		Profile:        profile,
	})
	return classify(err)
}

// writeOwnFigures stores a registered path's own figures, of coverage, and
// inserts its class rows; the caller has deleted any it had.
func writeOwnFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, own usage.OwnFigures, coverage storage.InventoryCoverage) error {
	params := sqlcgen.SetPathOwnFiguresParams{
		OwnFileCount:    sql.NullInt64{Int64: own.Objects, Valid: true},
		OwnSizeBytes:    sql.NullInt64{Int64: own.Bytes, Valid: true},
		OwnUnsizedFiles: sql.NullInt64{Int64: own.Unsized, Valid: true},
		OwnNewestFiles:  sql.NullInt64{Int64: own.NewestFiles, Valid: true},
		OwnCoverage:     nullString(string(coverage)),
		StoragePk:       storagePK,
		Path:            path,
	}
	if own.Newest != nil {
		params.OwnLastModifiedAt = nullString(formatTime(*own.Newest))
	}
	written, err := queries.SetPathOwnFigures(ctx, params)
	if err != nil {
		return classify(err)
	}
	if written != 1 {
		return fmt.Errorf("sqlite: storing own figures changed %d rows", written)
	}

	for _, class := range own.Classes {
		err := queries.InsertPathOwnClass(ctx, sqlcgen.InsertPathOwnClassParams{
			StoragePk:        storagePK,
			Path:             path,
			StorageClass:     class.Label,
			ObjectCount:      class.Objects,
			SizeBytes:        class.Bytes,
			UnsizedObjects:   class.Unsized,
			BillableBytes:    class.Billable,
			ObjectsAtMinimum: class.AtMinimum,
			MinimumBytes:     class.Minimum,
		})
		if err != nil {
			return classify(err)
		}
	}
	return nil
}

// clearStorageFigures clears every stored figure of a storage: its paths'
// own figures, class rows and profiles, and its handle's stamp. Putting
// another inventory in use, or none, does it in the same transaction.
func clearStorageFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) error {
	if err := queries.ClearStorageOwnFigures(ctx, storagePK); err != nil {
		return classify(err)
	}
	if err := queries.DeleteStorageOwnClasses(ctx, storagePK); err != nil {
		return classify(err)
	}
	if err := queries.DeleteStorageProfiles(ctx, storagePK); err != nil {
		return classify(err)
	}
	return classify(queries.ClearHandleFigures(ctx, storagePK))
}

// clearVersionFigures clears what a new version of the inventory in use
// may have changed, in the transaction that publishes it: with update's
// other figures carried to it, the own figures, class rows and profiles of
// the registered paths at, under and above the path whose keys it
// replaced, and the profiles left name the new manifest, as their keys are
// unchanged; without them, every stored figure of the storage. Either way
// the handle's stamp goes, the figures being no longer all there.
func clearVersionFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, update storage.InventoryVersionUpdate) error {
	if !update.KeepsOthers {
		return clearStorageFigures(ctx, queries, storagePK)
	}

	replaced := update.ReplacedPath()
	err := queries.ClearOwnFiguresAround(ctx, sqlcgen.ClearOwnFiguresAroundParams{StoragePk: storagePK, ReplacedPath: replaced})
	if err != nil {
		return classify(err)
	}
	err = queries.DeleteOwnClassesAround(ctx, sqlcgen.DeleteOwnClassesAroundParams{StoragePk: storagePK, ReplacedPath: replaced})
	if err != nil {
		return classify(err)
	}
	err = queries.DeleteProfilesAround(ctx, sqlcgen.DeleteProfilesAroundParams{StoragePk: storagePK, ReplacedPath: replaced})
	if err != nil {
		return classify(err)
	}
	err = queries.CarryProfilesToVersion(ctx, sqlcgen.CarryProfilesToVersionParams{
		ManifestSha256:         update.ManifestSHA256,
		StoragePk:              storagePK,
		InventoryID:            update.Expected.InventoryID[:],
		ExpectedManifestSha256: update.Expected.ManifestSHA256,
	})
	if err != nil {
		return classify(err)
	}
	return classify(queries.ClearHandleFigures(ctx, storagePK))
}

// clearNearestOwnFigures clears the own figures and class rows of the
// nearest registered path above path, just registered or unregistered, in
// that transaction, when the storage is a Bucket: that path's own objects
// are the ones that changed. Every profile stays, no subtree having
// changed, and the registration generation the insert or delete
// incremented tells the figures of the storage incomplete. A Filesystem
// stores no own figures. The paths above are looked up nearest first, a
// batch at a time, so that a path of any depth stays within SQLite's limit
// on variables.
func clearNearestOwnFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string) error {
	if path == "" {
		return nil
	}
	var above []string
	ancestors := storage.AncestorsFor(extid.Bucket, path)
	ancestors.Next() // the path itself
	for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
		above = append(above, ancestor)
	}

	for batch := range slices.Chunk(above, pathReadBatchSize) {
		nearest, err := queries.GetNearestBucketPath(ctx, sqlcgen.GetNearestBucketPathParams{StoragePk: storagePK, Paths: batch})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return classify(err)
		}
		if err := queries.ClearPathOwnFigures(ctx, sqlcgen.ClearPathOwnFiguresParams{StoragePk: storagePK, Path: nearest}); err != nil {
			return classify(err)
		}
		return classify(queries.DeletePathOwnClasses(ctx, sqlcgen.DeletePathOwnClassesParams{StoragePk: storagePK, Path: nearest}))
	}
	return nil
}
