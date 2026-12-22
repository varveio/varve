// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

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
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/testtemp"
)

// TestSwathFixtureObservationsMatchExpectations observes every expected
// object and prefix of both datasets and compares them with what DuckDB
// derived from the same parts.
func TestSwathFixtureObservationsMatchExpectations(t *testing.T) {
	for _, fixture := range []struct {
		name, provider, bucket string
	}{
		{s3Fixture, "s3", "fixture-bucket"},
		{gcsFixture, "gcs", "fixture-gcs"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			directory := swathFixture(t, fixture.name)
			expected := loadFixtureExpectation(t, fixture.name)
			listing, err := openSwathListing(context.Background(), directory, bucketInventorySource(storage.BucketProvider(fixture.provider), "", fixture.bucket), datasetReads{})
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

			published := fixturePublishedAt(t, directory)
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

// TestSwathImportRefusesANULKey imports a listing in which one key holds a
// NUL and checks that the import refuses it as not a listing, which the
// key check answers before the S3 listing is refused as other storage, and
// records and publishes nothing.
func TestSwathImportRefusesANULKey(t *testing.T) {
	directory := swathFixture(t, nulKeyFixture)
	home := Home(t.TempDir())
	selected := openV1RecordAt(t, home)
	id := storageIDOf(t, selected.swathTestBucket(t, "fixture-bucket"))

	selected.assertImportRefused(t, id, directory, "not_a_listing")
	if root := observationOf(t, selected, id, ""); root != nil {
		t.Fatalf("refused import published %+v", root)
	}
}

// assertImportRefused imports the listing at location as an inventory of
// storage and fails unless the import is refused as INVALID_INVENTORY with
// reason and no inventory of the storage is recorded.
func (record *v1Record) assertImportRefused(t *testing.T, storage extid.StorageID, location, reason string) {
	t.Helper()
	ctx := t.Context()
	err := record.importInUse(ctx, storage.String(), location)
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidInventory || portable.Details()["reason"] != reason {
		t.Fatalf("import = %v, want INVALID_INVENTORY with reason %s", err, reason)
	}

	page, err := record.client.ListInventoriesWithResponse(ctx, &apiv1.ListInventoriesParams{Storage: new(storage.String())})
	if err != nil || page.JSON200 == nil || page.JSON200.Total != 0 {
		t.Fatalf("inventories after the refused import = (%s, %v)", page.Body, err)
	}
}

// assertImportNotUsed imports the dataset at location into storage and
// checks that the inventory is recorded but not put in use, its use_error
// INVENTORY_NOT_USABLE with reason.
func (record *v1Record) assertImportNotUsed(t *testing.T, storage extid.StorageID, location, reason string) {
	t.Helper()
	imported, err := record.importInventory(t.Context(), storage.String(), apiv1.ImportInventoryRequest{Location: location})
	if err != nil {
		t.Fatalf("import = %v, want an inventory not in use", err)
	}

	inventory := imported.Inventory
	use := inventory.UseError
	if inventory.InUse || use == nil || use.Code != apiv1.ErrorCode(apierr.CodeInventoryNotUsable) || use.Details["reason"] != reason {
		t.Fatalf("import = in use %v, use_error %+v, want INVENTORY_NOT_USABLE with reason %s", inventory.InUse, use, reason)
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

// TestSwathAdmissionRefusals attaches and imports datasets admission must
// refuse, each a copy of the S3 fixture with one fault, and checks that the
// refusal names its cause and publishes nothing. An import refuses a
// listing it cannot read as not_a_listing and one of another bucket or
// provider as other_storage, recording nothing; one of the Bucket's own
// name it records, matched by name (listsStorage), and a fault its use
// reads refuses that use as unreadable (useReason).
func TestSwathAdmissionRefusals(t *testing.T) {
	coverage := func(manifest map[string]any) map[string]any {
		return swathExtension(manifest)["coverage"].(map[string]any)
	}
	for _, test := range []struct {
		name   string
		bucket string
		fault  func(t *testing.T, directory string)
		reason string
		// importReason is the reason detail of the import's refusal, and
		// useReason that of its use_error when the import records the
		// listing; one of the two is empty.
		importReason string
		useReason    string
	}{
		{"another bucket", "other-bucket", func(*testing.T, string) {}, "source.container", "other_storage", ""},
		{"another provider", "fixture-gcs", func(t *testing.T, directory string) {
			if err := os.RemoveAll(directory); err != nil {
				t.Fatal(err)
			}
			if err := os.CopyFS(directory, os.DirFS(swathFixture(t, gcsFixture))); err != nil {
				t.Fatal(err)
			}
		}, "schema swath/gcs-objects/v1 is not a Bucket inventory", "other_storage", ""},
		{"incomplete coverage", "fixture-bucket", func(t *testing.T, directory string) {
			editManifest(t, directory, func(manifest map[string]any) { coverage(manifest)["complete"] = false })
		}, "coverage.complete", "", "unreadable"},
		{"a prefix listing", "fixture-bucket", func(t *testing.T, directory string) {
			editManifest(t, directory, func(manifest map[string]any) {
				swathExtension(manifest)["scope"] = map[string]any{"kind": "prefix", "prefix": "a/"}
			})
		}, "scope.kind", "not_a_listing", ""},
		{"stopped early", "fixture-bucket", func(t *testing.T, directory string) {
			editManifest(t, directory, func(manifest map[string]any) { coverage(manifest)["stop_reason"] = "max_keys" })
		}, "coverage.stop_reason", "", "unreadable"},
		{"unreadable entries in a Bucket listing", "fixture-bucket", func(t *testing.T, directory string) {
			editManifest(t, directory, func(manifest map[string]any) {
				coverage(manifest)["complete"] = false
				coverage(manifest)["unreadable"] = 1
			})
		}, "coverage.unreadable", "", "unreadable"},
		{"unknown schema", "fixture-bucket", func(t *testing.T, directory string) {
			editManifest(t, directory, func(manifest map[string]any) { manifest["schema_id"] = "swath/unknown/v1" })
		}, "swath/unknown/v1", "not_a_listing", ""},
		// A versions manifest is refused from the manifest, with or without
		// parts, before any part is read.
		{"versions manifest over object parts", "fixture-bucket", func(t *testing.T, directory string) {
			editManifest(t, directory, func(manifest map[string]any) {
				manifest["schema_id"] = "swath/s3-versions/v1"
				manifest["key"].(map[string]any)["unique"] = false
			})
		}, "contains versions or generations", "not_a_listing", ""},
		{"versions dataset", "fixture-bucket", func(t *testing.T, directory string) {
			editManifest(t, directory, func(manifest map[string]any) {
				manifest["schema_id"] = "swath/gcs-generations/v1"
				manifest["key"].(map[string]any)["unique"] = false
				manifest["parts"] = []any{}
			})
		}, "contains versions or generations", "not_a_listing", ""},
		{"no publication time", "fixture-bucket", func(t *testing.T, directory string) {
			editManifest(t, directory, func(manifest map[string]any) { delete(swathExtension(manifest), "published_at") })
		}, "published_at", "", "unreadable"},
		{"Java-era manifest", "fixture-bucket", func(t *testing.T, directory string) {
			writeJavaEraManifest(t, directory)
		}, "manifest", "not_a_listing", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			home := Home(t.TempDir())
			database := home.DatabasePath()
			selected := openV1RecordAt(t, home)
			id := storageIDOf(t, selected.swathTestBucket(t, test.bucket))
			directory := copySwathTestDataset(t, swathFixture(t, s3Fixture))
			test.fault(t, directory)

			_, err := attachBucketHandle(ctx, database, id, directory)
			var portable *apierr.Error
			if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest {
				t.Fatalf("attach = %v, want INVALID_REQUEST", err)
			}
			if reasons, _ := portable.Details()["reasons"].([]string); portable.Message() != test.reason && (len(reasons) != 1 || !strings.Contains(reasons[0], test.reason)) {
				t.Fatalf("attach = %q, reasons %q, want the message or one reason naming %q", portable.Message(), reasons, test.reason)
			}
			if test.useReason != "" {
				selected.assertImportNotUsed(t, id, directory, test.useReason)
			} else {
				selected.assertImportRefused(t, id, directory, test.importReason)
			}
			_, found, err := selected.store.GetInventoryHandle(ctx, id)
			if err != nil || found {
				t.Fatalf("refused attach recorded a handle: (%+v, %v)", found, err)
			}
			if root := observationOf(t, selected, id, ""); root != nil {
				t.Fatalf("refused import published %+v", root)
			}
		})
	}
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

func (reader staticHandleReader) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return reader.handle, true, nil
}

func (staticHandleReader) GetInventoryRecord(_ context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	return storage.InventoryRecord{ID: id}, nil
}

// TestObsoleteInventoryHandlesAreRefusedWithRecovery reads Bucket contents
// and refreshes from handles stored before the current reader: a Java-era
// local inventory, remote snapshots of the Java-era and of varve's former
// encodings, and a dataset replaced since it was attached. Each is refused
// with its cause and the recovery; a missing directory stays a sanitized
// UNAVAILABLE.
func TestObsoleteInventoryHandlesAreRefusedWithRecovery(t *testing.T) {
	ctx := context.Background()
	javaEra := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	javaHandle := fixtureHandle(t, javaEra)
	writeJavaEraManifest(t, javaEra)
	replaced := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	replacedHandle := fixtureHandle(t, replaced)
	setSwathPublishedAt(t, replaced, replacedHandle.PublishedAt.Add(time.Hour))
	versions := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	versionsHandle := fixtureHandle(t, versions)
	editManifest(t, versions, func(manifest map[string]any) {
		manifest["schema_id"] = "swath/s3-versions/v1"
		manifest["key"].(map[string]any)["unique"] = false
	})
	missing := fixtureHandle(t, copySwathTestDataset(t, swathFixture(t, s3Fixture)))
	missing.Location = filepath.Join(t.TempDir(), "missing")

	region, pathStyle := "us-east-1", false
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "fixture-bucket", Region: &region, UsePathStyle: &pathStyle})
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
						assertBucketChildrenCode(t, err, apierr.CodeUnavailable)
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

// TestInventoryAttachmentThroughALinkIsRefused attaches a dataset through
// a location one of whose components is a link, an intermediate folder or
// the dataset's own folder: each attachment is refused and attaches
// nothing, while the same dataset at a location with no link attaches,
// its location kept as requested.
func TestInventoryAttachmentThroughALinkIsRefused(t *testing.T) {
	ctx := context.Background()
	home := Home(t.TempDir())
	database := home.DatabasePath()
	selected := openV1RecordAt(t, home)
	store, found, err := storesqlite.OpenRead(ctx, database)
	if err != nil || !found {
		t.Fatalf("open store = (%t, %v)", found, err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// The inventory lives at b/inventory. a/link points at b, and
	// a/final at b/inventory, so both locations below name it through a
	// link that the OS would follow.
	base := t.TempDir()
	plain := filepath.Join(base, "b", "inventory")
	if err := os.MkdirAll(filepath.Join(base, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(plain, os.DirFS(swathFixture(t, s3Fixture))); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, filepath.Join(base, "b"), filepath.Join(base, "a", "link"))
	testtemp.Symlink(t, plain, filepath.Join(base, "a", "final"))

	fixture := storageIDOf(t, selected.swathTestBucket(t, "fixture-bucket"))
	for name, throughLink := range map[string]string{
		"intermediate link": filepath.Join(base, "a", "link", "inventory"),
		"final link":        filepath.Join(base, "a", "final"),
	} {
		_, err := attachBucketHandle(ctx, database, fixture, throughLink)
		var portable *apierr.Error
		if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest {
			t.Fatalf("attach through the %s = %v, want an INVALID_REQUEST refusal", name, err)
		}
		if handle, found, err := store.GetInventoryHandle(ctx, fixture); err != nil || found {
			t.Fatalf("handle after the %s refusal = (%+v, %t, %v), want none", name, handle, found, err)
		}
	}

	if _, err := attachBucketHandle(ctx, database, fixture, plain); err != nil {
		t.Fatalf("attach at a plain location = %v", err)
	}
	handle, found, err := store.GetInventoryHandle(ctx, fixture)
	if err != nil || !found || handle.Location != plain {
		t.Fatalf("attached handle = (%+v, %t, %v), want location %q", handle, found, err, plain)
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
