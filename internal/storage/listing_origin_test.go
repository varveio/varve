// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestWhoMaySendAListing holds the two tables of *Who may send a listing* in
// api/v1/spec/api/reserveDropOff.md. A setting this binary does not know
// matters only to a client that would list the Bucket now.
func TestWhoMaySendAListing(t *testing.T) {
	const invalid, notListable = apierr.CodeInvalidRequest, apierr.CodeStorageNotListable
	s3 := storage.BucketProviderS3
	for _, test := range []struct {
		name             string
		kind             extid.Type
		filesystem       storage.FilesystemRecord
		bucket           storage.BucketRecord
		client, imported apierr.Code
	}{
		{"a Filesystem of the server's machine", extid.Filesystem, storage.FilesystemRecord{OnRecordMachine: true}, storage.BucketRecord{}, invalid, ""},
		{"a Filesystem of another machine", extid.Filesystem, storage.FilesystemRecord{}, storage.BucketRecord{}, "", ""},
		{"a Bucket the server reads", extid.Bucket, storage.FilesystemRecord{}, storage.BucketRecord{Provider: s3, Name: "lake", Reader: storage.ReaderServer}, invalid, ""},
		{"a Bucket the client reads", extid.Bucket, storage.FilesystemRecord{}, storage.BucketRecord{Provider: s3, Name: "lake", Reader: storage.ReaderClient}, "", ""},
		{"a Bucket of an unknown protocol", extid.Bucket, storage.FilesystemRecord{}, storage.BucketRecord{Provider: "r2", Name: "lake", Reader: storage.ReaderClient}, notListable, notListable},
		{"an unknown protocol, the server's to read", extid.Bucket, storage.FilesystemRecord{}, storage.BucketRecord{Provider: "r2", Name: "lake", Reader: storage.ReaderServer}, invalid, notListable},
		{"an S3 directory bucket", extid.Bucket, storage.FilesystemRecord{}, storage.BucketRecord{Provider: s3, Name: "lake--use1-az4--x-s3", Reader: storage.ReaderClient}, notListable, ""},
		{"an unknown setting", extid.Bucket, storage.FilesystemRecord{}, storage.BucketRecord{Provider: s3, Name: "lake", Reader: storage.ReaderClient, UnreadSettings: true}, notListable, ""},
	} {
		id := extid.StorageID{ID: extid.ID{Type: test.kind}}
		for origin, want := range map[storage.InventoryOrigin]apierr.Code{storage.OriginClient: test.client, storage.OriginImported: test.imported} {
			err := storage.CheckListingOrigin(id, origin, test.filesystem, test.bucket)
			var refusal *apierr.Error
			var got apierr.Code
			if errors.As(err, &refusal) {
				got = refusal.Code()
			}
			if got != want || (err == nil) != (want == "") || want == invalid && refusal.Details()["field"] != "storage" {
				t.Errorf("%s, origin %s: %v, want %q", test.name, origin, err, want)
			}
		}
	}
}
