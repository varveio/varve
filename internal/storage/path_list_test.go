// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestAtOrUnderMatchesWholeComponents(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket}}
	for _, test := range []struct {
		id             extid.StorageID
		ancestor, path string
		want           bool
	}{
		{filesystem, "atlas", "atlas", true},
		{filesystem, "atlas", "atlas/runs", true},
		{filesystem, "atlas", "atlas-old", false},
		{filesystem, "", "atlas", true},
		{bucket, "run", "run", true},
		{bucket, "run", "run/", true},
		{bucket, "run", "run/42", true},
		{bucket, "run", "runs/42", false},
		{bucket, "run", "runs", false},
		{bucket, "runs/", "runs/42", true},
		{bucket, "runs/", "runs/", true},
		{bucket, "runs/", "runs", false},
		{bucket, "", "runs/42", true},
	} {
		if got := storage.AtOrUnder(test.id, test.ancestor, test.path); got != test.want {
			t.Errorf("AtOrUnder(%s, %q, %q) = %t, want %t", test.id.Type, test.ancestor, test.path, got, test.want)
		}
	}
}
