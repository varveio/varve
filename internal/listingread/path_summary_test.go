// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/pathshape"
	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/usage"
)

// holdingSource opens the files of a dataset. Once armed, the first close of
// one of them tells held that it is waiting and waits for release.
type holdingSource struct {
	folder  *ImportFolder
	armed   atomic.Bool
	once    sync.Once
	held    chan struct{}
	release chan struct{}
}

func (source *holdingSource) Open(ctx context.Context, name string) (seekparquet.SourceFile, error) {
	file, err := source.folder.Open(ctx, name)
	if err != nil {
		return nil, err
	}
	return holdingFile{SourceFile: file, source: source}, nil
}

// TestBucketPatternsRefusesWhileTheInventoryBeforeItCloses opens the
// listing of an inventory replaced since it was attached while the
// inventory open before it is slow to close: the summary answers the
// refusal of the inventory, without waiting for that close, and a context
// ended after it changes nothing.
func TestBucketPatternsRefusesWhileTheInventoryBeforeItCloses(t *testing.T) {
	replaced := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	handle := fixtureHandle(t, replaced)
	swathtest.SetPublishedAt(t, replaced, handle.PublishedAt.Add(time.Hour))
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })

	previous := swathtest.Dataset(t, swathtest.S3Objects)
	folder, err := OpenImportFolder(t.Context(), previous)
	if err != nil {
		t.Fatal(err)
	}
	hold := &holdingSource{folder: folder, held: make(chan struct{}), release: make(chan struct{})}
	dataset, err := reader.Open(t.Context(), hold, seekparquet.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := dataset.CheckSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	source.inventories.open[testBucketStorageID().String()] = &inventoryEntry{openInventory: openInventory{
		location: previous,
		listing:  &swathListing{dataset: dataset, folder: folder},
	}}
	hold.armed.Store(true)
	defer close(hold.release)

	ctx, cancel := context.WithCancel(t.Context())
	_, err = source.BucketPatterns(ctx, bucket, testBucketStorageID(), handle, "", 0)
	cancel()
	<-hold.held
	swathtest.AssertRefusedHandle(t, err)
	if errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want the refusal alone", err)
	}
}

// TestBucketPatternsStopsAtTheRowLimit summarizes a small prefix of a larger
// listing with the row limit at the number of keys under it, which it reads
// in full, and at one less, which stops at the key past the limit with
// PATH_PATTERNS_READ_LIMIT.
func TestBucketPatternsStopsAtTheRowLimit(t *testing.T) {
	dataset := swathtest.Dataset(t, swathtest.S3Objects)
	handle := fixtureHandle(t, dataset)
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })

	const prefix = "a/"
	keys := swathtest.FixtureKeys(t, dataset)
	var under int64
	for _, key := range keys {
		if strings.HasPrefix(key, prefix) {
			under++
		}
	}
	if under < 2 || under >= int64(len(keys)) {
		t.Fatalf("%d of %d keys are under %s, want a small part", under, len(keys), prefix)
	}

	source.limits = &settings{summaryRows: under}
	if _, err := source.BucketPatterns(t.Context(), bucket, testBucketStorageID(), handle, prefix, 0); err != nil {
		t.Fatalf("summary at the limit = %v", err)
	}
	source.limits = &settings{summaryRows: under - 1}
	_, err := source.BucketPatterns(t.Context(), bucket, testBucketStorageID(), handle, prefix, 0)
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodePathPatternsReadLimit ||
		refusal.Details()["entries_read"] != under || refusal.Details()["limit_entries"] != under-1 {
		t.Fatalf("summary past the limit = %v, want PATH_PATTERNS_READ_LIMIT with entries_read %d and limit_entries %d", err, under, under-1)
	}
}

// pastDeadline is a context whose deadline has passed but that is not
// done: a read under it is past its share of the time at once, and is
// never ended by it.
type pastDeadline struct {
	context.Context
}

func (pastDeadline) Deadline() (time.Time, bool) {
	return time.Now().Add(-time.Hour), true
}

// TestLargeBucketPatterns reads a prefix with the row limit below the keys
// under it: BucketPatterns refuses, and LargeBucketPatterns, which has no
// limit on entries, reads every key with no deadline, and with its share
// of the time spent stops its first pass after the first batch, and counts
// the keys read by then in its recount, the first under the prefix.
// BucketFiles counts the keys under the prefix from where they lie.
func TestLargeBucketPatterns(t *testing.T) {
	dataset := swathtest.Dataset(t, swathtest.S3Objects)
	handle := fixtureHandle(t, dataset)
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })

	const prefix = "bulk/"
	var keys []string
	for _, key := range swathtest.FixtureKeys(t, dataset) {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	under := int64(len(keys))
	files, err := source.BucketFiles(t.Context(), bucket, testBucketStorageID(), handle, prefix)
	if err != nil || files == nil || *files != under {
		t.Fatalf("BucketFiles = %v, %v, want %d", files, err, under)
	}

	source.limits = &settings{summaryRows: 1}
	if _, err := source.BucketPatterns(t.Context(), bucket, testBucketStorageID(), handle, prefix, 0); err == nil {
		t.Fatal("BucketPatterns read past its row limit")
	}
	whole, stopped, err := source.LargeBucketPatterns(t.Context(), bucket, testBucketStorageID(), handle, prefix)
	if err != nil || stopped || whole.Total.Count != under {
		t.Fatalf("LargeBucketPatterns = %d files, stopped %v, %v; want all %d", whole.Total.Count, stopped, err, under)
	}

	part, stopped, err := source.LargeBucketPatterns(pastDeadline{t.Context()}, bucket, testBucketStorageID(), handle, prefix)
	if err != nil || !stopped || part.Total.Count <= 0 || part.Total.Count >= under {
		t.Fatalf("LargeBucketPatterns past its share = %d files, stopped %v, %v; want some of %d", part.Total.Count, stopped, err, under)
	}
	first := map[string]bool{}
	for _, key := range keys[:part.Total.Count] {
		first[strings.TrimPrefix(key, prefix)] = true
	}
	for _, file := range part.Largest {
		if !first[file.Key] {
			t.Errorf("largest file %q is not among the first %d keys under %s", file.Key, part.Total.Count, prefix)
		}
	}
}

// keyBatch is a batch of keys of one byte each (usage.Batch).
type keyBatch []string

func (batch keyBatch) Len() int { return len(batch) }

func (batch keyBatch) Key(i int) []byte { return []byte(batch[i]) }

func (batch keyBatch) Size(int) int64 { return 1 }

func (batch keyBatch) LastModified(int) (int64, bool) { return 0, false }

func (batch keyBatch) StorageClass(int) ([]byte, bool) { return nil, false }

func (batch keyBatch) Kind(int) ([]byte, bool) { return nil, false }

func (batch keyBatch) Identity(int) usage.Identity { return usage.Identity{} }

// batches hands over its batches in order on each scan, counting those it
// handed over.
type batches struct {
	list   []keyBatch
	handed int
}

func (scan *batches) ScanBatches(_ context.Context, _ []byte, _ int, fn func(usage.Batch) error) error {
	for _, batch := range scan.list {
		scan.handed++
		if err := fn(batch); err != nil {
			return err
		}
	}
	return nil
}

func runs(from, to int) keyBatch {
	keys := make(keyBatch, 0, to-from)
	for i := from; i < to; i++ {
		keys = append(keys, fmt.Sprintf("run-%05d.bin", i))
	}
	return keys
}

// TestPatternScanStops stops the first pass of a scan once it is past its
// share of the time, before an entry that remains: at a batch's start, or
// within a batch every stopCheckRows entries. The recount reads the same
// entries and asks for no batch past them. A first pass past its share
// after its last entry, before an empty batch, has read every entry and
// did not stop. A scan whose context ends stops at the next batch.
func TestPatternScanStops(t *testing.T) {
	for _, tc := range []struct {
		name    string
		list    []keyBatch
		pastAt  int // the entry read after which the time is past
		read    int64
		stopped bool
		handed  int // batches handed over in both passes
	}{
		{"at a batch", []keyBatch{runs(0, 10), runs(10, 20), runs(20, 30)}, 10, 10, true, 2 + 1},
		{"within a batch", []keyBatch{runs(0, 3*stopCheckRows)}, 1, stopCheckRows, true, 1 + 1},
		{"before an empty batch", []keyBatch{runs(0, 10), {}}, 10, 10, false, 2 + 2},
		{"never", []keyBatch{runs(0, 10), runs(10, 20)}, -1, 20, false, 2 + 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			objects := &batches{list: tc.list}
			var emitted int
			scan := patternScan{objects: objects, limit: math.MaxInt64}
			scan.past = func() bool { return tc.pastAt >= 0 && emitted >= tc.pastAt && scan.pass == 1 }
			reader := scan.reader(t.Context())
			summary, err := pathshape.Compute(t.Context(), func(emit func(string, int64) error) error {
				return reader(func(key string, size int64) error {
					emitted++
					return emit(key, size)
				})
			})
			if err != nil || summary.Total.Count != tc.read || scan.stopped() != tc.stopped || objects.handed != tc.handed {
				t.Fatalf("scan = %d entries, stopped %v, %d batches, %v; want %d, %v, %d", summary.Total.Count, scan.stopped(), objects.handed, err, tc.read, tc.stopped, tc.handed)
			}
		})
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	objects := &batches{list: []keyBatch{runs(0, 10)}}
	scan := patternScan{objects: objects, limit: math.MaxInt64}
	if err := scan.reader(ctx)(func(string, int64) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("a scan whose context ended = %v", err)
	}
}

type holdingFile struct {
	seekparquet.SourceFile
	source *holdingSource
}

func (file holdingFile) Close() error {
	if !file.source.armed.Load() {
		return file.SourceFile.Close()
	}
	file.source.once.Do(func() {
		close(file.source.held)
		<-file.source.release
	})
	return file.SourceFile.Close()
}
