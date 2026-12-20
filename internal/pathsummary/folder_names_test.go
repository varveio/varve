// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// checkedSummary computes the summary of in and replays every published rule
// independently, so a file that two rules claim or a rule that miscounts
// fails the test.
func checkedSummary(t *testing.T, in []Example) Summary {
	t.Helper()
	s, err := Compute(context.Background(), fromRows(in))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AuditBucket(fromRows(in)); err != nil {
		t.Fatal(err)
	}
	checkEveryRecord(t, in, s)
	checkDiscoveryIsCount(t, in)
	return s
}

// rowTitles lists each row as its file count and its displayed layout.
func rowTitles(s Summary) []string {
	var titles []string
	for _, row := range s.Top {
		titles = append(titles, fmt.Sprintf("%d %s", row.Measure.Count, row.Display()))
	}
	slices.Sort(titles)
	return titles
}

func checkRows(t *testing.T, s Summary, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := rowTitles(s); !slices.Equal(got, want) {
		t.Fatalf("rows\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// filesUnder puts each of names in each of folders.
func filesUnder(folders []string, names ...string) []Example {
	var in []Example
	for _, folder := range folders {
		for _, name := range names {
			in = append(in, Example{Key: folder + "/" + name, Size: 10})
		}
	}
	return in
}

// Pipelines write one results folder per commit, such as
// results-68b9930a74962f3c42eee71f51e6dd2646269199/. The commit is a field
// of the folder name, so the commits' trees form one layout.
func TestCommitFoldersShareOneLayout(t *testing.T) {
	var in []Example
	for _, commit := range []string{"686c054c33ec1606aa05d2347460994dfa2cd618", "76e2382b6d443db4dc2396e6831d1243256d80b0", "f47e8ed0680096be2e361d4b3b63bab697e497a1"} {
		for _, aligner := range []string{"bowtie2", "bwa", "star"} {
			in = append(in, Example{Key: "results-" + commit + "/" + aligner + "/merged_library/INPUT_TKO_REP2.mLb.clN.sorted.bam", Size: 30})
		}
	}
	in = append(in, Example{Key: "results-dev/bwa/merged_library/INPUT_TKO_REP2.mLb.clN.sorted.bam", Size: 30})
	s := checkedSummary(t, in)
	if len(s.Top) != 1 || s.Top[0].Template != "results-{1}/{2}/merged_library/INPUT_TKO_REP2.mLb.clN.sorted.bam" || s.Top[0].Measure.Count != 9 || s.Top[0].Fields[0].Type != "HEX_ID" {
		t.Fatal(rowTitles(s))
	}
	verifyOracle(t, in)
}

// A commit or a hex-looking word beside dated folders leaves their dates
// counters.
func TestHexBesideDecimalFolders(t *testing.T) {
	in := filesUnder([]string{"backup-20260101", "backup-20260102", "backup-a1b2c3d4", "backup-68b9930a74962f3c42eee71f51e6dd2646269199"}, "out.bin")
	s := checkedSummary(t, in)
	checkRows(t, s, "2 backup-{20260101,20260102}/out.bin")
	if s.Top[0].Fields[0].Type != "COUNTER" {
		t.Fatal(s.Top[0].Fields)
	}
	verifyOracle(t, in)
}

// A word with hex letters and digits, such as cafe1234, keeps its letters
// literal.
func TestHexLettersStayLiteralInFolders(t *testing.T) {
	in := filesUnder([]string{"batch-cafe1234", "batch-cafe1235", "batch-face1234", "batch-face1235"}, "out.bin")
	s := checkedSummary(t, in)
	checkRows(t, s, "2 batch-cafe{1234,1235}/out.bin", "2 batch-face{1234,1235}/out.bin")
	verifyOracle(t, in)
}

// Two families of commit folders each learn their own layout, beside a
// literal folder.
func TestCommitFolderFamilies(t *testing.T) {
	var folders []string
	for _, family := range []string{"results-", "results-test-"} {
		for _, commit := range []string{"686c054c33ec1606aa05d2347460994dfa2cd618", "76e2382b6d443db4dc2396e6831d1243256d80b0", strings.Repeat("0123456789abcdef", 4)} {
			folders = append(folders, family+commit)
		}
	}
	in := filesUnder(append(folders, "results-dev"), "out.bin", "log.txt")
	s := checkedSummary(t, in)
	checkRows(t, s, "3 results-{hex}/out.bin", "3 results-{hex}/log.txt", "3 results-test-{hex}/out.bin", "3 results-test-{hex}/log.txt")
	verifyOracle(t, in)
}

// Commit folders that start with a digit pin their single digits and the
// others do not, so the two rules learned overlap. Each folder is counted
// once, by the rule that pins it.
func TestCommitFoldersPinAlike(t *testing.T) {
	h := func(c string, n int) string { return c + strings.Repeat("a", 37) + fmt.Sprint(n) }
	in := filesUnder([]string{h("a", 12) + ".5.x", h("b", 12) + ".6.x", h("c", 12) + ".7.x", h("1", 12) + ".5.x", h("1", 13) + ".5.x"}, "out.bin")
	s := checkedSummary(t, in)
	checkRows(t, s, "3 {hex}.5.x/out.bin", "2 {hex}.{6,7}.x/out.bin")
	verifyOracle(t, in)
}

// A cache that moved from numbered child folders to digest folders learns
// a rule that pins the number and a broader one. The pinned rule keeps its
// files, whichever rule ranks first, and each row counts what it claims.
func TestNumberedAndDigestFoldersUnderCommits(t *testing.T) {
	commits := []string{"686c054c33ec1606aa05d2347460994dfa2cd618", "76e2382b6d443db4dc2396e6831d1243256d80b0", "f47e8ed0680096be2e361d4b3b63bab697e497a1", "e3952161090602b2b96dd729f604f8558e9b6e32", "68b9930a74962f3c42eee71f51e6dd2646269199"}
	children := []string{"1", "1", "a82c0e17", "6fb9e302", "c9f01ad4"}
	var in []Example
	for i, commit := range commits {
		in = append(in, Example{Key: "results-" + commit + "/" + children[i] + "/out.bin", Size: 10})
	}
	s := checkedSummary(t, in)
	checkRows(t, s, "2 results-{hex}/1/out.bin", "3 results-{hex}/{hex}/out.bin")
	verifyOracle(t, in)

	in = in[:4]
	in[0].Size, in[1].Size = 100, 100
	s = checkedSummary(t, in)
	checkRows(t, s, "2 results-{hex}/1/out.bin", "2 results-{hex}/{hex}/out.bin")
	verifyOracle(t, in)
}

// The same overlap arises under any folded parent, such as numbered runs,
// dates, partitions or UUIDs.
func TestNumberedAndDigestFoldersUnderRuns(t *testing.T) {
	children := []string{"1", "1", "a82c0e17", "6fb9e302", "c9f01ad4"}
	for _, tc := range []struct {
		parents []string
		want    []string
	}{
		{[]string{"run-11", "run-12", "run-13", "run-14", "run-15"}, []string{"2 run-{11,12}/1/out.bin", "3 run-{13,14,15}/{hex}/out.bin"}},
		{[]string{"year=2021", "year=2022", "year=2023", "year=2024", "year=2025"}, []string{"2 year={2021,2022}/1/out.bin", "3 year={2023,2024,2025}/{hex}/out.bin"}},
	} {
		var in []Example
		for i, parent := range tc.parents {
			in = append(in, Example{Key: parent + "/" + children[i] + "/out.bin", Size: 10})
		}
		s := checkedSummary(t, in)
		checkRows(t, s, tc.want...)
		verifyOracle(t, in)
	}
}

// Two learned rules that pin different captures of one path, here the
// folder 1 and the version 5, tie on every count. The tie is broken by the
// pinned values, so the recount, the audit and the replay give the shared
// file to the same row whatever order they read the rules in.
func TestRulesThatPinDifferentCaptures(t *testing.T) {
	h := []string{"686c054c33ec1606aa05d2347460994dfa2cd618", "76e2382b6d443db4dc2396e6831d1243256d80b0", "f47e8ed0680096be2e361d4b3b63bab697e497a1", "e3952161090602b2b96dd729f604f8558e9b6e32"}
	in := []Example{
		{Key: "1/" + h[2] + ".5.x/out-11.bin", Size: 10},
		{Key: "1/" + h[2] + ".5.x/out-12.bin", Size: 10},
		{Key: "1/" + h[3] + ".6.x/out-13.bin", Size: 10},
		{Key: "1/" + h[0] + ".5.x/out-11.bin", Size: 10},
		{Key: "1/" + h[1] + ".5.x/out-11.bin", Size: 10},
		{Key: "a82c0e17/" + h[0] + ".5.x/out-12.bin", Size: 100},
		{Key: "6fb9e302/" + h[1] + ".5.x/out-14.bin", Size: 100},
	}
	s := checkedSummary(t, in)
	var rows []string
	for _, row := range s.Top {
		rows = append(rows, fmt.Sprintf("%d %d %s", row.Measure.Count, row.Measure.Size, row.Display()))
	}
	want := []string{"3 210 {hex}/{hex}.5.x/out-{12,14}.bin", "3 30 1/{hex}.5.x/out-11.bin", "1 10 1/" + h[3] + ".6.x/out-13.bin"}
	if !slices.Equal(rows, want) {
		t.Fatalf("rows\n%s", strings.Join(rows, "\n"))
	}
	verifyOracle(t, in)
}

// Paths claim a file in a total order: fewer free captures first, then
// more pinned ones, then fewer captures of ids, then the lesser path, the
// lesser pinned values and the lesser predicate. Each case is decided by
// one of them, the ones before it equal and the ones after it, where they
// differ, the other way. Any order of the same predicates gives the same
// paths in the same order.
func TestClaimOrder(t *testing.T) {
	pinned := func(fixed ...string) *Predicate {
		return &Predicate{Segments: []SegmentRule{{Shape: mark + "q"}, {Shape: mark + "g." + mark + "q.x"}, {Shape: "out-" + mark + "q.bin"}}, Fixed: fixed}
	}
	ids := []SegmentRule{{Shape: "d"}, {Shape: idMark + ".dat", IDWidths: "4"}}
	scan := []SegmentRule{{Shape: "d"}, {Shape: mark + "q.dat"}}
	other := []SegmentRule{{Shape: "e"}, {Shape: mark + "q.dat"}}
	deeper := []SegmentRule{{Shape: "e"}, {Shape: mark + "q"}, {Shape: mark + "q.dat"}}
	cases := []struct {
		predicates []*Predicate
		// want is each claim's predicate and path, as index.alternative.
		want []string
	}{
		{[]*Predicate{pinned("1", "", "", ""), pinned("", "", "5", ""), pinned("1", "", "5", ""), pinned("", "", "", ""), pinned("", "", "5", "11")}, []string{"4.0", "2.0", "1.0", "0.0", "3.0"}},
		{[]*Predicate{{Segments: ids, Fixed: []string{""}}, {Segments: scan, Fixed: []string{""}}}, []string{"1.0", "0.0"}},
		{[]*Predicate{{Segments: ids, Alternatives: [][]SegmentRule{scan}, Fixed: []string{""}}}, []string{"0.1", "0.0"}},
		// Free: the path of one free capture claims before the one of two,
		// though that one is pinned twice.
		{[]*Predicate{{Segments: deeper, Fixed: []string{"", "", "7", "8"}}, {Segments: scan, Fixed: []string{""}}}, []string{"1.0", "0.0"}},
		// Pinned: the path pinned once claims before the lesser path.
		{[]*Predicate{{Segments: scan, Fixed: []string{""}}, {Segments: deeper, Fixed: []string{"7", ""}}}, []string{"1.0", "0.0"}},
		// Path: the lesser path claims before the lesser pinned value.
		{[]*Predicate{{Segments: other, Fixed: []string{"1"}}, {Segments: scan, Fixed: []string{"2"}}}, []string{"1.0", "0.0"}},
		// Pinned values: two predicates share a path, and the lesser value
		// claims it before the predicate that has another path.
		{[]*Predicate{
			{Segments: scan, Alternatives: [][]SegmentRule{{{Shape: "d"}, {Shape: mark + "q.bin"}}}, Fixed: []string{"2"}},
			{Segments: scan, Fixed: []string{"1"}},
		}, []string{"0.1", "1.0", "0.0"}},
		// Predicate: two predicates share a path, and the one whose other
		// path is the lesser claims it first.
		{[]*Predicate{
			{Segments: scan, Alternatives: [][]SegmentRule{{{Shape: "d"}, {Shape: mark + "q.csv"}}}, Fixed: []string{""}},
			{Segments: scan, Alternatives: [][]SegmentRule{{{Shape: "d"}, {Shape: mark + "q.bin"}}}, Fixed: []string{""}},
		}, []string{"1.1", "0.1", "1.0", "0.0"}},
	}
	for _, c := range cases {
		order := func(ps []*Predicate) []string {
			var out []string
			for _, cl := range claimOrder(ps) {
				out = append(out, fmt.Sprintf("%d.%d", slices.Index(c.predicates, ps[cl.index]), cl.alternative))
			}
			return out
		}
		for shift := range c.predicates {
			for _, reverse := range []bool{false, true} {
				ps := append(slices.Clone(c.predicates[shift:]), c.predicates[:shift]...)
				if reverse {
					slices.Reverse(ps)
				}
				if got := order(ps); !slices.Equal(got, c.want) {
					t.Fatalf("shift %d reverse %v: %q, want %q", shift, reverse, got, c.want)
				}
			}
		}
	}
}

// A bare commit folder beside numbered build folders leaves their single
// digits pinned, so each build keeps its own layout.
func TestNumberedFoldersBesideABareCommit(t *testing.T) {
	var in []Example
	for i, folder := range []string{"1", "2"} {
		for n := 1; n <= 3; n++ {
			in = append(in, Example{Key: fmt.Sprintf("%s/part-%d.dat", folder, 3*i+n), Size: 10})
		}
	}
	in = append(in, Example{Key: "686c054c33ec1606aa05d2347460994dfa2cd618/index.json", Size: 10})
	s := checkedSummary(t, in)
	checkRows(t, s, "3 1/part-{1,2,3}.dat", "3 2/part-{4,5,6}.dat")
	verifyOracle(t, in)
}

// Commit folders beside dated folders of the same title share one row: the
// counts are exact, and the field is typed as the commits' (a known limit).
func TestCommitFoldersBesideADatedFamily(t *testing.T) {
	in := filesUnder([]string{"backup-20260101", "backup-20260102", "backup-686c054c33ec1606aa05d2347460994dfa2cd618", "backup-76e2382b6d443db4dc2396e6831d1243256d80b0"}, "out.bin")
	s := checkedSummary(t, in)
	if len(s.Top) != 1 || s.Top[0].Measure.Count != 4 || s.Top[0].Fields[0].Type != "HEX_ID" {
		t.Fatal(rowTitles(s), s.Top[0].Fields)
	}
	verifyOracle(t, in)
}

// Commit folders are pooled, and the one-digit counters that differ
// between two commits take three values or more among them, so the
// counters vary and the six files are one row.
func TestCommitFoldersWithDisjointShards(t *testing.T) {
	var in []Example
	for n := 1; n <= 6; n++ {
		commit := "686c054c33ec1606aa05d2347460994dfa2cd618"
		if n > 3 {
			commit = "76e2382b6d443db4dc2396e6831d1243256d80b0"
		}
		in = append(in, Example{Key: fmt.Sprintf("results-%s/part-%d.dat", commit, n), Size: 10})
	}
	s := checkedSummary(t, in)
	checkRows(t, s, "6 results-{hex}/part-{1..6}.dat")
	verifyOracle(t, in)
}

// A folder that appears in one commit only joins the pooled folder names
// once, which keeps them from forming a category, so every file counts
// outside (a known limit).
func TestCommitFoldersWithAnExtraFolder(t *testing.T) {
	commit := "results-686c054c33ec1606aa05d2347460994dfa2cd618"
	in := filesUnder([]string{commit + "/bowtie2", commit + "/bwa", commit + "/star"}, "out.bin", "log.txt")
	in = append(in, Example{Key: "results-76e2382b6d443db4dc2396e6831d1243256d80b0/debug/trace.log", Size: 10})
	s := checkedSummary(t, in)
	checkRows(t, s)
	verifyOracle(t, in)
}

func TestPlateCoordinatesNotSplitAsHexShards(t *testing.T) {
	var in []Example
	for row := 'A'; row <= 'H'; row++ {
		for col := 1; col <= 12; col++ {
			in = append(in, Example{Key: fmt.Sprintf("plate/%c%02d/img.tif", row, col), Size: 100})
		}
	}
	s := checkedSummary(t, in)
	var want []string
	for row := 'A'; row <= 'H'; row++ {
		want = append(want, fmt.Sprintf("12 plate/%c{01..12}/img.tif", row))
	}
	checkRows(t, s, want...)
	verifyOracle(t, in)

	// A single digit-only control folder beside the plate does not turn A01..F12
	// into hex shards because no non-counter hex-letter sibling is present.
	withDigit := append(slices.Clone(in), Example{Key: "plate/001/img.tif", Size: 100})
	s2 := checkedSummary(t, withDigit)
	checkRows(t, s2, want...)
	if s2.Outside.Measure.Count != 1 {
		t.Fatalf("loose count = %d, want 1", s2.Outside.Measure.Count)
	}
	verifyOracle(t, withDigit)
}

func TestShortHexRouteDisjointFromSiblingHexShard(t *testing.T) {
	// Real 3-char hex shards (including a01, b02 alongside digit-only 000, 001
	// and non-counter hex c3d, fff) beside 4-char letter+digits folders (a001..a006).
	// The a{counter} rule carries HexMask so a01 matches only the hex shard.
	var in []Example
	for _, shard := range []string{"000", "001", "a01", "b02", "c3d", "fff"} {
		in = append(in, Example{Key: fmt.Sprintf("store/%s/obj.bin", shard), Size: 100})
	}
	for i := 1; i <= 6; i++ {
		in = append(in, Example{Key: fmt.Sprintf("store/a%03d/obj.bin", i), Size: 100})
	}
	s := checkedSummary(t, in)
	if s.Outside.Measure.Count != 0 {
		t.Fatalf("unexpected loose count %d in %v", s.Outside.Measure.Count, rowTitles(s))
	}
	checkRows(t, s,
		"6 store/a{001..006}/obj.bin",
		"6 store/{hex}/obj.bin",
	)
	verifyOracle(t, in)

	// Verify the serialized Rules roundtrip preserves HexMask disjointness.
	ctx := context.Background()
	sampler := NewSampler(1024)
	for _, x := range in {
		sampler.Add(x.Key, x.Size)
	}
	rules, err := Learn(ctx, sampler, "")
	if err != nil {
		t.Fatal(err)
	}
	recounted, err := roundTrip(t, rules).Recount(ctx, fromRows(in), int64(len(in)))
	if err != nil {
		t.Fatal(err)
	}
	checkRows(t, recounted,
		"6 store/a{001..006}/obj.bin",
		"6 store/{hex}/obj.bin",
	)
}

func TestShortHexRouteExhaustive(t *testing.T) {
	const hexChars = "0123456789abcdef"
	var buf [4]byte
	var check func(width, pos int)
	check = func(width, pos int) {
		if pos == width {
			s := string(buf[:width])
			seg := folderSegment(s)
			route := routeShape(seg.scan.shape)
			if scannedShortHex(s) {
				if !shortHexRoute(route) {
					t.Fatalf("scannedShortHex(%q)=true but shortHexRoute(%q)=false", s, route)
				}
			} else {
				if seg.scan.shape != s {
					t.Fatalf("scannedShortHex(%q)=false but folderSegment shape=%q", s, seg.scan.shape)
				}
				if shortHexRoute(route) {
					t.Fatalf("scannedShortHex(%q)=false but shortHexRoute(%q)=true", s, route)
				}
			}
			return
		}
		for i := range len(hexChars) {
			buf[pos] = hexChars[i]
			check(width, pos+1)
		}
	}
	for width := 1; width <= 4; width++ {
		check(width, 0)
	}
	// Spot-check uppercase letter+digits names as well.
	for _, s := range []string{"A01", "F12", "A001", "AB01", "FE99"} {
		route := routeShape(folderSegment(s).scan.shape)
		if !scannedShortHex(s) || !shortHexRoute(route) {
			t.Fatalf("uppercase %q: scanned=%v route=%q shortHexRoute=%v", s, scannedShortHex(s), route, shortHexRoute(route))
		}
	}
}
