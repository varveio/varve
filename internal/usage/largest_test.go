// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// heavyName is a file handed to heavyFiles; file numbers it.
type heavyName struct {
	file int
	size int64
}

// TestHeavyFilesKeepEveryFileThatHoldsTheShare hands two tallies files in
// a random order and merges them, as the scan does, and checks that every
// file holding 1/200 of the files' bytes is kept. At the bound, 200 files
// hold exactly the share each: all 200 are kept.
// Beside it, one file of 101 bytes holds exactly the share of 20,101, and
// is kept though 200 files of 100 bytes reach the trim right below it,
// and a trim after that keeps it too.
func TestHeavyFilesKeepEveryFileThatHoldsTheShare(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 81))

	var shared []heavyName
	for file := range 200 {
		shared = append(shared, heavyName{file: file, size: 1 << 20})
	}

	edge := []heavyName{{file: 0, size: 101}}
	for file := 1; file <= 200; file++ {
		edge = append(edge, heavyName{file: file, size: 100})
	}

	for _, tc := range []struct {
		name  string
		names []heavyName
		kept  int
	}{
		{"200 files at the share", shared, 200},
		{"one file at the floor", edge, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			names := append([]heavyName(nil), tc.names...)
			random.Shuffle(len(names), func(i, j int) { names[i], names[j] = names[j], names[i] })
			sizes := map[int]int64{}
			for _, name := range names {
				sizes[name.file] = name.size
			}
			var total int64
			for _, size := range sizes {
				total += size
			}

			var first, second heavyFiles
			for at, name := range names {
				item := object{key: fmt.Appendf(nil, "d/f%d-%d", name.file, at), size: name.size}
				if at%2 == 0 {
					first.add(item, "", 0)
				} else {
					second.add(item, "", 0)
				}
			}
			first.merge(second)
			first.trim()

			holding := 0
			for _, file := range first.kept {
				if file.size*largestShare >= total {
					holding++
				}
			}
			want := 0
			for _, name := range names {
				if name.size*largestShare >= total {
					want++
				}
			}
			if holding != want || want != tc.kept {
				t.Fatalf("%d files of %d bytes in all hold the share and %d of them are kept, want %d", want, total, holding, tc.kept)
			}
		})
	}
}

// TestHeavyFilesRankByAllocationKeepSpaceOnDisk keeps a Filesystem's files
// by their known space on disk: a sparse file of 1 GiB with no blocks and
// a file whose blocks are unknown are none of them, and a file of 10 bytes
// in one block is. By their lengths all three are kept, the longest first.
func TestHeavyFilesRankByAllocationKeepSpaceOnDisk(t *testing.T) {
	items := []object{
		{key: []byte("sparse"), size: 1 << 30, identity: Identity{Counted: true}},
		{key: []byte("unknown"), size: 5000, identity: Identity{Counted: true, allocation: Allocation{Missing: 1}}},
		{key: []byte("dense"), size: 10, identity: Identity{Counted: true, allocation: Allocation{Bytes: 4096}}},
	}

	for _, tc := range []struct {
		ranking Ranking
		want    string
	}{
		{RankByAllocation, "dense"},
		{RankByBytes, "sparse unknown dense"},
	} {
		files := heavyFiles{ranking: tc.ranking}
		for _, item := range items {
			files.add(item, "", 0)
		}
		files.trim()

		var kept []string
		for _, file := range files.kept {
			kept = append(kept, file.key)
		}
		if got := strings.Join(kept, " "); got != tc.want {
			t.Fatalf("ranking %d keeps %q, want %q", tc.ranking, got, tc.want)
		}
	}
}

// TestComputeKeepsAHardLinkedFileOnceAmongTheLargest lists one file under
// a/x and b/z: it is one of Heaviest.Files, under a/x, the name the total
// counts it under, in whichever order the names arrive.
func TestComputeKeepsAHardLinkedFileOnceAmongTheLargest(t *testing.T) {
	rows := []testRow{
		entryRow("a/", "dir", 0, 0),
		entryRow("a/x", "file", 100, 7),
		entryRow("b/", "dir", 0, 0),
		entryRow("b/z", "file", 100, 7),
		entryRow("c", "file", 5, 0),
	}

	for name, objects := range map[string]Scanner{"in key order": memoryRun(rows), "reversed": reversedRun(rows)} {
		run := Run{Objects: objects, ID: "run", PublishedAt: published}
		result, err := Compute(t.Context(), run, Request{Parts: AllParts, Components: true, Largest: true})
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, file := range result.Heaviest.Files {
			keys = append(keys, file.Key)
		}
		if !slices.Equal(keys, []string{"a/x", "c"}) {
			t.Errorf("%s: largest files %q, want [a/x c]", name, keys)
		}
	}
}
