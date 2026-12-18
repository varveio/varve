// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

// mixedListing is a listing of about 26,000 files in key order that holds
// each kind of name discovery reads: opaque ids and short hex ids in file
// names, counters beside words, a one-digit number in file names
// (res1km) and in folder names, three one-digit folders of unrelated
// names, dates, UUIDs, hex shards, a category of folders and a family of
// repeated folders.
func mixedListing() []Example {
	r := rand.New(rand.NewPCG(1, 2))
	token := func(alphabet string, n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = alphabet[r.IntN(len(alphabet))]
		}
		return string(b)
	}
	const base32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	const hex = "0123456789abcdef"
	var keys []string
	add := func(format string, args ...any) { keys = append(keys, fmt.Sprintf(format, args...)) }
	for range 6000 {
		add("objects/%s.bin", token(base32, 16))
	}
	for range 400 {
		tile := token(base32, 5)
		for p := 1; p <= 4; p++ {
			add("tiles/%s/part-%02d.parquet", tile, p)
		}
	}
	for d := 1; d <= 28; d++ {
		for i := 1; i <= 120; i++ {
			add("logs/2024-01-%02d/report_%03d.csv", d, i)
		}
	}
	for a := 1; a <= 6; a++ {
		for b := 1; b <= 6; b++ {
			add("grid/%d_%d.bin", a, b)
		}
	}
	for run := 1; run <= 9; run++ {
		for c := range 8 {
			add("runs/run%d/chunk_%d_of_10.parquet", run, c)
		}
	}
	for range 3000 {
		add("cells/%s_fp.fgb", token(hex, 3))
	}
	for range 4000 {
		add("shards/%s/%s.json", token(hex, 2), token(hex, 12))
	}
	for range 2000 {
		add("events/%08x-%04x-4%03x-a%03x-%012x.json", r.Uint32(), r.IntN(1<<16), r.IntN(1<<12), r.IntN(1<<12), r.Uint64()>>16)
	}
	for _, w := range []string{"align", "build", "clean", "serve", "train"} {
		for i := 1; i <= 50; i++ {
			add("scripts/%s_%03d.sh", w, i)
		}
	}
	for res := 1; res <= 4; res++ {
		for n := 1; n <= 50; n++ {
			add("bands/res%dkm_%03d.tif", res, n)
		}
	}
	for level := range 6 {
		for n := range 100 {
			add("levels/%d/tile_%03d.png", level, n)
		}
	}
	// Three one-digit folders of names that share no relative shape: the
	// most shapes their evidence compares.
	for i := range 1365 {
		w := string([]byte{byte('a' + i/676), byte('a' + i/26%26), byte('a' + i%26)})
		for d, c := range "abc" {
			add("forms/%d/%c%s.dat", d+1, c, w)
		}
	}
	for _, sample := range []string{"amber", "basil", "cedar", "delta", "ember", "fjord", "grove", "heath"} {
		for _, report := range []string{"align", "bases", "cover", "depth", "flags", "gains", "inset", "reads", "trims", "yield"} {
			for n := range 25 {
				add("samples/%s/qc/%s_%02d.txt", sample, report, n)
			}
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	listing := make([]Example, len(keys))
	for i, k := range keys {
		listing[i] = Example{Key: k, Size: int64(100 + r.IntN(10000))}
	}
	return listing
}

// BenchmarkLearnAndRecount learns rules from a sample of 4,096 names of a
// mixed listing, the most a stored path keeps, and counts the whole
// listing against them, as a stored path's count does.
func BenchmarkLearnAndRecount(b *testing.B) {
	listing := mixedListing()
	ctx := context.Background()
	run := func() (*Rules, Summary) {
		s := NewSampler(4096)
		for _, x := range listing {
			if err := s.Add(x.Key, x.Size); err != nil {
				b.Fatal(err)
			}
		}
		rules, err := Learn(ctx, s, "")
		if err != nil {
			b.Fatal(err)
		}
		sum, err := rules.Recount(ctx, fromRows(listing), int64(len(listing)))
		if err != nil {
			b.Fatal(err)
		}
		return rules, sum
	}
	_, sum := run()
	titles := rowTitles(sum)
	for _, want := range []string{
		"6000 objects/{name · >256 values}.bin",
		"2116 cells/{name · >256 values}_fp.fgb",
		"200 bands/res{1,2,3,4}km_{001..050}.tif",
		"600 levels/{0..5}/tile_{000..099}.png",
		"2000 samples/{name · 8 values}/qc/{250 paths}",
	} {
		if !slices.Contains(titles, want) {
			b.Fatalf("the listing of %d files makes no row %q: %v", len(listing), want, titles)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		run()
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(listing)), "ns/file")
}
