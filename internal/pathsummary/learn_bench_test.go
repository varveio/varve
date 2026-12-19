// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// mixedListing is a listing of about 26,000 files in key order that holds
// each kind of name discovery reads: opaque ids and short hex ids in file
// names, folders named by ids, counters beside words, a one-digit number in file names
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

// ordinaryListing is a listing of about 21,000 files in key order of
// names in which discovery reads no id and no one-digit number: dates,
// counters, hex ids, UUIDs, partitions, words before counters and a
// family of repeated folders. It measures what the id reading and the
// one-digit evidence cost where they find nothing.
func ordinaryListing() []Example {
	r := rand.New(rand.NewPCG(3, 4))
	token := func(alphabet string, n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = alphabet[r.IntN(len(alphabet))]
		}
		return string(b)
	}
	const hex = "0123456789abcdef"
	var keys []string
	add := func(format string, args ...any) { keys = append(keys, fmt.Sprintf(format, args...)) }
	for d := 1; d <= 28; d++ {
		for i := 1; i <= 120; i++ {
			add("logs/2024-01-%02d/report_%03d.csv", d, i)
		}
	}
	for range 4000 {
		add("shards/%s/%s.json", token(hex, 2), token(hex, 12))
	}
	for range 3000 {
		add("events/%08x-%04x-4%03x-a%03x-%012x.json", r.Uint32(), r.IntN(1<<16), r.IntN(1<<12), r.IntN(1<<12), r.Uint64()>>16)
	}
	for _, w := range []string{"align", "build", "clean", "serve", "train"} {
		for i := 10; i <= 99; i++ {
			add("scripts/%s_%03d.sh", w, i)
		}
	}
	for m := 10; m <= 12; m++ {
		for i := range 800 {
			add("warehouse/year=2024/month=%02d/part-%05d.parquet", m, i)
		}
	}
	for i := range 3000 {
		add("photos/IMG_%04d.jpg", 1000+i)
	}
	for range 3000 {
		add("objects/%s.bin", token(hex, 40))
	}
	for _, sample := range []string{"amber", "basil", "cedar", "delta", "ember", "fjord", "grove", "heath"} {
		for _, report := range []string{"align", "bases", "cover", "depth", "flags", "gains", "inset", "reads", "trims", "yield"} {
			for n := 10; n < 35; n++ {
				add("samples/%s/qc/%s_%02d.txt", sample, report, n)
			}
		}
	}
	keys = append(keys, "README.md", "LICENSE", "notes.txt", "setup.cfg")
	slices.Sort(keys)
	keys = slices.Compact(keys)
	listing := make([]Example, len(keys))
	for i, k := range keys {
		listing[i] = Example{Key: k, Size: int64(100 + r.IntN(10000))}
	}
	return listing
}

// idFolderListing is 2,000 folders named by ids, each holding the same
// 15 kinds of file, 30,000 files in key order: a row of each kind over
// every folder.
func idFolderListing() []Example {
	r := rand.New(rand.NewPCG(5, 6))
	kinds := strings.Fields("report.pdf summary.json photo.jpg thumb.png notes.txt data.csv index.html style.css app.js log.txt meta.xml map.geojson table.parquet model.bin config.yaml")
	var keys []string
	for range 2000 {
		id := idWith(r, crockford, 10, "GHJKMNPQRSTVWXYZ", 3)
		for _, k := range kinds {
			keys = append(keys, "users/usr_"+id+"/"+k)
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

// prefixListing is folders of six short ids after each of 676 prefixes, AA_
// to ZZ_, two files in each, 8,112 files in key order: many groups of ids
// in one folder, among one category of literal names.
func prefixListing() []Example {
	var keys []string
	for a := 'A'; a <= 'Z'; a++ {
		for b := 'A'; b <= 'Z'; b++ {
			for _, id := range strings.Fields("x1a2 m4p9 q8z3 w2j5 h6t1 k72x") {
				keys = append(keys, fmt.Sprintf("%c%c_%s/a.dat", a, b, id), fmt.Sprintf("%c%c_%s/b.dat", a, b, id))
			}
		}
	}
	slices.Sort(keys)
	listing := make([]Example, len(keys))
	for i, k := range keys {
		listing[i] = Example{Key: k, Size: int64(100 + i%1000)}
	}
	return listing
}

// alternativeListing is folders named by five ids of each width from 4 to
// 53 characters, each holding the same 50 kinds of file, 12,500 files in
// key order: learned whole, one repeated folder beside rows of file names
// of 50 paths each, one for each width of ids.
func alternativeListing() []Example {
	r := rand.New(rand.NewPCG(7, 8))
	var kinds []string
	for k := range 50 {
		kinds = append(kinds, strings.Repeat(string(rune('a'+k%26)), 1+k/26)+"_file.dat")
	}
	var keys []string
	for width := 4; width <= 53; width++ {
		for range 5 {
			// Two digits, which the scan reads as a number, so that no
			// id is a literal folder name of a category, then a letter
			// that no hex id has.
			id := idWith(r, crockford, width, "GHJKMNPQRSTVWXYZ", 2)
			id = fmt.Sprintf("%02d", r.IntN(100)) + id[2:]
			for _, k := range kinds {
				keys = append(keys, "runs/"+id+"/"+k)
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
// listing, the most a stored path keeps, and counts the whole listing
// against them, as a stored path's count does: the mixed listing, one of
// folders named by ids, one of many groups of ids in one folder, and the
// ordinary one, where the id reading and one-digit evidence find
// nothing.
func BenchmarkLearnAndRecount(b *testing.B) {
	b.Run("mixed", func(b *testing.B) {
		learnAndRecount(b, mixedListing(), 4096, []string{
			"6000 objects/{name · >256 values}.bin",
			"2116 cells/{name · >256 values}_fp.fgb",
			"1600 tiles/{name · >256 values}/part-{01,02,03,04}.parquet",
			"200 bands/res{1,2,3,4}km_{001..050}.tif",
			"600 levels/{0..5}/tile_{000..099}.png",
			"2000 samples/{name · 8 values}/qc/{250 paths}",
		})
	})
	b.Run("idfolders", func(b *testing.B) {
		learnAndRecount(b, idFolderListing(), 4096, []string{
			"2000 users/usr_{name · >256 values}/report.pdf",
			"2000 users/usr_{name · >256 values}/config.yaml",
		})
	})
	b.Run("prefixes", func(b *testing.B) {
		learnAndRecount(b, prefixListing(), 4096, nil)
	})
	b.Run("alternatives", func(b *testing.B) {
		listing := alternativeListing()
		s := NewSampler(len(listing))
		for _, x := range listing {
			if err := s.Add(x.Key, x.Size); err != nil {
				b.Fatal(err)
			}
		}
		rules, err := Learn(context.Background(), s, "")
		if err != nil {
			b.Fatal(err)
		}
		// The folders are one repeated folder, and its rows of file names
		// beside it, which a count counts too, are those of many paths.
		for _, m := range rules.baseline {
			if len(m.alternatives) != 49 {
				b.Fatalf("row %s has %d paths, want 50", m.row.Template, 1+len(m.alternatives))
			}
		}
		if len(rules.baseline) != 50 {
			b.Fatalf("%d rows of file names, want one for each kind of file", len(rules.baseline))
		}
		learnAndRecount(b, listing, len(listing), nil)
	})
	b.Run("ordinary", func(b *testing.B) {
		learnAndRecount(b, ordinaryListing(), 4096, []string{
			"3360 logs/{2024-01-01..2024-01-28 · 28 values}/report_{001..120}.csv",
			"4000 shards/{hex}/{hex}.json",
			"3000 photos/IMG_{1000..3999}.jpg",
			"2000 samples/{name · 8 values}/qc/{250 paths}",
		})
	})
}

// learnAndRecount measures learning rules from a sample of limit names of
// listing and counting the whole listing against them, once it has
// checked that the count makes the rows want.
func learnAndRecount(b *testing.B, listing []Example, limit int, want []string) {
	ctx := context.Background()
	run := func() (*Rules, Summary) {
		s := NewSampler(limit)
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
	for _, w := range want {
		if !slices.Contains(titles, w) {
			b.Fatalf("the listing of %d files makes no row %q: %v", len(listing), w, titles)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		run()
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(listing)), "ns/file")
}
