// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/usage"
)

func TestBucketUsageRefusesChangedManifest(t *testing.T) {
	ctx := t.Context()
	location := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	handle := fixtureHandle(t, location)
	id := testBucketStorageID()
	handle.InventoryID = new(id.Payload)
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Name: "fixture-bucket"}
	request := explore.StorageUsageRequest{ID: id, Handle: &handle}

	warm := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = warm.Close() })
	if _, _, err := warm.BucketUsage(ctx, bucket, request); err != nil {
		t.Fatalf("read original listing: %v", err)
	}

	manifest := filepath.Join(location, "manifest.json")
	original, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, append(original, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	cold := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = cold.Close() })
	want := map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.NewInventoryID(*handle.InventoryID).String(),
		"reason":       "unreadable",
	}
	for _, read := range []struct {
		name   string
		source *listingSource
	}{
		{"fresh open", cold},
		{"cached open", warm},
	} {
		t.Run(read.name, func(t *testing.T) {
			_, _, err := read.source.BucketUsage(ctx, bucket, request)
			var refusal *apierr.Error
			if !errors.As(err, &refusal) {
				t.Fatalf("usage report error = %v, want a portable refusal", err)
			}
			if refusal.Code() != apierr.CodeInventoryNotUsable || !reflect.DeepEqual(refusal.Details(), want) {
				t.Fatalf("usage report error = %s %v, want INVENTORY_NOT_USABLE %v", refusal.Code(), refusal.Details(), want)
			}
		})
	}
}

func assertUnreadableInventory(t *testing.T, operation string, err error, want map[string]any) {
	t.Helper()
	var refusal *apierr.Error
	if !errors.As(err, &refusal) {
		t.Fatalf("%s error = %v, want *apierr.Error", operation, err)
	}
	if refusal.HTTPStatus() != http.StatusConflict || refusal.Code() != apierr.CodeInventoryNotUsable || !reflect.DeepEqual(refusal.Details(), want) {
		t.Fatalf("%s error = %d %s %v, want 409 INVENTORY_NOT_USABLE %v", operation, refusal.HTTPStatus(), refusal.Code(), refusal.Details(), want)
	}
}

// TestRecordedListingRefusalsAreNotUsable verifies that every SeekParquet and
// Swath reader refusal on a recorded inventory answers 409 INVENTORY_NOT_USABLE
// with reason unreadable across listEntries, getUsage, mounted scans, and
// refreshPath, while legacy unrecorded handles and import-time checks stay
// 400 INVALID_REQUEST.
func TestRecordedListingRefusalsAreNotUsable(t *testing.T) {
	ctx := t.Context()
	id := testBucketStorageID()
	inventoryID := extid.Payload{0x42}
	recorded := storage.InventoryHandleRecord{InventoryID: &inventoryID}
	legacy := storage.InventoryHandleRecord{}
	want := map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.NewInventoryID(inventoryID).String(),
		"reason":       storage.UseRefusedUnreadable,
	}

	refusals := []struct {
		name      string
		err       error
		import400 bool
	}{
		{"no_manifest", &seekparquet.RefusalError{Code: seekparquet.CodeNoManifest}, true},
		{"invalid_current", &seekparquet.RefusalError{Code: seekparquet.CodeInvalidCurrent}, true},
		{"missing_manifest", &seekparquet.RefusalError{Code: seekparquet.CodeMissingManifest}, true},
		{"manifest_mismatch", &seekparquet.RefusalError{Code: seekparquet.CodeManifestMismatch}, true},
		{"invalid_manifest", &seekparquet.RefusalError{Code: seekparquet.CodeInvalidManifest}, true},
		{"unsupported_version", &seekparquet.RefusalError{Code: seekparquet.CodeUnsupportedVersion}, true},
		{"missing_part", &seekparquet.RefusalError{Code: seekparquet.CodeMissingPart}, true},
		{"part_mismatch", &seekparquet.RefusalError{Code: seekparquet.CodePartMismatch}, true},
		{"invalid_footer", &seekparquet.RefusalError{Code: seekparquet.CodeInvalidFooter}, true},
		{"stamp_mismatch", &seekparquet.RefusalError{Code: seekparquet.CodeStampMismatch}, true},
		{"invalid_key_column", &seekparquet.RefusalError{Code: seekparquet.CodeInvalidKeyColumn}, true},
		{"inconsistent_column", &seekparquet.RefusalError{Code: seekparquet.CodeInconsistentColumn}, true},
		{"missing_sorting_columns", &seekparquet.RefusalError{Code: seekparquet.CodeMissingSortingColumns}, true},
		{"missing_page_index", &seekparquet.RefusalError{Code: seekparquet.CodeMissingPageIndex}, true},
		{"invalid_page_index", &seekparquet.RefusalError{Code: seekparquet.CodeInvalidPageIndex}, true},
		{"invalid_key", &seekparquet.RefusalError{Code: seekparquet.CodeInvalidKey}, true},
		{"key_order", &seekparquet.RefusalError{Code: seekparquet.CodeKeyOrder}, true},
		{"invalid_parquet", &seekparquet.RefusalError{Code: seekparquet.CodeInvalidParquet}, true},
		{"bounds_mismatch", &seekparquet.RefusalError{Code: seekparquet.CodeBoundsMismatch}, true},
		{"digest_mismatch", &seekparquet.RefusalError{Code: seekparquet.CodeDigestMismatch}, true},
		{"semantic_row", &reader.SemanticError{Kind: reader.KindRow, Column: "size", Err: errors.New("negative")}, true},
		{"invalid_page", listing.ErrInvalidPage, true},
		{"object_changed", objfile.ErrObjectChanged, true},
		{"invalid_snapshot", objfile.ErrInvalidSnapshot, true},
		{"invalid_browse_handle", errInvalidBrowseInventory, true},
		{"published_at_mismatch", refuseInventory("not the attached dataset: published_at 2026-11-02T00:00:00Z, attached 2026-11-01T00:00:00Z"), true},
		{"invalid_object", usage.ErrInvalidObject, false},
	}

	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			outcome := listingOutcome(ctx, ctx, 0, tc.err, outcomeReadFailed)
			listErr := inventoryChildrenError(ctx, outcome, inventoryListingRefusal(id, recorded, tc.err))
			assertUnreadableInventory(t, "listEntries", listErr, want)

			usageErr := usageFailure(ctx, inventoryListingRefusal(id, recorded, tc.err))
			assertUnreadableInventory(t, "getUsage", usageErr, want)

			scan := indexLimitedScan{Scanner: failingScanner{err: tc.err}, id: id, handle: recorded}
			scanErr := usageFailure(ctx, scan.ScanBatches(ctx, nil, 1, func(usage.Batch) error { return nil }))
			assertUnreadableInventory(t, "mountedScan", scanErr, want)

			refreshErr := storage.InventoryUnreadable(id, inventoryID, inventoryRefreshError(ctx, tc.err))
			assertUnreadableInventory(t, "refreshPath", refreshErr, want)

			legacyOutcome := listingOutcome(ctx, ctx, 0, tc.err, outcomeReadFailed)
			legacyListErr := inventoryChildrenError(ctx, legacyOutcome, inventoryListingRefusal(id, legacy, tc.err))
			var portable *apierr.Error
			if tc.name != "invalid_object" && (!errors.As(legacyListErr, &portable) || portable.HTTPStatus() != http.StatusBadRequest || portable.Code() != apierr.CodeInvalidRequest) {
				t.Fatalf("legacy listEntries error = %v, want 400 INVALID_REQUEST", legacyListErr)
			}
			legacyUsageErr := usageFailure(ctx, inventoryListingRefusal(id, legacy, tc.err))
			if !errors.As(legacyUsageErr, &portable) || portable.HTTPStatus() != http.StatusBadRequest || portable.Code() != apierr.CodeInvalidRequest {
				t.Fatalf("legacy handle error = %v, want 400 INVALID_REQUEST", legacyUsageErr)
			}

			if tc.import400 {
				importErr := swathImportError(ctx, tc.err)
				if !errors.As(importErr, &portable) || portable.HTTPStatus() != http.StatusBadRequest || portable.Code() != apierr.CodeInvalidRequest {
					t.Fatalf("import error = %v, want 400 INVALID_REQUEST", importErr)
				}
			}
		})
	}

	t.Run("unknown_provider_schema_stays_invalid_request", func(t *testing.T) {
		unknownErr := refuseInventory("%w: schema swath/s3-objects/v1", errUnknownProviderSchema)
		outcome := listingOutcome(ctx, ctx, 0, unknownErr, outcomeOpenFailed)
		var portable *apierr.Error
		if err := inventoryChildrenError(ctx, outcome, inventoryListingRefusal(id, recorded, unknownErr)); !errors.As(err, &portable) || portable.HTTPStatus() != http.StatusBadRequest || portable.Code() != apierr.CodeInvalidRequest {
			t.Fatalf("listEntries unknown provider = %v, want 400 INVALID_REQUEST", err)
		}
		if err := usageFailure(ctx, inventoryListingRefusal(id, recorded, unknownErr)); !errors.As(err, &portable) || portable.HTTPStatus() != http.StatusBadRequest || portable.Code() != apierr.CodeInvalidRequest {
			t.Fatalf("getUsage unknown provider = %v, want 400 INVALID_REQUEST", err)
		}
	})
}

// refusalRefreshResolver returns a fixed refusal from ResolveInventory or
// ObserveMany through inventoryRefreshError, exercising storage.Refresher.RefreshPath.
type refusalRefreshResolver struct {
	storage.RefreshResolver
	openErr error
	readErr error
}

func (r refusalRefreshResolver) ResolveInventory(ctx context.Context, _ extid.StorageID, _ storage.RefreshBinding, _ storage.InventoryHandleRecord) (observation.MultiSource, error) {
	if r.openErr != nil {
		return nil, inventoryRefreshError(ctx, r.openErr)
	}
	return &inventoryObserver{
		inventory:   &fakeSummaries{err: r.readErr},
		publishedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		version:     "test",
		readError:   inventoryRefreshError,
	}, nil
}

// TestRecordedListingPartDamageAnswersNotUsable damages a recorded Swath
// dataset's part file (triggering part_mismatch / invalid_footer) and checks
// that listEntries, getUsage, getPathPatterns, and refreshPath all answer
// 409 INVENTORY_NOT_USABLE with reason unreadable, and that restoring the part
// lets a cached reader recover without re-attaching.
func TestRecordedListingPartDamageAnswersNotUsable(t *testing.T) {
	ctx := t.Context()
	location := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	dbPath := filepath.Join(t.TempDir(), "varve.db")
	store, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	svc := teststorage.New(store, storage.Machine{}, storage.Readers{}, func() time.Time { return now }, nil)
	added, _, err := svc.AddBucket(ctx, storage.NewBucket{
		Provider: storage.BucketProviderS3,
		Name:     "fixture-bucket",
		Options:  map[string]string{storage.OptionRegion: "us-east-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := added.ID()
	if _, err := attachBucketHandle(ctx, dbPath, id, location); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: "a/"}}, now); err != nil {
		t.Fatal(err)
	}

	storedHandle, found, err := store.GetInventoryHandle(ctx, id)
	if err != nil || !found || storedHandle.InventoryID == nil {
		t.Fatalf("stored handle = (%+v, %t, %v)", storedHandle, found, err)
	}
	bucket, err := store.GetBucketByID(ctx, id.Payload)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.NewInventoryID(*storedHandle.InventoryID).String(),
		"reason":       storage.UseRefusedUnreadable,
	}

	parts, err := filepath.Glob(filepath.Join(location, "data", "*.parquet"))
	if err != nil || len(parts) == 0 {
		t.Fatalf("parts = (%v, %v)", parts, err)
	}
	partPath := parts[0]
	originalPart, err := os.ReadFile(partPath)
	if err != nil {
		t.Fatal(err)
	}

	// Corrupt the part file by truncating it so fresh opens hit part_mismatch /
	// invalid_footer across listEntries, getUsage, getPathPatterns, and refreshPath.
	if err := os.WriteFile(partPath, originalPart[:16], 0o600); err != nil {
		t.Fatal(err)
	}
	cold := newListingSource(store)
	t.Cleanup(func() { _ = cold.Close() })
	t.Run("cold/listEntries", func(t *testing.T) {
		_, err := cold.ListBucketChildren(ctx, bucket, explore.BucketChildrenRequest{ID: id, Handle: &storedHandle, Limit: 10})
		assertUnreadableInventory(t, "ListBucketChildren", err, want)
	})
	t.Run("cold/getUsage", func(t *testing.T) {
		_, _, err := cold.BucketUsage(ctx, bucket, explore.StorageUsageRequest{ID: id, Handle: &storedHandle})
		assertUnreadableInventory(t, "BucketUsage", err, want)
	})
	t.Run("cold/getPathPatterns", func(t *testing.T) {
		_, err := cold.BucketPatterns(ctx, bucket, id, storedHandle, "", 0)
		assertUnreadableInventory(t, "BucketPatterns", err, want)
	})

	// Verify refreshPath on real damaged part and on every mismatch refusal code.
	inventorySource := storage.EntrySourceInventory
	realResolver := newRefreshObserverResolver("test", newInventoryBrowser(store), resolverOptions{})
	refresher := storage.NewRefresher(store, realResolver, svc, func() time.Time { return now })
	_, err = refresher.RefreshPath(ctx, id, "a/", storage.PathRefreshRequest{Source: &inventorySource})
	assertUnreadableInventory(t, "refreshPath(damaged part)", err, want)

	// Each warm operation gets its own freshly warmed source so eviction and
	// recovery are exercised independently for listEntries, getUsage, and
	// getPathPatterns.
	corrupted := make([]byte, len(originalPart))
	warmOps := []struct {
		name string
		call func(*listingSource) error
	}{
		{"listEntries", func(src *listingSource) error {
			_, err := src.ListBucketChildren(ctx, bucket, explore.BucketChildrenRequest{ID: id, Handle: &storedHandle, Limit: 10})
			return err
		}},
		{"getUsage", func(src *listingSource) error {
			_, _, err := src.BucketUsage(ctx, bucket, explore.StorageUsageRequest{ID: id, Handle: &storedHandle, Usage: usage.Request{ChildDepth: 2}})
			return err
		}},
		{"getPathPatterns", func(src *listingSource) error {
			_, err := src.BucketPatterns(ctx, bucket, id, storedHandle, "", 0)
			return err
		}},
	}
	for _, op := range warmOps {
		t.Run("warm/"+op.name, func(t *testing.T) {
			if err := os.WriteFile(partPath, originalPart, 0o600); err != nil {
				t.Fatal(err)
			}
			warm := newListingSource(store)
			t.Cleanup(func() { _ = warm.Close() })
			if err := op.call(warm); err != nil {
				t.Fatalf("warm %s before damage: %v", op.name, err)
			}
			if got := warm.inventories.openCount(); got != 1 {
				t.Fatalf("warm %s openCount before damage = %d, want 1", op.name, got)
			}

			if err := os.WriteFile(partPath, corrupted, 0o600); err != nil {
				t.Fatal(err)
			}
			assertUnreadableInventory(t, op.name, op.call(warm), want)
			if got := warm.inventories.openCount(); got != 0 {
				t.Fatalf("warm %s openCount after refusal = %d, want 0 (evicted)", op.name, got)
			}

			if err := os.WriteFile(partPath, originalPart, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := op.call(warm); err != nil {
				t.Fatalf("warm %s after restoring part: %v", op.name, err)
			}
		})
	}

	for _, code := range []seekparquet.RefusalCode{
		seekparquet.CodePartMismatch,
		seekparquet.CodeInvalidFooter,
		seekparquet.CodeStampMismatch,
		seekparquet.CodeDigestMismatch,
		seekparquet.CodeBoundsMismatch,
	} {
		t.Run("refreshPath/open/"+string(code), func(t *testing.T) {
			r := storage.NewRefresher(store, refusalRefreshResolver{openErr: &seekparquet.RefusalError{Code: code}}, svc, func() time.Time { return now })
			_, err := r.RefreshPath(ctx, id, "a/", storage.PathRefreshRequest{Source: &inventorySource})
			assertUnreadableInventory(t, "refreshPath", err, want)
		})
		t.Run("refreshPath/read/"+string(code), func(t *testing.T) {
			r := storage.NewRefresher(store, refusalRefreshResolver{readErr: &seekparquet.RefusalError{Code: code}}, svc, func() time.Time { return now })
			_, err := r.RefreshPath(ctx, id, "a/", storage.PathRefreshRequest{Source: &inventorySource})
			assertUnreadableInventory(t, "refreshPath", err, want)
		})
	}
}
