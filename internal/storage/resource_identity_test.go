// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
)

func TestCheckStorageIdentity(t *testing.T) {
	filesystem := func(change func(*FilesystemRecord)) Resource {
		record := FilesystemRecord{ID: extid.Payload{1}, CurrentLocator: "/a", MarkerExpected: true}
		change(&record)
		return Resource{Filesystem: &record}
	}
	bucket := func(change func(*BucketRecord)) Resource {
		record := BucketRecord{ID: extid.Payload{1}, Slug: "a", Name: "a", Options: map[string]string{"endpoint_url": "https://a"}}
		change(&record)
		return Resource{Bucket: &record}
	}
	folder, objects := filesystem(func(*FilesystemRecord) {}), bucket(func(*BucketRecord) {})
	for _, test := range []struct {
		name             string
		current, changed Resource
		ok               bool
	}{
		{"a filesystem moved", folder, filesystem(func(r *FilesystemRecord) { r.CurrentLocator = "/b" }), true},
		{"another ID", folder, filesystem(func(r *FilesystemRecord) { r.ID = extid.Payload{2} }), false},
		{"another kind", folder, objects, false},
		{"a bucket as a filesystem", objects, folder, false},
		{"a filesystem with neither kind", folder, Resource{}, false},
		{"a bucket with neither kind", objects, Resource{}, false},
		{"a filesystem with both kinds", folder, Resource{Filesystem: folder.Filesystem, Bucket: objects.Bucket}, false},
		{"a bucket with both kinds", objects, Resource{Filesystem: folder.Filesystem, Bucket: objects.Bucket}, false},
		{"another machine", folder, filesystem(func(r *FilesystemRecord) { r.Machine.ID = extid.Payload{3} }), false},
		{"the marker no longer required", folder, filesystem(func(r *FilesystemRecord) { r.MarkerExpected = false }), false},
		{"a first slug", folder, filesystem(func(r *FilesystemRecord) { r.Slug = new("a") }), true},
		{"a bucket without its slug", objects, bucket(func(r *BucketRecord) { r.Slug = "" }), false},
		{"an equal endpoint", objects, bucket(func(*BucketRecord) {}), true},
		{"another endpoint", objects, bucket(func(r *BucketRecord) { r.Options = map[string]string{"endpoint_url": "https://b"} }), false},
		{"no endpoint", objects, bucket(func(r *BucketRecord) { r.Options = nil }), false},
		{"another name", objects, bucket(func(r *BucketRecord) { r.Name = "b" }), false},
	} {
		if err := CheckStorageIdentity(test.current, test.changed); (err == nil) != test.ok {
			t.Errorf("%s: %v", test.name, err)
		}
	}
	if SameFilesystemPlace(*folder.Filesystem, *filesystem(func(r *FilesystemRecord) { r.CurrentLocator = "/b" }).Filesystem) {
		t.Error("two places are the same")
	}
}

func TestRetentionOrDefault(t *testing.T) {
	for _, test := range []struct {
		name      string
		retention *InventoryRetention
		want      InventoryRetention
	}{
		{"default", nil, RetentionTwo},
		{"latest", new(RetentionLatest), RetentionLatest},
		{"two", new(RetentionTwo), RetentionTwo},
		{"all", new(RetentionAll), RetentionAll},
	} {
		if got := RetentionOrDefault(test.retention); got != test.want {
			t.Errorf("%s: RetentionOrDefault = %q, want %q", test.name, got, test.want)
		}
	}
}
