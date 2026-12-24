// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"slices"
	"testing"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/swathsource"
)

// panickingInventory is a listing whose Close panics.
type panickingInventory struct {
	swathsource.Inventory
}

func (panickingInventory) Close() error { panic("the listing failed to close") }

// recovered runs release and reports whether it panicked.
func recovered(release func()) (panicked bool) {
	defer func() { panicked = recover() != nil }()
	release()
	return false
}

// TestAReleaseThatPanicsStillGivesBackTheAdmission closes the readers of
// a listing, whose Close panics, and calls releases of which one panics:
// each panic reaches the caller, and every later release, the admission
// among them, still runs, in its order.
func TestAReleaseThatPanicsStillGivesBackTheAdmission(t *testing.T) {
	var ran []string
	record := func(name string) func() { return func() { ran = append(ran, name) } }

	t.Run("releasing", func(t *testing.T) {
		ran = nil
		release := releasing(record("lease"), func() { ran = append(ran, "panics"); panic("a release failed") }, record("admission"))
		if !recovered(release) || !slices.Equal(ran, []string{"lease", "panics", "admission"}) {
			t.Fatalf("ran %q, want every release in order and the panic", ran)
		}
	})
	t.Run("an inventory observer", func(t *testing.T) {
		ran = nil
		observer := &inventoryObserver{inventory: panickingInventory{}, release: record("admission")}
		if !recovered(func() { _ = observer.Close() }) || !slices.Equal(ran, []string{"admission"}) {
			t.Fatalf("ran %q, want the admission given back and the panic", ran)
		}
	})
	t.Run("a Filesystem's inventory observer", func(t *testing.T) {
		ran = nil
		observer := &filesystemInventoryObserver{inventory: localfs.Inventory{Lister: panickingInventory{}}, release: record("admission")}
		if !recovered(func() { _ = observer.Close() }) || !slices.Equal(ran, []string{"admission"}) {
			t.Fatalf("ran %q, want the admission given back and the panic", ran)
		}
	})
	t.Run("a version's capture", func(t *testing.T) {
		ran = nil
		capture := &versionCapture{listed: panickingInventory{}, admission: record("admission")}
		if !recovered(capture.release) || !slices.Equal(ran, []string{"admission"}) {
			t.Fatalf("ran %q, want the admission given back and the panic", ran)
		}
	})
}

// panicked runs f and returns what it panicked with, nil for nothing.
func panicked(f func()) (value any) {
	defer func() { value = recover() }()
	f()
	return nil
}
