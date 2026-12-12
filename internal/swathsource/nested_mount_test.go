// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/reader/view"
)

// placedInventory is an inventory whose walk hands on its entries and
// then places, as swath's view of a partial refresh does, and whose gaps
// are those places.
type placedInventory struct {
	gapInventory
	entries   []listing.Entry
	places    []listing.Unread
	unlocated int64
	// mountsCounted is a range whose places, too many to record, were all
	// nested mounts: the walk's evidence then has no count.
	mountsCounted bool
}

func (inventory placedInventory) Walk(_ context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	if err := emit(listing.WalkBatch{Entries: inventory.entries}); err != nil {
		return listing.WalkSummary{}, err
	}
	if len(inventory.places) > 0 {
		if err := emit(listing.WalkBatch{Unread: inventory.places}); err != nil {
			return listing.WalkSummary{}, err
		}
	}
	evidence := listing.Evidence{Unlocated: &inventory.unlocated}
	if inventory.mountsCounted {
		evidence.Unlocated = nil
	}
	return listing.WalkSummary{
		Entries:  int64(len(inventory.entries)),
		Unread:   int64(len(inventory.places)),
		Complete: len(inventory.places) == 0 && inventory.unlocated == 0 && !inventory.mountsCounted,
		Evidence: evidence,
	}, nil
}

func (inventory placedInventory) Gaps([]byte, bool) (view.Gaps, error) {
	return view.Gaps{Unread: inventory.places, Unlocated: inventory.unlocated > 0, UnlocatedOtherDevice: inventory.mountsCounted}, nil
}

// TestOpenedInventoryKeepsNestedMountsOutOfItsGaps reads an inventory a
// partial refresh recorded a nested mount in, as a place it did not
// enter: the walk and the gaps hand on only the places it could not read,
// the summary counts only those, and a walk whose only place was the
// mount is complete unless the listing has an unlocated gap. A former
// mount, whose row the range no longer holds, is a gap.
func TestOpenedInventoryKeepsNestedMountsOutOfItsGaps(t *testing.T) {
	mount := listing.Unread{Key: []byte("a/mnt/"), Reason: fmt.Errorf("%w: on another device than the root", listing.ErrOtherDevice)}
	locked := listing.Unread{Key: []byte("a/locked/"), Reason: listing.ErrAuth}
	under := listing.Unread{Key: []byte("a/mnt/x/"), Reason: mount.Reason}
	entries := []listing.Entry{{Key: []byte("a/"), Kind: listing.KindDir}, {Key: []byte("a/mnt/"), Kind: listing.KindDir}}

	for _, test := range []struct {
		name          string
		places        []listing.Unread
		unlocated     int64
		mountsCounted bool
		mounts        []string
		want          []listing.Unread
		complete      bool
	}{
		{name: "a nested mount alone", places: []listing.Unread{mount}, complete: true},
		{name: "a nested mount beside a listing's unlocated gap", places: []listing.Unread{mount}, unlocated: 1},
		{name: "a nested mount and a folder it could not read", places: []listing.Unread{locked, mount}, want: []listing.Unread{locked}},
		{name: "a former mount whose row a later read restated", places: []listing.Unread{mount}, mounts: []string{}, want: []listing.Unread{mount}},
		{name: "a walk under a mount", places: []listing.Unread{under}, want: nil, complete: true},
		{name: "nested mounts too many to record", mountsCounted: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			mounts := test.mounts
			if mounts == nil {
				mounts = []string{"a/mnt/"}
			}
			inventory := mountsKept{
				gapInventory: placedInventory{entries: entries, places: test.places, unlocated: test.unlocated, mountsCounted: test.mountsCounted},
				mounts:       mounts,
			}

			var handed []listing.Unread
			var batches int
			summary, err := inventory.Walk(t.Context(), listing.WalkRequest{}, func(batch listing.WalkBatch) error {
				batches++
				handed = append(handed, batch.Unread...)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if !sameKeys(handed, test.want) || summary.Unread != int64(len(test.want)) || summary.Complete != test.complete || summary.Entries != 2 {
				t.Fatalf("walk handed %q, summary %+v; want %q, complete %t", keys(handed), summary, keys(test.want), test.complete)
			}
			if len(test.want) == 0 && batches != 1 {
				t.Fatalf("walk handed %d batches, want only the entries'", batches)
			}

			gaps, err := inventory.Gaps([]byte("a/"), true)
			if err != nil || !sameKeys(gaps.Unread, test.want) {
				t.Fatalf("gaps = %q, %v; want %q", keys(gaps.Unread), err, keys(test.want))
			}
		})
	}
}

// concurrentInventory is an inventory whose walk hands each of its
// batches to emit on a goroutine of its own, all at once, as swath's
// parallel walk of an inventory does when the request allows it.
type concurrentInventory struct {
	gapInventory
	batches []listing.WalkBatch
}

func (inventory concurrentInventory) Walk(_ context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	var summary listing.WalkSummary
	for _, batch := range inventory.batches {
		summary.Entries += int64(len(batch.Entries))
		summary.Unread += int64(len(batch.Unread))
	}

	start := make(chan struct{})
	errs := make(chan error, len(inventory.batches))
	var workers sync.WaitGroup
	for _, batch := range inventory.batches {
		workers.Go(func() {
			<-start
			errs <- emit(batch)
		})
	}
	close(start)
	workers.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			return summary, err
		}
	}

	none := int64(0)
	summary.Evidence = listing.Evidence{Unlocated: &none}
	return summary, nil
}

// TestKeptMountsUnderConcurrentEmits walks an inventory that hands nested
// mounts' places to emit from several goroutines at once: the walk leaves
// out every one of them and is complete. Run with -race.
func TestKeptMountsUnderConcurrentEmits(t *testing.T) {
	const workers = 8
	reason := fmt.Errorf("%w: on another device than the root", listing.ErrOtherDevice)
	var batches []listing.WalkBatch
	var mounts []string
	for worker := range workers {
		mount := fmt.Sprintf("a/mnt%d/", worker)
		mounts = append(mounts, mount)
		batches = append(batches, listing.WalkBatch{
			Entries: []listing.Entry{{Key: []byte(mount), Kind: listing.KindDir}},
			Unread:  []listing.Unread{{Key: []byte(mount), Reason: reason}},
		})
	}
	inventory := mountsKept{gapInventory: concurrentInventory{batches: batches}, mounts: mounts}

	var handed atomic.Int64
	summary, err := inventory.Walk(t.Context(), listing.WalkRequest{Workers: workers, ConcurrentEmit: true}, func(batch listing.WalkBatch) error {
		if len(batch.Unread) != 0 {
			return fmt.Errorf("walk handed on places %q", keys(batch.Unread))
		}
		handed.Add(int64(len(batch.Entries)))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if handed.Load() != workers || summary.Unread != 0 || !summary.Complete {
		t.Fatalf("walk handed %d entries, summary %+v; want %d entries, no places, complete", handed.Load(), summary, workers)
	}
}

func keys(places []listing.Unread) []string {
	out := make([]string, 0, len(places))
	for _, place := range places {
		out = append(out, string(place.Key))
	}
	return out
}

func sameKeys(got, want []listing.Unread) bool {
	return fmt.Sprint(keys(got)) == fmt.Sprint(keys(want))
}

// TestHeldMounts holds a nested mount while the range piece that records
// it holds its own row, and not once a later read restated that row.
func TestHeldMounts(t *testing.T) {
	mount := reader.Unread{Key: []byte("a/m/"), Reason: reader.UnreadOtherDevice}
	locked := reader.Unread{Key: []byte("a/l/"), Reason: reader.UnreadPermissionDenied}
	whole := reader.RefreshedRange{StartKey: []byte("a/"), EndKey: []byte("a0"), Unread: []reader.Unread{locked, mount}}
	before := reader.RefreshedRange{StartKey: []byte("a/"), EndKey: []byte("a/m/"), Unread: []reader.Unread{mount}}
	after := reader.RefreshedRange{StartKey: []byte("a/m/x0"), EndKey: []byte("a0"), Unread: []reader.Unread{mount}}

	if got := HeldMounts(reader.Metadata{RefreshedRanges: []reader.RefreshedRange{whole}}); fmt.Sprint(got) != "[a/m/]" {
		t.Fatalf("held = %q, want the mount", got)
	}
	if got := HeldMounts(reader.Metadata{RefreshedRanges: []reader.RefreshedRange{before, after}}); len(got) != 0 {
		t.Fatalf("held after a read restated the mount's row = %q, want none", got)
	}

	// A mount the listing recorded is held until a refresh reads at or
	// under it, restating its row.
	listed := reader.Metadata{Coverage: &reader.Coverage{Unread: []reader.Unread{locked, mount}}}
	if got := HeldMounts(listed); fmt.Sprint(got) != "[a/m/]" {
		t.Fatalf("held of the listing = %q, want its mount", got)
	}
	listed.RefreshedRanges = []reader.RefreshedRange{{StartKey: []byte("b/"), EndKey: []byte("b0")}}
	if got := HoldsMount(HeldMounts(listed), []byte("a/m/")); !got {
		t.Fatal("a refresh elsewhere let go of the listing's mount")
	}
	listed.RefreshedRanges = []reader.RefreshedRange{{StartKey: []byte("a/m/x/"), EndKey: []byte("a/m/x0")}}
	if got := HeldMounts(listed); len(got) != 0 {
		t.Fatalf("held after a refresh under the listing's mount = %q, want none", got)
	}
	if !HoldsMount([]string{"a/m/"}, []byte("a/m/x/")) || HoldsMount([]string{"a/m/"}, []byte("a/n/")) {
		t.Fatal("HoldsMount holds only keys at or under a mount")
	}
}

// TestReadAgainPlacesAreNoGaps: a place the listing records above its own
// output folder, which a later read read again whole but for that folder
// and its name, is no gap; one the reads left part of, or one a range
// records again, still is.
func TestReadAgainPlacesAreNoGaps(t *testing.T) {
	coverage := &reader.Coverage{OwnOutputExclusions: []string{"top/inv/"}, Unread: []reader.Unread{
		{Key: []byte("top/"), Reason: reader.UnreadPermissionDenied},
		{Key: []byte("other/"), Reason: reader.UnreadPermissionDenied},
	}}
	pieces := []reader.RefreshedRange{
		{StartKey: []byte("top/"), EndKey: []byte("top/inv")},
		{StartKey: []byte("top/inv\x00"), EndKey: []byte("top/inv/")},
		{StartKey: []byte("top/inv0"), EndKey: []byte("top0")},
		{StartKey: []byte("other/a/"), EndKey: []byte("other/a0")},
	}
	if got := rereadPlaces(reader.Metadata{Coverage: coverage, RefreshedRanges: pieces}); !slices.Equal(got, []string{"top/"}) {
		t.Fatalf("rereadPlaces = %q, want top/ alone", got)
	}
	again := slices.Clone(pieces)
	again[0].Unread = []reader.Unread{{Key: []byte("top/"), Reason: reader.UnreadPermissionDenied}}
	if got := rereadPlaces(reader.Metadata{Coverage: coverage, RefreshedRanges: again}); len(got) != 0 {
		t.Fatalf("rereadPlaces of a place a range records again = %q, want none", got)
	}
	if got := rereadPlaces(reader.Metadata{Coverage: coverage, RefreshedRanges: pieces[1:]}); len(got) != 0 {
		t.Fatalf("rereadPlaces of a place read in part = %q, want none", got)
	}
}

// TestReadAgainOfAnEntryOfUnknownKind: an entry the listing could not
// tell the kind of is recorded by its bare key ("a"). A refresh of a/b
// restates that key alone: a is not read again, as a/other was not read.
// Ranges that hold the key and every key under "a/" read it again.
func TestReadAgainOfAnEntryOfUnknownKind(t *testing.T) {
	coverage := &reader.Coverage{}
	below := []reader.RefreshedRange{
		{StartKey: []byte("a"), EndKey: []byte("a\x00")},
		{StartKey: []byte("a/b/"), EndKey: []byte("a/b0")},
	}
	if ReadAgain(reader.Metadata{Coverage: coverage, RefreshedRanges: below}, []byte("a")) {
		t.Fatal("ReadAgain(a) after a refresh of a/b = true, want false")
	}
	whole := []reader.RefreshedRange{
		{StartKey: []byte("a"), EndKey: []byte("a\x00")},
		{StartKey: []byte("a/"), EndKey: []byte("a0")},
	}
	if !ReadAgain(reader.Metadata{Coverage: coverage, RefreshedRanges: whole}, []byte("a")) {
		t.Fatal("ReadAgain(a) after a refresh of all of a = false, want true")
	}
}
