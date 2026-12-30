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
// totals of storage id counts from (storage.FiguresSource). A storage
// with no inventory in use has a handle with no inventory ID. Of a
// Filesystem, which has no stored totals, it reads only that it exists.
func (store *Store) FiguresSource(ctx context.Context, id extid.StorageID) (storage.FiguresSource, error) {
	tx, queries, storagePK, err := store.readStorage(ctx, id)
	if err != nil {
		return storage.FiguresSource{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if id.Type != extid.Bucket {
		return storage.FiguresSource{}, nil
	}
	stampRow, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return storage.FiguresSource{}, classify(err)
	}
	stamp, err := figuresStamp(stampRow)
	if err != nil {
		return storage.FiguresSource{}, err
	}
	paths, err := queries.ListStoragePaths(ctx, storagePK)
	if err != nil {
		return storage.FiguresSource{}, classify(err)
	}
	rows, err := queries.ListAutomaticPaths(ctx, storagePK)
	if err != nil {
		return storage.FiguresSource{}, classify(err)
	}
	automatic := make(map[string]storage.RegistrationMethod, len(rows))
	for _, row := range rows {
		automatic[row.Path] = storage.RegistrationMethod(row.RegistrationMethod)
	}
	source := storage.FiguresSource{
		Paths:      paths,
		Automatic:  automatic,
		Generation: stamp.Generation,
		Coverage:   stamp.Coverage,
		Complete:   stamp.Complete(),
	}
	if source.Complete {
		lower, upper := prefixRange("")
		rows, err := queries.ListOwnFiguresUnder(ctx, sqlcgen.ListOwnFiguresUnderParams{StoragePk: storagePK, LowerPath: lower, UpperPath: upper})
		if err != nil {
			return storage.FiguresSource{}, classify(err)
		}
		source.Uncounted = map[string]bool{}
		for _, row := range rows {
			if !row.OwnFileCount.Valid {
				source.Uncounted[row.Path] = true
			}
		}
	}
	if stampRow.FileCount.Valid {
		source.Objects = &stampRow.FileCount.Int64
	}
	if stampRow.ScopePrefix.Valid {
		source.ScopePrefix = &stampRow.ScopePrefix.String
	}

	row, err := queries.GetInventorySelection(ctx, storagePK)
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

// PublishFigures writes a build's figures in one transaction, as
// storage.FiguresRepository says: when the storage's inventory in use is still
// the publication's, at its manifest on the inventory's row and on its
// handle, and its registration generation is still the publication's, it
// unregisters the automatic registrations the publication removes and
// registers the folders it adds, replaces every path's own totals, class
// rows and profile, stamps the handle with the manifest, for the figures
// and for the profiles, and the generation those registrations leave,
// gives the inventory the root's totals when it has no sum of lengths and
// no other count of objects, and writes the observations of the
// publication's read as a refresh's publication settles them, and returns
// how many automatic registrations the storage has then. Otherwise, or when a path it removes is no
// longer an automatic registration, it writes nothing and returns a
// storage.FiguresChangedError. It refuses, writing nothing, figures of a
// storage that is not a Bucket, or that are not of every registered path
// of it, the root included.
func (store *Store) PublishFigures(ctx context.Context, publication storage.FiguresPublication) (int, error) {
	if publication.StorageID.Type != extid.Bucket {
		return 0, errors.New("sqlite: stored totals are a Bucket's")
	}
	// Encoding and compressing happen before the write transaction
	// opens, which then only checks, binds and inserts.
	encoded, err := encodeFigures(publication)
	if err != nil {
		return 0, err
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, publication.StorageID)
	if err != nil {
		return 0, err
	}
	stamp, err := readFiguresStamp(ctx, queries, storagePK)
	if err != nil {
		return 0, err
	}
	counted := storage.InventoryVersion{InventoryID: publication.InventoryID, ManifestSHA256: publication.ManifestSHA256}
	if err := stamp.CheckPublication(counted, publication.Generation); err != nil {
		return 0, err
	}
	generation, err := applyAutomatic(ctx, queries, storagePK, publication)
	if err != nil {
		return 0, err
	}
	paths, err := queries.ListStoragePaths(ctx, storagePK)
	if err != nil {
		return 0, classify(err)
	}
	for _, path := range paths {
		if _, ok := publication.Figures.Paths[path]; !ok || len(paths) != len(publication.Figures.Paths) {
			return 0, fmt.Errorf("sqlite: stored totals of %d paths, and the storage has %d", len(publication.Figures.Paths), len(paths))
		}
	}
	automatic, err := queries.ListAutomaticPaths(ctx, storagePK)
	if err != nil {
		return 0, classify(err)
	}

	if err := clearStorageFigures(ctx, queries, storagePK); err != nil {
		return 0, err
	}
	err = queries.SetSelectionProfiles(ctx, sqlcgen.SetSelectionProfilesParams{ProfilesManifestSha256: storedDigest(publication.ManifestSHA256), StoragePk: storagePK})
	if err != nil {
		return 0, classify(err)
	}
	for _, path := range slices.Sorted(maps.Keys(publication.Figures.Paths)) {
		if err := writePathFigures(ctx, queries, storagePK, path, publication, encoded); err != nil {
			return 0, err
		}
	}
	if err := writePatternRules(ctx, queries, storagePK, publication, encoded.rules); err != nil {
		return 0, err
	}
	stamped, err := queries.SetSelectionFigures(ctx, sqlcgen.SetSelectionFiguresParams{
		FiguresManifestSha256:         storedDigest(publication.ManifestSHA256),
		FiguresRegistrationGeneration: sql.NullInt64{Int64: generation, Valid: true},
		StoragePk:                     storagePK,
	})
	if err != nil {
		return 0, classify(err)
	}
	if stamped != 1 {
		return 0, fmt.Errorf("sqlite: stamping stored totals changed %d handles", stamped)
	}

	root := publication.Figures.Paths[""].Profile.Total
	err = queries.FillInventoryTotals(ctx, sqlcgen.FillInventoryTotalsParams{
		FileCount:      sql.NullInt64{Int64: root.Files, Valid: true},
		SizeBytes:      nullInt64(storage.SummaryMeasure{Files: root.Files, SizeBytes: root.Bytes, UnsizedFiles: root.UnsizedFiles}.KnownSize()),
		UnsizedFiles:   root.UnsizedFiles,
		StoragePk:      storagePK,
		InventoryID:    publication.InventoryID[:],
		ManifestSha256: storedDigest(publication.ManifestSHA256),
	})
	if err != nil {
		return 0, classify(err)
	}
	if _, err := writePathRead(ctx, queries, publication.StorageID, publication.Read, true); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, classify(err)
	}
	store.reclaimSpace(ctx)
	return len(automatic), nil
}

// applyAutomatic unregisters the automatic registrations a publication
// removes, moves those it keeps by another rule to that rule's method,
// and registers the folders it adds, each by its method, and returns the
// registration
// generation they leave. A path to remove that is no longer an automatic
// registration, which a write of metadata made a manual one since the
// read, is a storage.FiguresChangedError: the figures were counted
// without it. Every other change since the read moved the generation,
// which the caller checked first.
func applyAutomatic(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, publication storage.FiguresPublication) (int64, error) {
	// A registration moved to another rule is moved only while it has the
	// method the build planned against. One made manual since the read
	// stays manual, with the same objects, so the figures stand; one
	// another build moved to its own rule, which moves no generation, or
	// removed, refuses the publication: the build planned for a row that
	// is no longer there.
	changed := &storage.FiguresChangedError{Change: storage.FiguresRegistrationsChanged, Current: &publication.InventoryID}
	for _, path := range slices.Sorted(maps.Keys(publication.Remethod)) {
		moved, err := queries.SetAutomaticMethod(ctx, sqlcgen.SetAutomaticMethodParams{RegistrationMethod: string(publication.Remethod[path]), StoragePk: storagePK, Path: path, Planned: string(publication.Planned[path])})
		if err != nil {
			return 0, classify(err)
		}
		if moved == 1 {
			continue
		}
		method, err := queries.GetRegistrationMethod(ctx, sqlcgen.GetRegistrationMethodParams{StoragePk: storagePK, Path: path})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, classify(err)
		}
		if err != nil || storage.RegistrationMethod(method).Automatic() {
			return 0, changed
		}
	}
	if len(publication.Unregister) == 0 && len(publication.Register) == 0 {
		return publication.Generation, nil
	}
	for _, path := range publication.Unregister {
		removed, err := queries.DeleteAutomaticPath(ctx, sqlcgen.DeleteAutomaticPathParams{StoragePk: storagePK, Path: path, Planned: string(publication.Planned[path])})
		if err != nil {
			return 0, classify(err)
		}
		if removed != 1 {
			return 0, changed
		}
	}
	registeredAt := storedTime(publication.RegisteredAt)
	for _, path := range slices.Sorted(maps.Keys(publication.Register)) {
		added, err := queries.InsertAutomaticPath(ctx, sqlcgen.InsertAutomaticPathParams{StoragePk: storagePK, Path: path, RegisteredAt: registeredAt, RegistrationMethod: string(publication.Register[path])})
		if err != nil {
			return 0, classify(err)
		}
		if added != 1 {
			return 0, fmt.Errorf("sqlite: registering %q changed %d rows", path, added)
		}
	}

	stamp, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return 0, classify(err)
	}
	return stamp.RegistrationGeneration, nil
}

// encodedFigures is the stored form of a publication's JSON, by path
// (encodeStoredJSON): each path's profile and patterns, nil for a path
// with none, and its rules.
type encodedFigures struct {
	profiles map[string][]byte
	layouts  map[string][]byte
	rules    map[string][]byte
}

// encodeFigures encodes a publication's profiles, patterns and rules. It
// refuses patterns or rules that are not each one JSON object.
func encodeFigures(publication storage.FiguresPublication) (encodedFigures, error) {
	encoded := encodedFigures{
		profiles: make(map[string][]byte, len(publication.Figures.Paths)),
		layouts:  make(map[string][]byte, len(publication.Patterns)),
		rules:    make(map[string][]byte, len(publication.Rules)),
	}
	for path, figures := range publication.Figures.Paths {
		var err error
		if encoded.profiles[path], encoded.layouts[path], err = encodeProfile(figures.Profile, publication.Patterns[path]); err != nil {
			return encodedFigures{}, err
		}
	}
	for path, rules := range publication.Rules {
		var err error
		if encoded.rules[path], err = encodeStoredJSON("rule set", rules); err != nil {
			return encodedFigures{}, err
		}
	}
	return encoded, nil
}

// encodeProfile is the stored form of a path's profile and of its
// patterns, nil for none (encodeStoredJSON).
func encodeProfile(profile usage.Profile, layouts []byte) (encodedProfile, encodedPatterns []byte, err error) {
	if encodedProfile, err = json.Marshal(profile); err != nil {
		return nil, nil, err
	}
	if encodedProfile, err = encodeStoredJSON("profile", encodedProfile); err != nil {
		return nil, nil, err
	}
	if layouts != nil {
		if encodedPatterns, err = encodeStoredJSON("patterns summary", layouts); err != nil {
			return nil, nil, err
		}
	}
	return encodedProfile, encodedPatterns, nil
}

// writePathFigures writes one path's own totals, its class rows and its
// profile with its patterns, encoded.
func writePathFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, publication storage.FiguresPublication, encoded encodedFigures) error {
	if err := writeOwnFigures(ctx, queries, storagePK, path, publication.Figures.Paths[path].Own); err != nil {
		return err
	}
	return insertEncodedProfile(ctx, queries, storagePK, path, encoded.profiles[path], encoded.layouts[path])
}

// insertEncodedProfile stores a path's profile and its patterns, nil for
// none, both encoded, counted from the inventory at the manifest the
// caller's transaction leaves the storage's profiles at
// (inventory_selections.profiles_manifest_sha256).
func insertEncodedProfile(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, profile, layouts []byte) error {
	written, err := queries.InsertPathProfile(ctx, sqlcgen.InsertPathProfileParams{
		StoragePk:      storagePK,
		Path:           path,
		ProfileVersion: usage.ProfileVersion,
		Producer:       usage.ProfileProducer,
		Profile:        profile,
		Patterns:       layouts,
	})
	if err != nil {
		return classify(err)
	}
	if written != 1 {
		return fmt.Errorf("sqlite: storing a profile of %q wrote %d rows", path, written)
	}
	return nil
}

// writeOwnFigures stores a registered path's own totals and inserts its class
// rows; the caller has deleted any it had.
func writeOwnFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, own usage.OwnFigures) error {
	params := sqlcgen.SetPathOwnFiguresParams{
		OwnFileCount:    sql.NullInt64{Int64: own.Objects, Valid: true},
		OwnSizeBytes:    sql.NullInt64{Int64: own.Bytes, Valid: true},
		OwnUnsizedFiles: sql.NullInt64{Int64: own.Unsized, Valid: true},
		OwnNewestFiles:  sql.NullInt64{Int64: own.NewestFiles, Valid: true},
		StoragePk:       storagePK,
		Path:            path,
	}
	if params.OwnLastModifiedAt = storedNullTime(own.Newest); !params.OwnLastModifiedAt.Valid {
		params.OwnNewestFiles.Int64 = 0
	}
	written, err := queries.SetPathOwnFigures(ctx, params)
	if err != nil {
		return classify(err)
	}
	if written != 1 {
		return fmt.Errorf("sqlite: storing own totals changed %d rows", written)
	}

	for _, class := range own.Classes {
		err := queries.InsertPathStorageClassTotal(ctx, sqlcgen.InsertPathStorageClassTotalParams{
			StoragePk:         storagePK,
			Path:              path,
			StorageClass:      class.Label,
			FileCount:         class.Objects,
			SizeBytes:         class.Bytes,
			UnsizedFiles:      class.Unsized,
			BillableBytes:     class.Billable,
			FilesAtMinimum:    class.AtMinimum,
			ClassMinimumBytes: class.Minimum,
		})
		if err != nil {
			return classify(err)
		}
	}
	return nil
}

// writePatternRules replaces every rule set of a storage's paths with the
// publication's, encoded, each of a path it publishes figures of.
func writePatternRules(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, publication storage.FiguresPublication, rules map[string][]byte) error {
	if err := queries.DeleteStoragePatternRules(ctx, storagePK); err != nil {
		return classify(err)
	}
	for _, path := range slices.Sorted(maps.Keys(rules)) {
		if _, ok := publication.Figures.Paths[path]; !ok {
			return fmt.Errorf("sqlite: rules of %q, which has no figures", path)
		}
		if err := insertEncodedRules(ctx, queries, storagePK, path, publication.RulesFormat, rules[path]); err != nil {
			return err
		}
	}
	return nil
}

// insertEncodedRules stores a path's rules, encoded, in format.
func insertEncodedRules(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, format int, rules []byte) error {
	written, err := queries.InsertPatternRules(ctx, sqlcgen.InsertPatternRulesParams{
		StoragePk:   storagePK,
		Path:        path,
		RulesFormat: int64(format),
		Rules:       rules,
	})
	if err != nil {
		return classify(err)
	}
	if written != 1 {
		return fmt.Errorf("sqlite: storing rules of %q wrote %d rows", path, written)
	}
	return nil
}

// clearStorageFigures clears every stored total of a storage: its paths'
// own totals, class rows and profiles, the manifest its handle names for
// the profiles, and its handle's stamp. Putting another inventory in use,
// or none, does it in the same transaction.
func clearStorageFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) error {
	if err := queries.ClearStorageOwnFigures(ctx, storagePK); err != nil {
		return classify(err)
	}
	if err := queries.DeleteStorageClassTotals(ctx, storagePK); err != nil {
		return classify(err)
	}
	if err := deleteProfiles(ctx, queries, storagePK); err != nil {
		return err
	}
	return classify(queries.ClearSelectionFigures(ctx, storagePK))
}

// deleteProfiles deletes every stored profile of a storage, and the
// manifest its handle names for them.
func deleteProfiles(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) error {
	if err := queries.DeleteStorageProfiles(ctx, storagePK); err != nil {
		return classify(err)
	}
	return classify(queries.SetSelectionProfiles(ctx, sqlcgen.SetSelectionProfilesParams{StoragePk: storagePK}))
}

// clearReplacedRange clears what a new version of the inventory in use
// may have changed, in the transaction that publishes it
// (storage.VersionClearsReplacedRange): the own totals, class rows and
// profiles of the registered paths at, under and above the path whose
// keys it replaced, and the profiles left are carried to the new
// manifest, as their keys are unchanged. The handle's stamp goes, the
// figures being no longer all there.
func clearReplacedRange(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, update storage.InventoryVersionUpdate) error {
	replaced := update.ReplacedPath()
	err := queries.ClearOwnFiguresAround(ctx, sqlcgen.ClearOwnFiguresAroundParams{StoragePk: storagePK, ReplacedPath: replaced})
	if err != nil {
		return classify(err)
	}
	err = queries.DeleteStorageClassTotalsAround(ctx, sqlcgen.DeleteStorageClassTotalsAroundParams{StoragePk: storagePK, ReplacedPath: replaced})
	if err != nil {
		return classify(err)
	}
	err = queries.DeleteProfilesAround(ctx, sqlcgen.DeleteProfilesAroundParams{StoragePk: storagePK, ReplacedPath: replaced})
	if err != nil {
		return classify(err)
	}
	carried, err := carryProfiles(ctx, queries, storagePK, update)
	if err != nil {
		return err
	}
	if carried != 1 {
		// Profiles not at the version replaced cannot be carried, and none
		// is kept.
		if err := deleteProfiles(ctx, queries, storagePK); err != nil {
			return err
		}
	}
	return classify(queries.ClearSelectionFigures(ctx, storagePK))
}

// carryProfiles carries the stored profiles of the version update replaces
// to update's manifest, in the transaction that publishes it and moves the
// handle's manifest_sha256 to it, and returns how many handle rows it
// changed: one where the profiles were at the version replaced, and none
// otherwise, which carries nothing. The caller deletes those whose keys
// the version changed.
func carryProfiles(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, update storage.InventoryVersionUpdate) (int64, error) {
	carried, err := queries.CarryProfilesToVersion(ctx, sqlcgen.CarryProfilesToVersionParams{
		ManifestSha256:         storedDigest(update.ManifestSHA256),
		StoragePk:              storagePK,
		ExpectedManifestSha256: storedDigest(update.Expected.ManifestSHA256),
	})
	return carried, classify(err)
}
