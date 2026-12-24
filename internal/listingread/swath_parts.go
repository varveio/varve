// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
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
// objects, several at once (checkPart), after the manifest's key against
// the dataset's schema, as reader.Dataset.CheckSchema does. Unlike
// CheckSchema it does not verify the parts in dataset
// (seekparquet.Dataset.Verify, CHECK-3), which would keep the key page
// index of every row group of every part under one Limits.IndexMemory:
// each part's keys are checked in a dataset of its own, closed when its
// check ends, read with limits, but for limits.IndexMemory, which is
// divided among partChecks of them, so that the checks under way keep at
// most that together.
// Opening each part through objects pins it. Once a part fails, no other
// is started, and the parts under way end; the error is the first in
// manifest order, as Verify reports one.
func checkRemoteParts(ctx context.Context, dataset *reader.Dataset, objects *swathremote.ObjectSource, limits seekparquet.Limits) error {
	metadata := dataset.Metadata()
	// reader.Open refused a schema id it has no spec of.
	spec, _ := reader.Schema(metadata.SchemaID)
	if key := metadata.Manifest.Key; key.Column != spec.Key.Name || key.Unique != spec.UniqueKeys {
		return &reader.SemanticError{Kind: reader.KindSchema, Column: key.Column, Err: fmt.Errorf("the manifest's key; %s's is %s, unique %t", spec.ID, spec.Key.Name, spec.UniqueKeys)}
	}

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
			if errs[i] = check.part(ctx, i); errs[i] != nil {
				failed.Store(true)
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return ctx.Err()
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

// part checks part i of the listing. In the listing's dataset, it checks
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
	if err := checkPartColumns(ctx, check.shared, i, part.File.Path, check.spec); err != nil {
		return err
	}

	raw, err := seekparquet.MarshalManifest(seekparquet.Manifest{Key: check.manifest.Key, Version: check.manifest.Version, SchemaID: check.manifest.SchemaID, Parts: []seekparquet.PartEntry{part}})
	if err != nil {
		return err
	}
	dataset, err := seekparquet.OpenDataset(ctx, onePart{ObjectSource: check.objects, manifest: raw}, seekparquet.OpenOptions{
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

// onePart is a listing's objects, whose manifest names one part of it.
type onePart struct {
	*swathremote.ObjectSource
	manifest []byte
}

// ReadManifest is the one part's manifest.
func (source onePart) ReadManifest(context.Context, int64) ([]byte, string, error) {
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
