// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/usage"
)

// orderedListing reads a Bucket's listing in ranges of consecutive keys,
// each in key order, for a build of stored totals (usage.AnalyzeInventory):
// SeekParquet plans the whole dataset and splits the plan into shards at
// row group boundaries, balanced by the bytes they read, and each shard is
// scanned serially. It reads the columns a Bucket's entry takes from the
// rows of its schema, as swath's inventory view does: the length, the
// modification time and the storage class, where the schema has them.
//
// span, where not empty, confines the read to its keys (keySpan). workers,
// where not 0, is the most ranges it is read in at once.
type orderedListing struct {
	dataset *reader.Dataset
	shape   bucketShape
	span    seekparquet.Span
	workers int
}

// bucketShape is how the rows of a Bucket listing's schema hold an object:
// the columns read, the slots of the time and class, -1 where the schema
// has none, and which columns are never null.
type bucketShape struct {
	columns                        []string
	modified, class                int
	sizeRequired, modifiedRequired bool
}

// newOrderedListing reads dataset in order, in at most workers ranges at once
// where workers is not 0. It refuses a schema that is not a Bucket's listing of
// current objects.
func newOrderedListing(dataset *reader.Dataset, workers int) (orderedListing, error) {
	metadata := dataset.Metadata()
	spec, ok := reader.Schema(metadata.SchemaID)
	if !ok || spec.ID == reader.LocalV1 || !spec.UniqueKeys {
		return orderedListing{}, fmt.Errorf("a build of stored totals reads a Bucket's listing of objects, and this one is %s", metadata.SchemaID)
	}
	size, ok := spec.Column("size")
	if !ok {
		return orderedListing{}, fmt.Errorf("the listing of %s records no lengths", metadata.SchemaID)
	}
	shape := bucketShape{columns: []string{"size"}, modified: -1, class: -1, sizeRequired: size.Required}
	if modified, ok := spec.Column("last_modified"); ok {
		shape.modified, shape.modifiedRequired = len(shape.columns), modified.Required
		shape.columns = append(shape.columns, "last_modified")
	}
	if _, ok := spec.Column("storage_class"); ok {
		shape.class = len(shape.columns)
		shape.columns = append(shape.columns, "storage_class")
	}
	return orderedListing{dataset: dataset, shape: shape, workers: workers}, nil
}

// Ranges plans every row of the listing and splits the plan into at most n
// shards, and at most the listing's workers; a listing of fewer row groups
// has fewer.
func (listing orderedListing) Ranges(ctx context.Context, n int) ([]usage.OrderedRange, error) {
	if listing.workers > 0 {
		n = min(n, listing.workers)
	}
	plan, err := listing.dataset.SeekParquet().Plan(ctx, []seekparquet.Selection{{Span: listing.span}}, listing.shape.columns, nil)
	if err != nil {
		return nil, err
	}
	shards, err := plan.Split(ctx, n, nil)
	if err != nil {
		return nil, err
	}
	ranges := make([]usage.OrderedRange, len(shards))
	for index, shard := range shards {
		ranges[index] = orderedRange{plan: shard, shape: listing.shape}
	}
	return ranges, nil
}

// keySpan is the keys at or under a registered path of a Bucket: those
// that begin with a path ending in "/", and any other path's exact key.
// The root's is every key.
func keySpan(path string) seekparquet.Span {
	if storagepath.IsKeyPrefix(path) {
		return seekparquet.PrefixSpan([]byte(path))
	}
	// No key holds a NUL, so the key after path is past every key but it.
	return seekparquet.Span{Start: []byte(path), End: []byte(path + "\x00")}
}

// orderedRange is one shard of the listing's plan.
type orderedRange struct {
	plan  *seekparquet.Plan
	shape bucketShape
}

// Scan hands fn the shard's rows in key order. The read takes every row of
// the shard once, so it bypasses the byte cache of a remote listing rather
// than evicting the pages browsing revisits.
func (read orderedRange) Scan(ctx context.Context, fn func(usage.Batch) error) error {
	ctx = objfile.WithCacheMode(ctx, objfile.CacheBypass)
	batch := &objectBatch{shape: read.shape}
	return read.plan.Scan(ctx, nil, func(b *seekparquet.Batch) error {
		if err := batch.load(b); err != nil {
			return err
		}
		storage.CountEntries(ctx, batch.Len(), batch.bytes)
		return fn(batch)
	})
}

// objectBatch is one SeekParquet batch of a Bucket's rows as a usage.Batch:
// its keys and column values, borrowed until the callback returns.
type objectBatch struct {
	shape    bucketShape
	batch    *seekparquet.Batch
	size     seekparquet.ColumnView
	modified seekparquet.ColumnView
	class    seekparquet.ColumnView

	// bytes is the sum of its known lengths.
	bytes int64
}

// errRow refuses a row of the listing that swath's inventory view refuses:
// a key with a NUL, a column a part lacks or holds with another type, a
// null in a required column, or a negative length.
var errRow = errors.New("the listing holds a row that is not a Bucket's object")

// load takes b, after checking every row as the inventory view does.
func (batch *objectBatch) load(b *seekparquet.Batch) error {
	shape := batch.shape
	batch.batch, batch.size = b, b.Column(0)
	if shape.modified >= 0 {
		batch.modified = b.Column(shape.modified)
	}
	if shape.class >= 0 {
		batch.class = b.Column(shape.class)
	}
	column := func(view seekparquet.ColumnView, kind seekparquet.Kind, name string) error {
		if view.Kind() != kind {
			return fmt.Errorf("%w: its column %s is %s, not %s", errRow, name, view.Kind(), kind)
		}
		return nil
	}
	if err := column(batch.size, seekparquet.KindInt64, "size"); err != nil {
		return err
	}
	if shape.modified >= 0 {
		if err := column(batch.modified, seekparquet.KindInt64, "last_modified"); err != nil {
			return err
		}
	}
	if shape.class >= 0 {
		if err := column(batch.class, seekparquet.KindByteArray, "storage_class"); err != nil {
			return err
		}
	}
	batch.bytes = 0
	for i := range b.Len() {
		switch {
		case bytes.IndexByte(b.Key(i), 0) >= 0:
			return fmt.Errorf("%w: a key holds a NUL", errRow)
		case batch.size.IsNull(i) && shape.sizeRequired:
			return fmt.Errorf("%w: a null length", errRow)
		case !batch.size.IsNull(i) && batch.size.Int64(i) < 0:
			return fmt.Errorf("%w: a negative length", errRow)
		case shape.modified >= 0 && shape.modifiedRequired && batch.modified.IsNull(i):
			return fmt.Errorf("%w: a null modification time", errRow)
		}
		if !batch.size.IsNull(i) {
			batch.bytes += batch.size.Int64(i)
		}
	}
	return nil
}

func (batch *objectBatch) Len() int { return batch.batch.Len() }

func (batch *objectBatch) Key(i int) []byte { return batch.batch.Key(i) }

// Size is the object's length, -1 when the listing records none, as
// usage.Batch says.
func (batch *objectBatch) Size(i int) int64 {
	if batch.size.IsNull(i) {
		return -1
	}
	return batch.size.Int64(i)
}

// The microseconds of the first and last instants of the years RFC 3339
// can carry, 1 to 9999, which usage counts a time in.
var (
	firstDatable = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro()
	lastDatable  = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro() - 1
)

func (batch *objectBatch) LastModified(i int) (int64, bool) {
	if batch.shape.modified < 0 || batch.modified.IsNull(i) {
		return 0, false
	}
	micros := batch.modified.Int64(i)
	return micros, micros >= firstDatable && micros <= lastDatable
}

func (batch *objectBatch) StorageClass(i int) ([]byte, bool) {
	if batch.shape.class < 0 || batch.class.IsNull(i) {
		return nil, false
	}
	return batch.class.Bytes(i), true
}

func (batch *objectBatch) Kind(int) ([]byte, bool) { return nil, false }

func (batch *objectBatch) Identity(int) usage.Identity { return usage.Identity{} }
