// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

// holdingSource opens the files of a dataset. Once armed, the first close of
// one of them tells held that it is waiting and waits for release.
type holdingSource struct {
	folder  *importFolder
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

// TestBucketLayoutsRefusesWhileTheInventoryBeforeItCloses opens the
// listing of an inventory replaced since it was attached while the
// inventory open before it is slow to close: the summary answers the
// refusal of the inventory, without waiting for that close, and a context
// ended after it changes nothing.
func TestBucketLayoutsRefusesWhileTheInventoryBeforeItCloses(t *testing.T) {
	replaced := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	handle := fixtureHandle(t, replaced)
	setSwathPublishedAt(t, replaced, handle.PublishedAt.Add(time.Hour))
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })

	previous := swathFixture(t, s3Fixture)
	folder, err := openImportFolder(t.Context(), previous)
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
	_, err = source.BucketLayouts(ctx, bucket, testBucketStorageID(), handle, "", 0)
	cancel()
	<-hold.held
	assertRefusedHandle(t, err)
	if errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want the refusal alone", err)
	}
}

// TestBucketLayoutsStopsAtTheRowLimit summarizes a small prefix of a larger
// listing with the row limit at the number of keys under it, which it reads
// in full, and at one less, which stops at the key past the limit with
// LAYOUTS_ROW_LIMIT.
func TestBucketLayoutsStopsAtTheRowLimit(t *testing.T) {
	dataset := swathFixture(t, s3Fixture)
	handle := fixtureHandle(t, dataset)
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })

	const prefix = "a/"
	keys := swathFixtureKeys(t, dataset)
	var under int64
	for _, key := range keys {
		if strings.HasPrefix(key, prefix) {
			under++
		}
	}
	if under < 2 || under >= int64(len(keys)) {
		t.Fatalf("%d of %d keys are under %s, want a small part", under, len(keys), prefix)
	}

	source.summaryRows = under
	if _, err := source.BucketLayouts(t.Context(), bucket, testBucketStorageID(), handle, prefix, 0); err != nil {
		t.Fatalf("summary at the limit = %v", err)
	}
	source.summaryRows = under - 1
	_, err := source.BucketLayouts(t.Context(), bucket, testBucketStorageID(), handle, prefix, 0)
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeLayoutsRowLimit ||
		refusal.Details()["entries_read"] != under || refusal.Details()["limit_rows"] != under-1 {
		t.Fatalf("summary past the limit = %v, want LAYOUTS_ROW_LIMIT with entries_read %d and limit_rows %d", err, under, under-1)
	}
}

// TestBucketFiles counts the keys under a prefix from where they lie.
func TestBucketFiles(t *testing.T) {
	dataset := swathFixture(t, s3Fixture)
	handle := fixtureHandle(t, dataset)
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })

	const prefix = "bulk/"
	var under int64
	for _, key := range swathFixtureKeys(t, dataset) {
		if strings.HasPrefix(key, prefix) {
			under++
		}
	}
	files, err := source.BucketFiles(t.Context(), bucket, testBucketStorageID(), handle, prefix)
	if err != nil || files == nil || *files != under {
		t.Fatalf("BucketFiles = %v, %v, want %d", files, err, under)
	}
}
