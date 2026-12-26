// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

func writeJavaEraManifest(t *testing.T, directory string) {
	t.Helper()
	manifest := `{"sourceBucket":"fixture-bucket","version":"1","creationTimestamp":1767571200000,"fileFormat":"Parquet","fileSchema":"swath_listing","sorted":true,"files":[{"key":"data/part-00000.parquet","size":3910,"MD5checksum":"00000000000000000000000000000000"}]}`
	if err := os.WriteFile(filepath.Join(directory, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestSwathAdmissionRefusals refuses datasets that break attachment rules:
// checkInventory refuses each with INVALID_REQUEST, and an import refuses a
// listing it cannot read as not_a_listing and one of another bucket or
// provider as other_storage, recording nothing; one of the Bucket's own
// name it records, matched by name (listsStorage), and a fault its use
// reads refuses that use as unreadable (useReason).
func TestSwathAdmissionRefusals(t *testing.T) {
	coverage := func(manifest map[string]any) map[string]any {
		return swathtest.Extension(manifest)["coverage"].(map[string]any)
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
			if err := os.CopyFS(directory, os.DirFS(swathtest.Dataset(t, swathtest.GCSObjects))); err != nil {
				t.Fatal(err)
			}
		}, "schema swath/gcs-objects/v1 is not a Bucket inventory", "other_storage", ""},
		{"incomplete coverage", "fixture-bucket", func(t *testing.T, directory string) {
			swathtest.EditManifest(t, directory, func(manifest map[string]any) { coverage(manifest)["complete"] = false })
		}, "coverage.complete", "", "unreadable"},
		{"a prefix listing", "fixture-bucket", func(t *testing.T, directory string) {
			swathtest.EditManifest(t, directory, func(manifest map[string]any) {
				swathtest.Extension(manifest)["scope"] = map[string]any{"kind": "prefix", "prefix": "a/"}
			})
		}, "scope.kind", "not_a_listing", ""},
		{"stopped early", "fixture-bucket", func(t *testing.T, directory string) {
			swathtest.EditManifest(t, directory, func(manifest map[string]any) { coverage(manifest)["stop_reason"] = "max_keys" })
		}, "coverage.stop_reason", "", "unreadable"},
		{"unreadable entries in a Bucket listing", "fixture-bucket", func(t *testing.T, directory string) {
			swathtest.EditManifest(t, directory, func(manifest map[string]any) {
				coverage(manifest)["complete"] = false
				coverage(manifest)["unreadable"] = 1
			})
		}, "coverage.unreadable", "", "unreadable"},
		{"unknown schema", "fixture-bucket", func(t *testing.T, directory string) {
			swathtest.EditManifest(t, directory, func(manifest map[string]any) { manifest["schema_id"] = "swath/unknown/v1" })
		}, "swath/unknown/v1", "not_a_listing", ""},
		// A versions manifest is refused from the manifest, with or without
		// parts, before any part is read.
		{"versions manifest over object parts", "fixture-bucket", func(t *testing.T, directory string) {
			swathtest.EditManifest(t, directory, func(manifest map[string]any) {
				manifest["schema_id"] = "swath/s3-versions/v1"
				manifest["key"].(map[string]any)["unique"] = false
			})
		}, "contains versions or generations", "versions_unsupported", ""},
		{"versions dataset", "fixture-bucket", func(t *testing.T, directory string) {
			swathtest.EditManifest(t, directory, func(manifest map[string]any) {
				manifest["schema_id"] = "swath/gcs-generations/v1"
				manifest["key"].(map[string]any)["unique"] = false
				manifest["parts"] = []any{}
			})
		}, "contains versions or generations", "versions_unsupported", ""},
		{"no publication time", "fixture-bucket", func(t *testing.T, directory string) {
			swathtest.EditManifest(t, directory, func(manifest map[string]any) { delete(swathtest.Extension(manifest), "published_at") })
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
			id := swathtest.StorageIDOf(t, selected.SwathTestBucket(t, test.bucket))
			directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
			test.fault(t, directory)

			_, err := listingread.AttachBucketHandleForTest(ctx, database, id, directory)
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
				selected.AssertImportRefused(t, id, directory, test.importReason)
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
	if err := os.CopyFS(plain, os.DirFS(swathtest.Dataset(t, swathtest.S3Objects))); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, filepath.Join(base, "b"), filepath.Join(base, "a", "link"))
	testtemp.Symlink(t, plain, filepath.Join(base, "a", "final"))

	fixture := swathtest.StorageIDOf(t, selected.SwathTestBucket(t, "fixture-bucket"))
	for name, throughLink := range map[string]string{
		"intermediate link": filepath.Join(base, "a", "link", "inventory"),
		"final link":        filepath.Join(base, "a", "final"),
	} {
		_, err := listingread.AttachBucketHandleForTest(ctx, database, fixture, throughLink)
		var portable *apierr.Error
		if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest {
			t.Fatalf("attach through the %s = %v, want an INVALID_REQUEST refusal", name, err)
		}
		if handle, found, err := store.GetInventoryHandle(ctx, fixture); err != nil || found {
			t.Fatalf("handle after the %s refusal = (%+v, %t, %v), want none", name, handle, found, err)
		}
	}

	if _, err := listingread.AttachBucketHandleForTest(ctx, database, fixture, plain); err != nil {
		t.Fatalf("attach at a plain location = %v", err)
	}
	handle, found, err := store.GetInventoryHandle(ctx, fixture)
	if err != nil || !found || handle.Location != plain {
		t.Fatalf("attached handle = (%+v, %t, %v), want location %q", handle, found, err, plain)
	}
}

// assertImportNotUsed imports the dataset at location into storage and
// checks that the inventory is recorded but not put in use, its use_error
// INVENTORY_NOT_USABLE with reason.
func (record *v1Record) assertImportNotUsed(t *testing.T, storage extid.StorageID, location, reason string) {
	t.Helper()
	imported, err := record.ImportListing(t.Context(), storage.String(), swathtest.Import{Location: location})
	if err != nil {
		t.Fatalf("import = %v, want an inventory not in use", err)
	}

	inventory := imported.Inventory
	use := inventory.UseError
	if inventory.InUse || use == nil || use.Code != apiv1.ErrorCode(apierr.CodeInventoryNotUsable) || use.Details["reason"] != reason {
		t.Fatalf("import = in use %v, use_error %+v, want INVENTORY_NOT_USABLE with reason %s", inventory.InUse, use, reason)
	}
}

// observationOf is the observation the record holds for a registered path,
// or nil when it has none.
func observationOf(t *testing.T, selected *v1Record, id extid.StorageID, path string) *storage.ObservationRecord {
	t.Helper()

	record, err := selected.backend.Store.GetRegisteredPath(context.Background(), id.Owner(), path)
	if err != nil {
		t.Fatal(err)
	}
	return record.Observation
}
