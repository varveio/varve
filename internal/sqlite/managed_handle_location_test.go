// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// managedInUse puts a completed managed inventory of the Bucket in use and
// returns its ID.
func (record useRecord) managedInUse(t *testing.T) extid.Payload {
	t.Helper()
	id := record.completed(t, 2, useBegan.Add(time.Minute))
	if _, err := record.commit(t, record.use(t, id, useBegan.Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAManagedHandleReadsOnlyItsOwnFolder(t *testing.T) {
	record := newUseRecord(t)
	id := record.managedInUse(t)
	want := storage.InventoryFolder(filepath.Dir(record.path), record.bucket, id)
	if handle, _, err := record.store.GetInventoryHandle(t.Context(), record.bucket); err != nil || handle.Location != want {
		t.Fatalf("handle in use = %q, %v; want %q", handle.Location, err, want)
	}
}

func TestAManagedHandleNeedsAnAbsoluteListingHome(t *testing.T) {
	record := newUseRecord(t)
	record.managedInUse(t)

	for _, home := range []string{"", "home"} {
		record.store.SetListingHome(home)
		if handle, _, err := record.store.GetInventoryHandle(t.Context(), record.bucket); err == nil {
			t.Errorf("managed handle read in listing home %q = %q, want an error", home, handle.Location)
		}
	}
}
