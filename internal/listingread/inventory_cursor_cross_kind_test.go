// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

func TestInventoryCursorAcrossKinds(t *testing.T) {
	ctx := t.Context()
	harness := newBrowseHarness(t)
	backend := harness.record.backend
	bucketID := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, bucketID, swathtest.Dataset(t, swathtest.S3Objects))
	fsID, root := harness.record.InventoryFilesystemID(t)
	seedGroupInventory(t, backend, fsID, swathtest.LocalAt(t, swathtest.LocalEntries, root))

	bucket, err := backend.Store.GetBucketByID(ctx, bucketID.Payload)
	if err != nil {
		t.Fatal(err)
	}
	filesystem, err := backend.Store.GetFilesystemByID(ctx, fsID.Payload)
	if err != nil {
		t.Fatal(err)
	}
	handle := func(id extid.StorageID) storage.InventoryHandleRecord {
		t.Helper()
		value, found, err := harness.record.store.GetInventoryHandle(ctx, id)
		if err != nil || !found {
			t.Fatalf("inventory handle for %s: found %t, error %v", id, found, err)
		}
		return value
	}
	bucketHandle, fsHandle := handle(bucketID), handle(fsID)
	bucketPage := func(cursor *string) (explore.BucketChildrenResult, error) {
		return harness.source.ListBucketChildren(ctx, bucket, explore.BucketChildrenRequest{ID: bucketID, Handle: &bucketHandle, Limit: 1, Cursor: cursor})
	}
	fsPage := func(scope string, cursor *string) (storage.FilesystemContentsResult, error) {
		return harness.source.ListFilesystemInventoryChildren(ctx, filesystem, fsHandle, storage.FilesystemContentsRequest{ID: fsID, Scope: scope, Limit: 1, Cursor: cursor})
	}

	opens := 0
	listingread.WrapOpenInventoryForTest(harness.source, func(open func(*reader.Dataset) (swathsource.Inventory, error)) func(*reader.Dataset) (swathsource.Inventory, error) {
		return func(dataset *reader.Dataset) (swathsource.Inventory, error) {
			opens++
			return open(dataset)
		}
	})

	firstBucket, err := bucketPage(nil)
	if err != nil || opens == 0 || len(firstBucket.Items) != 1 || firstBucket.Items[0].Path != "a" || firstBucket.NextCursor == nil {
		t.Fatalf("first bucket page = (%+v, %v), opens = %d", firstBucket, err, opens)
	}
	opens = 0
	secondBucket, err := bucketPage(firstBucket.NextCursor)
	if err != nil || opens == 0 || len(secondBucket.Items) != 1 || secondBucket.Items[0].Path != "a/" {
		t.Fatalf("second bucket page = (%+v, %v), opens = %d", secondBucket, err, opens)
	}

	opens = 0
	firstFS, err := fsPage("", nil)
	if err != nil || opens == 0 || len(firstFS.Items) != 1 || string(firstFS.Items[0].Key) != "a.txt" || firstFS.NextCursor == nil {
		t.Fatalf("first filesystem page = (%+v, %v), opens = %d", firstFS, err, opens)
	}
	opens = 0
	secondFS, err := fsPage("", firstFS.NextCursor)
	if err != nil || opens == 0 || len(secondFS.Items) != 1 || string(secondFS.Items[0].Key) != "bad\xfedir/" {
		t.Fatalf("second filesystem page = (%+v, %v), opens = %d", secondFS, err, opens)
	}

	refused := func(name string, err error) {
		t.Helper()
		if !swathtest.HasCode(err, apierr.CodeInvalidCursor) || opens != 0 {
			t.Errorf("%s: opens = %d, error = %v, want zero opens and INVALID_CURSOR", name, opens, err)
		}
	}

	opens = 0
	_, err = bucketPage(firstFS.NextCursor)
	refused("filesystem cursor on bucket", err)
	opens = 0
	_, err = fsPage("", firstBucket.NextCursor)
	refused("bucket cursor on filesystem", err)
	opens = 0
	_, err = fsPage("dir", firstFS.NextCursor)
	refused("another directory", err)

	plain, err := base64.RawURLEncoding.DecodeString(*firstFS.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	var forged map[string]any
	if err := json.Unmarshal(plain, &forged); err != nil {
		t.Fatal(err)
	}
	sigRaw, _ := forged["h"].(string)
	sig, err := base64.StdEncoding.DecodeString(sigRaw)
	if err != nil || len(sig) == 0 {
		t.Fatalf("filesystem cursor signature = %q, err = %v", sigRaw, err)
	}
	sig[0] ^= 1
	forged["h"] = base64.StdEncoding.EncodeToString(sig)
	plain, err = json.Marshal(forged)
	if err != nil {
		t.Fatal(err)
	}
	token := base64.RawURLEncoding.EncodeToString(plain)
	opens = 0
	_, err = fsPage("", &token)
	refused("changed signature", err)

	seedGroupInventory(t, backend, fsID, swathtest.LocalAt(t, swathtest.LocalNames, root))
	fsHandle = handle(fsID)
	opens = 0
	_, err = fsPage("", firstFS.NextCursor)
	refused("replaced inventory", err)
}
