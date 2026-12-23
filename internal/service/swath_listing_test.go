// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// TestSwathImportRefusesANULKey imports a listing in which one key holds a
// NUL and checks that the import refuses it as not a listing, which the
// key check answers before the S3 listing is refused as other storage, and
// records and publishes nothing.
func TestSwathImportRefusesANULKey(t *testing.T) {
	directory := swathtest.Dataset(t, swathtest.NULKey)
	home := Home(t.TempDir())
	selected := openV1RecordAt(t, home)
	id := swathtest.StorageIDOf(t, selected.SwathTestBucket(t, "fixture-bucket"))

	selected.AssertImportRefused(t, id, directory, "not_a_listing")
	if root := observationOf(t, selected, id, ""); root != nil {
		t.Fatalf("refused import published %+v", root)
	}
}
