// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"crypto/sha1"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// keysOf gives each name a size of 100.
func keysOf(names ...string) []Example {
	var in []Example
	for _, n := range names {
		in = append(in, Example{Key: n, Size: 100})
	}
	return in
}

// sortedOf is keysOf the names in key order.
func sortedOf(names []string) []Example {
	names = slices.Clone(names)
	slices.Sort(names)
	return keysOf(slices.Compact(names)...)
}

// samplerOf is a Sampler of InferenceSampleK names fed keys.
func samplerOf(t *testing.T, keys []Example) *Sampler {
	t.Helper()
	s := NewSampler(InferenceSampleK)
	for _, x := range keys {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// learnAll learns the rules of the root from a Sampler fed keys.
func learnAll(t *testing.T, keys []Example) *Rules {
	t.Helper()
	rules, err := Learn(t.Context(), samplerOf(t, keys), "")
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

// trainingOf is the names that discovery learns from in a Sampler fed
// keys.
func trainingOf(t *testing.T, keys []Example) sampleHeap {
	t.Helper()
	items, _, _, err := samplerOf(t, keys).training("", map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	return items
}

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

// opaqueIDs is n ids of eight characters of base 32, the same for the
// same seed.
func opaqueIDs(n int, seed uint32) []string {
	r := rand.New(rand.NewPCG(uint64(seed), 0))
	ids := make([]string, n)
	for i := range ids {
		ids[i] = randomID(r, crockford, 8)
	}
	return ids
}

// Discovery takes the ids AA11 to 5EE5 before -tail, and the years before
// -tail make a path of the scan of the same title. A name that both paths
// accept, which the sample does not hold, is counted in their row.
func TestIDFamilyKeepsItsFilesAtCount(t *testing.T) {
	learned := keysOf(strings.Fields("2001-tail.dat 2002-tail.dat 2003-tail.dat AA11-tail.dat BB22-tail.dat CC33-tail.dat 4DD4-tail.dat 5EE5-tail.dat DD44-other.dat FF55-thing.dat GG66-stuff.dat HH77-extra.dat JJ88-final.dat")...)
	checkDiscoveryIsCount(t, learned)
	all := append(keysOf("1234-tail.dat"), learned...)
	sum, err := learnAll(t, learned).Recount(t.Context(), fromRows(all), int64(len(all)))
	if err != nil {
		t.Fatal(err)
	}
	checkRows(t, sum, "9 {name · 9 values}-tail.dat")
}

// The default discovery reads no family of words: rows of the scan that
// differ only in a word stay apart, and five unrelated words and an
// extension make no row.
func TestWordsAreNotRead(t *testing.T) {
	s := checkedSummary(t, keysOf(strings.Fields("align_001.sh align_002.sh build_001.sh build_002.sh clean_001.sh clean_002.sh serve_001.sh serve_002.sh train_001.sh train_002.sh")...))
	if len(s.Top) != 5 {
		t.Fatal(rowTitles(s))
	}
	for _, names := range []string{"build.sh clean.sh deploy.sh lint.sh serve.sh", "agenda.txt budget.txt invoice.txt minutes.txt proposal.txt", "Makefile Dockerfile Vagrantfile Procfile Justfile", "notes_draft.md budget_final.md plan_review.md memo_old.md todo_new.md", "main.go util.go test.go init.go flag.go"} {
		s := checkedSummary(t, keysOf(strings.Fields(names)...))
		if !s.Abstain || len(s.Top) != 0 {
			t.Fatal(names, rowTitles(s))
		}
	}
}

// One-digit numbers that do not vary are spelled in the rule and take no
// place among its captures: sixteen of them and a counter are one row,
// and so with a wider number after them (Q1 beside Q10).
func TestPinnedOneDigitsTakeNoCapture(t *testing.T) {
	p := "A1_B1_C1_D1_E1_F1_G1_H1_I1_J1_K1_L1_M1_N1_O1_P1_"
	s := checkedSummary(t, keysOf(p+"part-001.dat", p+"part-002.dat"))
	if s.Abstain || len(s.Top) != 1 || s.Top[0].Measure.Count != 2 || len(s.Top[0].Fields) != 1 || slices.Contains(s.Inference.Reasons, "field_limit") {
		t.Fatal(s.Abstain, s.Inference.Reasons, rowTitles(s))
	}
	s = checkedSummary(t, keysOf(p+"Q1_part-001.dat", p+"Q1_part-002.dat", p+"Q10_part-001.dat", p+"Q10_part-002.dat"))
	if len(s.Top) != 1 || s.Top[0].Measure.Count != 4 || len(s.Top[0].Fields) != 2 {
		t.Fatal(rowTitles(s))
	}
	// A name of seventeen such numbers and no field is no name over the
	// limit of fields, in discovery or in the count.
	s = checkedSummary(t, keysOf(p+"part-001.dat", p+"part-002.dat", p+"Q1.dat"))
	if slices.Contains(s.Inference.Reasons, "field_limit") {
		t.Fatal(s.Inference.Reasons, rowTitles(s))
	}
}

// Only letters (and marks) of any script make tokens: emoji and digits of
// other scripts stay literal, so five such names make no row.
func TestNonLettersStayLiteral(t *testing.T) {
	for _, names := range []string{"😀.txt 😁.txt 😂.txt 😃.txt 😄.txt", "١.txt ٢.txt ٣.txt ٤.txt ٥.txt", "a😀1.txt b😁2.txt c😂3.txt d😃4.txt e😄5.txt"} {
		s := checkedSummary(t, keysOf(strings.Fields(names)...))
		if !s.Abstain || len(s.Top) != 0 || s.Loose.Measure.Count != 5 {
			t.Fatal(names, rowTitles(s))
		}
	}
	if in := tokenBytes(nil, "é😀1"); !slices.Equal(in, []bool{true, true, false, false, false, false, true}) {
		t.Fatal(in)
	}
}

// A folder's names are read as ids only where two of them have a digit
// before a letter (mayHoldIDs), a letter of any script: ids whose only
// letters are Cyrillic or Greek are still read.
func TestIDsOfOtherScriptsAreRead(t *testing.T) {
	s := checkedSummary(t, keysOf(strings.Fields("1ж2.dat 3я4.dat 5б6.dat 7ю8.dat 9д0.dat")...))
	checkRows(t, s, "5 {1ж2,3я4,5б6,7ю8,9д0}.dat")
	// Their width is three characters, of four bytes: a1b of three bytes
	// is an id of their width, and 1жж2 of three letters is not.
	if p := s.Top[0].Rule; !p.Matches("a1b.dat", 1) || p.Matches("1жж2.dat", 1) {
		t.Fatal("the rule of ids takes another width")
	}
	// Greek letters share their first byte, and no character at a place.
	s = checkedSummary(t, keysOf(strings.Fields("1α2.dat 3β4.dat 5γ6.dat 7δ8.dat 9ε0.dat")...))
	checkRows(t, s, "5 {1α2,3β4,5γ6,7δ8,9ε0}.dat")
}

// Names and the rows that the id reading and the scan make of them.
func TestIDReadingRows(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	const nonHex = "GHJKMNPQRSTVWXYZ"
	sha := func(i int) string {
		sum := sha1.Sum(fmt.Appendf(nil, "%d\n", i+1))
		return fmt.Sprintf("%x", sum[:5])
	}
	digitLed, mixedCase, runs := make([]string, 300), make([]string, 300), make([]string, 300)
	for i := range digitLed {
		digitLed[i] = randomID(r, "0123456789", 1) + idWith(r, crockford, 9, nonHex, 4)
	}
	for i := range mixedCase {
		mixedCase[i] = idWith(r, "abcdefghijkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789", 10, "23456789", 3)
	}
	for i := range runs {
		runs[i] = idWith(r, crockford, 10, nonHex, 7)
	}
	var twoUp []string
	for _, id := range runs {
		for p := 1; p <= 3; p++ {
			twoUp = append(twoUp, fmt.Sprintf("runs/%s/logs/part-%03d.txt", id, p))
		}
	}

	r = rand.New(rand.NewPCG(7, 8))
	hexIDs, uuids := make([]string, 300), make([]string, 300)
	for i := range hexIDs {
		hexIDs[i] = idWith(r, "0123456789abcdef", 8, "0123456789", 2)
		uuids[i] = fmt.Sprintf("%08x-%04x-4%03x-a%03x-%012x", r.Uint32(), r.IntN(1<<16), r.IntN(1<<12), r.IntN(1<<12), r.Uint64()>>16)
	}
	r = rand.New(rand.NewPCG(13, 14))
	runUUIDs := make([]string, 300)
	for i := range runUUIDs {
		runUUIDs[i] = fmt.Sprintf("%08x-%04x-4%03x-a%03x-%012x", r.Uint32(), r.IntN(1<<16), r.IntN(1<<12), r.IntN(1<<12), r.Uint64()>>16)
	}

	r = rand.New(rand.NewPCG(9, 10))
	var kinds []string
	for i := range 300 {
		id := "d/" + idWith(r, crockford, 10, "GHJKMNPQRSTVWXYZ", 5)
		switch i % 3 {
		case 0:
			for _, p := range photos() {
				kinds = append(kinds, id+"/"+p)
			}
		case 1:
			kinds = append(kinds, id+"/report.pdf", id+"/summary.json")
		case 2:
			kinds = append(kinds, id+"/log-001.txt", id+"/log-002.txt")
		}
	}

	var nested []string
	for i := range 5 {
		for j := range 5 {
			for _, p := range photos() {
				nested = append(nested, fmt.Sprintf("d/%s%c/%s%c/%s", strings.Repeat("z12", 9), 'A'+i, strings.Repeat("y34", 9), 'A'+j, p))
			}
		}
	}

	var variable []string
	for run := 1; run <= 5; run++ {
		for _, id := range strings.Fields("x72k m49p q83z w25j h61t 1234") {
			variable = append(variable, fmt.Sprintf("run-%02d/%s/part-001.dat", run, id), fmt.Sprintf("run-%02d/%s/part-002.dat", run, id))
		}
	}
	variable = append(variable, "run-01/2024/part-001.dat", "run-01/2024/part-002.dat", "run-02/2024/part-001.dat", "run-02/2024/part-002.dat")

	underParents := func(ids []string, parent func(int) string) []string {
		var keys []string
		for i := range 3 {
			for _, id := range ids {
				keys = append(keys, parent(i)+"/"+id+"/a.dat", parent(i)+"/"+id+"/b.dat")
			}
		}
		return keys
	}
	inD := func(int) string { return "d" }
	inRun := func(i int) string { return fmt.Sprintf("run-%02d", i+1) }
	literal := strings.Fields("x7k2 m4p9 q8z3 w2j5 h6t1 g5r6 k72x p49m")
	shards := strings.Fields("a3f1 b2e4 c9d0 d1a8 e5b2 x72k p49m q83z")

	kept := strings.Fields("x72km49pq8 z37wj56ht1 q83zw25jx7 m49pq83zw2 h61tx72km4 k27mp94qz8")

	var fewTokens []string
	for _, prefix := range []string{"north_A1", "north_A2", "south_A3"} {
		for _, id := range []string{"x7k2", "m4p9", "q8z3", "w2j5", "h6t1"} {
			fewTokens = append(fewTokens, prefix+"_"+id+".dat")
		}
	}
	var chunks []string
	for a := range 4 {
		for b := range 3 {
			chunks = append(chunks, fmt.Sprintf("c/%d/%d", a, b))
		}
	}
	var chrs, chrFolders, versions []string
	for i := 1; i <= 22; i++ {
		chrs = append(chrs, fmt.Sprintf("chr%d.fa", i))
		chrFolders = append(chrFolders, fmt.Sprintf("chr%d/reads.bam", i), fmt.Sprintf("chr%d/reads.bai", i))
	}
	chrs = append(chrs, "chrX.fa")
	chrFolders = append(chrFolders, "chrX/reads.bam", "chrX/reads.bai")
	for i := 1; i <= 9; i++ {
		versions = append(versions, fmt.Sprintf("v%d/out.bin", i))
	}
	var distinct []string
	for _, w := range []string{"apple", "berry", "grape", "peach", "mango"} {
		distinct = append(distinct, w+"_2020.dat")
	}
	for y := 2020; y < 2030; y++ {
		distinct = append(distinct, fmt.Sprintf("a1b2c_%d.dat", y), fmt.Sprintf("d3e4f_%d.dat", y))
	}
	var counters []string
	for i, id := range opaqueIDs(10, 1) {
		counters = append(counters, fmt.Sprintf("part_%03d_%s.bin", i+1, id))
	}
	numbered := func(word string, from, to int) []string {
		var names []string
		for s := from; s <= to; s++ {
			for _, id := range opaqueIDs(5, uint32(s)) {
				names = append(names, fmt.Sprintf("%s_%d_%s.bin", word, s, id))
			}
		}
		return names
	}
	var year, days []string
	for _, id := range opaqueIDs(6, 9) {
		year = append(year, "2024/"+id+".bin")
	}
	year = append(year, "2024/notes_a.txt", "2024/notes_b.txt")
	for d := 1; d <= 3; d++ {
		for _, id := range opaqueIDs(2, uint32(d)) {
			days = append(days, fmt.Sprintf("day=%d/%s.bin", d, id))
		}
	}
	sampleCodes := strings.Fields("S1A01 S2B02 S3C03 S4D04 S5E05")

	// probes holds, by case, a name that the rows must accept, an id of
	// the learned width that the listing does not hold, and one they must
	// refuse, a word of another width: the rows alone do not show that the
	// folders are read as ids of one width.
	probes := map[string][2]string{
		"ids below a literal folder": {"d/z9y8/a.dat", "d/zebra/a.dat"},
		"ids below a field":          {"run-02/z9y8/a.dat", "run-02/zebra/a.dat"},
	}

	for _, c := range []struct {
		name string
		keys []Example
		rows []string
	}{
		// Sibling folders named by ids, after a word and a delimiter or
		// not, whatever their first character, are one id field, with one
		// row for each kind of file inside them; an id that the scan reads
		// whole as a hex id keeps a row of its own.
		{"folders of a word and hex digits", idFolders(1500, func(i int) string { return "lab/users/usr_" + sha(i) }, photos()...), []string{"13500 lab/users/usr_{hex}/photo-{01..09}.jpg"}},
		{"folders of ids that begin with a digit", idFolders(300, func(i int) string { return "d/" + digitLed[i] }, photos()...), []string{"2700 d/{name · >256 values}/photo-{01..09}.jpg"}},
		{"folders of mixed-case ids", idFolders(300, func(i int) string { return "d/" + mixedCase[i] }, photos()...), []string{"2700 d/{name · >256 values}/photo-{01..09}.jpg"}},
		{"folders of ids two folders up", sortedOf(twoUp), []string{"900 runs/{name · >256 values}/logs/part-{001,002,003}.txt"}},
		{"a hex id among folders of ids", idFolders(6, func(i int) string {
			return "d/" + []string{"1A2B3C4D5E", "x72km49pq8", "z37wj56ht1", "q83zw25jx7", "m49pq83zw2", "h61tx72km4"}[i]
		}, photos()...), []string{"45 d/{name · 5 values}/photo-{01..09}.jpg", "9 d/1A2B3C4D5E/photo-{01..09}.jpg"}},
		{"folders of ids of different files", sortedOf(kinds), []string{"900 d/{name · 100 values}/photo-{01..09}.jpg", "200 d/{name · 100 values}/log-{001,002}.txt", "100 d/{name · 100 values}/report.pdf", "100 d/{name · 100 values}/summary.json"}},
		// Folders that hex ids and UUIDs name stay as the scan reads them,
		// and a UUID inside a folder name is one field, as in a file name.
		{"folders of hex ids", idFolders(300, func(i int) string { return "d/" + hexIDs[i] }, photos()...), []string{"2700 d/{hex}/photo-{01..09}.jpg"}},
		{"folders of UUIDs", idFolders(300, func(i int) string { return "d/" + uuids[i] }, photos()...), []string{"2700 d/{id}/photo-{01..09}.jpg"}},
		{"a UUID after a word", idFolders(300, func(i int) string { return "d/run-" + runUUIDs[i] }, photos()...), []string{"2700 d/run-{id}/photo-{01..09}.jpg"}},
		{"a UUID in upper case", idFolders(300, func(i int) string { return "d/run-" + strings.ToUpper(runUUIDs[i]) }, photos()...), []string{"2700 d/run-{id}/photo-{01..09}.jpg"}},
		{"a UUID before a suffix", idFolders(300, func(i int) string { return "d/" + runUUIDs[i] + "-attempt-1" }, photos()...), []string{"2700 d/{id}-attempt-1/photo-{01..09}.jpg"}},
		// A folder of ids whose scan holds more captures than a rule does
		// is counted by the row discovery learned it in.
		{"folders of seventeen runs of digits", idFolders(5, func(i int) string { return "d/" + strings.Repeat("z12", 17) + string(rune('A'+i)) }, photos()...), []string{"45 d/{name · 5 values}/photo-{01..09}.jpg"}},
		{"folders of ids two deep", sortedOf(nested), []string{"225 d/{name · 5 values}/{name · 5 values}/photo-{01..09}.jpg"}},
		// Below a folder of the walk that joins several parents, sibling
		// folder names are read once each, and two years beside the ids
		// are a path of the ids' row.
		{"folders of ids below a variable parent", sortedOf(variable), []string{"60 run-{01..05}/{name · 6 values}/part-{001,002}.dat", "4 run-{01,02}/2024/part-{001,002}.dat"}},
		{"two years beside folders of ids", sortedOf(append(slices.Clone(variable), "run-03/2025/part-001.dat", "run-03/2025/part-002.dat")), []string{"66 run-{01..05}/{name · 8 values}/part-{001,002}.dat"}},
		// Whether a group of folders of ids is taken does not depend on
		// whether the folder above them is a field.
		{"ids below a literal folder", sortedOf(underParents(literal, inD)), []string{"8 d/{name · 8 values}/a.dat", "8 d/{name · 8 values}/b.dat"}},
		{"ids below a field", sortedOf(underParents(literal, inRun)), []string{"24 run-{01,02,03}/{name · 8 values}/a.dat", "24 run-{01,02,03}/{name · 8 values}/b.dat"}},
		{"hex shards below a literal folder", sortedOf(underParents(shards, inD)), []string{"5 d/{a3f1,b2e4,c9d0,d1a8,e5b2}/a.dat", "5 d/{a3f1,b2e4,c9d0,d1a8,e5b2}/b.dat"}},
		{"hex shards below a field", sortedOf(underParents(shards, inRun)), []string{"15 run-{01,02,03}/{a3f1,b2e4,c9d0,d1a8,e5b2}/a.dat", "15 run-{01,02,03}/{a3f1,b2e4,c9d0,d1a8,e5b2}/b.dat",
			"3 run-{01,02,03}/p49m/a.dat", "3 run-{01,02,03}/p49m/b.dat", "3 run-{01,02,03}/q83z/a.dat",
			"3 run-{01,02,03}/q83z/b.dat", "3 run-{01,02,03}/x72k/a.dat", "3 run-{01,02,03}/x72k/b.dat"}},
		// A token that the scan of a folder name keeps whole is no id.
		{"a compact timestamp beside folders of ids", idFolders(7, func(i int) string { return "d/run_" + append(slices.Clone(kept), "20240101T1200Z")[i] }, "a.dat", "b.dat"), []string{"6 d/run_{name · 6 values}/a.dat", "6 d/run_{name · 6 values}/b.dat"}},
		{"a commit beside folders of ids", idFolders(7, func(i int) string {
			return "d/run_" + append(slices.Clone(kept), "68b9930a74962f3c42eee71f51e6dd2646269199")[i]
		}, "a.dat", "b.dat"), []string{"6 d/run_{name · 6 values}/a.dat", "6 d/run_{name · 6 values}/b.dat"}},
		// A sample code of five characters or more is beyond the
		// short-code rule: its folders are read as ids.
		{"sample codes of five characters", idFolders(5, func(i int) string { return "d/" + sampleCodes[i] }, photos()...), []string{"45 d/{S1A01,S2B02,S3C03,S4D04,S5E05}/photo-{01..09}.jpg"}},
		// Whether a place holds ids is decided among a group's own names,
		// by their distinct values.
		{"words split off by a literal token", keysOf(strings.Fields("west_cafe.dat west_beef.dat west_dead.dat west_face.dat west_fade.dat east_1a2b.dat east_3c4d.dat east_5e6f.dat east_7g8h.dat east_9i0j.dat east_1k2l.dat")...), []string{"6 east_{name · 6 values}.dat"}},
		{"words and counters beside ids", keysOf(strings.Fields("west_fig1.dat west_fig2.dat west_fig3.dat west_tab1.dat west_tab2.dat west_tab3.dat east_1a2b.dat east_3c4d.dat east_5e6f.dat east_7g8h.dat east_9i0j.dat east_1k2l.dat")...), []string{"6 east_{name · 6 values}.dat", "3 west_fig{1,2,3}.dat", "3 west_tab{1,2,3}.dat"}},
		{"one stray beside words and counters", keysOf(strings.Fields("fig1.dat fig2.dat fig3.dat tab1.dat tab2.dat tab3.dat 1xyz.dat")...), []string{"3 fig{1,2,3}.dat", "3 tab{1,2,3}.dat"}},
		{"two ids that recur beside five words", keysOf(distinct...), []string{"10 a1b2c_{2020..2029}.dat", "10 d3e4f_{2020..2029}.dat"}},
		{"a token of fewer than five values beside ids", keysOf(fewTokens...), []string{"5 north_A1_{h6t1,m4p9,q8z3,w2j5,x7k2}.dat", "5 north_A2_{h6t1,m4p9,q8z3,w2j5,x7k2}.dat", "5 south_A3_{h6t1,m4p9,q8z3,w2j5,x7k2}.dat"}},
		{"a token of digits alone among ids", keysOf(strings.Fields("cells/006_fp.fgb cells/1fc_fp.fgb cells/20b_fp.fgb cells/22a_fp.fgb cells/aaf_fp.fgb cells/f3a_fp.fgb")...), []string{"6 cells/{name · 6 values}_fp.fgb"}},
		// A place of digits alone beside ids is a number: a counter, or a
		// one-digit number of three values among its group's own names.
		{"a counter beside ids", keysOf(counters...), []string{"10 part_{001..010}_{name · 10 values}.bin"}},
		{"a one-digit number of three values beside ids", keysOf(numbered("shard", 1, 3)...), []string{"15 shard_{1,2,3}_{name · 15 values}.bin"}},
		{"a one-digit number of two values beside ids", keysOf(numbered("shard", 1, 2)...), []string{"5 shard_1_{name · 5 values}.bin", "5 shard_2_{name · 5 values}.bin"}},
		{"a third value under another word", keysOf(append(numbered("west", 1, 2), "east_3_"+opaqueIDs(1, 7)[0]+".bin")...), []string{"5 west_1_{name · 5 values}.bin", "5 west_2_{name · 5 values}.bin"}},
		// Ids under a captured folder are one row.
		{"ids under a year", keysOf(year...), []string{"6 2024/{name · 6 values}.bin"}},
		{"ids under partitions", keysOf(days...), []string{"6 day={1,2,3}/{name · 6 values}.bin"}},
		// One-digit folders join only where their subtrees have one form.
		{"one-digit folders of unrelated files", keysOf(strings.Fields("1/alpha_one.md 1/beta_two.md 2/gamma_three.md 2/delta_four.md 3/eps_five.md 3/zeta_six.md")...), nil},
		{"one-digit folders of unrelated folders", keysOf(strings.Fields("v-1/legacy/part-001.csv v-1/legacy/part-002.csv v-2/api/part-001.csv v-2/api/part-002.csv v-3/train/part-001.csv v-3/train/part-002.csv")...), []string{"2 v-1/legacy/part-{001,002}.csv", "2 v-2/api/part-{001,002}.csv", "2 v-3/train/part-{001,002}.csv"}},
		{"chunk coordinates", keysOf(chunks...), []string{"12 c/{0,1,2,3}/{0,1,2}"}},
		// Codes, short numbers and words: short codes that share a letter
		// at one place make no field, words of letters and digits of one
		// width are ids, a quarter and a chromosome number are counters,
		// folders of them a category, and words make no row.
		{"short codes", keysOf(strings.Fields("H1N1.txt H3N2.txt H5N1.txt H7N9.txt H9N2.txt")...), nil},
		{"words of letters and digits", keysOf(strings.Fields("black.txt white.txt br0wn.txt gr33n.txt a11ce.txt")...), []string{"5 {a11ce,black,br0wn,gr33n,white}.txt"}},
		{"words with a digit in one", keysOf(strings.Fields("alpha.dat bravo.dat delt4.dat gamma.dat omega.dat")...), nil},
		{"quarters", keysOf(strings.Fields("Q1.csv Q2.csv Q3.csv Q4.csv")...), []string{"4 Q{1,2,3,4}.csv"}},
		{"folders of quarters", keysOf(strings.Fields("Q1/report.json Q1/data.bin Q2/report.json Q2/data.bin Q3/report.json Q3/data.bin Q4/report.json Q4/data.bin")...), []string{"4 {Q1,Q2,Q3,Q4}/data.bin", "4 {Q1,Q2,Q3,Q4}/report.json"}},
		{"chromosomes", keysOf(chrs...), []string{"22 chr{1..22}.fa"}},
		{"folders of chromosomes", keysOf(chrFolders...), []string{"10 {name · 10 values}/reads.bai", "10 {name · 10 values}/reads.bam", "13 chr{10..22}/reads.bai", "13 chr{10..22}/reads.bam"}},
		{"folders of one file each", keysOf(versions...), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := checkedSummary(t, c.keys)
			checkRows(t, s, c.rows...)
			if p, ok := probes[c.name]; ok {
				matches := func(key string) bool {
					return slices.ContainsFunc(s.Top, func(row Row) bool { return row.Rule.Matches(key, 1) })
				}
				if !matches(p[0]) || matches(p[1]) {
					t.Fatalf("%s accepted %v, %s accepted %v", p[0], matches(p[0]), p[1], matches(p[1]))
				}
			}
		})
	}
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
		if row.Fields[0].Name == nil || *row.Fields[0].Name == "" {
			t.Fatalf("%s reads its key as an id", row.Display())
		}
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
	rules := learnAll(t, ids)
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
		if len(s.Top) != 2 || s.Top[0].Measure.Count != 1007 || s.Top[1].Measure.Count != 1007 {
			t.Fatalf("%s: %v", parent, rowTitles(s))
		}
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
	}{
		{both, "600 d/{name · >256 values}/{name · >256 values}.bin"},
		{numbered, "300 d/run_{10..49}_{name · >256 values}/a.dat"},
		{beside, "300 d/{name · >256 values}/a.dat"},
	} {
		slices.Sort(c.keys)
		in := keysOf(c.keys...)
		s := checkedSummary(t, in)
		if !slices.Contains(rowTitles(s), c.row) {
			t.Fatalf("rows %v, want %q among them", rowTitles(s), c.row)
		}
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
	if est.Inference.Method != "sample_estimate" || len(est.Top) == 0 || est.Top[0].Display() != "d/{name}/a.dat" {
		t.Fatalf("estimate %+v of rows %v", est.Inference, rowTitles(est))
	}
}

// The independent count of a summary's rows (checkEveryRecord) reads ids
// as discovery does: a name that the scanner keeps whole as a year, a
// compact date or a hex id is no id of the family beside it.
func TestOracleKeepsYearsDatesAndHexOutOfIDs(t *testing.T) {
	s := checkedSummary(t, keysOf(strings.Fields("x7k2.dat m4p9.dat q8z3.dat w2j5.dat h6t1.dat 2001.dat")...))
	checkRows(t, s, "5 {h6t1,m4p9,q8z3,w2j5,x7k2}.dat")
	if !refKept("20240101", false) || !refKept("a1b2c3d4", false) || !refKept("deadbeef", true) || refKept("deadbeef", false) || refKept("1234", false) || refKept("99999999", false) {
		t.Fatal("refKept reads a year, a date or a hex id otherwise than the scanner")
	}
}

// A family of ids with a plain number and a name the scanner keeps
// whole (a year, a compact date, a hex id) keeps its ids and the number,
// the year or date or hex id left out, where the two share a key of the
// scan.
func TestIDsBesideAKeptNumber(t *testing.T) {
	ids := opaqueIDs(6, 3)
	for _, c := range []struct {
		names []string
		row   string
	}{
		{strings.Fields("x7k2.fgb m4p9.fgb q8z3.fgb w2j5.fgb h6t1.fgb 1234.fgb 2024.fgb"), "6 {name · 6 values}.fgb"},
		{append(slices.Clone(ids), "99999999", "a1b2c3d4"), "7 {name · 7 values}.bin"},
		{append(slices.Clone(ids), "99999999", "20240101"), "7 {name · 7 values}.bin"},
	} {
		var names []string
		for _, n := range c.names {
			if !strings.Contains(n, ".") {
				n += ".bin"
			}
			names = append(names, n)
		}
		s := checkedSummary(t, keysOf(names...))
		checkRows(t, s, c.row)
		if s.Loose.Measure.Count != 1 {
			t.Fatal(names, s.Loose.Measure)
		}
	}
}

// checkDiscoveryIsCount checks that each of keys, which the rules are
// learned from whole, has one row in discovery, or none, and that a count
// gives it the same, in the answer with repeated folders and in the
// baseline's where there is one: discovery's row is a repeated-folder row
// where one holds the name, and otherwise the row of file names that
// holds it, whose rule matches the name (Predicate.Matches). A count of
// the keys on one lane in key order, as Recount reads them, a count on
// three lanes, and a count by the rules loaded from their encoding each
// give every key that row, or outside; and Recount gives each row of one
// of the answers, and outside, the names discovery gives it. Each row of
// file names in discovery is the tally of its names. It returns the rules.
func checkDiscoveryIsCount(t *testing.T, keys []Example) *Rules {
	t.Helper()
	ctx := context.Background()
	s := samplerOf(t, keys)
	rules, err := Learn(ctx, s, "")
	if err != nil {
		t.Fatal(err)
	}
	if !s.complete() {
		t.Fatal("the sample does not hold every name")
	}
	items, _, _, err := s.training("", map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	answers := [][]*model{rules.models}
	if rules.baseline != nil {
		answers = append(answers, rules.baseline)
	}
	learned := make([][]int, len(answers))
	for a, models := range answers {
		learned[a] = learnedOwners(t, items, keys, models)
	}

	loaded := roundTrip(t, rules)
	for _, c := range []struct {
		how   string
		rules *Rules
		lanes int
		seed  uint64
	}{
		{"a count in key order", rules, 1, 0},
		{"a count on three lanes", rules, 3, 1},
		{"a count of loaded rules", loaded, 1, 0},
		{"a count of loaded rules on three lanes", loaded, 3, 2},
	} {
		counted := countOwners(t, c.rules, keys, c.lanes, c.seed)
		for a, models := range answers {
			rowName := func(o int) string {
				if o < 0 {
					return "outside"
				}
				return fmt.Sprintf("%q", models[o].row.Template)
			}
			var differ []string
			for k, x := range keys {
				if counted[a][k] != learned[a][k] {
					differ = append(differ, fmt.Sprintf("%s: discovery %s, a count %s", x.Key, rowName(learned[a][k]), rowName(counted[a][k])))
				}
			}
			if len(differ) > 0 {
				t.Fatalf("discovery and %s give names other rows of answer %d:\n%s", c.how, a, strings.Join(differ, "\n"))
			}
		}
	}

	sum, err := rules.Recount(ctx, fromRows(keys), int64(len(keys)))
	if err != nil {
		t.Fatal(err)
	}
	// The rows an answer leaves out are counted outside too.
	got, omitted := map[string]int64{}, int64(0)
	for _, row := range append(slices.Clone(sum.Top), sum.Omitted...) {
		got[row.Template] += row.Measure.Count
	}
	for _, row := range sum.Omitted {
		omitted += row.Measure.Count
	}
	got["outside"] = sum.Loose.Measure.Count - omitted
	var wanted []map[string]int64
	for a, models := range answers {
		want := map[string]int64{"outside": 0}
		for _, o := range learned[a] {
			if o < 0 {
				want["outside"]++
			} else {
				want[models[o].row.Template]++
			}
		}
		if maps.Equal(got, want) {
			return rules
		}
		wanted = append(wanted, want)
	}
	t.Fatalf("a count counts %v, discovery %v", got, wanted)
	return nil
}

// learnedOwners is the row of each of keys in discovery, by its index in
// models, or -1 for none: a repeated-folder row's where one holds the
// key, and otherwise that of the row of file names that holds it, which
// is the tally of its names and whose rule matches it.
func learnedOwners(t *testing.T, items sampleHeap, keys []Example, models []*model) []int {
	t.Helper()
	owner := make([]int, len(items))
	for i := range owner {
		owner[i] = -1
	}
	for i, m := range models {
		if m.folder != nil {
			for _, at := range m.items {
				owner[at] = i
			}
		}
	}
	for i, m := range models {
		if m.folder != nil {
			continue
		}
		if m.row.Measure.Count != int64(len(m.items)) {
			t.Fatalf("row %q counts %d names and holds %d", m.row.Template, m.row.Measure.Count, len(m.items))
		}
		for _, at := range m.items {
			if o := owner[at]; o >= 0 {
				t.Fatalf("%s learned in %q and %q", items[at].x.Key, models[o].row.Template, m.row.Template)
			}
			owner[at] = i
		}
	}
	byKey := map[string]int{}
	for at, it := range items {
		byKey[it.x.Key] = owner[at]
	}
	learned := make([]int, len(keys))
	for k, x := range keys {
		o, ok := byKey[x.Key]
		if !ok {
			o = -1
		}
		learned[k] = o
		if o >= 0 && !models[o].row.Rule.Matches(x.Key, x.Size) {
			t.Fatalf("%s: the rule of %q does not match it", x.Key, models[o].row.Template)
		}
	}
	return learned
}

// countOwners counts keys against rules on lanes of one count, each key on
// a lane drawn from seed, in key order on one lane, and gives the row,
// by its index among the rows, that each key goes to, or -1 for outside:
// in the rules' rows, and in the baseline's where there is one. A key
// that a repeated-folder row and a row of file names both accept fails
// the test: the answer would be the baseline's.
func countOwners(t *testing.T, rules *Rules, keys []Example, lanes int, seed uint64) [][]int {
	t.Helper()
	count := rules.Count(int64(len(keys)))
	open := make([]*CountLane, lanes)
	for i := range open {
		open[i] = count.Lane()
	}
	random := rand.New(rand.NewPCG(seed, 7))
	owners := [][]int{make([]int, len(keys))}
	if count.baseline != nil {
		owners = append(owners, make([]int, len(keys)))
	}
	var before [2][]int64
	for k, x := range keys {
		lane := open[random.IntN(lanes)]
		states := []*laneState{lane.state, lane.state.baseline}[:len(owners)]
		for a, state := range states {
			before[a] = before[a][:0]
			for i := range state.models {
				before[a] = append(before[a], state.models[i].m.Count)
			}
		}
		if err := lane.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
		if lane.state.overlap {
			t.Fatalf("%s is in a repeated folder and a row of file names", x.Key)
		}
		for a, state := range states {
			owners[a][k] = -1
			for i := range state.models {
				if state.models[i].m.Count == before[a][i] {
					continue
				}
				if owners[a][k] >= 0 {
					t.Fatalf("%s is counted in two rows", x.Key)
				}
				owners[a][k] = i
			}
		}
	}
	return owners
}
