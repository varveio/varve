// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// largePatterns is a Bucket's inventory of three objects under big/, read
// with no limit (storage.PatternsRequest.ReadLarge) as a read that stops
// early where stopped is set, or that holds until its context ends, having
// read seven entries, where hold is set. reads counts its reads.
type largePatterns struct {
	memoryInventory
	stopped, hold bool
	reads         *atomic.Int32
}

func newLargePatterns(stopped, hold bool) largePatterns {
	return largePatterns{
		memoryInventory: memoryInventory{objects: map[string]int64{"big/run-1.bin": 1, "big/run-2.bin": 1, "big/run-3.bin": 1}},
		stopped:         stopped, hold: hold, reads: new(atomic.Int32),
	}
}

func (source largePatterns) LargeBucketPatterns(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string) (pathshape.Summary, bool, error) {
	source.reads.Add(1)
	if source.hold {
		<-ctx.Done()
		return pathshape.Summary{}, false, &pathshape.Stopped{Entries: 7, Err: ctx.Err()}
	}
	summary, err := pathshape.Compute(ctx, func(visit func(string, int64) error) error {
		for _, key := range []string{"run-1.bin", "run-2.bin"} {
			if err := visit(key, 1); err != nil {
				return err
			}
		}
		return nil
	})
	return summary, source.stopped, err
}

func largeSummaryBackend(t *testing.T, source largePatterns) Backend {
	t.Helper()
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region})
	return summaryBackendWithInventory(t, record, bucket, source)
}

// TestSummaryOfALargeFolder lowers the limit of a summary read on request
// below the three objects under big/: by default the answer is
// PATH_PATTERNS_READ_LIMIT with the count and the reason, and nothing is
// read; with read_large, a read that stopped early answers its objects
// with read_stopped and truncated coverage, which a read-only server does
// not keep, and one that completed has neither and may be kept; a read that
// its time limit ends is PATH_PATTERNS_TIME_LIMIT with what it read.
func TestSummaryOfALargeFolder(t *testing.T) {
	limit := storage.ScanFileLimit
	storage.ScanFileLimit = 2
	t.Cleanup(func() { storage.ScanFileLimit = limit })
	params := func(readLarge bool) *apiv1.GetPathPatternsParams {
		path := "big/"
		if !readLarge {
			return &apiv1.GetPathPatternsParams{Path: &path}
		}
		return &apiv1.GetPathPatternsParams{Path: &path, ReadLarge: new(true)}
	}

	t.Run("by default", func(t *testing.T) {
		source := newLargePatterns(false, false)
		_, err := localClient(t, largeSummaryBackend(t, source)).GetPathPatternsWithResponse(t.Context(), "archive", params(false))
		failure := wantFailure(t, err, apierr.CodePathPatternsReadLimit, http.StatusUnprocessableEntity)
		wantFailureDetails(t, failure, map[string]any{"path": "big/", "entries_read": 0, "limit_entries": 2, "file_count": 3, "reason": "not_registered"})
		if source.reads.Load() != 0 {
			t.Error("a refused summary read its folder")
		}
	})

	for _, stopped := range []bool{true, false} {
		t.Run(map[bool]string{true: "stopped", false: "completed"}[stopped], func(t *testing.T) {
			ops := &operations{backend: largeSummaryBackend(t, newLargePatterns(stopped, false))}
			hold := &answerHold{}
			ctx := context.WithValue(t.Context(), answerHoldKey{}, hold)
			response, err := ops.GetPathPatterns(ctx, apiv1.GetPathPatternsRequestObject{Storage: "archive", Params: *params(true)})
			report, ok := response.(apiv1.GetPathPatterns200JSONResponse)
			if err != nil || !ok {
				t.Fatalf("read_large = %v %v", response, err)
			}
			if stopped != (report.ReadStopped != nil) || stopped != (report.Coverage == apiv1.CoverageTruncated) || report.UnreadEntriesOnly != nil ||
				stopped && (report.ReadStopped.LimitSeconds != 30 || report.ReadStopped.FileCount == nil || *report.ReadStopped.FileCount != 3) ||
				report.Subtree.FileCount == nil || *report.Subtree.FileCount != 2 {
				t.Fatalf("read_large answer = %+v", report)
			}
			if hold.unkept.Load() != stopped {
				t.Errorf("a read-only server keeps the answer: %v, want %v", !hold.unkept.Load(), !stopped)
			}
		})
	}

	t.Run("time limit", func(t *testing.T) {
		previous := patternsLimit
		patternsLimit = time.Second
		t.Cleanup(func() { patternsLimit = previous })
		_, err := localClient(t, largeSummaryBackend(t, newLargePatterns(false, true))).GetPathPatternsWithResponse(t.Context(), "archive", params(true))
		failure := wantFailure(t, err, apierr.CodePathPatternsTimeLimit, http.StatusUnprocessableEntity)
		wantFailureDetails(t, failure, map[string]any{"path": "big/", "entries_read": 7, "limit_seconds": 1})
	})

	t.Run("live", func(t *testing.T) {
		live := params(true)
		live.Source = new(apiv1.SourceLive)
		_, err := localClient(t, largeSummaryBackend(t, newLargePatterns(false, false))).GetPathPatternsWithResponse(t.Context(), "archive", live)
		failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
		if failure.Details()["field"] != "read_large" {
			t.Fatalf("details = %v", failure.Details())
		}
	})
}

// storedAt is inventoryInUse whose path stored holds a complete stored
// summary of the inventory in use.
type storedAt struct {
	inventoryInUse
	stored  string
	summary []byte
}

func (record storedAt) StoredPatterns(ctx context.Context, id extid.StorageID, path string) (storage.StoredPatterns, error) {
	if path != record.stored {
		return record.inventoryInUse.StoredPatterns(ctx, id, path)
	}
	return storage.StoredPatterns{InventoryID: record.handle.InventoryID, ManifestSHA256: record.handle.ManifestSHA256, Complete: true, Summary: record.summary}, nil
}

// heldLarge is largePatterns whose reads with no limit wait for release,
// noting in started that each began.
type heldLarge struct {
	largePatterns
	started chan struct{}
	release chan struct{}
}

func (source heldLarge) LargeBucketPatterns(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, handle storage.InventoryHandleRecord, path string) (pathshape.Summary, bool, error) {
	source.started <- struct{}{}
	<-source.release
	return source.largePatterns.LargeBucketPatterns(ctx, bucket, id, handle, path)
}

// TestReadOnlySummaryTakesATurnOnlyToRead asks a read-only server through
// its handler, with its two turns among the reads of inventories held by
// two reads of large folders (read_large): a stored answer and a refusal
// by the record's own count take no turn and answer at once, while a
// summary that counts objects from the key index waits for one and is
// UNAVAILABLE past scanWait, not PATH_PATTERNS_TIME_LIMIT, though
// patternsLimit is shorter than its wait, and so does a read_large,
// and a path without its final slash, which is decided from the inventory
// before the folder's size.
// Once the reads end, their turns are free again.
func TestReadOnlySummaryTakesATurnOnlyToRead(t *testing.T) {
	limit, wait, previous := storage.ScanFileLimit, scanWait, patternsLimit
	storage.ScanFileLimit, scanWait, patternsLimit = 2, 300*time.Millisecond, time.Minute
	t.Cleanup(func() { storage.ScanFileLimit, scanWait, patternsLimit = limit, wait, previous })

	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region})
	inventory, manifest := extid.Payload{1, 2, 3}, strings.Repeat("a", 64)
	finished, files := time.Date(2026, 11, 24, 3, 9, 41, 0, time.UTC), int64(3)
	if _, _, err := record.store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
		ID: inventory, StorageID: bucket, Location: t.TempDir(), ImportedAt: finished,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingFinishedAt: finished, ManifestSHA256: manifest, FileCount: &files},
	}); err != nil {
		t.Fatal(err)
	}
	kept, err := pathshape.Compute(t.Context(), func(visit func(string, int64) error) error { return visit("a", 1) })
	if err != nil {
		t.Fatal(err)
	}
	stored, err := storage.EncodeStoredPatterns(kept)
	if err != nil {
		t.Fatal(err)
	}
	handle := storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: finished, ManifestSHA256: manifest, ListingFinishedAt: &finished}
	repository := storedAt{inventoryInUse{Store: record.store, id: bucket, handle: handle}, "kept/", stored}
	source := heldLarge{newLargePatterns(false, false), make(chan struct{}, 2), make(chan struct{})}
	source.objects["kept/a"] = 1
	backend := Backend{Service: teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: source}, nil, nil), Store: record.backend.Store, ReadOnly: true}
	client := localClient(t, backend)
	ask := func(path string, readLarge bool) error {
		params := &apiv1.GetPathPatternsParams{Path: &path}
		if readLarge {
			params.ReadLarge = new(true)
		}
		_, err := client.GetPathPatternsWithResponse(t.Context(), "archive", params)
		return err
	}

	held := make(chan error, 2)
	for range 2 {
		go func() { held <- ask("big/", true) }()
		<-source.started
	}
	// The reads begun keep their minute; a wait for a turn spends none of
	// the time of a read, however short.
	patternsLimit = 100 * time.Millisecond
	start := time.Now()
	if err := ask("kept/", false); err != nil {
		t.Errorf("a stored answer = %v", err)
	}
	wantFailureDetails(t, wantFailure(t, ask("", false), apierr.CodePathPatternsReadLimit, http.StatusUnprocessableEntity),
		map[string]any{"path": "", "entries_read": 0, "limit_entries": 2, "file_count": 3, "reason": "not_analyzed"})
	if took := time.Since(start); took >= scanWait {
		t.Errorf("the answers that take no turn took %v", took)
	}
	wantFailure(t, ask("big/", false), apierr.CodeUnavailable, http.StatusServiceUnavailable)
	wantFailure(t, ask("big/", true), apierr.CodeUnavailable, http.StatusServiceUnavailable)
	// big, without its final slash, is decided from the inventory before
	// the folder's size is: that read takes a turn too.
	wantFailure(t, ask("big", false), apierr.CodeUnavailable, http.StatusServiceUnavailable)

	patternsLimit = time.Minute
	close(source.release)
	for range 2 {
		if err := <-held; err != nil {
			t.Errorf("a held read = %v", err)
		}
	}
	wantFailure(t, ask("big/", false), apierr.CodePathPatternsReadLimit, http.StatusUnprocessableEntity)
	source.started = make(chan struct{}, 2)
	if err := ask("big/", true); err != nil {
		t.Errorf("a read once the turns are free = %v", err)
	}
	if source.reads.Load() != 3 {
		t.Errorf("read %d times, want 3", source.reads.Load())
	}
}
