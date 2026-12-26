// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
)

func TestValidIsResourceAware(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket}}

	for _, value := range []string{"", "plain", "space here/%2F/🚀", "control\nkey"} {
		if !Valid(filesystem, value) || !Valid(bucket, value) {
			t.Fatalf("ordinary path %q was rejected", value)
		}
	}
	for _, value := range []string{"directory/", "/leading", "repeated//slash/", "./dot/../like"} {
		if Valid(filesystem, value) {
			t.Fatalf("Filesystem path %q was accepted", value)
		}
		if !Valid(bucket, value) {
			t.Fatalf("Bucket path %q was rejected", value)
		}
	}
	for _, value := range []string{"nul\x00key", string([]byte{0xff})} {
		if Valid(filesystem, value) || Valid(bucket, value) {
			t.Fatalf("unrepresentable path %q was accepted", value)
		}
	}
}

// TestValidTakesSpacesAtTheEdgesOfAComponent accepts, for a Filesystem
// and a Bucket alike, a path whose components begin or end with a space
// or a tab: a name is kept as it is spelled, never trimmed.
func TestValidTakesSpacesAtTheEdgesOfAComponent(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket}}

	for _, value := range []string{"x ", " lead", " my runs/x ", "runs/ ", "tab\t/\tx"} {
		if !Valid(filesystem, value) {
			t.Errorf("Filesystem path %q was rejected", value)
		}
		if !Valid(bucket, value) {
			t.Errorf("Bucket path %q was rejected", value)
		}
	}
}

func TestIsKeyPrefix(t *testing.T) {
	for _, test := range []struct {
		name string
		path string
		want bool
	}{
		{"Root", "", true},
		{"Slash", "/", true},
		{"SinglePrefix", "runs/", true},
		{"NestedPrefix", "atlas/runs/", true},
		{"EmptyComponentPrefix", "atlas//", true},
		{"TopLevelObject", "manifest.json", false},
		{"NestedObject", "atlas/runs", false},
		{"LeadingSlashObject", "/leading", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := IsKeyPrefix(test.path); got != test.want {
				t.Errorf("IsKeyPrefix(%q) = %t, want %t", test.path, got, test.want)
			}
		})
	}
}

func TestBucketKindPredicates(t *testing.T) {
	for _, test := range []struct {
		name       string
		kind       extid.Type
		path       string
		wantObject bool
		wantPrefix bool
	}{
		{"BucketRoot", extid.Bucket, "", false, true},
		{"BucketSlash", extid.Bucket, "/", false, true},
		{"BucketPrefix", extid.Bucket, "atlas/runs/", false, true},
		{"BucketEmptyComponentPrefix", extid.Bucket, "atlas//", false, true},
		{"BucketTopLevelObject", extid.Bucket, "manifest.json", true, false},
		{"BucketNestedObject", extid.Bucket, "atlas/runs", true, false},
		{"BucketLeadingSlashObject", extid.Bucket, "/leading", true, false},
		{"FilesystemRoot", extid.Filesystem, "", false, false},
		{"FilesystemPath", extid.Filesystem, "atlas/runs", false, false},
		{"FilesystemTrailingSlash", extid.Filesystem, "atlas/runs/", false, false},
		{"MachineRoot", extid.Machine, "", false, false},
		{"MachineObjectLike", extid.Machine, "atlas/runs", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := IsBucketObject(test.kind, test.path); got != test.wantObject {
				t.Errorf("IsBucketObject(%s, %q) = %t, want %t", test.kind, test.path, got, test.wantObject)
			}
			if got := IsBucketPrefix(test.kind, test.path); got != test.wantPrefix {
				t.Errorf("IsBucketPrefix(%s, %q) = %t, want %t", test.kind, test.path, got, test.wantPrefix)
			}
		})
	}
}

func TestChildPrefix(t *testing.T) {
	for _, test := range []struct {
		name       string
		kind       extid.Type
		path       string
		wantPrefix string
		wantOK     bool
	}{
		{"FilesystemRoot", extid.Filesystem, "", "", true},
		{"FilesystemFolder", extid.Filesystem, "atlas/runs", "atlas/runs/", true},
		{"BucketRoot", extid.Bucket, "", "", true},
		{"BucketSlash", extid.Bucket, "/", "/", true},
		{"BucketPrefix", extid.Bucket, "atlas/runs/", "atlas/runs/", true},
		{"BucketEmptyComponentPrefix", extid.Bucket, "atlas//", "atlas//", true},
		{"BucketObject", extid.Bucket, "atlas/runs", "", false},
		{"NonStorageRoot", extid.Machine, "", "", false},
		{"NonStoragePath", extid.Machine, "atlas/", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, ok := ChildPrefix(test.kind, test.path)
			if got != test.wantPrefix || ok != test.wantOK {
				t.Errorf("ChildPrefix(%s, %q) = (%q, %t), want (%q, %t)", test.kind, test.path, got, ok, test.wantPrefix, test.wantOK)
			}
		})
	}
}
