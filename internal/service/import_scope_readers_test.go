// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/varveio/swath/command"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

func TestScopedBucketEmptyAncestor(t *testing.T) {
	record, id := scopedImportBucket(t)
	const scope = "a/b/"
	dataset := swathtest.BucketPrefixDataset(t, scope, "gs://fixture-gcs/"+scope, true)
	imported, err := record.ImportInventory(t.Context(), id, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil {
		t.Fatal(err)
	}
	if !imported.Inventory.InUse {
		t.Fatal("scoped listing was not put in use")
	}

	t.Run("usage", func(t *testing.T) {
		got, err := record.Usage(t.Context(), id, apiv1.GetUsageParams{Path: new("a/")})
		if err != nil || got.Kind == nil || *got.Kind != apiv1.EntryKindPrefix ||
			got.Coverage != apiv1.CoverageTruncated || got.UnreadEntriesOnly != nil ||
			got.Subtree.FileCount != nil || got.Subtree.SizeBytes != nil ||
			len(got.Children) != 1 || got.Children[0].Path == nil || *got.Children[0].Path != scope {
			t.Fatalf("empty ancestor usage report = %+v, %v, want one prefix child and unknown figures", got, err)
		}
	})

	t.Run("depth zero and empty scope", func(t *testing.T) {
		ancestor, err := record.Usage(t.Context(), id, apiv1.GetUsageParams{Path: new("a/"), Depth: new(0)})
		if err != nil || ancestor.Coverage != apiv1.CoverageTruncated || len(ancestor.Children) != 0 {
			t.Errorf("depth-zero ancestor = %+v, %v, want truncated coverage and no children", ancestor, err)
		}

		scoped, err := record.Usage(t.Context(), id, apiv1.GetUsageParams{Path: new(scope)})
		if err != nil || scoped.Kind != nil || scoped.Coverage != apiv1.CoverageFull ||
			scoped.Subtree.FileCount == nil || *scoped.Subtree.FileCount != 0 ||
			scoped.Subtree.SizeBytes == nil || *scoped.Subtree.SizeBytes != 0 {
			t.Errorf("empty scope = %+v, %v, want full coverage and measured zeroes", scoped, err)
		}
	})

	t.Run("outside prefix and object", func(t *testing.T) {
		for _, path := range []string{"a/b-old/", "a/b"} {
			_, err := record.Usage(t.Context(), id, apiv1.GetUsageParams{Path: &path})
			assertOutsideScope(t, err, id, imported.Inventory.ID, scope, path)
		}
	})

	t.Run("outside analysis", func(t *testing.T) {
		path := "a/b-old/"
		_, err := record.Client.GetUsageWithResponse(t.Context(), id, &apiv1.GetUsageParams{Path: &path, Include: &swathtest.EveryPart})
		assertOutsideScope(t, err, id, imported.Inventory.ID, scope, path)
	})

	t.Run("ancestor entries", func(t *testing.T) {
		for _, check := range []struct{ path, child string }{{"", "a/"}, {"a/", scope}} {
			page, err := record.Entries(t.Context(), id, apiv1.ListEntriesParams{Path: &check.path})
			if err != nil || len(page.Items) != 1 || page.Items[0].Path == nil || *page.Items[0].Path != check.child ||
				page.Total != nil || page.NextCursor != nil || page.Listing.Coverage != apiv1.CoverageTruncated ||
				page.Listing.UnreadEntriesOnly != nil || len(page.Warnings) != 0 {
				t.Errorf("entries at %q = %+v, %v, want one child and truncated coverage", check.path, page, err)
				continue
			}
			if (page.Items[0].Subtree != nil) != (check.child == scope) {
				t.Errorf("entry %q subtree = %+v, want figures only at scope", check.child, page.Items[0].Subtree)
			}
		}
	})

	t.Run("outside entries", func(t *testing.T) {
		for _, path := range []string{"a/b-old/", "a/b"} {
			_, err := record.Entries(t.Context(), id, apiv1.ListEntriesParams{Path: &path})
			assertOutsideScope(t, err, id, imported.Inventory.ID, scope, path)
		}
	})
}

func assertOutsideScope(t *testing.T, err error, id, inventory, scope, path string) {
	t.Helper()
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.HTTPStatus() != 409 || refusal.Code() != apierr.CodeInventoryNotUsable ||
		refusal.Details()["reason"] != "outside_prefix" || refusal.Details()["storage_id"] != id ||
		refusal.Details()["inventory_id"] != inventory || refusal.Details()["scope_prefix"] != scope ||
		refusal.Details()["path"] != path {
		t.Errorf("%q error = %v, want outside_prefix with inventory details", path, err)
	}
}

func TestScopedBucketZeroByteObject(t *testing.T) {
	record := openV1Record(t)
	bucket, err := record.AddStorage(t.Context(), apiv1.CreateStorageRequest{
		Slug: new("archive"), Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: swathtest.NewStorageSettings(apiv1.NewGCSBucket{Bucket: "fixture-gcs"}), LiveListing: new(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := bucket.Storage.ID
	for path, group := range map[string]string{"": "ancestor", "lab-old/": "outside", "lab/missing/": "inside"} {
		if _, err := record.Register(t.Context(), id, apiv1.CreatePathRequest{
			Path: path, Tags: wire.Of(map[string]*string{"team": &group}), Refresh: new(false),
		}); err != nil {
			t.Fatal(err)
		}
	}

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/storage/v1/b/fixture-gcs" {
			fmt.Fprint(w, `{"kind":"storage#bucket","name":"fixture-gcs"}`)
			return
		}
		if r.URL.Query().Get("prefix") != "lab/" {
			t.Errorf("listing prefix = %q, want lab/", r.URL.Query().Get("prefix"))
		}
		fmt.Fprint(w, `{"kind":"storage#objects","items":[{"name":"lab/empty","bucket":"fixture-gcs","size":"0","updated":"2026-11-20T00:00:00Z","storageClass":"STANDARD","generation":"1700000000000000","etag":"fixture"}]}`)
	}))
	defer provider.Close()
	dataset := filepath.Join(t.TempDir(), "listing")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := command.List(ctx, command.ListOptions{Source: "gs://fixture-gcs/lab/", Output: dataset, Connection: &source.Options{Endpoint: provider.URL, Anonymous: true}}); err != nil {
		t.Fatal(err)
	}

	if err := record.ImportInUse(t.Context(), id, dataset); err != nil {
		t.Fatal(err)
	}

	t.Run("usage report figures", func(t *testing.T) {
		got, err := record.Usage(t.Context(), id, apiv1.GetUsageParams{})
		if err != nil || got.Subtree.FileCount == nil || *got.Subtree.FileCount != 1 ||
			got.Subtree.SizeBytes != nil || got.Subtree.AllocatedBytes != nil ||
			len(got.Children) != 1 || got.Children[0].Subtree.SizeBytes != nil || got.Direct.FileCount != nil {
			t.Errorf("root usage report = %+v, %v, want 1 file and unknown sizes", got, err)
		}
		scoped, err := record.Usage(t.Context(), id, apiv1.GetUsageParams{Path: new("lab/")})
		if err != nil || scoped.Subtree.FileCount == nil || *scoped.Subtree.FileCount != 1 ||
			scoped.Subtree.SizeBytes == nil || *scoped.Subtree.SizeBytes != 0 || scoped.Coverage != apiv1.CoverageFull {
			t.Errorf("scope usage report = %+v, %v, want 1 file and measured zero bytes", scoped, err)
		}
	})

	t.Run("object and entries inside scope", func(t *testing.T) {
		object, err := record.Usage(t.Context(), id, apiv1.GetUsageParams{Path: new("lab/empty")})
		if err != nil || object.Entry == nil || object.Entry.SizeBytes == nil || *object.Entry.SizeBytes != 0 {
			t.Errorf("exact object = %+v, %v, want a zero-byte object", object, err)
		}
		page, err := record.Entries(t.Context(), id, apiv1.ListEntriesParams{Path: new("lab/")})
		if err != nil || page.Total == nil || *page.Total != 1 || page.Listing.Coverage != apiv1.CoverageFull ||
			len(page.Items) != 1 || page.Items[0].Path == nil || *page.Items[0].Path != "lab/empty" {
			t.Errorf("scope entries = %+v, %v, want the one measured object", page, err)
		}
	})

	t.Run("analysis figures", func(t *testing.T) {
		response, err := record.Client.GetUsageWithResponse(t.Context(), id, &apiv1.GetUsageParams{Include: &swathtest.EveryPart})
		if err != nil {
			t.Fatal(err)
		}
		got := response.JSON200
		if got == nil || got.Coverage != apiv1.CoverageTruncated ||
			len(got.Children) != 1 || got.Unfiltered == nil || got.Unfiltered.FileCount == nil ||
			*got.Unfiltered.FileCount != 1 || got.Unfiltered.SizeBytes != nil || got.Timeline == nil || got.Timeline.Older.FileCount != nil {
			t.Fatalf("ancestor analysis = %s, want one child and lower bounds or nulls", response.Body)
		}
	})

	t.Run("groups not counted", func(t *testing.T) {
		result, err := record.Query(t.Context(), apiv1.PathQuery{
			Filter:  &apiv1.PathFilter{StorageIds: new([]string{id})},
			GroupBy: new([]apiv1.Key{"team"}), Include: new([]apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups}),
		})
		if err != nil {
			t.Fatal(err)
		}
		// A listing of one prefix counts no stored totals (analyzeInventory,
		// outside_prefix): no path of the Bucket has a figure to add.
		rows := result.Groups["team"].Values
		if len(rows) != 3 {
			t.Fatalf("groups = %+v, want three tagged groups", rows)
		}
		for _, row := range rows {
			if row.FileCount != nil || row.WithoutStoredTotalsCount != row.PathCount || row.UnobservedCount != 0 || row.CostUnknownCount != row.PathCount {
				t.Errorf("group = %+v, want no count and every path uncounted", row)
			}
		}
	})
}

func TestScopedFilesystemReaders(t *testing.T) {
	record := openV1Record(t)
	root := t.TempDir()
	disk := record.AddFilesystem(t, root)
	if err := os.MkdirAll(filepath.Join(root, "lab"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "lab", "file"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	const scope = "lab"
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: root, Output: dataset, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}
	swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
		swathtest.Extension(manifest)["scope"] = map[string]any{"kind": "prefix", "prefix": scope + "/"}
	})
	if err := record.ImportInUse(t.Context(), disk.ID, dataset); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, scope, "file")); err != nil {
		t.Fatal(err)
	}

	t.Run("entries", func(t *testing.T) {
		for _, check := range []struct {
			path, child         string
			truncated, measured bool
		}{
			{"", scope, true, true},
			{scope, scope + "/file", false, false},
		} {
			page, err := record.Entries(t.Context(), disk.ID, apiv1.ListEntriesParams{Path: &check.path})
			if err != nil || len(page.Items) != 1 || page.Items[0].Path == nil || *page.Items[0].Path != check.child ||
				(page.Listing.Coverage == apiv1.CoverageTruncated) != check.truncated {
				t.Errorf("entries at %q = %+v, %v, want one scoped child %q", check.path, page, err, check.child)
				continue
			}
			if (page.Items[0].Subtree != nil) != check.measured {
				t.Errorf("subtree for %q = %+v, measured = %t", check.child, page.Items[0].Subtree, check.measured)
			}
		}
	})

	t.Run("usage", func(t *testing.T) {
		for _, path := range []string{"", scope} {
			got, err := record.Usage(t.Context(), disk.ID, apiv1.GetUsageParams{Path: &path})
			if err != nil || got.Kind == nil || *got.Kind != apiv1.EntryKindDirectory ||
				got.Subtree.FileCount == nil || *got.Subtree.FileCount != 1 ||
				got.Subtree.SizeBytes == nil || *got.Subtree.SizeBytes != 4 ||
				(got.Coverage == apiv1.CoverageTruncated) != (path == "") {
				t.Errorf("usage report at %q = %+v, %v, want one file of 4 bytes", path, got, err)
			}
		}
	})
}

func TestFolderRootedFilesystemReaders(t *testing.T) {
	record := openV1Record(t)
	root := t.TempDir()
	disk := record.AddFilesystem(t, root)
	const scope = "a/lab"
	const nested = scope + "/nested"
	folder := filepath.Join(root, filepath.FromSlash(scope))
	if err := os.MkdirAll(filepath.Join(folder, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file", "nested/file"} {
		if err := os.WriteFile(filepath.Join(folder, filepath.FromSlash(name)), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for path, group := range map[string]string{"a": "ancestor", scope: "scope", nested: "nested", "a/lab-old": "outside"} {
		if _, err := record.Register(t.Context(), disk.ID, apiv1.CreatePathRequest{
			Path: path, Tags: wire.Of(map[string]*string{"team": &group}), Refresh: new(false),
		}); err != nil {
			t.Fatal(err)
		}
	}
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: folder, Output: dataset, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}
	imported, err := record.ImportInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("folder import in use = %t, err = %v", imported.Inventory.InUse, err)
	}
	for _, name := range []string{"file", "nested/file"} {
		if err := os.Remove(filepath.Join(folder, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("entries", func(t *testing.T) {
		for _, check := range []struct {
			path, first, last string
			count             int64
		}{
			{"", "a", "a", 0},
			{"a", scope, scope, 2},
			{scope, scope + "/file", nested, 1},
			{nested, nested + "/file", nested + "/file", 0},
		} {
			page, err := record.Entries(t.Context(), disk.ID, apiv1.ListEntriesParams{Path: &check.path})
			var paths []string
			for _, item := range page.Items {
				if item.Path != nil {
					paths = append(paths, *item.Path)
				}
			}
			want := []string{check.first}
			if check.last != check.first {
				want = append(want, check.last)
			}
			if err != nil || !slices.Equal(paths, want) {
				t.Errorf("entries at %q = %v, %v, want %v", check.path, paths, err, want)
				continue
			}
			if check.path == "" || check.path == "a" {
				if page.Listing.Coverage != apiv1.CoverageTruncated || page.Listing.UnreadEntriesOnly != nil ||
					page.Total != nil || page.NextCursor != nil || len(page.Warnings) != 0 {
					t.Errorf("entries at %q: want truncated one-child page without a total, cursor, or warnings", check.path)
				}
			} else if page.Listing.Coverage != apiv1.CoverageFull || page.Total == nil || *page.Total != int64(len(want)) {
				t.Errorf("entries at %q: want full coverage and a measured total of %d", check.path, len(want))
			}

			subtree := page.Items[len(page.Items)-1].Subtree
			if check.count == 0 && subtree != nil {
				t.Errorf("entries at %q: want no subtree, got %+v", check.path, subtree)
			}
			if check.count > 0 {
				if subtree == nil || subtree.FileCount != check.count || subtree.SizeBytes == nil || *subtree.SizeBytes != 4*check.count {
					t.Errorf("entries at %q: want subtree of %d files of 4 bytes each, got %+v", check.path, check.count, subtree)
				}
			}
			if check.last == scope && (subtree == nil || subtree.AllocatedBytes == nil || subtree.UnmeasuredEntries != 1) {
				t.Errorf("listed folder subtree = %s, want the listed sum and one unmeasured entry", swathtest.AsJSON(t, subtree))
			}
		}
	})

	t.Run("usage report and analysis", func(t *testing.T) {
		page, err := record.Entries(t.Context(), disk.ID, apiv1.ListEntriesParams{Path: new(scope)})
		if err != nil || len(page.Items) != 2 || page.Items[0].Entry == nil || page.Items[1].Subtree == nil {
			t.Fatalf("entries at %q: want the file and nested directory, got %+v, %v", scope, page.Items, err)
		}

		var known int64
		for _, size := range []*int64{page.Items[0].Entry.AllocatedBytes, page.Items[1].Subtree.AllocatedBytes} {
			if size != nil {
				known += *size
			}
		}

		for _, path := range []string{"", "a", scope, nested} {
			want := int64(2)
			if path == nested {
				want = 1
			}
			got, err := record.Usage(t.Context(), disk.ID, apiv1.GetUsageParams{Path: &path})
			if err != nil || got.Subtree.FileCount == nil || *got.Subtree.FileCount != want ||
				got.Subtree.SizeBytes == nil || *got.Subtree.SizeBytes != 4*want ||
				got.Kind == nil || *got.Kind != apiv1.EntryKindDirectory ||
				(got.Coverage == apiv1.CoverageTruncated) != (path == "" || path == "a") {
				t.Errorf("usage report at %q: want %d files of 4 bytes each and directory coverage, err = %v, coverage = %q", path, want, err, got.Coverage)
			}
			// The listing has no row for the folder it starts at, whose
			// blocks are left out of the space on disk of the files; the
			// Filesystem's root above it is of no listing (Measure).
			unmeasured := int64(1)
			if path == nested {
				unmeasured = 0
			}
			allocated := got.Subtree.AllocatedBytes
			if path == scope && (allocated == nil || *allocated != known) {
				t.Errorf("usage at %q: allocated_bytes = %s, want the listed sum %d", path, swathtest.AsJSON(t, allocated), known)
			}
			if path == nested && allocated == nil {
				t.Errorf("usage at %q: allocated_bytes is null for a listed directory", path)
			}
			if got.Subtree.UnmeasuredEntries != unmeasured {
				t.Errorf("usage at %q: unmeasured_entries = %d, want %d", path, got.Subtree.UnmeasuredEntries, unmeasured)
			}
			if path == "" || path == "a" {
				if (allocated == nil) != (known == 0) || allocated != nil && *allocated != known {
					t.Errorf("usage above scope at %q: got %s with coverage %q, want the partial lower bound from %d listed bytes", path, swathtest.AsJSON(t, got.Subtree), got.Coverage, known)
				}
				child := "a"
				if path == "a" {
					child = scope
				}
				if len(got.Children) != 1 || got.Children[0].Path == nil || *got.Children[0].Path != child {
					t.Errorf("usage report at %q: want only child %q, got %+v", path, child, got.Children)
				}
			}
			response, err := record.Client.GetUsageWithResponse(t.Context(), disk.ID, &apiv1.GetUsageParams{Path: &path, Include: &swathtest.EveryPart})
			if err != nil {
				t.Fatal(err)
			}
			if got := response.JSON200; got == nil || got.Subtree.FileCount == nil || *got.Subtree.FileCount != want {
				t.Errorf("analysis at %q: want %d files", path, want)
			}
		}
	})

	// The listing has no row for the folder itself: every answer at the
	// folder gives the sum of what the listing records and counts the
	// folder's own entry as unmeasured.
	t.Run("one figure at the folder", func(t *testing.T) {
		receipt := imported.Inventory.Result
		report, usageErr := record.Usage(t.Context(), disk.ID, apiv1.GetUsageParams{Path: new(scope)})
		page, entriesErr := record.Entries(t.Context(), disk.ID, apiv1.ListEntriesParams{Path: new("a")})
		registered, pathErr := record.Path(t.Context(), disk.ID, scope)
		if receipt == nil || usageErr != nil || entriesErr != nil || len(page.Items) != 1 || page.Items[0].Subtree == nil ||
			pathErr != nil || registered.Observation == nil || registered.Observation.Subtree == nil {
			t.Fatalf("receipt %s, usage %v, entries %v, path %v: want each answer at %q", swathtest.AsJSON(t, receipt), usageErr, entriesErr, pathErr, scope)
		}

		entry := page.Items[0].Subtree
		stored := registered.Observation.Subtree
		answers := map[string]struct {
			allocated  *int64
			unmeasured int64
		}{
			"receipt": {receipt.AllocatedBytes, receipt.UnmeasuredEntries},
			"usage":   {report.Subtree.AllocatedBytes, report.Subtree.UnmeasuredEntries},
			"entry":   {entry.AllocatedBytes, entry.UnmeasuredEntries},
			"path":    {stored.AllocatedBytes, stored.UnmeasuredEntries},
		}
		for name, got := range answers {
			if got.allocated == nil || stored.AllocatedBytes == nil || *got.allocated != *stored.AllocatedBytes || got.unmeasured != 1 {
				t.Errorf("%s at %q: allocated_bytes = %s with %d unmeasured, want %s with 1 like the stored path figures",
					name, scope, swathtest.AsJSON(t, got.allocated), got.unmeasured, swathtest.AsJSON(t, stored.AllocatedBytes))
			}
		}
	})

	t.Run("largest keeps listed files", func(t *testing.T) {
		page, err := record.Entries(t.Context(), disk.ID, apiv1.ListEntriesParams{Path: new(scope)})
		if err != nil || len(page.Items) == 0 || page.Items[0].Entry == nil {
			t.Fatalf("entries at %q = %+v, %v, want the listed file", scope, page.Items, err)
		}
		allocated := page.Items[0].Entry.AllocatedBytes
		if allocated == nil || *allocated <= 0 {
			t.Fatalf("listed file allocated_bytes = %s, want positive bytes", swathtest.AsJSON(t, allocated))
		}

		got, err := record.Usage(t.Context(), disk.ID, apiv1.GetUsageParams{
			Path: new(scope), View: new(apiv1.UsageViewLargest),
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Subtree.AllocatedBytes == nil || got.Subtree.UnmeasuredEntries != 1 {
			t.Errorf("folder subtree = %s, want the listed sum and one unmeasured entry", swathtest.AsJSON(t, got.Subtree))
		}
		if got.Largest != nil {
			for _, item := range *got.Largest {
				if item.Path == scope+"/file" {
					if item.Subtree.AllocatedBytes == nil || *item.Subtree.AllocatedBytes != *allocated {
						t.Errorf("largest file allocated_bytes = %s, want %d", swathtest.AsJSON(t, item.Subtree.AllocatedBytes), *allocated)
					}
					return
				}
			}
		}
		t.Errorf("largest = %s, want %q with %d allocated bytes", swathtest.AsJSON(t, got.Largest), scope+"/file", *allocated)
	})

	t.Run("empty extension filter has measured zero allocation", func(t *testing.T) {
		got, err := record.Usage(t.Context(), disk.ID, apiv1.GetUsageParams{
			Path: new(scope), Query: new("ext:txt"),
		})
		if err != nil {
			t.Fatal(err)
		}

		if got.Subtree.FileCount == nil || *got.Subtree.FileCount != 0 ||
			got.Subtree.AllocatedBytes == nil || *got.Subtree.AllocatedBytes != 0 ||
			got.Subtree.UnmeasuredEntries != 0 {
			t.Errorf("filtered subtree = %s, want file_count, allocated_bytes and unmeasured_entries all 0", swathtest.AsJSON(t, got.Subtree))
		}
	})

	t.Run("exact file", func(t *testing.T) {
		path := nested + "/file"
		got, err := record.Usage(t.Context(), disk.ID, apiv1.GetUsageParams{Path: &path})
		if err != nil || got.Kind == nil || *got.Kind != apiv1.EntryKindFile ||
			got.Entry == nil || got.Entry.SizeBytes == nil || *got.Entry.SizeBytes != 4 {
			t.Errorf("usage report at %q: want exact file of 4 bytes, err = %v", path, err)
		}

		_, err = record.Entries(t.Context(), disk.ID, apiv1.ListEntriesParams{Path: &path})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidPath ||
			refusal.Details()["reason"] != "not_a_folder" {
			t.Errorf("entries at %q: want INVALID_PATH with not_a_folder, got %v", path, err)
		}
	})

	t.Run("partition totals", func(t *testing.T) {
		result, err := record.Query(t.Context(), apiv1.PathQuery{
			Filter:  &apiv1.PathFilter{StorageIds: new([]string{disk.ID})},
			GroupBy: new([]apiv1.Key{"team"}), Include: new([]apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups}),
		})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]int64{"scope": 1, "nested": 1}
		rows := result.Groups["team"].Values
		if len(rows) != 5 {
			t.Fatalf("got %d groups, want 5 including the untagged root", len(rows))
		}
		for _, row := range rows {
			if row.Value == nil {
				continue
			}
			name := *row.Value
			if name == "scope" && (row.AllocatedBytes == nil || row.UnmeasuredEntries != 1) {
				t.Errorf("scope group: allocation (%v, %d left out), want the folder root alone left out", swathtest.Deref(row.AllocatedBytes), row.UnmeasuredEntries)
			}
			count := want[name]
			if name == "outside" {
				if row.FileCount != nil || row.TruncatedCount != 1 {
					t.Errorf("group %q: want null count and truncated coverage", name)
				}
			} else if row.FileCount == nil || *row.FileCount != count || row.SizeBytes == nil || *row.SizeBytes != 4*count {
				t.Errorf("group %q: want %d files of 4 bytes each, got size %v", name, count, row.SizeBytes)
			}
		}
	})

	t.Run("outside prefix", func(t *testing.T) {
		path := "a/lab-old"
		_, err := record.Entries(t.Context(), disk.ID, apiv1.ListEntriesParams{Path: &path})
		assertOutsideScope(t, err, disk.ID, imported.Inventory.ID, scope, path)
		_, err = record.Usage(t.Context(), disk.ID, apiv1.GetUsageParams{Path: &path})
		assertOutsideScope(t, err, disk.ID, imported.Inventory.ID, scope, path)
		_, err = record.Client.GetUsageWithResponse(t.Context(), disk.ID, &apiv1.GetUsageParams{Path: &path, Include: &swathtest.EveryPart})
		assertOutsideScope(t, err, disk.ID, imported.Inventory.ID, scope, path)
	})
}
