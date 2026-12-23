// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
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
