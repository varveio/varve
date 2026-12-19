// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"crypto/sha1"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// idFolders puts each of names in each of count folders that name makes
// of its index, in key order.
func idFolders(count int, name func(int) string, names ...string) []Example {
	var keys []string
	for i := range count {
		for _, n := range names {
			keys = append(keys, name(i)+"/"+n)
		}
	}
	slices.Sort(keys)
	return keysOf(keys...)
}

// photos is nine numbered photos.
func photos() []string {
	var names []string
	for j := 1; j <= 9; j++ {
		names = append(names, fmt.Sprintf("photo-%02d.jpg", j))
	}
	return names
}

// idWith draws an id of n characters of alphabet (randomID) with one of
// must at place at, so that every id has a character of must.
func idWith(r *rand.Rand, alphabet string, n int, must string, at int) string {
	b := []byte(randomID(r, alphabet, n))
	b[at] = must[r.IntN(len(must))]
	return string(b)
}

// Sibling folders named by ids, with a word and a delimiter before them
// or not, whatever their first character, read as one id field, as
// file names do: one row of each kind of file inside them, counted alike
// by discovery, a count, a count on lanes and loaded rules. An id that
// the scan reads whole as a hex id stays in a row of its own, as it does
// beside ids in file names.
func TestIDFoldersAreOneField(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	const nonHex = "GHJKMNPQRSTVWXYZ"
	sha := func(i int) string {
		sum := sha1.Sum(fmt.Appendf(nil, "%d\n", i+1))
		return fmt.Sprintf("%x", sum[:5])
	}
	digitLed := make([]string, 300)
	for i := range digitLed {
		digitLed[i] = randomID(r, "0123456789", 1) + idWith(r, crockford, 9, nonHex, 4)
	}
	mixedCase := make([]string, 300)
	for i := range mixedCase {
		mixedCase[i] = idWith(r, "abcdefghijkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789", 10, "23456789", 3)
	}
	runs := make([]string, 300)
	for i := range runs {
		runs[i] = idWith(r, crockford, 10, nonHex, 7)
	}
	var twoUp []string
	for _, id := range runs {
		for p := 1; p <= 3; p++ {
			twoUp = append(twoUp, fmt.Sprintf("runs/%s/logs/part-%03d.txt", id, p))
		}
	}
	slices.Sort(twoUp)
	for _, c := range []struct {
		name string
		keys []Example
		rows []string
		at   int
	}{
		{"a word, a delimiter and ten hex digits", idFolders(1500, func(i int) string { return "lab/users/usr_" + sha(i) }, photos()...),
			[]string{"13500 lab/users/usr_{hex}/photo-{01..09}.jpg"}, 2},
		{"ids that begin with a digit", idFolders(300, func(i int) string { return "d/" + digitLed[i] }, photos()...),
			[]string{"2700 d/{name · >256 values}/photo-{01..09}.jpg"}, 1},
		{"mixed-case ids", idFolders(300, func(i int) string { return "d/" + mixedCase[i] }, photos()...),
			[]string{"2700 d/{name · >256 values}/photo-{01..09}.jpg"}, 1},
		{"ids two folders up", keysOf(twoUp...),
			[]string{"900 runs/{name · >256 values}/logs/part-{001,002,003}.txt"}, 1},
		// Ids each of which the scan reads into a route of its own.
		{"a hex id among ids", idFolders(6, func(i int) string {
			return "d/" + []string{"1A2B3C4D5E", "x72km49pq8", "z37wj56ht1", "q83zw25jx7", "m49pq83zw2", "h61tx72km4"}[i]
		}, photos()...),
			[]string{"45 d/{name · 5 values}/photo-{01..09}.jpg", "9 d/1A2B3C4D5E/photo-{01..09}.jpg"}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := checkedSummary(t, c.keys)
			checkRows(t, s, c.rows...)
			checkIDCapture(t, s, c.rows[0], c.at)
			checkDiscoveryIsCount(t, c.keys)
		})
	}
}

// Folders of one shape that hex ids and UUIDs name are one field already,
// as the scan reads the whole name.
func TestHexAndUUIDFoldersStayAsTheScanReadsThem(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	hexIDs, uuids := make([]string, 300), make([]string, 300)
	for i := range hexIDs {
		hexIDs[i] = idWith(r, "0123456789abcdef", 8, "0123456789", 2)
		uuids[i] = fmt.Sprintf("%08x-%04x-4%03x-a%03x-%012x", r.Uint32(), r.IntN(1<<16), r.IntN(1<<12), r.IntN(1<<12), r.Uint64()>>16)
	}
	for _, c := range []struct {
		names []string
		row   string
		shape string
	}{
		{hexIDs, "2700 d/{hex}/photo-{01..09}.jpg", mark + "q"},
		{uuids, "2700 d/{id}/photo-{01..09}.jpg", mark + "u"},
	} {
		keys := idFolders(300, func(i int) string { return "d/" + c.names[i] }, photos()...)
		s := checkedSummary(t, keys)
		checkRows(t, s, c.row)
		if got := s.Top[0].Rule.Segments[1].Shape; got != c.shape {
			t.Fatalf("%s: the folder is read %q, want %q", c.row, got, c.shape)
		}
		checkDiscoveryIsCount(t, keys)
	}
}

// Id folders that hold different files are one id field for each kind
// of file: each row counts the folders that hold its files, and no row
// takes a file of another kind.
func TestIDFoldersOfDifferentFiles(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 10))
	var keys []string
	for i := range 300 {
		id := "d/" + idWith(r, crockford, 10, "GHJKMNPQRSTVWXYZ", 5)
		switch i % 3 {
		case 0:
			for _, p := range photos() {
				keys = append(keys, id+"/"+p)
			}
		case 1:
			keys = append(keys, id+"/report.pdf", id+"/summary.json")
		case 2:
			keys = append(keys, id+"/log-001.txt", id+"/log-002.txt")
		}
	}
	slices.Sort(keys)
	in := keysOf(keys...)
	checkRows(t, checkedSummary(t, in),
		"900 d/{name · 100 values}/photo-{01..09}.jpg",
		"200 d/{name · 100 values}/log-{001,002}.txt",
		"100 d/{name · 100 values}/report.pdf",
		"100 d/{name · 100 values}/summary.json")
	checkDiscoveryIsCount(t, in)
}

// Folders that the scan reads as dates, words and counters, quarters,
// chromosomes, versions and words stay as it reads them, many of them a
// category of folder names, and fewer than five ids, or ids of unlike
// widths, that the scan reads each into a route of its own, make no field:
// no folder's rule holds an id capture.
func TestFoldersThatAreNoIDs(t *testing.T) {
	folders := func(format string, from, to int) []string {
		var names []string
		for i := from; i <= to; i++ {
			names = append(names, fmt.Sprintf(format, i))
		}
		return names
	}
	under := func(names []string) []Example {
		return idFolders(len(names), func(i int) string { return "d/" + names[i] }, photos()...)
	}
	for _, c := range []struct {
		names []string
		rows  []string
	}{
		{folders("2024-01-%02d", 1, 20), []string{"180 d/{2024-01-01..2024-01-20 · 20 values}/photo-{01..09}.jpg"}},
		{folders("v%d", 1, 9), []string{"81 d/{name · 9 values}/photo-{01..09}.jpg"}},
		{append(folders("chr%d", 1, 22), "chrX"), []string{"90 d/{name · 10 values}/photo-{01..09}.jpg", "117 d/chr{10..22}/photo-{01..09}.jpg"}},
		{folders("Q%d", 1, 4), []string{"36 d/{Q1,Q2,Q3,Q4}/photo-{01..09}.jpg"}},
		{folders("2024-Q%d", 1, 4), []string{"9 d/2024-Q1/photo-{01..09}.jpg", "9 d/2024-Q2/photo-{01..09}.jpg", "9 d/2024-Q3/photo-{01..09}.jpg", "9 d/2024-Q4/photo-{01..09}.jpg"}},
		{strings.Fields("alpha bravo charlie delta echo foxtrot golf hotel"), []string{"72 d/{name · 8 values}/photo-{01..09}.jpg"}},
		{strings.Fields("x72km4 p93q8z w25jh6 t17xk2"), []string{"9 d/p93q8z/photo-{01..09}.jpg", "9 d/t17xk2/photo-{01..09}.jpg", "9 d/w25jh6/photo-{01..09}.jpg", "9 d/x72km4/photo-{01..09}.jpg"}},
		{strings.Fields("x72k p93q8z w25jh6t1 q83 m49pq83zw2"), []string{"9 d/m49pq83zw2/photo-{01..09}.jpg", "9 d/p93q8z/photo-{01..09}.jpg", "9 d/q83/photo-{01..09}.jpg", "9 d/w25jh6t1/photo-{01..09}.jpg", "9 d/x72k/photo-{01..09}.jpg"}},
	} {
		t.Run(c.names[0], func(t *testing.T) {
			s := checkedSummary(t, under(c.names))
			checkRows(t, s, c.rows...)
			for _, row := range s.Top {
				if hasIDCapture(row.Rule.Segments[1].Shape) {
					t.Fatalf("%s reads its folders as ids", row.Display())
				}
			}
		})
	}
}

// A folder of ids whose scan holds more captures than a rule does is
// counted by the row discovery learned it in: five folders of seventeen
// runs of digits each, and ids two folders deep of nine runs each.
func TestLongIDFoldersAreCounted(t *testing.T) {
	long := idFolders(5, func(i int) string { return "d/" + strings.Repeat("z12", 17) + string(rune('A'+i)) }, photos()...)
	checkRows(t, checkedSummary(t, long), "45 d/{name · 5 values}/photo-{01..09}.jpg")
	checkDiscoveryIsCount(t, long)
	var nested []string
	for i := range 5 {
		for j := range 5 {
			for _, p := range photos() {
				nested = append(nested, fmt.Sprintf("d/%s%c/%s%c/%s", strings.Repeat("z12", 9), 'A'+i, strings.Repeat("y34", 9), 'A'+j, p))
			}
		}
	}
	slices.Sort(nested)
	in := keysOf(nested...)
	checkRows(t, checkedSummary(t, in), "225 d/{name · 5 values}/{name · 5 values}/photo-{01..09}.jpg")
	checkDiscoveryIsCount(t, in)
}

// Below a folder of the walk that joins several parents, sibling folder
// names are read once each however many parents hold them: ids beside a
// number, a year that two parents hold among them, are one field.
func TestIDFoldersBelowAVariableParent(t *testing.T) {
	ids := strings.Fields("x72k m49p q83z w25j h61t 1234")
	var keys []string
	for run := 1; run <= 5; run++ {
		for _, id := range ids {
			keys = append(keys, fmt.Sprintf("run-%02d/%s/part-001.dat", run, id), fmt.Sprintf("run-%02d/%s/part-002.dat", run, id))
		}
	}
	keys = append(keys, "run-01/2024/part-001.dat", "run-01/2024/part-002.dat", "run-02/2024/part-001.dat", "run-02/2024/part-002.dat")
	slices.Sort(keys)
	in := keysOf(keys...)
	s := checkedSummary(t, in)
	checkRows(t, s, "60 run-{01..05}/{name · 6 values}/part-{001,002}.dat", "4 run-{01,02}/2024/part-{001,002}.dat")
	checkDiscoveryIsCount(t, in)
	// Two years beside the ids keep a path of their own, which has the
	// template of the ids' row and so is its alternative.
	keys = append(keys, "run-03/2025/part-001.dat", "run-03/2025/part-002.dat")
	slices.Sort(keys)
	in = keysOf(keys...)
	s = checkedSummary(t, in)
	checkRows(t, s, "66 run-{01..05}/{name · 8 values}/part-{001,002}.dat")
	if p := s.Top[0].Rule; !hasIDCapture(p.Segments[1].Shape) || len(p.Alternatives) != 1 || p.Alternatives[0][1].Shape != mark+"q" {
		t.Fatalf("rule %+v", p)
	}
	checkDiscoveryIsCount(t, in)
}

// A sibling of another width beside a family of ids is left to the scan,
// and the ids are one field still: logs/ or tmp/ beside a thousand bare
// ids, usr_admin/, usr_alpha/ or org_ and eight characters beside a
// thousand usr_ ids, and Makefile beside files named by ids alone. The
// rule of ids takes a token of its width alone, so a count leaves the
// stray to the scan as discovery does.
func TestAStrayBesideIDsLeavesThemOneField(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 12))
	bare, users := make([]string, 1000), make([]string, 1000)
	for i := range bare {
		bare[i] = idWith(r, crockford, 10, "GHJKMNPQRSTVWXYZ", 3)
		users[i] = "usr_" + idWith(r, crockford, 10, "GHJKMNPQRSTVWXYZ", 3)
	}
	files := []string{"a.dat", "b.dat"}
	for _, c := range []struct {
		stray string
		ids   []string
		row   string
	}{
		{"logs", bare, "1000 d/{name · >256 values}/a.dat"},
		{"tmp", bare, "1000 d/{name · >256 values}/a.dat"},
		{"usr_admin", users, "1000 d/usr_{name · >256 values}/a.dat"},
		{"usr_alpha", users, "1000 d/usr_{name · >256 values}/a.dat"},
		{"org_" + idWith(r, crockford, 8, "GHJKMNPQRSTVWXYZ", 3), users, "1000 d/usr_{name · >256 values}/a.dat"},
	} {
		t.Run(c.stray, func(t *testing.T) {
			names := append(slices.Clone(c.ids), c.stray)
			in := idFolders(len(names), func(i int) string { return "d/" + names[i] }, files...)
			s := checkedSummary(t, in)
			if !slices.Contains(rowTitles(s), c.row) {
				t.Fatalf("rows %v, want %q among them", rowTitles(s), c.row)
			}
			checkIDCapture(t, s, c.row, 1)
			checkDiscoveryIsCount(t, in)
		})
	}
	var keys []string
	for _, id := range bare[:300] {
		keys = append(keys, "bin/"+id)
	}
	keys = append(keys, "bin/Makefile")
	slices.Sort(keys)
	in := keysOf(keys...)
	s := checkedSummary(t, in)
	checkRows(t, s, "300 bin/{name · >256 values}")
	checkIDCapture(t, s, "300 bin/{name · >256 values}", 1)
	checkDiscoveryIsCount(t, in)
}

// checkIDCapture checks that the segment at of the rule of the row titled
// title holds an id capture.
func checkIDCapture(t *testing.T, s Summary, title string, at int) {
	t.Helper()
	for _, row := range s.Top {
		if fmt.Sprintf("%d %s", row.Measure.Count, row.Display()) == title {
			if !hasIDCapture(row.Rule.Segments[at].Shape) {
				t.Fatalf("%s: segment %d is %q, want an id capture", title, at, row.Rule.Segments[at].Shape)
			}
			return
		}
	}
	t.Fatalf("no row %s: %v", title, rowTitles(s))
}

// Whether a group of id folders is taken does not depend on whether the
// folder above them is a field: ids most of which the scan leaves literal,
// a category of folder names, join below d/ and below run-{01..03}/ alike,
// and ids most of which are hex shards stay as the scan reads them below
// both.
func TestIDFoldersBelowAnyParentAlike(t *testing.T) {
	for _, c := range []struct {
		ids          []string
		root, parent []string
		shape        string
	}{
		{strings.Fields("x7k2 m4p9 q8z3 w2j5 h6t1 g5r6 k72x p49m"),
			[]string{"8 d/{name · 8 values}/a.dat", "8 d/{name · 8 values}/b.dat"},
			[]string{"24 run-{01,02,03}/{name · 8 values}/a.dat", "24 run-{01,02,03}/{name · 8 values}/b.dat"},
			mark + "k"},
		{strings.Fields("a3f1 b2e4 c9d0 d1a8 e5b2 x72k p49m q83z"),
			[]string{"5 d/{a3f1,b2e4,c9d0,d1a8,e5b2}/a.dat", "5 d/{a3f1,b2e4,c9d0,d1a8,e5b2}/b.dat"},
			[]string{"15 run-{01,02,03}/{a3f1,b2e4,c9d0,d1a8,e5b2}/a.dat", "15 run-{01,02,03}/{a3f1,b2e4,c9d0,d1a8,e5b2}/b.dat",
				"3 run-{01,02,03}/p49m/a.dat", "3 run-{01,02,03}/p49m/b.dat", "3 run-{01,02,03}/q83z/a.dat",
				"3 run-{01,02,03}/q83z/b.dat", "3 run-{01,02,03}/x72k/a.dat", "3 run-{01,02,03}/x72k/b.dat"},
			mark + "s"},
	} {
		for _, parent := range []func(int) string{func(int) string { return "d" }, func(i int) string { return fmt.Sprintf("run-%02d", i+1) }} {
			var keys []string
			for i := range 3 {
				for _, id := range c.ids {
					keys = append(keys, parent(i)+"/"+id+"/a.dat", parent(i)+"/"+id+"/b.dat")
				}
			}
			slices.Sort(keys)
			keys = slices.Compact(keys)
			in := keysOf(keys...)
			s := checkedSummary(t, in)
			want := c.root
			if parent(0) != "d" {
				want = c.parent
			}
			checkRows(t, s, want...)
			if got := s.Top[0].Rule.Segments[1].Shape; got != c.shape {
				t.Fatalf("the folder of ids is read %q, want %q", got, c.shape)
			}
			checkDiscoveryIsCount(t, in)
		}
	}
}

// A key=value folder keeps its key, which names its field: keys that look
// like ids are not read as ids, and each keeps its own named field.
func TestPartitionKeysAreNotIDs(t *testing.T) {
	var keys []string
	for i, kv := range strings.Fields("x72km4=red p93q8z=blue w25jh6=green t17xk2=black h61tx7=white") {
		for n := 1; n <= 3; n++ {
			keys = append(keys, fmt.Sprintf("%s/part-%03d.bin", kv, n+i))
		}
	}
	slices.Sort(keys)
	in := keysOf(keys...)
	s := checkedSummary(t, in)
	if len(s.Top) != 5 {
		t.Fatal(rowTitles(s))
	}
	for _, row := range s.Top {
		if hasIDCapture(row.Rule.Segments[0].Shape) || row.Fields[0].Name == nil || *row.Fields[0].Name == "" {
			t.Fatalf("%s reads its key as an id: %q", row.Display(), row.Rule.Segments[0].Shape)
		}
	}
	checkDiscoveryIsCount(t, in)
}

// A UUID inside a folder name is one field, as in a file name: after a
// word, in upper case, and with a suffix after it.
func TestUUIDsInsideFolderNames(t *testing.T) {
	r := rand.New(rand.NewPCG(13, 14))
	uuids := make([]string, 300)
	for i := range uuids {
		uuids[i] = fmt.Sprintf("%08x-%04x-4%03x-a%03x-%012x", r.Uint32(), r.IntN(1<<16), r.IntN(1<<12), r.IntN(1<<12), r.Uint64()>>16)
	}
	for _, c := range []struct {
		name func(int) string
		row  string
	}{
		{func(i int) string { return "d/run-" + uuids[i] }, "2700 d/run-{id}/photo-{01..09}.jpg"},
		{func(i int) string { return "d/run-" + strings.ToUpper(uuids[i]) }, "2700 d/run-{id}/photo-{01..09}.jpg"},
		{func(i int) string { return "d/" + uuids[i] + "-attempt-1" }, "2700 d/{id}-attempt-1/photo-{01..09}.jpg"},
	} {
		in := idFolders(len(uuids), c.name, photos()...)
		s := checkedSummary(t, in)
		checkRows(t, s, c.row)
		if !strings.Contains(s.Top[0].Rule.Segments[1].Shape, mark+"u") {
			t.Fatalf("%s: the folder is read %q, want a UUID", c.row, s.Top[0].Rule.Segments[1].Shape)
		}
		checkDiscoveryIsCount(t, in)
	}
}

// A token that the scan of a folder name keeps whole, a compact timestamp
// or a commit, is no id: a row of ids beside such a folder does not take
// its files, in a count or in the independent count.
func TestKeptTokensBesideIDFolders(t *testing.T) {
	ids := strings.Fields("x72km49pq8 z37wj56ht1 q83zw25jx7 m49pq83zw2 h61tx72km4 k27mp94qz8")
	for _, kept := range []string{"20240101T1200Z", "68b9930a74962f3c42eee71f51e6dd2646269199"} {
		names := append(slices.Clone(ids), kept)
		in := idFolders(len(names), func(i int) string { return "d/run_" + names[i] }, "a.dat", "b.dat")
		s := checkedSummary(t, in)
		checkRows(t, s, "6 d/run_{name · 6 values}/a.dat", "6 d/run_{name · 6 values}/b.dat")
		checkDiscoveryIsCount(t, in)
	}
}

// A year glued to a quarter is a date and a short code that shares a
// character at one place is a code, not ids, in folder names and in file
// names: 2023Q1 to 2024Q4, 1Q2023 to 4Q2024 and S1A to S9B stay as the
// scan reads them.
func TestDatesAndCodesAreNoIDs(t *testing.T) {
	var quarters, leading, codes []string
	for y := 2023; y <= 2024; y++ {
		for q := 1; q <= 4; q++ {
			quarters = append(quarters, fmt.Sprintf("%dQ%d", y, q))
			leading = append(leading, fmt.Sprintf("%dQ%d", q, y))
		}
	}
	for n := 1; n <= 9; n++ {
		codes = append(codes, fmt.Sprintf("S%dA", n), fmt.Sprintf("S%dB", n))
	}
	for _, names := range [][]string{quarters, leading, codes} {
		folders := idFolders(len(names), func(i int) string { return "d/" + names[i] }, photos()...)
		var files []string
		for _, n := range names {
			files = append(files, "f/"+n+".csv", "f/"+n+".json")
		}
		slices.Sort(files)
		for _, in := range [][]Example{folders, keysOf(files...)} {
			s := checkedSummary(t, in)
			if len(s.Top) == 0 {
				t.Fatalf("no row of %s", names[0])
			}
			for _, row := range s.Top {
				for _, seg := range row.Rule.Segments {
					if hasIDCapture(seg.Shape) {
						t.Fatalf("%s reads %s as ids", row.Display(), names[0])
					}
				}
			}
		}
	}
}

// Years beside folders of ids keep their own row in a count as in
// discovery, on lanes, from loaded rules and in Predicate.Matches: a year
// folder is read as the scan reads it everywhere, and no rule of ids
// takes it.
func TestYearFoldersBesideIDFolders(t *testing.T) {
	keys := keysOf("d/2023/part-001.dat", "d/2023/part-002.dat", "d/2024/part-001.dat", "d/2024/part-002.dat",
		"d/h61t/part-001.dat", "d/m49p/part-001.dat", "d/q83z/part-001.dat", "d/w25j/part-001.dat", "d/x72k/part-001.dat")
	s := checkedSummary(t, keys)
	checkRows(t, s, "5 d/{h61t,m49p,q83z,w25j,x72k}/part-001.dat", "4 d/{2023,2024}/part-{001,002}.dat")
	checkDiscoveryIsCount(t, keys)
	for _, row := range s.Top {
		if hasIDCapture(row.Rule.Segments[1].Shape) {
			for _, year := range []string{"d/2024/part-001.dat", "d/2025/part-001.dat"} {
				if row.Rule.Matches(year, 100) {
					t.Fatalf("the row of ids %s takes %s", row.Display(), year)
				}
			}
		}
	}
	// A lone year folder that the rules were not learned from stays
	// outside the row of ids in a count.
	ids := keys[4:]
	sampler := NewSampler(InferenceSampleK)
	for _, x := range ids {
		if err := sampler.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := Learn(t.Context(), sampler, "")
	if err != nil {
		t.Fatal(err)
	}
	all := append(slices.Clone(ids), keysOf("d/2024/part-001.dat")...)
	for _, r := range []*Rules{rules, roundTrip(t, rules)} {
		sum, err := r.Recount(t.Context(), fromRows(all), int64(len(all)))
		if err != nil {
			t.Fatal(err)
		}
		checkRows(t, sum, "5 d/{h61t,m49p,q83z,w25j,x72k}/part-001.dat")
	}
}

// A family of ids survives the names of its scan keys that the scan keeps
// for itself, below a partition folder too: a thousand base32 ids among
// which the scan reads a few as hex ids and one as a number, and two
// strays that share a key of the scan with literal ids, all of which the
// row of ids holds: the hex ids and the strays keep paths of their own,
// which the row of ids holds as alternatives, as their template is the
// ids'.
func TestIDFoldersBesideNamesTheScanKeeps(t *testing.T) {
	r := rand.New(rand.NewPCG(15, 16))
	names := []string{"3f2a9c1e", "0b7d4e6a", "9c8e1f2d", "7a6b5c4d", "12345678", "AB1", "CD2"}
	for range 1000 {
		names = append(names, idWith(r, crockford, 8, "GHJKMNPQRSTVWXYZ", 3))
	}
	for _, parent := range []string{"d/", "year=2024/"} {
		in := idFolders(len(names), func(i int) string { return parent + names[i] }, "a.dat", "b.dat")
		s := checkedSummary(t, in)
		at := strings.Count(parent, "/")
		if len(s.Top) != 2 {
			t.Fatalf("%s: %v", parent, rowTitles(s))
		}
		for _, row := range s.Top {
			hexes := slices.ContainsFunc(row.Rule.Alternatives, func(path []SegmentRule) bool { return path[at].Shape == mark+"q" })
			if row.Measure.Count != 1007 || !hasIDCapture(row.Rule.Segments[at].Shape) || !hexes {
				t.Fatalf("%s: %d %s, segment %q, alternatives %v", parent, row.Measure.Count, row.Display(), row.Rule.Segments[at].Shape, row.Rule.Alternatives)
			}
		}
		checkDiscoveryIsCount(t, in)
	}
}

// Ids read where a folder of ids holds files named by ids, where a number
// stands beside the id in a folder name, where hidden and descriptor
// folders stand beside the folders of ids, and from a partial sample,
// which Summarize estimates.
func TestIDFoldersInPlace(t *testing.T) {
	r := rand.New(rand.NewPCG(17, 18))
	ids := make([]string, 300)
	for i := range ids {
		ids[i] = idWith(r, crockford, 10, "GHJKMNPQRSTVWXYZ", 3)
	}
	var both, numbered, beside []string
	for i, id := range ids {
		both = append(both, "d/"+id+"/"+ids[(i+1)%len(ids)]+".bin", "d/"+id+"/"+ids[(i+2)%len(ids)]+".bin")
		numbered = append(numbered, fmt.Sprintf("d/run_%02d_%s/a.dat", 10+i%40, id), fmt.Sprintf("d/run_%02d_%s/b.dat", 10+i%40, id))
		beside = append(beside, "d/"+id+"/a.dat", "d/"+id+"/b.dat")
	}
	beside = append(beside, "d/.git/a.dat", "d/.git/b.dat", "d/README/a.dat", "d/README/b.dat")
	for _, c := range []struct {
		keys []string
		row  string
		at   []int
	}{
		{both, "600 d/{name · >256 values}/{name · >256 values}.bin", []int{1, 2}},
		{numbered, "300 d/run_{10..49}_{name · >256 values}/a.dat", []int{1}},
		{beside, "300 d/{name · >256 values}/a.dat", []int{1}},
	} {
		slices.Sort(c.keys)
		in := keysOf(c.keys...)
		s := checkedSummary(t, in)
		if !slices.Contains(rowTitles(s), c.row) {
			t.Fatalf("rows %v, want %q among them", rowTitles(s), c.row)
		}
		for _, at := range c.at {
			checkIDCapture(t, s, c.row, at)
		}
		checkDiscoveryIsCount(t, in)
	}

	// A sample of 256 of the 600 names estimates one row of the ids.
	sampler := NewSampler(256)
	for _, k := range beside {
		if err := sampler.Add(k, 100); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := Learn(t.Context(), sampler, "")
	if err != nil {
		t.Fatal(err)
	}
	est, err := rules.Summarize(t.Context(), sampler)
	if err != nil {
		t.Fatal(err)
	}
	if est.Inference.Method != "sample_estimate" || len(est.Top) == 0 || !hasIDCapture(est.Top[0].Rule.Segments[1].Shape) {
		t.Fatalf("estimate %+v of rows %v", est.Inference, rowTitles(est))
	}
}

// A sample code of five characters or more, S1A01 to S5E05, is beyond the
// short-code rule, which stops below five characters: its folders are read
// as ids. This records the outcome, so that a change to it is deliberate.
func TestLongerSampleCodesAreRead(t *testing.T) {
	names := strings.Fields("S1A01 S2B02 S3C03 S4D04 S5E05")
	in := idFolders(len(names), func(i int) string { return "d/" + names[i] }, photos()...)
	s := checkedSummary(t, in)
	checkRows(t, s, "45 d/{S1A01,S2B02,S3C03,S4D04,S5E05}/photo-{01..09}.jpg")
	checkIDCapture(t, s, "45 d/{S1A01,S2B02,S3C03,S4D04,S5E05}/photo-{01..09}.jpg", 1)
}
