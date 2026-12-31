// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// TestSwathFixtureObservationsMatchExpectations observes every expected
// object and prefix of both datasets and compares them with what DuckDB
// derived from the same parts.
func TestSwathFixtureObservationsMatchExpectations(t *testing.T) {
	for _, fixture := range []struct {
		name, provider, bucket string
	}{
		{swathtest.S3Objects, "s3", "fixture-bucket"},
		{swathtest.GCSObjects, "gcs", "fixture-gcs"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			directory := swathtest.Dataset(t, fixture.name)
			expected := swathtest.LoadExpectation(t, fixture.name)
			listing, err := openSwathListing(context.Background(), directory, bucketInventorySource(storage.BucketProvider(fixture.provider), "", fixture.bucket), DatasetReads{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listing.Close() })

			// The root, the first expected prefix, is the addressed target.
			var paths []string
			for _, prefix := range expected.Prefixes {
				paths = append(paths, prefix.Prefix)
			}
			for _, object := range expected.Objects {
				if !slices.Contains(paths, object.Key) {
					paths = append(paths, object.Key)
				}
			}
			results, err := observeSwathListing(context.Background(), listing, paths)
			if err != nil {
				t.Fatal(err)
			}
			observed := make(map[string]observation.Result, len(results))
			for _, result := range results {
				observed[result.Path] = result.Result
			}

			published := swathtest.PublishedAt(t, directory)
			for _, object := range expected.Objects {
				result := observed[object.Key]
				var modified *time.Time
				if object.LastModified != nil {
					parsed, err := time.Parse("2006-01-02T15:04:05.000000Z", *object.LastModified)
					if err != nil {
						t.Fatal(err)
					}
					modified = &parsed
				}
				want := observation.KindObject
				if object.Key == "a/" {
					want = observation.KindObjectAndPrefix
				}
				if result.Kind != want || result.Exact == nil || result.Exact.Bytes != object.Size || !reflect.DeepEqual(result.Exact.ModifiedAt, modified) {
					t.Fatalf("%q = %+v (exact %+v), want %d bytes modified %v", object.Key, result, result.Exact, object.Size, modified)
				}
			}
			for index, prefix := range expected.Prefixes {
				result := results[index].Result
				switch {
				case prefix.Count == 0:
					if result.Kind != observation.KindAbsent || result.Stats != nil {
						t.Fatalf("%q = %+v, want absent", prefix.Prefix, result)
					}
				case result.Stats == nil || result.Stats.Count != prefix.Count || result.Stats.Bytes != prefix.Bytes:
					t.Fatalf("%q stats = %+v, want %d objects of %d bytes", prefix.Prefix, result.Stats, prefix.Count, prefix.Bytes)
				}
			}
			for _, result := range results {
				if !result.Meaningful || result.Result.Coverage != observation.CoverageFull || !result.Result.ObservedAt.Equal(published) {
					t.Fatalf("evidence = %+v, want full coverage observed at %s", result, published)
				}
			}
			if root := results[0].Result; root.Stats.Count != expected.Rows || root.Stats.Bytes != expected.Bytes {
				t.Fatalf("root = %+v, want %d rows of %d bytes", root.Stats, expected.Rows, expected.Bytes)
			}
		})
	}
}

// observeSwathListing observes paths of an imported listing as the import
// does: from the run's summary, after its key check.
func observeSwathListing(ctx context.Context, listing *swathListing, paths []string) ([]observation.TargetResult, error) {
	inventory, err := swathsource.OpenInventory(listing.dataset)
	if err != nil {
		return nil, err
	}
	observer := &inventoryObserver{inventory: inventory, checkKeys: true, publishedAt: listing.published, version: "test", readError: swathImportError}
	return observation.ObserveMany(ctx, observer, observation.Target{Path: ""}, paths, observation.Limits{})
}

// writeJavaEraManifest replaces a dataset's manifest with one of the format
// the Java swath wrote, which nothing reads any longer.
func writeJavaEraManifest(t *testing.T, directory string) {
	t.Helper()
	manifest := `{"sourceBucket":"fixture-bucket","version":"1","creationTimestamp":1767571200000,"fileFormat":"Parquet","fileSchema":"swath_listing","sorted":true,"files":[{"key":"data/part-00000.parquet","size":3910,"MD5checksum":"00000000000000000000000000000000"}]}`
	if err := os.WriteFile(filepath.Join(directory, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
}

// staticHandleReader returns one stored handle for every Bucket, and a
// record with no result for every inventory.
type staticHandleReader struct {
	handle storage.InventoryHandleRecord
}

func (staticHandleReader) GetInventoryRecord(_ context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	return storage.InventoryRecord{ID: id}, nil
}

func (reader staticHandleReader) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return reader.handle, true, nil
}

// TestObsoleteInventoryHandlesAreRefusedWithRecovery reads Bucket contents
// and refreshes from handles stored before the current reader: a Java-era
// local inventory, remote snapshots of the Java-era and of varve's former
// encodings, and a dataset replaced since it was attached. Each is refused
// with its cause and the recovery; a missing directory stays a sanitized
// UNAVAILABLE.
func TestObsoleteInventoryHandlesAreRefusedWithRecovery(t *testing.T) {
	ctx := context.Background()
	javaEra := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	javaHandle := fixtureHandle(t, javaEra)
	writeJavaEraManifest(t, javaEra)
	replaced := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	replacedHandle := fixtureHandle(t, replaced)
	swathtest.SetPublishedAt(t, replaced, replacedHandle.PublishedAt.Add(time.Hour))
	versions := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	versionsHandle := fixtureHandle(t, versions)
	swathtest.EditManifest(t, versions, func(manifest map[string]any) {
		manifest["schema_id"] = "swath/s3-versions/v1"
		manifest["key"].(map[string]any)["unique"] = false
	})
	missing := fixtureHandle(t, swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects)))
	missing.Location = filepath.Join(t.TempDir(), "missing")

	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	id := testBucketStorageID()
	for _, test := range []struct {
		name    string
		handle  storage.InventoryHandleRecord
		refused string
	}{
		{"Java-era manifest", javaHandle, "manifest"},
		{"old snapshot encoding", storage.InventoryHandleRecord{Location: "s3://datasets/run/", PublishedAt: javaHandle.PublishedAt, ManifestSHA256: javaHandle.ManifestSHA256, Snapshot: []byte(`{"version":1,"location":"s3://datasets/run/","objects":{"manifest.json":{"size":1,"etag":"\"a\""}}}`)}, "snapshot"},
		{"varve's former snapshot encoding", storage.InventoryHandleRecord{Location: "s3://datasets/run/", PublishedAt: javaHandle.PublishedAt, ManifestSHA256: javaHandle.ManifestSHA256, Snapshot: []byte(`{"version":2,"location":"s3://datasets/run/","objects":{"manifest.json":{"size":1,"identity":"a"}}}`)}, "snapshot"},
		{"remote handle without pins", storage.InventoryHandleRecord{Location: "s3://datasets/run/", PublishedAt: javaHandle.PublishedAt, ManifestSHA256: javaHandle.ManifestSHA256}, "does not match"},
		{"replaced dataset", replacedHandle, "not the attached dataset"},
		{"replaced with a versions listing", versionsHandle, "not the attached dataset"},
		{"missing directory", missing, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := newListingSource(staticHandleReader{handle: test.handle})
			t.Cleanup(func() { _ = source.Close() })
			_, browseErr := source.ListBucketChildren(ctx, bucket, explore.BucketChildrenRequest{ID: id, Limit: 10})
			resolver := newRefreshObserverResolver("1", newInventoryBrowser(staticHandleReader{handle: test.handle}), resolverOptions{})
			_, refreshErr := resolver.ResolveInventory(ctx, id, binding, test.handle)
			for operation, err := range map[string]error{"browse": browseErr, "refresh": refreshErr} {
				t.Run(operation, func(t *testing.T) {
					if test.refused == "" {
						swathtest.AssertBucketChildrenCode(t, err, apierr.CodeUnavailable)
						return
					}
					assertRefusedHandleCause(t, err, test.refused)
				})
			}
		})
	}
}

func assertRefusedHandleCause(t *testing.T, err error, fragments ...string) {
	t.Helper()
	const message = "attached Swath inventory is refused; re-attach a Swath dataset"
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest || portable.Error() != message {
		t.Fatalf("error = %v, want INVALID_REQUEST with message %q", err, message)
	}

	cause := errors.Unwrap(portable)
	for _, fragment := range fragments {
		if cause == nil || !strings.Contains(cause.Error(), fragment) {
			t.Fatalf("refusal cause = %v, want it to contain %q", cause, fragment)
		}
	}
}

// TestUnsupportedFeatureIsNamed maps a reader error for a feature it does not
// read, at admission or import and at an attached-inventory refresh: each
// names the feature, an ordinary storage failure stays sanitized, and
// cancellation keeps precedence.
func TestUnsupportedFeatureIsNamed(t *testing.T) {
	unsupported := fmt.Errorf("read part: %w", &seekparquet.UnsupportedError{Code: "unsupported_encoding", Detail: "codec LZO in part data/part-00000.parquet"})
	storageFailure := errors.New("dial tcp 10.0.0.1:443: secret-host refused")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	var portable *apierr.Error
	admitted := swathOpenError(context.Background(), unsupported)
	reasons := []string(nil)
	if errors.As(admitted, &portable) {
		reasons, _ = portable.Details()["reasons"].([]string)
	}
	if portable == nil || portable.Code() != apierr.CodeInvalidRequest || !strings.Contains(portable.Error(), "does not support") || len(reasons) != 1 || !strings.Contains(reasons[0], "codec LZO") {
		t.Fatalf("admission = %v, reasons %q, want the feature named", admitted, reasons)
	}

	refreshed := inventoryRefreshError(context.Background(), unsupported)
	if !errors.As(refreshed, &portable) || portable.Code() != apierr.CodeUnavailable || !strings.Contains(portable.Error(), "codec LZO") {
		t.Fatalf("refresh = %v, want UNAVAILABLE naming the feature", refreshed)
	}
	if err := inventoryRefreshError(context.Background(), storageFailure); strings.Contains(err.Error(), "secret-host") {
		t.Fatalf("refresh storage failure = %v, want it sanitized", err)
	}
	if err := swathOpenError(context.Background(), storageFailure); strings.Contains(err.Error(), "secret-host") {
		t.Fatalf("admission storage failure = %v, want it sanitized", err)
	}

	for operation, err := range map[string]error{"admission": swathOpenError(canceled, unsupported), "refresh": inventoryRefreshError(canceled, unsupported)} {
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled %s = %v, want the context's error", operation, err)
		}
	}
}

// A request on an open listing parses none of its manifest again: once the
// first has, its inventory and its metadata are had without an allocation.
// Each listing of one source keeps its own.
func TestOpenListingKeepsItsInventory(t *testing.T) {
	source := newListingSource(nil)
	for fixture, objects := range map[string]int64{swathtest.S3Objects: 1109, swathtest.AzureObjects: 7} {
		opened, err := openLocalDataset(t.Context(), swathtest.Dataset(t, fixture), seekparquet.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		defer opened.Close()

		request := func() {
			inventory, err := source.openInventory(opened)
			if err != nil {
				t.Fatal(err)
			}
			_ = opened.Metadata()
			if err := inventory.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if allocations := testing.AllocsPerRun(10, request); allocations != 0 {
			t.Errorf("%s: a later request allocates %v times, want none", fixture, allocations)
		}
		inventory, err := source.openInventory(opened)
		if err != nil {
			t.Fatal(err)
		}
		if summaries, _, err := inventory.Summarize(t.Context(), []listing.Target{{Subtree: true}}, listing.SummaryOptions{}); err != nil || summaries[0].Totals.Entries != objects {
			t.Errorf("%s: after earlier requests closed it, the inventory counts %+v, %v; want %d objects", fixture, summaries, err, objects)
		}
	}
}

// The root's allocation is the reader's own: changing it leaves the open
// listing's metadata as it was.
func TestRootAllocationIsACopy(t *testing.T) {
	metadata := reader.Metadata{RootDirectory: &reader.RootDirectory{AllocatedBytes: new(int64(4096))}}
	*manifestRootAllocatedBytes(metadata) = 1
	if got := *manifestRootAllocatedBytes(metadata); got != 4096 {
		t.Errorf("root allocation = %d after a reader changed its own, want 4096", got)
	}
}
