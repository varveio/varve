// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/swathtest"
)

// TestPuttingAnInventoryInUseRefreshesTheRegisteredPaths covers the step a
// person expects of a listing: once its inventory is in use, the record's
// registered paths carry what it lists, without a separate refresh.
func TestPuttingAnInventoryInUseRefreshesTheRegisteredPaths(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id := selected.gcsTestBucket(t, false)
	expected := swathtest.LoadExpectation(t, swathtest.GCSObjects)

	before, err := selected.Path(ctx, id.ID, "")
	if err != nil || before.Observation != nil {
		t.Fatalf("root before any inventory = (%+v, %v)", before, err)
	}

	dataset := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	if _, err := selected.ImportListing(ctx, id.ID, swathtest.Import{Location: dataset}); err != nil {
		t.Fatal(err)
	}
	root, err := selected.Path(ctx, id.ID, "")
	if err != nil || root.Observation == nil || root.Observation.Subtree == nil || root.Observation.Subtree.FileCount != expected.Rows || root.Observation.Subtree.SizeBytes == nil || *root.Observation.Subtree.SizeBytes != expected.Bytes {
		t.Fatalf("root after the import = (%+v, %v), want %d objects and %d bytes", root, err, expected.Rows, expected.Bytes)
	}
	if root.Observation.Source != apiv1.SourceInventory {
		t.Fatalf("observation source = %v", root.Observation.Source)
	}

	// Importing without putting the listing in use leaves the root unobserved.
	other, err := selected.AddStorage(ctx, apiv1.CreateStorageRequest{URI: new("gs://other-bucket")})
	if err != nil {
		t.Fatal(err)
	}
	swathtest.SetSourceBucket(t, dataset, "other-bucket")

	if _, err := selected.ImportListing(ctx, other.Storage.ID, swathtest.Import{Location: dataset, Use: new(false)}); err != nil {
		t.Fatal(err)
	}
	if unrefreshed, err := selected.Path(ctx, other.Storage.ID, ""); err != nil || unrefreshed.Observation != nil {
		t.Fatalf("root after import with use disabled = (%+v, %v)", unrefreshed, err)
	}
}

// TestRegisteringAPathOnABucketWithAnInventoryFillsItsFigures covers a
// registration that needs no refresh: the inventory in use already has the
// path's size and count, and a path it does not have is left unobserved
// instead of reported missing.
func TestRegisteringAPathOnABucketWithAnInventoryFillsItsFigures(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id := selected.gcsTestBucket(t, false)
	if _, err := selected.ImportListing(ctx, id.ID, swathtest.Import{Location: swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))}); err != nil {
		t.Fatal(err)
	}

	if _, err := selected.Register(ctx, id.ID, apiv1.CreatePathRequest{Path: "a/"}); err != nil {
		t.Fatal(err)
	}
	listed, err := selected.Path(ctx, id.ID, "a/")
	if err != nil || listed.Observation == nil || listed.Observation.Subtree == nil || listed.Observation.Subtree.FileCount != 4 || listed.Observation.Subtree.SizeBytes == nil || *listed.Observation.Subtree.SizeBytes != 115 {
		t.Fatalf("a path in the inventory after registration = (%+v, %v), want 4 objects and 115 bytes", listed, err)
	}

	if _, err := selected.Register(ctx, id.ID, apiv1.CreatePathRequest{Path: "created-after-the-listing/"}); err != nil {
		t.Fatal(err)
	}
	newer, err := selected.Path(ctx, id.ID, "created-after-the-listing/")
	if err != nil || newer.Observation != nil {
		t.Fatalf("a path newer than the inventory after registration = (%+v, %v), want it unobserved", newer, err)
	}
}

// TestRemoteBucketImportSizesWaitForAnAnalysis imports a whole Bucket
// listing from an object store, which counts its objects without summing
// their lengths: its result's size_bytes and unsized_files are null, as
// neither is known yet, until an inventory analysis sums them.
func TestRemoteBucketImportSizesWaitForAnAnalysis(t *testing.T) {
	t.Setenv("AWS_CA_BUNDLE", "")
	swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	expected := swathtest.LoadExpectation(t, swathtest.S3Objects)
	record := newWiredRecord(t)
	status, created := record.Call(t, http.MethodPost, "/api/v1/storage", `{"uri": "s3://fixture-bucket", "options": {"region": "us-east-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, created)
	}
	bucket := swathtest.At(created, "storage.id").(string)

	status, imported := record.Importing(t, bucket, map[string]any{"location": "s3://datasets/run/"})
	if status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, imported)
	}
	result := swathtest.At(imported, "inventory.result").(map[string]any)
	if unsized, ok := result["unsized_files"]; result["file_count"] != float64(expected.Rows) || result["size_bytes"] != nil || !ok || unsized != nil {
		t.Errorf("imported result = %v, want %d files, size_bytes and unsized_files null", result, expected.Rows)
	}

	if status, answer := record.Call(t, http.MethodPost, "/api/v1/storage/"+bucket+"/inventories/analyze", ""); status != http.StatusOK {
		t.Fatalf("analyzeInventory = %d %v", status, answer)
	}
	status, shown := record.Call(t, http.MethodGet, "/api/v1/inventories/"+swathtest.At(imported, "inventory.id").(string), "")
	if status != http.StatusOK {
		t.Fatalf("getInventory = %d %v", status, shown)
	}
	if result := swathtest.At(shown, "result").(map[string]any); result["file_count"] != float64(expected.Rows) || result["size_bytes"] != float64(expected.Bytes) || result["unsized_files"] != float64(0) {
		t.Errorf("analyzed result = %v, want %d files of %d bytes, none unsized", result, expected.Rows, expected.Bytes)
	}
}

// TestImportEchoesNoQueryOfTheLocation refuses, over HTTP, a
// location URI that carries a query, a fragment or a credential as
// INVALID_REQUEST of the field location, before anything is opened: no
// part of the secret is in the answer, and nothing is recorded.
func TestImportEchoesNoQueryOfTheLocation(t *testing.T) {
	record := newWiredRecord(t)
	record.AddGCSBucket(t, "fixture-gcs")

	for _, location := range []string{
		"az://account/container/listing?sig=sentinel",
		"az://account/container/listing#sentinel",
		"s3://inventories/listing?X-Amz-Signature=sentinel",
		"gs://user:sentinel@inventories/listing/",
		"s3://user:sentinel/listing/",
		"s3://user%3Asentinel%40inventories/listing/",
		"s3://inventories/listing%3FX-Amz-Signature=sentinel",
	} {
		body, err := json.Marshal(map[string]any{"location": location, "use": false})
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/api/v1/storage/fixture-gcs/inventories/commit", strings.NewReader(string(body)))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		record.Handler.ServeHTTP(response, request)

		if strings.Contains(response.Body.String(), "sentinel") {
			t.Errorf("%s: the answer echoes the secret: %s", location, response.Body)
		}
		var answer map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Fatalf("%s: %d %q: %v", location, response.Code, response.Body, err)
		}
		swathtest.WantError(t, location, response.Code, answer, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "location"})
	}

	if page := record.Inventories(t, ""); page["total"] != float64(0) {
		t.Fatalf("listInventories = %v", page)
	}
}

// TestInventoryAttachmentAcrossLocations imports a Filesystem's listing
// stored in a bucket: where a dataset is stored is not what it lists.
func TestInventoryAttachmentAcrossLocations(t *testing.T) {
	ctx := context.Background()
	record := openV1Record(t)
	filesystem, root := record.InventoryFilesystem(t)
	swathtest.ServeS3(t, swathtest.RefreshableDatasetAt(t, swathtest.LocalEntries, root))

	imported, err := record.ImportListing(ctx, filesystem.ID, swathtest.Import{Location: "s3://datasets/run/"})
	if err != nil {
		t.Fatalf("Filesystem inventory in a bucket: %v", err)
	}
	if !imported.Created || !imported.Inventory.InUse {
		t.Fatalf("S3-hosted Filesystem inventory: created %t, in use %t, use error %+v", imported.Created, imported.Inventory.InUse, imported.Inventory.UseError)
	}
}

// TestSwathImportRefusesANULKey imports a listing in which one key holds a
// NUL and checks that the import refuses it as not a listing, which the
// key check answers before the S3 listing is refused as other storage, and
// records and publishes nothing.
func TestSwathImportRefusesANULKey(t *testing.T) {
	directory := swathtest.Dataset(t, swathtest.NULKey)
	home := Home(t.TempDir())
	selected := openV1RecordAt(t, home)
	id := swathtest.StorageIDOf(t, selected.SwathTestBucket(t, "fixture-bucket"))

	selected.AssertImportRefused(t, id, directory, "not_a_listing")
	if root := observationOf(t, selected, id, ""); root != nil {
		t.Fatalf("refused import published %+v", root)
	}
}

// TestImportKeptToOneFilesystemThroughTheBackendIsTruncated imports, through
// the production backend, a complete listing whose every directory is on
// its root's device: kept to one filesystem by its maker it is truncated,
// since an import is full only when its maker filtered nothing, and the
// same listing unfiltered is full.
func TestImportKeptToOneFilesystemThroughTheBackendIsTruncated(t *testing.T) {
	for name, test := range map[string]struct {
		dataset  func(t *testing.T, root string) string
		coverage string
	}{
		"kept to one filesystem": {swathtest.OneFilesystemListing, "truncated"},
		"unfiltered": {func(t *testing.T, root string) string {
			return swathtest.LocalAt(t, swathtest.LocalEntries, root)
		}, "full"},
	} {
		record := newWiredRecord(t)
		root := t.TempDir()
		body, err := json.Marshal(map[string]any{"filesystem": map[string]any{"path": root}, "slug": "work"})
		if err != nil {
			t.Fatal(err)
		}
		if status, created := record.Call(t, http.MethodPost, "/api/v1/storage", string(body)); status != http.StatusCreated {
			t.Fatalf("%s: add the Filesystem = %d %v", name, status, created)
		}

		status, imported := record.Importing(t, "work", map[string]any{"location": test.dataset(t, root), "use": false})
		if status != http.StatusCreated {
			t.Fatalf("%s: commitInventory = %d %v", name, status, imported)
		}
		result, _ := imported["inventory"].(map[string]any)["result"].(map[string]any)
		if result["coverage"] != test.coverage {
			t.Errorf("%s: coverage = %v, want %s", name, result["coverage"], test.coverage)
		}
	}
}

// TestImportOfARangeWithAnUnknownCountGivesNoExactCount imports a listing
// whose refreshed range a later refresh clipped after it recorded its
// unread places by their count alone, so the count is gone: the import is
// truncated and gives no exact count of unread entries.
func TestImportOfARangeWithAnUnknownCountGivesNoExactCount(t *testing.T) {
	record := newWiredRecord(t)
	root := t.TempDir()
	body, err := json.Marshal(map[string]any{"filesystem": map[string]any{"path": root}, "slug": "work"})
	if err != nil {
		t.Fatal(err)
	}
	if status, created := record.Call(t, http.MethodPost, "/api/v1/storage", string(body)); status != http.StatusCreated {
		t.Fatalf("add the Filesystem = %d %v", status, created)
	}

	dataset := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
		extension := swathtest.Extension(manifest)
		finished := extension["coverage"].(map[string]any)["listing_finished_at"]
		extension["version"] = 2
		extension["refreshed_ranges"] = []any{map[string]any{
			"start_key_base64":    "YS8=",
			"end_key_base64":      "YTA=",
			"listing_started_at":  finished,
			"listing_finished_at": finished,
			"unread_truncated":    true,
		}}
	})

	status, imported := record.Importing(t, "work", map[string]any{"location": dataset, "use": false})
	if status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, imported)
	}
	result, _ := imported["inventory"].(map[string]any)["result"].(map[string]any)
	if result["coverage"] != "truncated" || result["unread_entries_only"] != nil {
		t.Fatalf("result = %v, want truncated with no exact count of unread entries", result)
	}
}

// TestInventoryImportLocalRefreshRegisteredPaths imports a Bucket's
// dataset locally: the import puts a full listing in use and
// refreshes the registered paths from it, records a partial one without
// using it.
func TestInventoryImportLocalRefreshRegisteredPaths(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	bucket := selected.gcsTestBucket(t, false)
	id := swathtest.StorageIDOf(t, bucket)
	if _, err := selected.Register(ctx, bucket.ID, apiv1.CreatePathRequest{Path: "registered/", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, selected.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.SetListingHome(string(selected.home))
	beforeRoot, _ := selected.Path(ctx, bucket.ID, "")
	beforeChild, _ := selected.Path(ctx, bucket.ID, "registered/")
	beforeClaim, err := store.ClaimRegistrationObservation(ctx, id, "registered/", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	generation := beforeClaim.Generation
	if before, err := selected.GetStorage(ctx, bucket.ID); err != nil || before.InventoryID != nil {
		t.Fatalf("bucket before import = (%+v, %v)", before, err)
	}
	location := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	imported, err := selected.ImportListing(ctx, bucket.ID, swathtest.Import{Location: location})
	item := imported.Inventory
	if err != nil || !imported.Created || item.Origin != apiv1.InventoryOriginImported || item.FilesKept != apiv1.InventoryFilesKeptInRecord || *item.ImportedFrom != location || !item.InUse || item.Result == nil {
		t.Fatalf("import = (%+v, %v)", imported, err)
	}
	published := item.Result.ListingFinishedAt.Time
	after, err := selected.GetStorage(ctx, bucket.ID)
	if err != nil || after.InventoryID == nil || *after.InventoryID != item.ID {
		t.Fatalf("bucket after import = (%+v, %v)", after, err)
	}
	afterRoot, _ := selected.Path(ctx, bucket.ID, "")
	afterChild, _ := selected.Path(ctx, bucket.ID, "registered/")
	afterClaim, err := store.ClaimRegistrationObservation(ctx, id, "registered/", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	afterGeneration := afterClaim.Generation
	// Putting the import in use refreshed the root from the inventory.
	if beforeRoot.Observation != nil || beforeChild.Observation != nil {
		t.Fatalf("paths observed before the import: %+v, %+v", beforeRoot, beforeChild)
	}
	if afterRoot.Observation == nil || !afterRoot.Observation.ObservedAt.Equal(published) {
		t.Fatalf("import left the root unrefreshed: root %+v", afterRoot)
	}
	// Unlike the old client, v1 leaves the generation of this unobserved child unchanged.
	if generation != afterGeneration {
		t.Fatalf("registered/ refresh generation changed from %v to %v", generation, afterGeneration)
	}
	// The child was registered after the listing was taken and is not
	// in it: it may be newer than the listing, so it is not reported
	// missing.
	if afterChild.Observation != nil {
		t.Fatalf("a path newer than the inventory was observed from it: %+v", afterChild)
	}
	page, err := selected.Entries(ctx, bucket.ID, apiv1.ListEntriesParams{})
	if err != nil || len(page.Items) == 0 || page.Listing.Source != apiv1.SourceInventory || !page.Listing.ObservedAt.Equal(published) {
		t.Fatalf("imported contents = (%+v, %v)", page, err)
	}
	incomplete := swathtest.Copy(t, location)
	swathtest.EditManifest(t, incomplete, func(manifest map[string]any) {
		swathtest.Extension(manifest)["coverage"].(map[string]any)["complete"] = false
	})
	partial, err := selected.ImportListing(ctx, bucket.ID, swathtest.Import{Location: incomplete})
	if err != nil || !partial.Created || partial.Inventory.InUse || partial.Inventory.UseError == nil || partial.Inventory.Result == nil || partial.Inventory.Result.Coverage != apiv1.CoverageTruncated {
		t.Fatalf("partial import = (%+v, %v)", partial, err)
	}
	handle, found, err := store.GetInventoryHandle(ctx, id)
	if err != nil || !found || handle.Location != *item.Location {
		t.Fatalf("partial import changed handle = (%+v, %t, %v)", handle, found, err)
	}

	var portable *apierr.Error
	slug := "tree"
	created, err := selected.AddStorage(ctx, apiv1.CreateStorageRequest{Filesystem: &apiv1.NewFilesystem{Path: t.TempDir()}, Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}
	filesystemID := swathtest.StorageIDOf(t, created.Storage)
	// A Bucket's listing is not a Filesystem inventory: it is refused as
	// the listing of other storage, and nothing is stored.
	_, err = selected.ImportListing(ctx, created.Storage.ID, swathtest.Import{Location: location})
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidInventory || portable.Details()["reason"] != "other_storage" {
		t.Fatalf("Bucket listing on a Filesystem = %v (%v)", err, portable.Details())
	}
	if _, found, err := store.GetInventoryHandle(ctx, filesystemID); err != nil || found {
		t.Fatalf("Filesystem handle after refused import = (%t, %v)", found, err)
	}
}
