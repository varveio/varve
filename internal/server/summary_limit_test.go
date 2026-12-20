// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	swathlisting "github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/pathsummary"
	"github.com/varveio/varve/internal/storage"
)

// heldPatterns is a Bucket's inventory of three keys whose summary read
// holds: the pass numbered hold (1 the first, 2 the recount) reads the
// first after keys, closes held and waits until its context ends, then
// returns fail, or the context's error when fail is nil. A hold of 3 holds
// the finished summary at its return.
type heldPatterns struct {
	memoryInventory
	hold  int
	after int
	fail  error
	held  chan struct{}
}

func (source heldPatterns) BucketPatterns(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string, _ int64) (pathsummary.Summary, error) {
	pass := 0
	summary, err := pathsummary.Compute(ctx, func(visit func(string, int64) error) error {
		pass++
		for i, key := range []string{"run-1.bin", "run-2.bin", "run-3.bin"} {
			if pass == source.hold && i == source.after {
				close(source.held)
				<-ctx.Done()
				if source.fail != nil {
					return source.fail
				}
				return ctx.Err()
			}
			if err := visit(key, 1); err != nil {
				return err
			}
		}
		return nil
	})
	if source.hold == 3 {
		close(source.held)
		<-ctx.Done()
	}
	return summary, err
}

// heldFilesystemPatterns reads measured rows and holds the completed result.
type heldFilesystemPatterns struct {
	memoryInventory
	rows []swathlisting.Entry
	held chan struct{}
}

func (source heldFilesystemPatterns) FilesystemPatterns(ctx context.Context, _ storage.FilesystemRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string, _ int64) (pathsummary.Summary, int64, bool, error) {
	var entriesRead int64
	summary, err := pathsummary.ComputeFilesystem(ctx, func(_ bool, visit func(string, int64, int64) error) (pathsummary.ScopeFigures, error) {
		var entries int64
		seen := make(map[[2]uint64]struct{})
		for _, row := range source.rows {
			entries++
			if row.Kind != swathlisting.KindFile {
				continue
			}
			if *row.Links > 1 {
				identity := [2]uint64{*row.Device, *row.Inode}
				if _, ok := seen[identity]; ok {
					continue
				}
				seen[identity] = struct{}{}
			}
			if err := visit(string(row.Key), *row.Size, *row.Size); err != nil {
				return pathsummary.ScopeFigures{}, err
			}
		}
		entriesRead = max(entriesRead, entries)
		return pathsummary.ScopeFigures{}, nil
	})
	if err == nil {
		summary.EntriesRead = entriesRead
		close(source.held)
		<-ctx.Done()
	}
	return summary, 0, false, err
}

func heldSummaryBackend(t *testing.T, source heldPatterns) Backend {
	t.Helper()
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region})
	return summaryBackendWithInventory(t, record, bucket, source)
}

func summaryBackendWithInventory(t *testing.T, record testRecord, id extid.StorageID, source storage.StorageUsageSource) Backend {
	t.Helper()
	inventory := extid.Payload{1, 2, 3}
	finished := time.Date(2026, 11, 24, 3, 9, 41, 0, time.UTC)
	manifest := strings.Repeat("a", 64)
	_, _, err := record.backend.Store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
		ID: inventory, StorageID: id, Location: t.TempDir(), ImportedAt: finished,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingFinishedAt: finished, ManifestSHA256: manifest},
	})
	if err != nil {
		t.Fatal(err)
	}

	repository := inventoryInUse{Store: record.backend.Store, id: id, handle: storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: finished, ManifestSHA256: manifest, ListingFinishedAt: &finished}}
	service := storage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: source}, nil, nil)

	return Backend{Service: service, Store: record.backend.Store}
}

// TestSummaryTimeLimit holds the summary's read until its limit, lowered
// to one second, ends it: the answer is PATH_PATTERNS_TIME_LIMIT with the
// distinct entries read, which in the recount are the three of the first
// pass and not those of both passes, and for a summary finished as the
// limit ends are all three. A read that fails of itself as the limit ends,
// here a listing the source refuses as unreadable, is answered by that
// failure, INVENTORY_NOT_USABLE. A caller that gives up while the read
// is held is answered CANCELED, as before the limit, even when the read
// then fails of itself.
func TestSummaryTimeLimit(t *testing.T) {
	limit := patternsLimit
	t.Cleanup(func() { patternsLimit = limit })

	t.Run("limit", func(t *testing.T) {
		patternsLimit = time.Second
		for _, tc := range []struct {
			name        string
			hold, after int
			entries     int64
		}{
			{"first pass", 1, 2, 2},
			{"recount", 2, 1, 3},
			{"at its return", 3, 0, 3},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				held := make(chan struct{})
				client := localClient(t, heldSummaryBackend(t, heldPatterns{hold: tc.hold, after: tc.after, held: held}))
				_, err := client.GetPathPatternsWithResponse(t.Context(), "archive", nil)
				select {
				case <-held:
				default:
					t.Fatal("the read was never held")
				}
				failure := wantFailure(t, err, apierr.CodePathPatternsTimeLimit, http.StatusUnprocessableEntity)
				wantFailureDetails(t, failure, map[string]any{"path": "", "entries_read": tc.entries, "limit_seconds": 1})
			})
		}

		t.Run("non-files and aliases at its return", func(t *testing.T) {
			t.Parallel()
			record := newTestRecord(t)
			held := make(chan struct{})
			length, single, linked, device, inode := int64(1), uint32(1), uint32(2), uint64(1), uint64(2)
			source := heldFilesystemPatterns{held: held, rows: []swathlisting.Entry{
				{Key: []byte("runs/"), Kind: swathlisting.KindDir, Device: &device},
				{Key: []byte("runs/run-1.bin"), Kind: swathlisting.KindFile, Size: &length, Links: &linked, Device: &device, Inode: &inode},
				{Key: []byte("runs/run-2.bin"), Kind: swathlisting.KindFile, Size: &length, Links: &single},
				{Key: []byte("runs/run-3.bin"), Kind: swathlisting.KindFile, Size: &length, Links: &single},
				{Key: []byte("runs/run-4.bin"), Kind: swathlisting.KindFile, Size: &length, Links: &linked, Device: &device, Inode: &inode},
			}}
			client := localClient(t, summaryBackendWithInventory(t, record, record.id, source))
			_, err := client.GetPathPatternsWithResponse(t.Context(), "work", nil)
			select {
			case <-held:
			default:
				t.Fatal("the completed Filesystem read was never held")
			}
			failure := wantFailure(t, err, apierr.CodePathPatternsTimeLimit, http.StatusUnprocessableEntity)
			wantFailureDetails(t, failure, map[string]any{"path": "", "entries_read": 5, "limit_seconds": 1})
		})
	})

	t.Run("unreadable as the limit ends", func(t *testing.T) {
		patternsLimit = time.Second
		held := make(chan struct{})
		unreadable := apierr.New(apierr.CodeInvalidRequest, "attached Swath inventory is refused: not the attached dataset; re-attach a Swath dataset", nil)
		client := localClient(t, heldSummaryBackend(t, heldPatterns{hold: 1, after: 2, fail: unreadable, held: held}))
		_, err := client.GetPathPatternsWithResponse(t.Context(), "archive", nil)
		select {
		case <-held:
		default:
			t.Fatal("the read was never held")
		}
		wantFailure(t, err, apierr.CodeInventoryNotUsable, http.StatusConflict)
	})

	t.Run("caller cancels", func(t *testing.T) {
		patternsLimit = time.Hour
		for _, tc := range []struct {
			name string
			fail error
		}{
			{"read ends", nil},
			{"read then fails", errors.New("the listing cannot be read")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				held := make(chan struct{})
				handler := NewHandler(heldSummaryBackend(t, heldPatterns{hold: 1, after: 2, fail: tc.fail, held: held}))
				ctx, cancel := context.WithCancel(t.Context())
				go func() {
					<-held
					cancel()
				}()
				request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/storage/archive/path-patterns", nil)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)

				var body struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
					t.Fatalf("answer %d %s: %v", response.Code, response.Body, err)
				}
				if response.Code != 499 || body.Error.Code != string(apierr.CodeCanceled) {
					t.Fatalf("answer %d %s, want 499 CANCELED", response.Code, response.Body)
				}
			})
		}
	})
}

// A summary whose reading ran out of its time is a time limit, unless it
// is a stored answer, which read no listing.
func TestSummaryOutOfTime(t *testing.T) {
	expired, cancel := context.WithDeadlineCause(t.Context(), time.Now().Add(-time.Second), errPatternsLimit)
	defer cancel()
	<-expired.Done()
	for _, tc := range []struct {
		err    error
		stored bool
		want   bool
	}{
		{nil, true, false},
		{nil, false, true},
		{context.DeadlineExceeded, false, true},
		{errors.New("the listing failed"), false, false},
	} {
		if got := outOfTime(tc.err, expired, tc.stored); got != tc.want {
			t.Errorf("%v, stored %v: %v, want %v", tc.err, tc.stored, got, tc.want)
		}
	}
	if outOfTime(nil, t.Context(), false) || outOfTime(nil, nil, false) {
		t.Error("a reading with time left ran out of it")
	}
}

// emptyHeld is a Bucket path of no object whose read holds its finished
// summary until its context ends, as one past the time limit would.
type emptyHeld struct{ memoryInventory }

func (emptyHeld) BucketPatterns(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string, _ int64) (pathsummary.Summary, error) {
	summary, err := pathsummary.Compute(ctx, func(func(string, int64) error) error { return nil })
	<-ctx.Done()
	return summary, err
}

// movedOnce is a Bucket path whose first read finds the inventory moved
// to another version.
type movedOnce struct{ memoryInventory }

func (movedOnce) BucketPatterns(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string, int64) (pathsummary.Summary, error) {
	return pathsummary.Summary{}, storage.ErrInventoryMoved
}

// storedLate is inventoryInUse whose stored summary of the root appears
// on the second lookup, the time limit having passed meanwhile.
type storedLate struct {
	inventoryInUse
	summary []byte
	lookups *int
	wait    time.Duration
}

func (record storedLate) StoredPatterns(ctx context.Context, id extid.StorageID, path string) (storage.StoredPatterns, error) {
	if *record.lookups++; *record.lookups == 1 {
		return storage.StoredPatterns{}, nil
	}
	time.Sleep(record.wait)
	return storage.StoredPatterns{InventoryID: record.handle.InventoryID, ManifestSHA256: record.handle.ManifestSHA256, Complete: true, Summary: record.summary}, nil
}

// A read of no object that ends past its time limit is the time limit,
// as any read is; a stored answer found after a move is no read, and
// stands though the reading of the first attempt ran out of time.
func TestSummaryTimeLimitOfAnswersThatReadNothing(t *testing.T) {
	limit := patternsLimit
	t.Cleanup(func() { patternsLimit = limit })
	patternsLimit = 200 * time.Millisecond

	t.Run("empty read", func(t *testing.T) {
		record := newTestRecord(t)
		slug, region := "archive", "us-east-1"
		bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region})
		client := localClient(t, summaryBackendWithInventory(t, record, bucket, emptyHeld{}))
		_, err := client.GetPathPatternsWithResponse(t.Context(), "archive", nil)
		wantFailure(t, err, apierr.CodePathPatternsTimeLimit, http.StatusUnprocessableEntity)
	})

	t.Run("stored after a move", func(t *testing.T) {
		record := newTestRecord(t)
		slug, region := "archive", "us-east-1"
		bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region})
		backend := summaryBackendWithInventory(t, record, bucket, movedOnce{})
		kept, err := pathsummary.Compute(t.Context(), func(visit func(string, int64) error) error { return visit("a", 1) })
		if err != nil {
			t.Fatal(err)
		}
		stored, err := pathsummary.EncodeStored(kept)
		if err != nil {
			t.Fatal(err)
		}
		inventory, manifest := extid.Payload{1, 2, 3}, strings.Repeat("a", 64)
		finished := time.Date(2026, 11, 24, 3, 9, 41, 0, time.UTC)
		handle := storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: finished, ManifestSHA256: manifest, ListingFinishedAt: &finished}
		repository := storedLate{inventoryInUse{Store: record.backend.Store, id: bucket, handle: handle}, stored, new(0), 2 * patternsLimit}
		backend.Service = storage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: movedOnce{}}, nil, nil)
		response, err := localClient(t, backend).GetPathPatternsWithResponse(t.Context(), "archive", nil)
		if err != nil || response.JSON200 == nil || response.JSON200.Subtree.FileCount == nil || *response.JSON200.Subtree.FileCount != 1 {
			t.Fatalf("status %d, error %v", response.StatusCode(), err)
		}
	})
}
