// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

// TestBucketNamePageFromStoredFigures lists the levels of a Bucket whose
// figures are counted (storedRecord): its root, registered folders with
// registered folders under them, a folder marker that holds more, a lone
// one, a registered folder that holds nothing and one that is a folder
// marker alone. A child of the root or of a registered folder is sized
// from the stored totals, and the inventory sums no prefix of it. Once
// the figures are not complete for the paths registered, every page is
// the same page, member for member, costs included, sized by sums.
func TestBucketNamePageFromStoredFigures(t *testing.T) {
	record, bucket := storedRecord(t)
	source := listingread.New(record.Store, listingread.Options{})
	t.Cleanup(func() { _ = source.Close() })
	service := teststorage.NewExplore(record.Store, explore.Readers{Buckets: source, Usages: source}, nil)
	_, summed, reset := countReads(browseHarness{Source: source}, nil)

	levels := []string{"", "a/", "a/b/", "n/", "q/"}
	list := func(t *testing.T, path string) []explore.Entry {
		t.Helper()
		page, err := service.ListEntries(t.Context(), bucket, path, explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 100})
		if err != nil || page.NextCursor != nil {
			t.Fatalf("entries of %q = %+v, %v", path, page, err)
		}
		return page.Items
	}

	stored := map[string][]explore.Entry{}
	for _, path := range levels {
		reset()
		stored[path] = list(t, path)
		// n/ and q/ are registered nowhere: their children are summed. A
		// lone folder marker, m/, is no child folder of a profile, which
		// counts it among the objects directly in the path: it is summed,
		// one object.
		want := []string(nil)
		if path == "" {
			want = []string{"m/"}
		}
		if registered := path != "n/" && path != "q/"; registered && !reflect.DeepEqual(*summed, want) {
			t.Errorf("entries of %q summed %q, want %q, every other prefix from the stored totals", path, *summed, want)
		}
		for _, entry := range stored[path] {
			if (entry.Kind == explore.EntryKindPrefix || entry.Kind == explore.EntryKindObjectAndPrefix) && (entry.Subtree == nil || entry.NotSized) {
				t.Errorf("%q in %q = %+v, want it sized", entry.Key, path, entry)
			}
		}
	}
	kinds := map[string]explore.EntryKind{}
	for _, entry := range stored[""] {
		kinds[string(entry.Key)] = entry.Kind
		if string(entry.Key) == "q/" && entry.Cost == nil {
			t.Errorf("q/ = %+v, want its estimate from the stored totals", entry)
		}
	}
	for key, kind := range map[string]explore.EntryKind{"a/": explore.EntryKindObjectAndPrefix, "m/": explore.EntryKindObject, "n/": explore.EntryKindPrefix, "q/": explore.EntryKindPrefix, "e": explore.EntryKindObject} {
		if kinds[key] != kind {
			t.Errorf("%q is a %q, want %q", key, kinds[key], kind)
		}
	}

	swathtest.LeaveFiguresIncomplete(t, record.ListerRecord)
	for _, path := range levels {
		reset()
		summedPage := list(t, path)
		if path == "" && len(*summed) == 0 {
			t.Errorf("entries of the root summed nothing once the figures were not complete")
		}
		if !reflect.DeepEqual(withoutRegistrationTimes(summedPage), withoutRegistrationTimes(stored[path])) {
			t.Errorf("entries of %q by sums differ from those from stored totals:\n sums %+v\nstored %+v", path, summedPage, stored[path])
		}
	}
}

// withoutRegistrationTimes are entries with their registrations' update
// times cleared, which a change of other registrations can move.
func withoutRegistrationTimes(entries []explore.Entry) []explore.Entry {
	cleared := make([]explore.Entry, len(entries))
	for index, entry := range entries {
		if entry.Registration != nil {
			registration := *entry.Registration
			registration.UpdatedAt = registration.RegisteredAt
			entry.Registration = &registration
		}
		cleared[index] = entry
	}
	return cleared
}
