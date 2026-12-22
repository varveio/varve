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
