// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/varve/internal/storage"
)

// TestRecordsLeftOutAccountsForEveryOmission publishes a read of a folder
// that is not registered only when the version records every entry the
// read's tally counted as left out: by its place, or, past swath's bound,
// by an exact count. A file the tally could not size or identify is
// counted beside a recorded place but recorded nowhere, and a range whose
// count is gone proves nothing.
func TestRecordsLeftOutAccountsForEveryOmission(t *testing.T) {
	place := reader.Unread{Key: []byte("data/sub/locked/"), Reason: reader.UnreadPermissionDenied}
	located := reader.RefreshedRange{StartKey: []byte("data/sub/"), EndKey: []byte("data/sub0"), Unread: []reader.Unread{place}}
	counted := reader.RefreshedRange{StartKey: []byte("data/sub/"), EndKey: []byte("data/sub0"), UnreadTruncated: true, Unreadable: new(int64(1001))}
	uncounted := reader.RefreshedRange{StartKey: []byte("data/sub/"), EndKey: []byte("data/sub0"), UnreadTruncated: true}
	above := reader.RefreshedRange{StartKey: []byte("data/"), EndKey: []byte("data/\x00")}
	mount := reader.Unread{Key: []byte("data/sub/mnt/"), Reason: reader.UnreadOtherDevice}
	beside := reader.RefreshedRange{StartKey: []byte("data/sub/"), EndKey: []byte("data/sub0"), Unread: []reader.Unread{place, mount}}

	for _, test := range []struct {
		name   string
		unread int64
		ranges []reader.RefreshedRange
		want   bool
	}{
		{name: "each place recorded", unread: 1, ranges: []reader.RefreshedRange{above, located}, want: true},
		{name: "a place and a file the tally could not count", unread: 2, ranges: []reader.RefreshedRange{above, located}},
		{name: "places by their count", unread: 1001, ranges: []reader.RefreshedRange{counted}, want: true},
		{name: "fewer places counted than left out", unread: 1002, ranges: []reader.RefreshedRange{counted}},
		{name: "a count that is gone", unread: 1001, ranges: []reader.RefreshedRange{uncounted}},
		{name: "nothing recorded", unread: 1, ranges: []reader.RefreshedRange{above}},
		{name: "a place beside a nested mount, which is no omission", unread: 1, ranges: []reader.RefreshedRange{above, beside}, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			prepare := &rangePrepare{allowUnread: true}
			read := storage.PathRead{
				Path:               "data/sub",
				LeftOut:            true,
				UnregisteredTarget: true,
				Found:              map[string]storage.ObservationRecord{"data/sub": {UnreadEntriesOnly: &test.unread}},
			}
			if got := prepare.recordsLeftOut(read, refresh.Result{Replaced: test.ranges}); got != test.want {
				t.Fatalf("recordsLeftOut = %t, want %t", got, test.want)
			}
		})
	}
}

// TestRecordedPlacesFollowTheCapture keeps a strict folder capture from
// refusing a walk whose only places are nested mounts, and a registered
// folder's or a Bucket's capture from recording any place.
func TestRecordedPlacesFollowTheCapture(t *testing.T) {
	for _, test := range []struct {
		mode                       storage.CaptureMode
		local, unread, otherDevice bool
	}{
		{mode: storage.CaptureWhole, local: true},
		{mode: storage.CaptureFolder, local: true, otherDevice: true},
		{mode: storage.CaptureFolderWithGaps, local: true, unread: true},
		{mode: storage.CaptureFolder},
		{mode: storage.CaptureFolderWithGaps},
	} {
		unread, otherDevice := recordedPlaces(test.mode, test.local)
		if unread != test.unread || otherDevice != test.otherDevice {
			t.Errorf("recordedPlaces(%d, %t) = %t, %t, want %t, %t", test.mode, test.local, unread, otherDevice, test.unread, test.otherDevice)
		}
	}
}
