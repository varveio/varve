// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

func TestImportBucketPrefixWithoutUse(t *testing.T) {
	record, id := scopedImportBucket(t)
	dataset := swathtest.BucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)

	imported, err := record.ImportListing(t.Context(), id, swathtest.Import{
		Location: dataset,
		Use:      new(false),
	})
	if err != nil {
		t.Fatalf("import of lab/ without use: %v", err)
	}
	got, err := record.Inventory(t.Context(), imported.Inventory.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !imported.Created || got.InUse || got.ScopePrefix == nil || *got.ScopePrefix != "lab/" {
		t.Fatalf("inventory = %+v, want a new listing of lab/ out of use", got)
	}
}

func TestImportRefusesInvalidBucketPrefix(t *testing.T) {
	record, id := scopedImportBucket(t)
	for _, test := range []struct {
		name, prefix, uri, reason string
		empty                     bool
	}{
		{"missing trailing separator", "lab", "gs://fixture-gcs/lab", "scoped", true},
		{"contradictory address", "lab/", "gs://fixture-gcs/other/", "scoped", true},
		{"entry outside prefix", "lab/", "gs://fixture-gcs/lab/", "not_a_listing", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dataset := swathtest.BucketPrefixDataset(t, test.prefix, test.uri, test.empty)
			_, err := record.ImportListing(t.Context(), id, swathtest.Import{
				Location: dataset,
				Use:      new(false),
			})
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidInventory || refusal.Details()["reason"] != test.reason {
				t.Fatalf("import error = %#v, want INVALID_INVENTORY %s", refusal, test.reason)
			}
			if got := record.inventoriesOf(t, id); len(got) != 0 {
				t.Fatalf("inventories after refusal = %+v, want none", got)
			}
		})
	}
}

func TestRefreshCannotNameBucketPrefixInventory(t *testing.T) {
	record, id := scopedImportBucket(t)
	dataset := swathtest.BucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)
	imported, err := record.ImportListing(t.Context(), id, swathtest.Import{
		Location: dataset,
		Use:      new(false),
	})
	if err != nil {
		t.Fatalf("import of lab/ without use: %v", err)
	}
	if _, err := record.Register(t.Context(), id, apiv1.CreatePathRequest{Path: "lab/", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}

	_, err = record.Refresh(t.Context(), id, "lab/", apiv1.RefreshRequest{
		Source:      new(apiv1.Source("inventory")),
		InventoryID: &imported.Inventory.ID,
	})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidRequest || refusal.Details()["field"] != "inventory_id" {
		t.Fatalf("refresh error = %v, want INVALID_REQUEST for inventory_id", err)
	}
	path, err := record.Path(t.Context(), id, "lab/")
	if err != nil || path.Observation != nil {
		t.Fatalf("path after refusal = (%+v, %v), want no observation", path, err)
	}
}

func scopedImportBucket(t *testing.T) (*v1Record, string) {
	t.Helper()
	record := openV1Record(t)
	id := record.offlineBucket(t, apiv1.CreateStorageRequest{
		URI: new("gs://fixture-gcs"),
	})
	return record, id
}

func TestUseImportedBucketPrefix(t *testing.T) {
	record, id := scopedImportBucket(t)
	whole := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	if err := record.ImportInUse(t.Context(), id, whole); err != nil {
		t.Fatalf("select whole listing: %v", err)
	}
	dataset := swathtest.BucketPrefixDataset(t, "a/b/", "gs://fixture-gcs/a/b/", true)
	imported, err := record.ImportListing(t.Context(), id, swathtest.Import{Location: dataset})
	if err != nil || imported.Inventory.InUse || imported.Inventory.UseError != nil {
		t.Fatalf("default import with whole listing = (%+v, %v), want record-only success", imported, err)
	}
	current, err := record.UpdateStorage(t.Context(), id, apiv1.StoragePatch{InventoryID: wire.Of(imported.Inventory.ID)})
	if err != nil || current.InventoryID == nil || *current.InventoryID != imported.Inventory.ID {
		t.Fatalf("select scoped listing = (%+v, %v)", current, err)
	}

	for _, path := range []string{"", "a/", "other/"} {
		_, err := record.Client.GetPathPatternsWithResponse(t.Context(), id, &apiv1.GetPathPatternsParams{Path: &path})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.HTTPStatus() != 409 ||
			refusal.Details()["reason"] != "outside_prefix" || refusal.Details()["path"] != path {
			t.Fatalf("summary of %q = %v, want outside_prefix", path, err)
		}
	}
	for _, path := range []string{"a/b/", "a/b/missing/"} {
		report, err := record.Client.GetPathPatternsWithResponse(t.Context(), id, &apiv1.GetPathPatternsParams{Path: &path})
		if err != nil {
			t.Fatalf("summary of %q: %v", path, err)
		}
		if report.JSON200 == nil || !*report.JSON200.Abstained ||
			report.JSON200.Subtree.FileCount == nil || *report.JSON200.Subtree.FileCount != 0 {
			t.Fatalf("summary of %q = %s, want zero files and no pattern", path, report.Body)
		}
	}

	for _, test := range []struct {
		path, reason string
	}{
		{"", "path"},
		{"a/", "outside_prefix"},
	} {
		_, err := record.Register(t.Context(), id, apiv1.CreatePathRequest{Path: test.path, Refresh: new(false)})
		if err != nil {
			t.Fatal(err)
		}
		_, err = record.Refresh(t.Context(), id, test.path, apiv1.RefreshRequest{Source: new(apiv1.Source("inventory"))})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) {
			t.Fatalf("refresh %q = %v, want %s", test.path, err, test.reason)
		}
		if test.path == "" {
			if refusal.Code() != apierr.CodeInvalidRequest || refusal.Details()["field"] != test.reason {
				t.Fatalf("refresh root = %v %v, want INVALID_REQUEST path", refusal.Code(), refusal.Details())
			}
		} else if refusal.HTTPStatus() != 409 || refusal.Details()["reason"] != test.reason {
			t.Fatalf("refresh ancestor = %v %v, want 409 outside_prefix", refusal.Code(), refusal.Details())
		}
	}
}

// TestPrefixImportYieldsToAWholeListingPutInUse imports a listing of one
// prefix, with none in use, and puts a whole listing in use before the import
// puts its own. The import then tries nothing: the whole listing stays in use,
// and the prefix's inventory has no use_error.
func TestPrefixImportYieldsToAWholeListingPutInUse(t *testing.T) {
	for _, moment := range []string{"before it reads the listing", "before its transaction"} {
		t.Run(moment, func(t *testing.T) {
			fixture := commitFixture{sendFixture: sendFixture{record: newWiredRecord(t)}}
			id := fixture.record.AddGCSBucket(t, "fixture-gcs")
			var whole any
			putWhole := func() {
				location := swathtest.Dataset(t, swathtest.GCSObjects)
				status, answer := fixture.record.Importing(t, id, map[string]any{"location": location})
				if inventory, _ := answer["inventory"].(map[string]any); status != http.StatusCreated || inventory["in_use"] != true {
					t.Fatalf("put the whole listing in use = %d %v", status, answer)
				}
				whole = answer["inventory"].(map[string]any)["id"]
			}
			store := eventStore{Store: fixture.record.store, inserted: putWhole}
			if moment == "before its transaction" {
				store.inserted, store.use = nil, func(context.Context) error { putWhole(); return nil }
			}
			held := fixture.record
			held.Handler = fixture.over(t, store, nil)

			prefix := swathtest.BucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)
			status, answer := held.Importing(t, id, map[string]any{"location": prefix})
			inventory, _ := answer["inventory"].(map[string]any)
			if status != http.StatusCreated || inventory["in_use"] != false || inventory["use_error"] != nil {
				t.Fatalf("import = %d %v, want it recorded, not in use, with no use_error", status, answer)
			}
			if _, bucket := fixture.record.Call(t, http.MethodGet, "/api/v1/storage/"+id, ""); whole == nil || bucket["inventory_id"] != whole {
				t.Fatalf("in use = %v, want the whole listing %v", bucket["inventory_id"], whole)
			}
		})
	}
}

// TestOlderImportKeepsTheListingInUse imports a listing that ended before the
// one in use, twice by its address. Neither import tries to use it, and
// updateStorage puts it in use.
func TestOlderImportKeepsTheListingInUse(t *testing.T) {
	record, id := scopedImportBucket(t)
	newer := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	if err := record.ImportInUse(t.Context(), id, newer); err != nil {
		t.Fatal(err)
	}
	older := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	swathtest.EditManifest(t, older, func(manifest map[string]any) {
		coverage := swathtest.Extension(manifest)["coverage"].(map[string]any)
		coverage["listing_started_at"], coverage["listing_finished_at"] = "2026-11-01T00:00:00Z", "2026-11-01T01:00:00Z"
	})
	swathtest.ServeS3(t, older)

	var inventory apiv1.InventoryID
	for _, created := range []bool{true, false} {
		imported, err := record.ImportListing(t.Context(), id, swathtest.Import{Location: "s3://datasets/run/"})
		if err != nil || imported.Created != created || imported.Inventory.InUse || imported.Inventory.UseError != nil {
			t.Fatalf("import of the older listing = (%+v, %v), want created %t, not in use, with no use_error", imported, err, created)
		}
		inventory = imported.Inventory.ID
	}
	updated, err := record.UpdateStorage(t.Context(), id, apiv1.StoragePatch{InventoryID: wire.Of(inventory)})
	if err != nil || updated.InventoryID == nil || *updated.InventoryID != inventory {
		t.Fatalf("explicit use = (%+v, %v), want %s in use", updated, err, inventory)
	}
}

// TestImportedReportIsCurrentThroughAnEarlierTime imports a store's own report,
// copied and left in place: it states one time, no lister's, is current through
// 48 hours before it, holds everything its source gave, and takes no live
// refresh.
func TestImportedReportIsCurrentThroughAnEarlierTime(t *testing.T) {
	const stated, through = "2026-11-24T00:00:00.000000000Z", "2026-11-22T00:00:00.000000000Z"
	report := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	swathtest.MakeReport(t, report, "gcs-inventory", stated)
	swathtest.ServeS3(t, report)

	for _, location := range []string{report, "s3://datasets/run/"} {
		record, id := scopedImportBucket(t)
		if _, err := record.Register(t.Context(), id, apiv1.CreatePathRequest{Path: "a/", Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
		imported, err := record.ImportListing(t.Context(), id, swathtest.Import{Location: location})
		if err != nil {
			t.Fatalf("import of %s = %v", location, err)
		}
		inventory := imported.Inventory
		if !inventory.InUse || inventory.Refreshable {
			t.Errorf("%s: in_use %t, refreshable %t, want in use and not refreshable", location, inventory.InUse, inventory.Refreshable)
		}
		result := inventory.Result
		if result.Coverage != apiv1.CoverageFull || result.ListingStartedAt != nil || result.ListingFinishedAt != nil || result.Report == nil {
			t.Fatalf("%s: result = %+v, want a report, full, with no listing times", location, result)
		}
		if got := swathtest.AsJSON(t, result.Report); got != `{"format":"gcs-inventory","reported_at":"`+stated+`"}` {
			t.Errorf("%s: report = %s", location, got)
		}
		wantTimes := func(what string, observed, current wire.Time) {
			t.Helper()
			if got := swathtest.AsJSON(t, []wire.Time{observed, current}); got != `["`+stated+`","`+through+`"]` {
				t.Errorf("%s: %s observed_at and current_through = %s, want %s and %s", location, what, got, stated, through)
			}
		}
		wantTimes("result", result.Report.ReportedAt, result.CurrentThrough)
		path, err := record.Path(t.Context(), id, "a/")
		if err != nil || path.Observation == nil || path.Observation.Coverage != apiv1.CoverageFull {
			t.Fatalf("%s: a/ = (%+v, %v), want a full observation", location, path, err)
		}
		wantTimes("observation", path.Observation.ObservedAt, path.Observation.CurrentThrough)
		entries, err := record.Entries(t.Context(), id, apiv1.ListEntriesParams{})
		if err != nil || entries.Listing.Coverage != apiv1.CoverageFull {
			t.Fatalf("%s: entries = (%+v, %v), want full", location, entries.Listing, err)
		}
		wantTimes("entries", entries.Listing.ObservedAt, entries.Listing.CurrentThrough)
		usage, err := record.Usage(t.Context(), id, apiv1.GetUsageParams{})
		if err != nil || usage.Coverage != apiv1.CoverageFull {
			t.Fatalf("%s: usage = (%+v, %v), want full", location, usage.Coverage, err)
		}
		wantTimes("usage", usage.ObservedAt, usage.CurrentThrough)
	}
}

// TestImportedReportWithUnreadPlacesIsTruncated imports, copied and left in
// place, a report whose list of the places it did not read was cut short.
func TestImportedReportWithUnreadPlacesIsTruncated(t *testing.T) {
	report := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	swathtest.MakeReport(t, report, "gcs-inventory", "2026-11-24T00:00:00Z")
	swathtest.EditManifest(t, report, func(manifest map[string]any) {
		swathtest.Extension(manifest)["coverage"].(map[string]any)["unread_truncated"] = true
	})
	swathtest.ServeS3(t, report)

	for _, location := range []string{report, "s3://datasets/run/"} {
		record, id := scopedImportBucket(t)
		imported, err := record.ImportListing(t.Context(), id, swathtest.Import{Location: location})
		if err != nil || imported.Inventory.Result.Coverage != apiv1.CoverageTruncated {
			t.Errorf("import of %s = (%+v, %v), want it truncated", location, imported.Inventory.Result, err)
		}
	}
}

// TestDefaultScopedImportDoesNotPrepareUseWithWholeSelected imports a listing of
// one prefix that no use takes, with one of the whole Bucket in use. A filtered
// one is recorded alone, with no use tried. One that ended early is refused for
// that.
func TestDefaultScopedImportDoesNotPrepareUseWithWholeSelected(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(coverage map[string]any)
		// cause is that of the refusal, and of the use_error; empty for no use_error.
		cause string
	}{
		{"filtered", func(coverage map[string]any) {
			coverage["filters"] = []any{map[string]any{"filter": "min_size", "value": "1"}}
		}, ""},
		{"incomplete", func(coverage map[string]any) { coverage["stop_reason"], coverage["complete"] = "max_keys", false }, "incomplete"},
	} {
		t.Run(test.name, func(t *testing.T) {
			record, id := scopedImportBucket(t)
			whole := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
			if err := record.ImportInUse(t.Context(), id, whole); err != nil {
				t.Fatal(err)
			}
			dataset := swathtest.BucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)
			swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
				test.edit(swathtest.Extension(manifest)["coverage"].(map[string]any))
			})

			imported, err := record.ImportListing(t.Context(), id, swathtest.Import{Location: dataset})
			if err != nil || !imported.Created || imported.Inventory.InUse {
				t.Fatalf("import with whole selected = (%+v, %v), want it recorded and not in use", imported, err)
			}
			if useError := imported.Inventory.UseError; (useError != nil) != (test.cause != "") || useError != nil && useError.Details["cause"] != test.cause {
				t.Errorf("use_error = %+v, want the cause %q, none when empty", useError, test.cause)
			}
			_, err = record.UpdateStorage(t.Context(), id, apiv1.StoragePatch{InventoryID: wire.Of(imported.Inventory.ID)})
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Details()["reason"] != "unreadable" {
				t.Fatalf("explicit use = %v, want unreadable refusal", err)
			}
			if cause, _ := refusal.Details()["cause"].(string); cause != test.cause {
				t.Errorf("explicit use has the cause %q, want %q", cause, test.cause)
			}
		})
	}
}

func TestAutomaticallySelectImportedBucketPrefix(t *testing.T) {
	record, id := scopedImportBucket(t)
	dataset := swathtest.BucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)
	imported, err := record.ImportListing(t.Context(), id, swathtest.Import{Location: dataset})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("default import without whole listing = (%+v, %v), want in use", imported, err)
	}
}
