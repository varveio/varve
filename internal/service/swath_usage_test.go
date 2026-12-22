// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
	"github.com/varveio/varve/internal/wire"
)

func usageClient(t *testing.T) (*v1Record, extid.StorageID) {
	t.Helper()

	selected, id, _ := usageRecord(t)
	return selected, id
}

// usageRecord is usageClient with the path of its database.
func usageRecord(t *testing.T) (*v1Record, extid.StorageID, string) {
	t.Helper()

	home := Home(t.TempDir())
	database := home.DatabasePath()
	selected := openV1RecordAt(t, home)

	return selected, storageIDOf(t, selected.swathTestBucket(t, "fixture-bucket")), database
}

func attachedUsageClient(t *testing.T) (*v1Record, extid.StorageID) {
	t.Helper()

	selected, id, database := usageRecord(t)
	if _, err := attachBucketHandle(context.Background(), database, id, swathFixture(t, s3Fixture)); err != nil {
		t.Fatal(err)
	}

	return selected, id
}

// allocated is a measure's space on disk, -1 when it has none.
func allocated(measure storage.SummaryMeasure) int64 {
	if measure.AllocatedBytes == nil {
		return -1
	}

	return *measure.AllocatedBytes
}

func TestSummarizeReadsTheAttachedRun(t *testing.T) {
	selected, id := attachedUsageClient(t)

	result, err := selected.backend.Explore.Summarize(context.Background(), id, "", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}

	if result.Subtree != (storage.SummaryMeasure{Files: 1109, SizeBytes: 606685}) {
		t.Fatalf("subtree = %+v", result.Subtree)
	}
}

func TestSummarizeJoinsRegistrations(t *testing.T) {
	ctx := context.Background()
	selected, id := attachedUsageClient(t)

	description := "Nested fixture"
	if _, err := selected.register(ctx, id.String(), apiv1.CreatePathRequest{Path: "a/c/", Description: wire.Of(description), Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}

	result, err := selected.backend.Explore.Summarize(ctx, id, "a/", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}

	if result.Subtree != (storage.SummaryMeasure{Files: 4, SizeBytes: 115}) {
		t.Fatalf("subtree = %+v", result.Subtree)
	}
	if result.Direct != (storage.SummaryMeasure{Files: 3, SizeBytes: 110}) {
		t.Fatalf("direct = %+v", result.Direct)
	}
	if len(result.Children) != 1 || result.Children[0].Path != "a/c/" {
		t.Fatalf("children = %+v", result.Children)
	}
	if len(result.Registered) != 1 {
		t.Fatalf("registered = %+v", result.Registered)
	}
	if own := result.Registered[0]; own.Path != "a/c/" || own.Description == nil || *own.Description != description || own.Own != (storage.SummaryMeasure{Files: 1, SizeBytes: 5}) {
		t.Fatalf("registered = %+v", own)
	}
}

func TestSummarizeRequiresAnAttachedInventory(t *testing.T) {
	selected, id := usageClient(t)

	_, err := selected.backend.Explore.Summarize(context.Background(), id, "", explore.UsageQuery{Depth: 1})

	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInventoryRequired {
		t.Fatalf("error = %v", err)
	}
}

func TestSummarizeOfAnUnknownBucketIsNotFound(t *testing.T) {
	selected, id := attachedUsageClient(t)
	unknown, err := extid.Parse("bk_00000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	id.ID = unknown

	_, err = selected.backend.Explore.Summarize(context.Background(), id, "", explore.UsageQuery{Depth: 1})

	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeBucketNotFound {
		t.Fatalf("error = %v", err)
	}
}

// TestFilesystemUsageCountsFiles summarizes a Filesystem's attached
// inventory: its files are the objects, and paths are component paths that
// registrations govern, a directory's and a file's alike.
func TestFilesystemUsageCountsFiles(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.inventoryFilesystemID(t)
	seedGroupInventory(t, selected.backend, id, localDatasetAt(t, localFixture, root))
	description := "Data"
	for _, path := range []string{"dir", "z.txt"} {
		if _, err := selected.register(ctx, id.String(), apiv1.CreatePathRequest{Path: path, Description: wire.Of(description), Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}

	whole, err := selected.backend.Explore.Summarize(ctx, id, "", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	// A file's space on disk is whole 4 KiB blocks in the fixture. The
	// root's subtree adds up the six files and the folder dir, and leaves
	// out the root's own blocks, since the listing has no row for them;
	// direct counts the files directly in it.
	if whole.Subtree.Files != 6 || allocated(whole.Subtree) != 28672 || whole.Subtree.UnmeasuredEntries != 1 || whole.Direct.Files != 3 || allocated(whole.Direct) != 12288 {
		t.Fatalf("subtree %d files on %d bytes leaving out %d, direct %d on %d, want 6 files on 28672 leaving out the root, 3 on 12288 directly",
			whole.Subtree.Files, allocated(whole.Subtree), whole.Subtree.UnmeasuredEntries, whole.Direct.Files, allocated(whole.Direct))
	}
	if len(whole.Classes) != 0 {
		t.Fatalf("classes = %+v, want none", whole.Classes)
	}
	children := map[string]explore.SummaryChild{}
	for _, child := range whole.Children {
		children[child.Path] = child
	}
	if dir := children["dir"]; dir.Subtree.Files != 2 || allocated(dir.Subtree) != 8192 {
		t.Fatalf("child dir = %+v, want 2 files on 8192 bytes", dir)
	}
	owners := map[string]explore.SummaryRegistered{}
	for _, row := range whole.Registered {
		owners[row.Path] = row
	}
	for path, want := range map[string][2]int64{"dir": {2, 8192}, "z.txt": {1, 4096}} {
		row := owners[path]
		if row.Own.Files != want[0] || allocated(row.Own) != want[1] || row.Description == nil || *row.Description != description {
			t.Fatalf("registered %s = %+v, want %d files on %d bytes, described", path, row, want[0], want[1])
		}
	}

	nested, err := selected.backend.Explore.Summarize(ctx, id, "dir", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(nested.Children) != 1 || nested.Children[0].Path != "dir/nested" || allocated(nested.Children[0].Subtree) != 4096 {
		t.Fatalf("children of dir %+v, want dir/nested on 4096 bytes", nested.Children)
	}
}

// TestFilesystemUsageRefusesNamesOnly refuses a listing without file sizes,
// which browses but cannot be summed, and keeps it attached.
func TestFilesystemUsageRefusesNamesOnly(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.inventoryFilesystemID(t)
	seedGroupInventory(t, selected.backend, id, localDatasetAt(t, localNamesFixture, root))

	_, err := selected.backend.Explore.Summarize(ctx, id, "", explore.UsageQuery{Depth: 1})
	if !hasCode(err, apierr.CodeNotImplemented) {
		t.Fatalf("usage report of a names-only listing = %v, want NOT_IMPLEMENTED", err)
	}
	if _, err := selected.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100}); err != nil {
		t.Fatalf("browse after the refused usage report = %v", err)
	}
}

// TestFilesystemInventoryWithUnreadEntries attaches a Filesystem listing that
// could not read an entry: it is browsed and summarized, and every page and
// the usage report say how many entries are missing.
func TestFilesystemInventoryWithUnreadEntries(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	home := selected.home
	id, root := selected.inventoryFilesystemID(t)
	dataset := localDatasetAt(t, localFixture, root)
	editManifest(t, dataset, func(manifest map[string]any) {
		swathExtension(manifest)["coverage"].(map[string]any)["complete"] = false
		swathExtension(manifest)["coverage"].(map[string]any)["unreadable"] = 1
	})
	seedGroupInventory(t, selected.backend, id, dataset)

	for _, limit := range []int{1, 100} {
		page, err := selected.backend.Explore.ListEntries(ctx, id, "dir", explore.EntriesRequest{Limit: limit})
		if err != nil || len(page.Items) == 0 || page.UnreadEntries != 1 {
			t.Fatalf("page of %d = (%+v, %v), want rows and one unread entry", limit, page, err)
		}
	}

	summary, err := selected.backend.Explore.Summarize(ctx, id, "", explore.UsageQuery{Depth: 1})
	if err != nil || summary.UnreadEntries != 1 || summary.Subtree.Files != 6 {
		t.Fatalf("usage report = (%v, %v, %+v), want 6 files and 1 unread entry", summary.UnreadEntries, err, summary.Subtree)
	}

	backend, closeRecord, err := OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer closeRecord()
	v1, err := apiclient.Local(NewAPIHandler(backend))
	if err != nil {
		t.Fatal(err)
	}
	response, err := v1.GetUsageWithResponse(t.Context(), id.String(), &apiv1.GetUsageParams{Path: new("dir")})
	if err != nil {
		t.Fatal(err)
	}
	if body := response.JSON200; body == nil || body.UnreadEntries != 1 || body.Coverage != apiv1.CoverageTruncated {
		t.Fatalf("v1 usage report = %s, want truncated with 1 unread entry", response.Body)
	}
}

// TestFilesystemInventorySpace keeps the space a Filesystem listing measured
// for its filesystem with the attached inventory, and nothing for a listing
// without it.
func TestFilesystemInventorySpace(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.inventoryFilesystemID(t)
	unmeasured := localDatasetAt(t, localFixture, root)
	editManifest(t, unmeasured, func(manifest map[string]any) { delete(swathExtension(manifest), "filesystem") })
	seedGroupInventory(t, selected.backend, id, unmeasured)
	read, attached, err := selected.store.GetInventoryHandle(ctx, id)
	if err != nil || !attached || read.Space != nil {
		t.Fatalf("filesystem without a measurement = (%+v, %v), want an inventory with no space", read, err)
	}

	dataset := localDatasetAt(t, localFixture, root)
	editManifest(t, dataset, func(manifest map[string]any) {
		swathExtension(manifest)["filesystem"] = map[string]any{
			"total_bytes":     994610155520,
			"free_bytes":      185973387264,
			"available_bytes": 180000000000,
			"measured_at":     "2026-11-13T13:44:48Z",
		}
	})
	seedGroupInventory(t, selected.backend, id, dataset)
	want := usage.FilesystemSpace{TotalBytes: 994610155520, FreeBytes: 185973387264, AvailableBytes: 180000000000, MeasuredAt: time.Date(2026, 11, 13, 13, 44, 48, 0, time.UTC)}

	read, attached, err = selected.store.GetInventoryHandle(ctx, id)
	if err != nil || !attached || read.Space == nil {
		t.Fatalf("filesystem = (%+v, %v), want its inventory's space", read, err)
	}
	stored := *read.Space
	if !stored.MeasuredAt.Equal(want.MeasuredAt) {
		t.Fatalf("stored measurement time = %v, want %v", stored.MeasuredAt, want.MeasuredAt)
	}
	stored.MeasuredAt = want.MeasuredAt
	if stored != want {
		t.Fatalf("stored space = %+v, want %+v", stored, want)
	}
}

// TestBucketInventoryKeepsNoFilesystemSpace attaches a Bucket listing whose
// manifest carries a filesystem measurement: only a Filesystem's listing
// describes a filesystem, so the Bucket's inventory reports none.
func TestBucketInventoryKeepsNoFilesystemSpace(t *testing.T) {
	ctx := context.Background()
	home := Home(t.TempDir())
	database := home.DatabasePath()
	selected := openV1RecordAt(t, home)
	id := storageIDOf(t, selected.swathTestBucket(t, "fixture-bucket"))
	directory := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	editManifest(t, directory, func(manifest map[string]any) {
		swathExtension(manifest)["filesystem"] = map[string]any{"total_bytes": 1000, "free_bytes": 10, "available_bytes": 10, "measured_at": "2026-11-13T13:44:48Z"}
	})
	if _, err := attachBucketHandle(ctx, database, id, directory); err != nil {
		t.Fatal(err)
	}

	inventory, attached, err := selected.store.GetInventoryHandle(ctx, id)
	if err != nil || !attached || inventory.Space != nil {
		t.Fatalf("inventory = (%+v, %v, %v), want one with no filesystem space", inventory, attached, err)
	}
}

// TestUsageRefusesSwathsInvalidRow maps swath's refusal of a negative
// size to INVALID_REQUEST with the re-attach recovery, as an inventory the
// usage report cannot count.
func TestUsageRefusesSwathsInvalidRow(t *testing.T) {
	negative := &reader.SemanticError{Kind: reader.KindRow, Column: "size", Err: errors.New("negative")}
	err := usageFailure(context.Background(), fmt.Errorf("%w: %w", listing.ErrInvalidPage, negative))

	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest || !strings.HasSuffix(err.Error(), "; re-attach a Swath dataset") {
		t.Fatalf("usage report failure = %v, want INVALID_REQUEST with the re-attach recovery", err)
	}
}

func TestSummarizeEstimatesAnS3BucketsStorageCost(t *testing.T) {
	selected, id := attachedUsageClient(t)

	result, err := selected.backend.Explore.Summarize(context.Background(), id, "", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}

	if result.Pricing == nil || result.Pricing.Service != "aws-s3" || result.Pricing.Region != "us-east-1" || len(result.Pricing.Dimensions) != 0 {
		t.Fatalf("pricing = %+v", result.Pricing)
	}

	// The fixture holds one archive object of 1000 bytes, billed 40 KiB more,
	// one infrequent-access object of 10 bytes, billed as 128 KiB, and one
	// object with no storage class, which is unpriced.
	billable := map[string]int64{}
	var unpriced objprice.Estimate
	for _, class := range result.Classes {
		if class.Class == "" {
			unpriced = class.Cost
			continue
		}
		if class.Cost.MonthlyUSD == nil {
			t.Fatalf("class %s is unpriced: %+v", class.Class, class.Cost)
		}
		billable[class.Class] = class.Cost.BillableBytes
	}
	if unpriced.MonthlyUSD != nil || unpriced.UnpricedObjects != 1 || unpriced.UnpricedBytes != 3 {
		t.Fatalf("classless row = %+v, want 1 unpriced object of 3 bytes", unpriced)
	}
	if billable["STANDARD"] != 605672 || billable["STANDARD_IA"] != 131072 || billable["GLACIER"] != 41960 {
		t.Fatalf("billable bytes = %v", billable)
	}

	total := result.Cost
	if total == nil || total.MonthlyUSD == nil || total.BillableBytes != 605672+131072+41960 || total.UnpricedObjects != 1 || total.UnpricedBytes != 3 {
		t.Fatalf("total estimate = %+v", total)
	}

	// The total is the classes' unrounded sum, rounded once.
	region := "us-east-1"
	prices, err := objprice.S3(&region, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := prices.Class("STANDARD", 1106, 605672, 605672).
		Plus(prices.Class("STANDARD_IA", 1, 10, 131072)).
		Plus(prices.Class("GLACIER", 1, 1000, 1000))
	if objprice.FormatUSD(total.MonthlyUSD) != objprice.FormatUSD(want.MonthlyUSD) {
		t.Fatalf("total monthly_usd = %s, want %s", objprice.FormatUSD(total.MonthlyUSD), objprice.FormatUSD(want.MonthlyUSD))
	}
}

func TestSummarizeEstimatesEachFolder(t *testing.T) {
	selected, id := attachedUsageClient(t)

	result, err := selected.backend.Explore.Summarize(context.Background(), id, "", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}

	region := "us-east-1"
	prices, err := objprice.S3(&region, nil)
	if err != nil {
		t.Fatal(err)
	}
	// a/ holds three STANDARD objects of 105 bytes and one STANDARD_IA object
	// of 10 bytes, billed as 128 KiB.
	want := prices.Class("STANDARD", 3, 105, 105).Plus(prices.Class("STANDARD_IA", 1, 10, 131072))
	for _, child := range result.Children {
		if child.Path != "a/" {
			continue
		}
		if child.Cost == nil || !sameEstimate(*child.Cost, want) || child.Cost.BillableBytes != 105+131072 {
			t.Fatalf("a/ estimate = %+v, want %+v", child.Cost, want)
		}
		return
	}
	t.Fatalf("children = %+v, want a/", result.Children)
}

func TestGetFilesystemUsageMeasures(t *testing.T) {
	ctx := t.Context()
	selected := openV1Record(t)
	home := selected.home
	id, root := selected.inventoryFilesystemID(t)
	for _, path := range []string{"dir", "dir/nested"} {
		if _, err := selected.register(ctx, id.String(), apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}

	backend, closeBackend, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeBackend() })
	client, err := apiclient.Local(NewAPIHandler(backend))
	if err != nil {
		t.Fatal(err)
	}
	seedGroupInventory(t, selected.backend, id, localDatasetAt(t, localFixture, root))
	path := "dir"
	params := &apiv1.GetUsageParams{Path: &path}
	response, err := client.GetUsageWithResponse(ctx, id.String(), params)
	if err != nil {
		t.Fatal(err)
	}
	got := response.JSON200
	measure := func(count, length, blocks int64) apiv1.Measure {
		return apiv1.Measure{FileCount: &count, SizeBytes: &length, AllocatedBytes: &blocks}
	}
	direct := measure(1, 10, 4096)
	nested := measure(1, 100, 4096)
	subtree := measure(2, 110, 8192)
	children := []apiv1.UsageChild{{Path: new("dir/nested"), DisplayName: "nested", Kind: apiv1.EntryKindDirectory, Subtree: nested, Children: []apiv1.UsageChild{}}}
	// Registered paths rank by their own space on disk: one block each, so
	// by path, though dir/nested's own file is the longer.
	registered := []apiv1.UsageRegisteredPath{
		{Path: "dir", Own: direct, Subtree: subtree},
		{Path: "dir/nested", Own: nested, Subtree: nested},
	}
	if got == nil || got.EstimatedStorageCost != nil || got.Pricing != nil || len(got.Classes) != 0 {
		t.Fatalf("usage report = %s", response.Body)
	}
	gotDirect := apiv1.Measure{FileCount: got.Direct.FileCount, SizeBytes: got.Direct.SizeBytes, AllocatedBytes: got.Direct.AllocatedBytes}
	if got.Direct.EstimatedStorageCost != nil || !strings.Contains(string(response.Body), `"direct":{"allocated_bytes":4096,"estimated_storage_cost":null,`) ||
		!reflect.DeepEqual(got.Subtree, subtree) || !reflect.DeepEqual(gotDirect, direct) ||
		!reflect.DeepEqual(got.Children, children) || !reflect.DeepEqual(got.Registered, registered) ||
		!reflect.DeepEqual(got.Unregistered, measure(0, 0, 0)) {
		t.Fatalf("usage report = %s", response.Body)
	}

	analysisParams := &apiv1.GetUsageParams{Path: &path, Include: &[]apiv1.UsagePart{apiv1.UsagePartSizeBands}}
	analysis, err := client.GetUsageWithResponse(ctx, id.String(), analysisParams)
	if err != nil {
		t.Fatal(err)
	}
	if analysis.JSON200 == nil {
		t.Fatalf("analysis = %s", analysis.Body)
	}
	withBands := *analysis.JSON200
	withBands.SizeBands = nil
	if !reflect.DeepEqual(withBands, *got) {
		t.Fatalf("analysis = %s, usage report = %s", analysis.Body, response.Body)
	}

	bands := analysis.JSON200.SizeBands
	if bands == nil {
		t.Fatalf("missing size bands in analysis = %s", analysis.Body)
	}
	var files, length int64
	for _, band := range *bands {
		if band.Subtree.FileCount == nil || band.Subtree.SizeBytes == nil {
			t.Fatalf("size band %q lacks a count or length: %s", band.Label, analysis.Body)
		}
		files += *band.Subtree.FileCount
		length += *band.Subtree.SizeBytes
	}
	if files != *got.Subtree.FileCount || length != *got.Subtree.SizeBytes {
		t.Fatalf("size bands count %d files of %d bytes, want %d files of %d bytes", files, length, *got.Subtree.FileCount, *got.Subtree.SizeBytes)
	}

	seedGroupInventory(t, selected.backend, id, localDatasetAt(t, localNamesFixture, root))
	_, err = client.GetUsageWithResponse(ctx, id.String(), params)
	if !hasCode(err, apierr.CodeNotImplemented) {
		t.Fatalf("names-only usage report = %v", err)
	}

	_, err = client.GetUsageWithResponse(ctx, id.String(), analysisParams)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeNotImplemented || failure.HTTPStatus() != http.StatusNotImplemented {
		t.Fatalf("names-only analysis = %v, want 501 NOT_IMPLEMENTED", err)
	}
}
