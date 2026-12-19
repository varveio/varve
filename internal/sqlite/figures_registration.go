// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// figuresComplete reports whether the stored totals of a storage are
// complete by its stamp: counted for its inventory in use at the manifest
// of its handle, with its profiles at that manifest, and at its
// registration generation (record.md).
func figuresComplete(stamp sqlcgen.GetFiguresStampRow) bool {
	manifest := stamp.HandleManifestSha256
	return stamp.InventoryID != nil && manifest.Valid &&
		stamp.InventoryManifestSha256.Valid && stamp.InventoryManifestSha256.String == manifest.String &&
		stamp.FiguresManifestSha256.Valid && stamp.FiguresManifestSha256.String == manifest.String &&
		stamp.ProfilesManifestSha256.Valid && stamp.ProfilesManifestSha256.String == manifest.String &&
		stamp.FiguresRegistrationGeneration.Valid && stamp.FiguresRegistrationGeneration.Int64 == stamp.RegistrationGeneration
}

// keepFiguresComplete stamps the handle's figures with the registration
// generation the storage is at now, in the transaction that registered or
// unregistered a path and kept every stored total exact.
func keepFiguresComplete(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, manifest string) error {
	stamp, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return classify(err)
	}
	stamped, err := queries.SetHandleFigures(ctx, sqlcgen.SetHandleFiguresParams{
		FiguresManifestSha256:         nullString(manifest),
		FiguresRegistrationGeneration: sql.NullInt64{Int64: stamp.RegistrationGeneration, Valid: true},
		StoragePk:                     storagePK,
	})
	if err != nil {
		return classify(err)
	}
	if stamped != 1 {
		return errors.New("sqlite: stamping stored totals changed no handle")
	}
	return nil
}

// registerFigures keeps the complete figures of a Bucket, stamped as
// before, exact once path has a row, in the transaction that inserted it:
// with prepared, read for path from the inventory and manifest they are
// counted for, and the registered paths under what it read that have own
// totals, each with the own totals prepared gives it, path gets
// prepared's own totals, profile, patterns and rules, and the nearest
// registered path above it that has own totals gives up those own
// objects: it keeps what prepared read of it, where prepared read it
// (storage.RegistrationFigures.Holder), and otherwise what is left
// (usage.SubtractOwn). Otherwise, or where what that path keeps cannot be
// told, path has no figures and the paths above it keep the objects. Where
// prepared and the record disagree on the same objects, or what is taken
// away is more than that path holds, the record is not what the figures
// say: it leaves them for a count to replace, no longer complete.
func registerFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, before sqlcgen.GetFiguresStampRow, prepared *storage.RegistrationFigures) error {
	manifest := before.FiguresManifestSha256.String
	change := usage.OwnUnknown
	if prepared != nil && prepared.Path == path {
		var err error
		if change, err = publishRegistration(ctx, queries, storagePK, before, *prepared); err != nil {
			return err
		}
	}
	if change == usage.OwnInconsistent {
		return nil
	}
	return keepFiguresComplete(ctx, queries, storagePK, manifest)
}

// PublishRegistrationFigures gives figures to their path, registered
// with no own totals, in a transaction of its own, as registering it with
// them does (registerFigures): only while the stored totals of the Bucket
// are complete and the path is still registered with none. Where the
// record and figures disagree on the same objects, it clears the stamp of
// the stored totals, which are then no longer complete
// (storage.RegistrationFiguresPublisher).
func (store *Store) PublishRegistrationFigures(ctx context.Context, id extid.StorageID, figures storage.RegistrationFigures) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return err
	}
	before, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return classify(err)
	}
	if !figuresComplete(before) {
		return nil
	}
	row, err := queries.GetPathOwnFigures(ctx, sqlcgen.GetPathOwnFiguresParams{StoragePk: storagePK, Path: figures.Path})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return classify(err)
	}
	if row.OwnCoverage.Valid {
		return nil
	}

	change, err := publishRegistration(ctx, queries, storagePK, before, figures)
	if err != nil {
		return err
	}
	if change == usage.OwnInconsistent {
		if err := queries.ClearHandleFigures(ctx, storagePK); err != nil {
			return classify(err)
		}
	}
	return classify(tx.Commit())
}

// publishRegistration writes prepared, as registerFigures says, and how
// the objects left above path came out: OwnExact where it wrote,
// OwnUnknown where it wrote nothing and path stays with no figures, and
// OwnInconsistent where it wrote nothing for a record that disagrees.
func publishRegistration(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, before sqlcgen.GetFiguresStampRow, prepared storage.RegistrationFigures) (usage.OwnChange, error) {
	inventory, err := optionalInventoryID(before.InventoryID)
	if err != nil {
		return 0, err
	}
	if inventory == nil || *inventory != prepared.InventoryID || before.FiguresManifestSha256.String != prepared.ManifestSHA256 ||
		before.Coverage.String != string(prepared.Coverage) {
		return usage.OwnUnknown, nil
	}
	path := prepared.Path
	own, ok := prepared.Own[path]
	if !ok {
		return usage.OwnUnknown, nil
	}
	holder, held, err := nearestCounted(ctx, queries, storagePK, path)
	if err != nil {
		return 0, err
	}
	if holder == nil {
		return usage.OwnInconsistent, nil
	}
	if prepared.Holder != nil && *prepared.Holder != *holder {
		return usage.OwnUnknown, nil
	}

	// The registered paths under what was read that have own totals are
	// those the read counted by, and hold what it counted: the holder,
	// where read, what it keeps and what path takes.
	read := path
	if prepared.Holder != nil {
		read = *holder
	}
	under := map[string]usage.OwnFigures{}
	if read == "" || read[len(read)-1] == '/' {
		lower, upper := prefixRange(read)
		rows, err := queries.ListOwnFiguresUnder(ctx, sqlcgen.ListOwnFiguresUnderParams{StoragePk: storagePK, LowerPath: lower, UpperPath: upper})
		if err != nil {
			return 0, classify(err)
		}
		if under, err = ownFigures(ctx, queries, storagePK, read, rows); err != nil {
			return 0, err
		}
	}
	if len(under)+1 != len(prepared.Own) {
		return usage.OwnUnknown, nil
	}
	for below, stored := range under {
		counted, ok := prepared.Own[below]
		if !ok || below == path {
			return usage.OwnUnknown, nil
		}
		if below == *holder {
			counted = usage.AddOwn(counted, own)
		}
		if !usage.SameOwn(stored, counted) {
			return usage.OwnInconsistent, nil
		}
	}

	left, change := prepared.Own[*holder], usage.OwnExact
	if prepared.Holder == nil {
		left, change = usage.SubtractOwn(held, own)
	}
	if change != usage.OwnExact {
		return change, nil
	}

	coverage := storage.InventoryCoverage(before.Coverage.String)
	if err := replaceOwnFigures(ctx, queries, storagePK, *holder, left, coverage); err != nil {
		return 0, err
	}
	if err := writeOwnFigures(ctx, queries, storagePK, path, own, coverage); err != nil {
		return 0, err
	}
	if err := insertProfile(ctx, queries, storagePK, path, prepared.InventoryID, prepared.Profile, prepared.Patterns); err != nil {
		return 0, err
	}
	if err := insertRules(ctx, queries, storagePK, path, prepared.RulesFormat, prepared.Rules); err != nil {
		return 0, err
	}
	return usage.OwnExact, nil
}

// unregisterFigures keeps the complete figures of a Bucket, stamped as
// before, exact once path, which had own (nil for none), is unregistered,
// in that transaction: its own objects join those of the nearest
// registered path above it that has own totals (usage.AddOwn). Where that
// path has none, or a class of the two was counted at another minimum, it
// leaves the figures no longer complete.
func unregisterFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, before sqlcgen.GetFiguresStampRow, own *usage.OwnFigures) error {
	if own != nil {
		folded, err := foldOwn(ctx, queries, storagePK, path, *own, before)
		if err != nil || !folded {
			return err
		}
	}
	return keepFiguresComplete(ctx, queries, storagePK, before.FiguresManifestSha256.String)
}

// foldOwn gives own, the own totals of path, unregistered, to the
// nearest registered path above it that has own totals (usage.AddOwn),
// and reports whether it could: not where no path above has them, or a
// class of the two was counted at another minimum.
func foldOwn(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, own usage.OwnFigures, before sqlcgen.GetFiguresStampRow) (bool, error) {
	holder, held, err := nearestCounted(ctx, queries, storagePK, path)
	if err != nil || holder == nil {
		return false, err
	}
	sum := usage.AddOwn(held, own)
	labels := map[string]bool{}
	for _, class := range sum.Classes {
		if labels[class.Label] {
			return false, nil
		}
		labels[class.Label] = true
	}
	coverage := storage.InventoryCoverage(before.Coverage.String)
	return true, replaceOwnFigures(ctx, queries, storagePK, *holder, sum, coverage)
}

// relinkFigures keeps the complete figures of a Bucket exact through a
// relink, in its transaction: each path it unregisters gives its own
// objects to the nearest registered path above it that has own totals
// (foldOwn), from owns, read before it is; each it registers has none;
// and the figures stay complete where every one could be given.
type relinkFigures struct {
	before   sqlcgen.GetFiguresStampRow
	complete bool
	owns     map[string]usage.OwnFigures
}

// readRelinkFigures reads, before a relink of from to to, what keeping the
// figures complete takes: the stamp, and the own totals of every path at
// or under the two.
func readRelinkFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, from, to string) (*relinkFigures, error) {
	before, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return nil, classify(err)
	}
	figures := &relinkFigures{before: before, complete: figuresComplete(before), owns: map[string]usage.OwnFigures{}}
	if !figures.complete {
		return figures, nil
	}
	for _, prefix := range []string{from, to} {
		lower, upper := prefixRange(prefix)
		rows, err := queries.ListOwnFiguresUnder(ctx, sqlcgen.ListOwnFiguresUnderParams{StoragePk: storagePK, LowerPath: lower, UpperPath: upper})
		if err != nil {
			return nil, classify(err)
		}
		owns, err := ownFigures(ctx, queries, storagePK, prefix, rows)
		if err != nil {
			return nil, err
		}
		maps.Copy(figures.owns, owns)
	}
	return figures, nil
}

// unregistering reads the own totals of path, about to be unregistered,
// as they are now: a path unregistered before it may have given it its
// own.
func (figures *relinkFigures) unregistering(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string) error {
	if !figures.complete {
		return nil
	}
	own, counted, err := readOwnFigures(ctx, queries, storagePK, path)
	if counted {
		figures.owns[path] = own
	}
	return err
}

// unregistered gives the own objects of path, just unregistered, to the
// path above that holds them.
func (figures *relinkFigures) unregistered(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string) error {
	own, counted := figures.owns[path]
	if !figures.complete || !counted {
		return nil
	}
	folded, err := foldOwn(ctx, queries, storagePK, path, own, figures.before)
	figures.complete = folded
	return err
}

// finish stamps the figures complete where every path unregistered gave
// its objects.
func (figures *relinkFigures) finish(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) error {
	if !figures.complete {
		return nil
	}
	return keepFiguresComplete(ctx, queries, storagePK, figures.before.FiguresManifestSha256.String)
}

// nearestCounted is the nearest registered path above path of a Bucket
// that has own totals, with them; nil for none. The paths above are
// looked up nearest first, a batch at a time, so that a path of any depth
// stays within SQLite's limit on variables.
func nearestCounted(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string) (*string, usage.OwnFigures, error) {
	var above []string
	ancestors := storage.AncestorsFor(extid.Bucket, path)
	ancestors.Next() // the path itself
	for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
		above = append(above, ancestor)
	}
	for batch := range slices.Chunk(above, pathReadBatchSize) {
		nearest, err := queries.GetNearestCountedPath(ctx, sqlcgen.GetNearestCountedPathParams{StoragePk: storagePK, Paths: batch})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, usage.OwnFigures{}, classify(err)
		}
		own, counted, err := readOwnFigures(ctx, queries, storagePK, nearest)
		if err != nil || !counted {
			return nil, usage.OwnFigures{}, err
		}
		return &nearest, own, nil
	}
	return nil, usage.OwnFigures{}, nil
}

// readOwnFigures is one registered path's stored own totals with its
// class rows, and whether it has any.
func readOwnFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string) (usage.OwnFigures, bool, error) {
	row, err := queries.GetPathOwnFigures(ctx, sqlcgen.GetPathOwnFiguresParams{StoragePk: storagePK, Path: path})
	if errors.Is(err, sql.ErrNoRows) {
		return usage.OwnFigures{}, false, nil
	}
	if err != nil {
		return usage.OwnFigures{}, false, classify(err)
	}
	if !row.OwnCoverage.Valid {
		return usage.OwnFigures{}, false, nil
	}
	own, err := storedOwn(row.OwnFileCount, row.OwnSizeBytes, row.OwnUnsizedFiles, row.OwnNewestFiles, row.OwnLastModifiedAt)
	if err != nil {
		return usage.OwnFigures{}, false, err
	}
	classes, err := queries.ListPathOwnClasses(ctx, sqlcgen.ListPathOwnClassesParams{StoragePk: storagePK, Path: path})
	if err != nil {
		return usage.OwnFigures{}, false, classify(err)
	}
	for _, class := range classes {
		own.Classes = append(own.Classes, storedClass(class.StorageClass, class.ObjectCount, class.SizeBytes, class.UnsizedObjects, class.BillableBytes, class.ObjectsAtMinimum, class.MinimumBytes))
	}
	return own, true, nil
}

// replaceOwnFigures stores a registered path's own totals and class rows
// in place of those it has.
func replaceOwnFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, own usage.OwnFigures, coverage storage.InventoryCoverage) error {
	if err := queries.DeletePathOwnClasses(ctx, sqlcgen.DeletePathOwnClassesParams{StoragePk: storagePK, Path: path}); err != nil {
		return classify(err)
	}
	return writeOwnFigures(ctx, queries, storagePK, path, own, coverage)
}

// HolderFigures reads, in one snapshot, the nearest registered path above
// path of a Bucket that has own totals, with them and the objects the
// complete figures count at or under it: its own and those of every
// registered path under it, which hold each object there once
// (storage.HolderFiguresReader). It needs no stored profile, which a
// refresh of a folder under the path deletes. found is false where the
// figures of the storage are not complete, or no path above has own
// totals.
func (store *Store) HolderFigures(ctx context.Context, id extid.StorageID, path string) (string, usage.OwnFigures, int64, bool, error) {
	tx, queries, storagePK, err := store.readStorage(ctx, id)
	if err != nil {
		return "", usage.OwnFigures{}, 0, false, err
	}
	defer func() { _ = tx.Rollback() }()
	stamp, err := queries.GetFiguresStamp(ctx, storagePK)
	if err != nil {
		return "", usage.OwnFigures{}, 0, false, classify(err)
	}
	if id.Type != extid.Bucket || !figuresComplete(stamp) {
		return "", usage.OwnFigures{}, 0, false, nil
	}
	holder, own, err := nearestCounted(ctx, queries, storagePK, path)
	if err != nil || holder == nil {
		return "", usage.OwnFigures{}, 0, false, err
	}
	lower, upper := prefixRange(*holder)
	files, err := queries.SumOwnFilesUnder(ctx, sqlcgen.SumOwnFilesUnderParams{StoragePk: storagePK, LowerPath: lower, UpperPath: upper})
	if err != nil {
		return "", usage.OwnFigures{}, 0, false, classify(err)
	}
	return *holder, own, files, true, nil
}

// keepVersionFigures keeps the complete figures of a Bucket, stamped as
// before, exact through update, a new version of its inventory in use
// that replaced the keys of one range, in the transaction that publishes
// it (storage.VersionFigures), and reports whether it could: the figures
// were counted for the version replaced and update counted that range,
// the registered paths of the range with own totals are those counted,
// each with its own totals in the version replaced, and the holder of the
// range, where the range is not a registered path's with own totals,
// keeps an own newest time it can tell (usage.ReplaceOwn); the other
// registered paths of the range, which have none, are those counted
// without. It then gives each path of the range its own totals, class
// rows, profile, patterns and rules in the new version, the holder its own
// with the range's part replaced, deletes the
// profiles of the registered paths above the range, whose subtrees
// changed, carries every other profile to the new version, and stamps the
// figures complete for it. Where it cannot, it writes nothing, and the
// caller clears the figures as before.
func keepVersionFigures(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, before sqlcgen.GetFiguresStampRow, update storage.InventoryVersionUpdate) (bool, error) {
	figures := update.Figures
	if figures == nil || !update.KeepsOthers || !figuresComplete(before) || update.ReplacedHolder {
		return false, nil
	}
	inventory, err := optionalInventoryID(before.InventoryID)
	if err != nil {
		return false, err
	}
	if *inventory != figures.InventoryID || figures.ManifestSHA256 != update.ManifestSHA256 ||
		before.FiguresManifestSha256.String != update.Expected.ManifestSHA256 || before.Coverage.String != string(figures.Coverage) ||
		figures.Prefix != update.ReplacedPath() {
		return false, nil
	}

	prefix := figures.Prefix
	lower, upper := prefixRange(prefix)
	rows, err := queries.ListOwnFiguresUnder(ctx, sqlcgen.ListOwnFiguresUnderParams{StoragePk: storagePK, LowerPath: lower, UpperPath: upper})
	if err != nil {
		return false, classify(err)
	}
	stored, err := ownFigures(ctx, queries, storagePK, prefix, rows)
	if err != nil {
		return false, err
	}
	if len(rows) != len(figures.Own) || len(stored) != len(figures.Old) {
		return false, nil
	}
	for _, row := range rows {
		if _, read := figures.Own[row.Path]; !read {
			return false, nil
		}
	}
	for path, own := range stored {
		old, counted := figures.Old[path]
		if !counted || !usage.SameOwn(own, old) {
			return false, nil
		}
	}

	gains := maps.Clone(figures.Own)
	var holder *string
	var holderOwn usage.OwnFigures
	if _, counted := figures.Old[prefix]; !counted {
		var held usage.OwnFigures
		var change usage.OwnChange
		holder, held, err = nearestCounted(ctx, queries, storagePK, prefix)
		if err != nil || holder == nil {
			return false, err
		}
		holderOwn, change = usage.ReplaceOwn(held, figures.OldRest, figures.Rest)
		if change == usage.OwnUnknown {
			holderOwn, change = usage.ReplaceOwn(held, figures.OldRest, withheldGains(figures, gains))
		}
		if change != usage.OwnExact {
			return false, nil
		}
	}

	// The profiles move to the new version first, and only from the
	// version replaced: where they are not at it, nothing is written.
	carried, err := carryProfiles(ctx, queries, storagePK, update)
	if err != nil || carried != 1 {
		return false, err
	}
	coverage := storage.InventoryCoverage(before.Coverage.String)
	if holder != nil {
		if err := replaceOwnFigures(ctx, queries, storagePK, *holder, holderOwn, coverage); err != nil {
			return false, err
		}
	}
	err = queries.DeleteProfilesAround(ctx, sqlcgen.DeleteProfilesAroundParams{StoragePk: storagePK, ReplacedPath: prefix})
	if err != nil {
		return false, classify(err)
	}
	for _, path := range slices.Sorted(maps.Keys(gains)) {
		if err := replaceOwnFigures(ctx, queries, storagePK, path, gains[path], coverage); err != nil {
			return false, err
		}
		if err := insertProfile(ctx, queries, storagePK, path, figures.InventoryID, figures.Profiles[path], figures.Patterns[path]); err != nil {
			return false, err
		}
		if _, folder := figures.Patterns[path]; !folder {
			continue
		}
		if err := queries.DeletePathPatternRules(ctx, sqlcgen.DeletePathPatternRulesParams{StoragePk: storagePK, Path: path}); err != nil {
			return false, classify(err)
		}
		if err := insertRules(ctx, queries, storagePK, path, figures.RulesFormat, figures.Rules[path]); err != nil {
			return false, err
		}
	}
	return true, keepFiguresComplete(ctx, queries, storagePK, update.ManifestSHA256)
}

// withheldGains is figures.Rest with the own objects of each path of the
// range that has no own totals before the version and no path of the
// range with them above it, whose objects the holder of the range held,
// each of which it deletes from gains: those paths stay without figures,
// and the holder keeps their objects, as before the version. The holder
// then gives up only what it held of the range that a path of the range
// with own totals holds now, and its newest time may be told where it
// could not be had it given up those paths' objects too.
func withheldGains(figures *storage.VersionFigures, gains map[string]usage.OwnFigures) usage.OwnFigures {
	rest := figures.Rest
	for path, own := range figures.Own {
		if _, counted := figures.Old[path]; counted {
			continue
		}
		held := true
		ancestors := storage.AncestorsFor(extid.Bucket, path)
		ancestors.Next() // the path itself
		for ancestor, ok := ancestors.Next(); ok && held; ancestor, ok = ancestors.Next() {
			_, counted := figures.Old[ancestor]
			held = !counted
		}
		if held {
			rest = usage.AddOwn(rest, own)
			delete(gains, path)
		}
	}
	return rest
}

// insertProfile encodes a path's profile with its patterns, nil for none,
// and stores them (insertEncodedProfile).
func insertProfile(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, inventory extid.Payload, profile usage.Profile, layouts []byte) error {
	encodedProfile, encodedPatterns, err := encodeProfile(profile, layouts)
	if err != nil {
		return err
	}
	return insertEncodedProfile(ctx, queries, storagePK, path, inventory, encodedProfile, encodedPatterns)
}

// insertRules encodes a path's rules, nil for none, and stores them
// (insertEncodedRules).
func insertRules(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, path string, format int, rules []byte) error {
	if rules == nil {
		return nil
	}
	encoded, err := encodeStoredJSON("rule set", rules)
	if err != nil {
		return err
	}
	return insertEncodedRules(ctx, queries, storagePK, path, format, encoded)
}
