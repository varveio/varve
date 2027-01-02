// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
)

// TestFilesystemMeasureAddsWhatIsKnown sums the lengths and the blocks
// that a listing records and counts beside each sum what it leaves out: a
// file of no recorded blocks, a file of no recorded length and the root,
// whose own blocks no listing records. The file of no length is in no
// size band and no largest file, and among the heaviest, by their blocks,
// it is an unsized file.
func TestFilesystemMeasureAddsWhatIsKnown(t *testing.T) {
	sized := localEntry("data/a", 4096, nil)
	sized.Size = new(int64(5))
	blockless := localEntry("data/b", 0, nil)
	blockless.Size, blockless.AllocatedBytes = new(int64(3)), nil
	unsized := localEntry("data/c", 8192, nil)
	entries := entryWalker{localEntry("data/", 512, nil), sized, blockless, unsized}

	result, err := Compute(t.Context(), Run{Objects: WalkedLengths(entries, nil)}, Request{Parts: AllParts, FilesystemMeasures: true, Components: true, Largest: true, Ranking: RankByAllocation})
	if err != nil {
		t.Fatal(err)
	}

	folder := Measure{Objects: 3, Bytes: 8, Unsized: 1, Allocation: Allocation{Bytes: 4096 + 8192 + 512, Known: 3, Missing: 1}}
	scoped := folder
	scoped.merge(Measure{Allocation: Allocation{Missing: 1}})
	if result.Scoped != scoped || len(result.Children) != 1 || result.Children[0].Measure != folder {
		t.Fatalf("scoped = %+v, children = %+v, want %+v and one folder of %+v", result.Scoped, result.Children, scoped, folder)
	}
	if !result.Scoped.SizeKnown() || !result.Scoped.Allocation.Recorded() {
		t.Errorf("scoped = %+v, want both sizes known", result.Scoped)
	}

	heaviest := result.Heaviest.Files
	if len(heaviest) != 2 || heaviest[0].Key != "data/c" || heaviest[1].Key != "data/a" {
		t.Fatalf("heaviest files = %+v, want data/c, then data/a", heaviest)
	}
	if want := (Measure{Objects: 1, Unsized: 1, Allocation: Allocation{Bytes: 8192, Known: 1}}); heaviest[0].Measure != want {
		t.Errorf("heaviest file of no length = %+v, want %+v", heaviest[0].Measure, want)
	}
	if want := (Measure{Objects: 1, Bytes: 5, Allocation: Allocation{Bytes: 4096, Known: 1}}); heaviest[1].Measure != want {
		t.Errorf("heaviest file of 5 bytes = %+v, want %+v", heaviest[1].Measure, want)
	}

	var banded int64
	for _, band := range result.Sizes {
		banded += band.Objects
	}
	if banded != 2 || len(result.Largest) != 2 {
		t.Errorf("size bands hold %d files and largest %+v, want the 2 files of known length", banded, result.Largest)
	}
}

// TestMeasureWithNothingKnown has no size where something was counted
// and nothing of it is known, and a known 0 where nothing was counted.
func TestMeasureWithNothingKnown(t *testing.T) {
	for _, test := range []struct {
		measure   Measure
		size      bool
		allocated bool
	}{
		{Measure{}, true, true},
		{Measure{Objects: 1, Unsized: 1, Allocation: Allocation{Missing: 1}}, false, false},
		{Measure{Objects: 2, Unsized: 1, Allocation: Allocation{Known: 1, Missing: 1}}, true, true},
	} {
		if test.measure.SizeKnown() != test.size || test.measure.Allocation.Recorded() != test.allocated {
			t.Errorf("%+v: size known %t, allocation recorded %t, want %t and %t", test.measure,
				test.measure.SizeKnown(), test.measure.Allocation.Recorded(), test.size, test.allocated)
		}
	}
}

// TestBucketMeasureCountsUnsizedObjects counts an object of no recorded
// length in its class and its folder, beside the lengths that are known.
func TestBucketMeasureCountsUnsizedObjects(t *testing.T) {
	class := "STANDARD"
	sized := listing.Entry{Key: []byte("logs/a"), Kind: listing.KindObject, Size: new(int64(7)), StorageClass: &class}
	unsized := listing.Entry{Key: []byte("logs/b"), Kind: listing.KindObject, StorageClass: &class}

	result, err := Compute(t.Context(), Run{Objects: Walked(entryWalker{sized, unsized})}, Request{Parts: AllParts})
	if err != nil {
		t.Fatal(err)
	}

	want := Measure{Objects: 2, Bytes: 7, Unsized: 1}
	if result.Scoped != want || len(result.Children) != 1 || result.Children[0].Measure != want ||
		len(result.Classes) != 1 || result.Classes[0].Measure != want || result.Classes[0].Billable != 7 {
		t.Fatalf("scoped = %+v, children = %+v, classes = %+v, want %+v throughout, 7 bytes billed", result.Scoped, result.Children, result.Classes, want)
	}
}

// TestListingBelowTheRootLeavesOutNoRoot counts the root's own blocks as
// left out of a listing that starts at the root, and not of one that
// starts below it, whose root is of no listing.
func TestListingBelowTheRootLeavesOutNoRoot(t *testing.T) {
	file := localEntry("lab/a.txt", 4096, nil)
	file.Size = new(int64(4))
	for _, below := range []bool{false, true} {
		run := Run{Objects: WalkedLengths(entryWalker{file}, nil), BelowRoot: below}
		result, err := Compute(t.Context(), run, Request{Parts: AllParts, FilesystemMeasures: true, Components: true})
		if err != nil {
			t.Fatal(err)
		}
		want := Allocation{Bytes: 4096, Known: 1}
		if !below {
			want.Missing = 1
		}
		if result.Scoped.Allocation != want {
			t.Errorf("below the root %t: allocation = %+v, want %+v", below, result.Scoped.Allocation, want)
		}
	}
}

// TestTimelineOlderLeavesOutBinnedUnsizedFiles keeps a dated file of no
// recorded length in its bin and out of older, which holds only the files
// before the first bin.
func TestTimelineOlderLeavesOutBinnedUnsizedFiles(t *testing.T) {
	unsized := row("b", 0, time.Minute, "")
	unsized.Size = new(unknownLength)

	result := compute(t, Request{Parts: AllParts}, row("a", 7, time.Minute, ""), unsized)

	if result.Timeline.Older != (Measure{}) {
		t.Errorf("older = %+v, want nothing", result.Timeline.Older)
	}
}
