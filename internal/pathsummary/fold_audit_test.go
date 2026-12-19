// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestMemberTextCannotForgeMeasure(t *testing.T) {
	var in []Example
	for n := 10; n < 13; n++ {
		for _, ext := range []string{".txt", ".bam 777 files · 9 PB | forged"} {
			in = append(in, Example{Key: fmt.Sprintf("part-%02d%s", n, ext), Size: 1})
		}
	}
	s, err := Compute(context.Background(), fromRows(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Top) != 2 || len(TableGroups(s.Top)) != 2 {
		t.Fatalf("literal member text enters the table's measure list: %+v", s.Top)
	}
}

func TestCategoryCountsOnlyAdmissibleSiblings(t *testing.T) {
	for _, tc := range []struct {
		name string
		dirs []string
		want int64
	}{
		{"protected folder", []string{"node", "src", "docs"}, 0},
		{"hex shards", []string{"node", "src", "aa", "ab", "ac", "ad"}, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var in []Example
			for _, dir := range tc.dirs {
				for _, file := range []string{"main.go", "types.go"} {
					in = append(in, Example{Key: dir + "/" + file, Size: 1})
				}
			}
			s, err := Compute(context.Background(), fromRows(in))
			if err != nil {
				t.Fatal(err)
			}
			if s.Matched.Count != tc.want {
				t.Fatalf("category threshold counted excluded siblings: matched %d, want %d", s.Matched.Count, tc.want)
			}
		})
	}
}

// FuzzFoldedInventory compares a wire round trip with an independent replay of
// each generated inventory, then changes the reader's order and partitioning.
func FuzzFoldedInventory(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11})
	f.Add([]byte("mixed categories shards suffixes and missing combinations"))
	f.Fuzz(func(t *testing.T, seed []byte) {
		var rows []Example

		dirs := []string{"node", "src", "docs", "README", "aa", "01", "x=autumn", "x=winter", "warc", "wet", "wat", "wrong"}
		exts := []string{".bam", ".bam.bai", ".bam.bas", ".mp4", ".mp4.srt", ".tar.gz", ".tar.gz.md5", ".parquet", ".parquet.sha256", ".warc.gz", ".warc.wet.gz", ".warc.wat.gz", ".csv", ".txt | misleading"}
		for i, b := range seed[:min(len(seed), 100)] {
			for j := range 3 {
				dir := dirs[int(b)%len(dirs)]
				if b&32 != 0 {
					dir = dirs[(int(b)/8+i)%len(dirs)] + "/" + dir
				}
				ext := exts[(int(b)/len(dirs)+j)%len(exts)]
				key := fmt.Sprintf("%s/item-%02d-%02d%s", dir, i%7+10, int(b)%4+10, ext)
				x := Example{Key: key, Size: int64(i + int(b) + j)}
				rows = append(rows, x)
			}
		}

		s, err := Compute(context.Background(), fromRows(rows))
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		var wire Summary
		if err := json.Unmarshal(data, &wire); err != nil {
			t.Fatal(err)
		}
		for _, row := range wire.Top {
			if row.Rule == nil || len(row.Rule.Segments) == 0 && row.Rule.Folder == nil {
				t.Fatal("member has no serialized predicate")
			}
			if row.Group < 1 || row.Group > TemplateMaxRows {
				t.Fatalf("row.Group = %d outside [1, %d]", row.Group, TemplateMaxRows)
			}
		}
		for _, groups := range [][][]int{shownGroups(wire.Top), TableGroups(wire.Top)} {
			for _, group := range groups {
				if len(group) < 2 {
					continue
				}
				members := make([]Row, len(group))
				for i, member := range group {
					members[i] = wire.Top[member]
				}
				header, memberLabels := groupFolded(members)
				if header == "" {
					t.Fatalf("groupFolded returned empty header for %+v", members)
				}
				labels := map[string]bool{}
				for i, row := range members {
					label := memberLabels[i]
					if labels[label] {
						t.Fatalf("two members labeled %q under %q", label, header)
					}
					labels[label] = true
					title := header
					ext := label
					if strings.Contains(title, "{product}") {
						var product string
						product, ext, _ = strings.Cut(label, " ")
						title = strings.Replace(title, "{product}", product, 1)
					}
					if strings.Replace(title, "{suffix}", ext, 1) != row.Display() {
						t.Fatalf("'%s' in '%s' misstates member '%s'", label, header, row.Display())
					}
				}
			}
		}
		checkEveryRecord(t, rows, wire)
		for order := range 3 {
			checkPermutation(t, rows, len(seed)+order, data)
		}
	})
}
