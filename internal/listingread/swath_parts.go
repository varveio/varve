// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"sync/atomic"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathremote"
)

// partChecks bounds the parts checkRemoteParts checks at once: as many as
// a remote source has requests in flight (swathremote).
const partChecks = 64

// importFooterWindow is the end of a part a remote import reads first:
// SeekParquet's own footer window, which holds a listing part's footer
// whole, where the reader's default of 2 MiB would also fetch page
// indexes that partCheck never reads. A larger footer costs one more read
// of exactly the bytes missing.
const importFooterWindow = 64 << 10

// checkRemoteParts checks every part of dataset, a listing read through
// objects, several at once (partCheck), and then the manifest's key against
// the dataset's schema, as reader.Dataset.CheckSchema does. Unlike
// CheckSchema it does not verify the parts in dataset
// (seekparquet.Dataset.Verify, CHECK-3), which would keep the key page
// index of every row group of every part under one Limits.IndexMemory:
// each part's keys are checked in a dataset of its own, closed when its
// check ends, read with limits, but for limits.IndexMemory, which is
// divided among partChecks of them, so that the checks under way keep at
// most that together.
// Opening each part through objects pins it. The error is partFault's of the
// part that the contract's checks meet first (firstPartFault). So a part that
// is not the file named stops those not started. One whose rows are at fault
// does not: a later one may not be there.
func checkRemoteParts(ctx context.Context, dataset *reader.Dataset, objects *swathremote.ObjectSource, limits seekparquet.Limits) error {
	metadata := dataset.Metadata()
	// reader.Open refused a schema id it has no spec of.
	spec, _ := reader.Schema(metadata.SchemaID)

	limits.IndexMemory = max(limits.IndexMemory/partChecks, 1)
	check := partCheck{shared: dataset.SeekParquet(), objects: objects, spec: spec, limits: limits}
	check.manifest = check.shared.Metadata()
	errs := make([]error, len(check.manifest.Parts))
	var (
		wg     sync.WaitGroup
		failed atomic.Bool
	)
	slots := make(chan struct{}, partChecks)
	for i := range check.manifest.Parts {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil || failed.Load() {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := check.part(ctx, i); err != nil {
				errs[i] = partFault(ctx, err, objects, []seekparquet.PartFile{check.manifest.Parts[i].File})
				if _, refused := errors.AsType[*storage.ListingRefusal](errs[i]); refused {
					failed.Store(true)
				}
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := firstPartFault(errs); err != nil {
		return err
	}
	if key := metadata.Manifest.Key; key.Column != spec.Key.Name || key.Unique != spec.UniqueKeys {
		return storage.ErrNotAListing
	}
	return nil
}

// firstPartFault is the error of errs, partFault's in manifest order, that
// refuses the listing, or nil. A part that is not the file named comes before
// any other fault.
func firstPartFault(errs []error) error {
	var fault error
	for _, err := range errs {
		if _, refused := errors.AsType[*storage.ListingRefusal](err); refused {
			return err
		}
		fault = cmp.Or(fault, err)
	}
	return fault
}

// partFault is the refusal of a listing whose read failed with err, met in one
// of files. storage.ErrIndexLimit is for key indexes past the limit,
// storage.ErrNotAListing for a fault in what the files hold, and
// storage.ErrListingUnreachable for a store that does not answer now. Any other failure
// is that of a file missing or not the one named (checkPartFiles), or else of a
// place that cannot be read.
func partFault(ctx context.Context, err error, source seekparquet.Source, files []seekparquet.PartFile) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if refusal, refused := errors.AsType[*storage.ListingRefusal](err); refused {
		return refusal
	}
	if indexLimit(err) || errors.Is(err, storage.ErrIndexLimit) {
		return storage.ErrIndexLimit
	}

	// The reader gives a part of another count of rows the code of one of
	// another size.
	code := seekparquet.RefusalCodeOf(err)
	otherFile := code == seekparquet.CodeMissingPart || code == seekparquet.CodePartMismatch
	if faultInListing(err) && !otherFile {
		return storage.ErrNotAListing
	}
	if storeOutage(err) || errors.Is(err, storage.ErrListingUnreachable) {
		return storage.ErrListingUnreachable
	}
	if refusal := checkPartFiles(ctx, source, files); refusal != nil {
		return refusal
	}
	if otherFile {
		return storage.ErrNotAListing
	}
	return &storage.ListingRefusal{Reason: storage.InventoryLocationUnreadable}
}

// faultInListing reports whether err is a fault in what a listing's files hold,
// or more than a read takes. A failure to read them is neither.
func faultInListing(err error) bool {
	if errors.Is(err, objfile.ErrObjectChanged) {
		return false
	}
	_, unsupported := unsupportedFeature(err)
	return unsupported || invalidInventory(err) || readerLimit(err) ||
		errors.Is(err, storage.ErrNotAListing) || errors.Is(err, errFigureInconsistent) ||
		errors.Is(err, du.ErrOverflow) || errors.Is(err, listing.ErrInvalidRequest)
}

// checkPartFiles checks that each of files is in source, a regular file of the
// size given. It reads none.
func checkPartFiles(ctx context.Context, source seekparquet.Source, files []seekparquet.PartFile) error {
	for _, file := range files {
		if err := checkPartFile(ctx, source, file); err != nil {
			return err
		}
	}
	return nil
}

func checkPartFile(ctx context.Context, source seekparquet.Source, file seekparquet.PartFile) error {
	refuse := func(reason storage.InvalidInventoryReason) error {
		return &storage.ListingRefusal{Reason: reason, Part: file.Path}
	}
	opened, err := source.Open(ctx, file.Path)
	switch {
	case ctx.Err() != nil:
		if err == nil {
			_ = opened.Close()
		}
		return ctx.Err()
	case errors.Is(err, errNotRegular):
		return refuse(storage.InventoryNotRegularFile)
	case errors.Is(err, objfile.ErrObjectChanged):
		return refuse(storage.InventoryPartMismatch)
	case errors.Is(err, fs.ErrNotExist), isNotDirOrNameTooLong(err):
		return refuse(storage.InventoryPartMissing)
	case storeOutage(err):
		return storage.ErrListingUnreachable
	case err != nil:
		return &storage.ListingRefusal{Reason: storage.InventoryLocationUnreadable}
	}

	size := opened.Size()
	if err := opened.Close(); err != nil {
		return &storage.ListingRefusal{Reason: storage.InventoryLocationUnreadable}
	}
	if size != file.Bytes {
		return refuse(storage.InventoryPartMismatch)
	}
	return nil
}

// partCheck is what checkRemoteParts checks each part with: the listing's
// dataset, its manifest and objects, its schema, and the reader's limits of
// each part's own dataset.
type partCheck struct {
	shared   *seekparquet.Dataset
	manifest seekparquet.Metadata
	objects  *swathremote.ObjectSource
	spec     reader.SchemaSpec
	limits   seekparquet.Limits
}

// part checks part i of the listing: its keys first, and so its footer and
// then its key indexes. In the listing's dataset, it checks
// its footer as the first read to touch it would
// (seekparquet.Dataset.Columns, CHECK-1: its size, footer, stamps, key
// column, row groups, row count against the manifest's, and columns
// consistent with those of the parts checked before it, COL-5), and its
// columns against the schema (checkPartColumns); this keeps no key index.
// In a dataset of the part alone, it checks the part's keys against its
// manifest entry's bounds, which route every read of a key to the part
// that holds it: its first row has min_key, and the row at max_key is its
// last. Those two reads decode the key pages, and load the key indexes,
// that lead to them, and are checked as every read is (CHECK-2). A part
// that is a range of its file's rows is verified there instead
// (seekparquet.Dataset.Verify, CHECK-3), which also checks the rows just
// outside the range (PART-8). The order of the other row groups of a whole
// file, and every other key and value, is checked by the read that
// decodes them.
func (check partCheck) part(ctx context.Context, i int) error {
	part := check.manifest.Parts[i]
	if err := check.keys(ctx, part); err != nil {
		return err
	}
	return checkPartColumns(ctx, check.shared, i, part.File.Path, check.spec)
}

func (check partCheck) keys(ctx context.Context, part seekparquet.PartEntry) error {
	raw, err := seekparquet.MarshalManifest(seekparquet.Manifest{Key: check.manifest.Key, Version: check.manifest.Version, SchemaID: check.manifest.SchemaID, Parts: []seekparquet.PartEntry{part}})
	if err != nil {
		return err
	}
	dataset, err := seekparquet.OpenDataset(ctx, objectsOfManifest{ObjectSource: check.objects, manifest: raw}, seekparquet.OpenOptions{
		ManifestPath: seekparquet.ManifestName,
		Limits:       check.limits,
		Read:         seekparquet.ReadPolicy{MetadataPrefetchBytes: importFooterWindow},
	})
	if err != nil {
		return err
	}
	defer func() { _ = dataset.Close() }()

	if part.Sliced() {
		return dataset.Verify(ctx, nil)
	}
	head, err := dataset.Rows(ctx, seekparquet.Query{Limit: 1}, nil)
	if err != nil {
		return err
	}
	tail, err := dataset.Rows(ctx, seekparquet.Query{Selection: seekparquet.Selection{Span: seekparquet.Span{Start: part.MaxKey}}, Limit: 2}, nil)
	if err != nil {
		return err
	}
	if len(head) != 1 || !bytes.Equal(head[0].Key, part.MinKey) || len(tail) != 1 || !bytes.Equal(tail[0].Key, part.MaxKey) {
		return refuseInventory("part %s: its first and last keys are not its manifest entry's bounds", part.File.Path)
	}
	return nil
}

type objectsOfManifest struct {
	*swathremote.ObjectSource
	manifest []byte
}

// ReadManifest is the manifest given.
func (source objectsOfManifest) ReadManifest(context.Context, int64) ([]byte, string, error) {
	return bytes.Clone(source.manifest), "", nil
}

// checkPartColumns checks part i of dataset, at path, and its columns
// against spec: every column of the spec, the key included, is a
// top-level, non-repeated column of the spec's physical and logical type,
// stored REQUIRED where the spec requires a value. Columns the spec does
// not define are ignored.
func checkPartColumns(ctx context.Context, dataset *seekparquet.Dataset, i int, path string, spec reader.SchemaSpec) error {
	columns, err := dataset.Columns(ctx, i, nil)
	if err != nil {
		return err
	}
	byName := make(map[string]*seekparquet.Column, len(columns))
	for j := range columns {
		byName[columns[j].Name] = &columns[j]
	}
	for _, column := range append([]reader.ColumnSpec{spec.Key}, spec.Columns...) {
		if err := columnMatches(byName[column.Name], column); err != nil {
			return &reader.SemanticError{Kind: reader.KindSchema, Column: column.Name, Err: fmt.Errorf("part %s: %w", path, err)}
		}
	}
	return nil
}

// columnMatches checks a part's column, nil when the part has none of that
// name, against its spec.
func columnMatches(column *seekparquet.Column, spec reader.ColumnSpec) error {
	switch {
	case column == nil:
		return errors.New("absent from the part")
	case column.Group || column.Repetition == seekparquet.RepetitionRepeated:
		return errors.New("not a top-level, non-repeated column")
	case spec.Required && column.Repetition != seekparquet.RepetitionRequired:
		return errors.New("optional; the schema requires a value")
	case !storesType(column, spec.Type):
		return fmt.Errorf("a %s column (%s), not the schema's type", column.Type, column.Logical)
	}
	return nil
}

// storesType reports whether column stores values of the schema's type: its
// physical type, and the logical type that gives the values their meaning.
// A signed integer may be unannotated.
func storesType(column *seekparquet.Column, want reader.ColumnType) bool {
	logical := column.Logical
	none := logical.Kind == seekparquet.LogicalNone
	integer := func(width int8, signed bool) bool {
		return logical.Kind == seekparquet.LogicalInt && logical.BitWidth == width && logical.Signed == signed || none && signed
	}
	switch want {
	case reader.TypeString:
		return column.Type == seekparquet.KindByteArray && logical.Kind == seekparquet.LogicalString
	case reader.TypeBinary:
		return column.Type == seekparquet.KindByteArray && none
	case reader.TypeBool:
		return column.Type == seekparquet.KindBoolean && none
	case reader.TypeInt32:
		return column.Type == seekparquet.KindInt32 && integer(32, true)
	case reader.TypeUint32:
		return column.Type == seekparquet.KindInt32 && integer(32, false)
	case reader.TypeInt64:
		return column.Type == seekparquet.KindInt64 && integer(64, true)
	case reader.TypeUint64:
		return column.Type == seekparquet.KindInt64 && integer(64, false)
	case reader.TypeTimestampMicros:
		return column.Type == seekparquet.KindInt64 && logical.Kind == seekparquet.LogicalTimestamp &&
			logical.AdjustedToUTC && logical.Unit == seekparquet.TimeUnitMicros
	}
	return false
}
