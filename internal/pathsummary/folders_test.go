// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// qcReport is the relative paths of one per-sample QC report: many file
// names, each once, as a sample folder of nf-core/sarek's Reports/ has.
func qcReport(n int) []string {
	rel := []string{"genome_results.txt", "qualimapReport.html", "css/agogo.css", "css/basic.css", "css/jquery.js", "css/doctools.js"}
	for i := 0; len(rel) < n; i++ {
		rel = append(rel, "images_qualimapReport/genome_"+word(i)+"_histogram.png")
	}
	return rel
}

// sarekReports is shaped like sarek/results-…/Reports/: eleven sample
// folders whose names do not fold into one field, each holding bamQC/ and a
// folder of its own name with the same 50 files, two more in seven of
// them and a note in one; two tumor and normal folders that repeat each
// other; and a MultiQC folder of its own.
func sarekReports() []Example {
	samples := []string{"1234N_1234N_M1", "1234N_1234N_M2", "1234N_1234N_M4", "1234N_1234N_M5", "1234N_1234N_M6", "1234N_1234N_M7", "9876T_9876T_M1", "9876T_9876T_M2", "9876T_9876T_M3", "9876T_9876T_M4", "9876T_9876T_M5"}
	var keys []Example
	for i, s := range samples {
		rel := qcReport(50)
		if i < 7 {
			rel = append(rel, "images_qualimapReport/genome_homopolymer_indels.png", "raw_data_qualimapReport/homopolymer_indels.txt")
		}
		for j, r := range rel {
			keys = append(keys, Example{Key: s + "/bamQC/" + s + "/" + r, Size: int64(1000 + 37*j + i)})
		}
		keys = append(keys, Example{Key: s + "/bamQC/", Size: 0})
	}
	keys = append(keys, Example{Key: "1234N_1234N_M4/notes.txt", Size: 9})
	for _, s := range []string{"1234N", "9876T"} {
		for j, r := range qcReport(40) {
			keys = append(keys, Example{Key: s + "/bamQC/" + s + ".recal/" + r, Size: int64(30000 + 101*j)})
		}
		keys = append(keys, Example{Key: s + "/MarkDuplicates/" + s + ".bam.metrics", Size: 3500})
	}
	for j := range 20 {
		keys = append(keys, Example{Key: fmt.Sprintf("MultiQC/multiqc_data/%c_stats.txt", 'a'+j), Size: 3000})
	}
	return keys
}

// checkFolderSummary audits a summary against the listing: every count is
// rematched by the production predicates and by an independent replay of
// their wire form, in which no two rows accept one file and each
// repeated-folder row's template gives its paths back.
func checkFolderSummary(t *testing.T, keys []Example, s Summary) {
	t.Helper()
	if err := auditFolderSummary(s, fromRows(keys)); err != nil {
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
	wire.hidden = s.hidden // The rules that are not shown are not on the wire.
	checkEveryRecord(t, keys, wire)
}

func folderRows(s Summary) []Row {
	var rows []Row
	for _, row := range s.Top {
		if row.Rule.Folder != nil {
			rows = append(rows, row)
		}
	}
	return rows
}

// checkLeafAnswer checks that s, the answer of keys, is the one that the
// rows of file names alone give: the rules learned from keys less their
// repeated folders, counted over keys. Their rows, coverage, abstention,
// limits, candidates, largest files and descriptors are compared.
func checkLeafAnswer(t *testing.T, keys []Example, s Summary) {
	t.Helper()
	rules := learnAll(t, keys)
	leaves := *rules
	leaves.models, leaves.reasons, leaves.distinct = rules.leaves()
	leaves.baseline = nil
	want, err := leaves.Recount(t.Context(), fromRows(keys), int64(len(keys)))
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		Top             []Row
		Matched         Measure
		Covered         Shares
		Loose           LooseSummary
		Abstain, Capped bool
		Reasons         []string
		Distinct        int
		Largest         []Example
		Descriptors     Measure
		DescriptorFiles []NamedMeasure
	}
	of := func(s Summary) answer {
		return answer{s.Top, s.Matched, s.Covered, s.Loose, s.Abstain, s.Inference.Capped, s.Inference.Reasons, s.Distinct, s.Largest, s.Descriptors, s.DescriptorFiles}
	}
	if len(folderRows(s)) != 0 || !reflect.DeepEqual(of(want), of(s)) {
		t.Fatalf("want the answer of the rows of file names alone:\nwant %+v\ngot  %+v", of(want), of(s))
	}
}

// The sample folders of sarek's Reports/ repeat one report of 50 file names
// or more. Rows of file names give each name its own row, which no 15
// groups can sum up, so the summary abstained; one repeated-folder row per
// repeated structure sums the folder up.
func TestRepeatedFoldersSumUpSampleReports(t *testing.T) {
	keys := sarekReports()
	s, lines := writeReport(t, keys, TableOptions{})
	checkFolderSummary(t, keys, s)

	if s.Abstain {
		t.Fatalf("a folder of repeated sample reports abstains:\n%s", strings.Join(lines, "\n"))
	}
	rows := folderRows(s)
	if len(rows) != 2 {
		t.Fatalf("want two repeated-folder rows, got %d:\n%s", len(rows), strings.Join(lines, "\n"))
	}
	samples := rows[0]
	if samples.Template != "{1}/bamQC/{2}/{3}" || samples.Measure.Count != 11*50+7*2 {
		t.Fatalf("sample row %q holds %d files", samples.Template, samples.Measure.Count)
	}
	if f := samples.Fields; len(f) != 3 || f[0].Type != "VAR" || f[1].SameAsField != 1 || f[2].Type != "RELATIVE_PATH" ||
		f[0].Statistics.Distinct != 11 || f[2].Statistics.Distinct != 52 {
		t.Fatalf("sample row fields %+v", samples.Fields)
	}
	if pair := rows[1]; pair.Template != "{1}/{2}" || pair.Measure.Count != 2*41 || pair.Display() != "{1234N,9876T}/{82 paths}" {
		t.Fatalf("tumor and normal row %q (%s) holds %d files", pair.Template, pair.Display(), pair.Measure.Count)
	}
	if !slices.ContainsFunc(lines, func(line string) bool {
		return strings.HasPrefix(line, "        564  ") && strings.HasSuffix(line, "  {A=name · 11 values}/bamQC/{=A}/{52 paths}")
	}) {
		t.Fatalf("no line for the sample folders:\n%s", strings.Join(lines, "\n"))
	}

	// The note in one sample folder is no relative path that two of them
	// share, so it stays outside the row; so do the MultiQC files.
	if s.Loose.Measure.Count != 1+20+11 {
		t.Fatalf("outside %+v", s.Loose.Measure)
	}
}

// A repeated folder whose member names fold into a field (sample01 to
// sample11) still repeats more file names than 15 groups hold; it gets the
// same row, and its first field is the folded names.
func TestRepeatedFoldersWithFoldedNames(t *testing.T) {
	var keys []Example
	for i := range 11 {
		s := fmt.Sprintf("sample%02d", i+1)
		for j, r := range qcReport(53) {
			keys = append(keys, Example{Key: s + "/bamQC/" + s + "/" + r, Size: int64(1000 + j)})
		}
	}
	s, lines := writeReport(t, keys, TableOptions{})
	checkFolderSummary(t, keys, s)
	if s.Abstain || len(s.Top) != 1 || s.Top[0].Measure.Count != 11*53 || s.Top[0].Rule.Folder == nil {
		t.Fatalf("folded sample folders:\n%s", strings.Join(lines, "\n"))
	}
}

// Siblings that are not repeats of one another make no repeated-folder
// row.
func TestUnlikeSiblingsKeepTheirRows(t *testing.T) {
	cases := map[string][]Example{}

	// Two genome builds with different files.
	var genomes []Example
	for j, f := range []string{"genome.fa", "genome.fa.fai", "genome.dict", "bwa/genome.amb", "bwa/genome.ann", "bwa/genome.bwt", "bwa/genome.pac", "bwa/genome.sa"} {
		genomes = append(genomes, Example{Key: "GRCh38/" + f, Size: int64(100 + j)})
	}
	for j := range 9 {
		genomes = append(genomes, Example{Key: fmt.Sprintf("hg19/chromosomes/chr%d.fa.gz", j+1), Size: int64(200 + j)})
	}
	cases["genome builds"] = genomes

	// Two plate wells with disjoint files.
	var wells []Example
	for j := range 8 {
		wells = append(wells, Example{Key: fmt.Sprintf("plate-01_A1/image_%c.tif", 'a'+j), Size: 10})
		wells = append(wells, Example{Key: fmt.Sprintf("plate-01_A2/measure_%c.csv", 'a'+j), Size: 10})
	}
	cases["disjoint wells"] = wells

	// Aligner folders with similar files, which rows of file names already
	// describe in a few groups.
	var aligners []Example
	for _, a := range []string{"bowtie2", "bwa", "star"} {
		for i := range 12 {
			for _, ext := range []string{".bam", ".bam.bai", ".flagstat.txt", ".idxstats.txt", ".stats.txt"} {
				aligners = append(aligners, Example{Key: fmt.Sprintf("%s/sample%02d%s", a, i+1, ext), Size: int64(10 + i)})
			}
		}
	}
	cases["aligners"] = aligners

	// Run folders with a numbered checkpoint series and a config each.
	var runs []Example
	for r := range 30 {
		for step := range 20 {
			runs = append(runs, Example{Key: fmt.Sprintf("runs/run-%03d/checkpoints/step-%05d.safetensors", r+1, (step+1)*1000), Size: 5000})
		}
		runs = append(runs, Example{Key: fmt.Sprintf("runs/run-%03d/config.json", r+1), Size: 100})
		runs = append(runs, Example{Key: fmt.Sprintf("runs/run-%03d/metrics.csv", r+1), Size: 300})
	}
	cases["checkpoint runs"] = runs

	for name, keys := range cases {
		t.Run(name, func(t *testing.T) {
			s, err := Compute(context.Background(), fromRows(keys))
			if err != nil {
				t.Fatal(err)
			}
			checkFolderSummary(t, keys, s)
			checkLeafAnswer(t, keys, s)
		})
	}
}

// alpha-x and beta-y share 20 reports, half or more of each, and beta-y
// and gamma-z share 20 others, half or more of each: both pairs qualify
// alone, and alpha-x and gamma-z share nothing. One pair is a row, with
// the reports it shares, and the third folder is not put in it through
// beta-y.
func TestRepeatedFoldersDoNotChain(t *testing.T) {
	var keys []Example
	add := func(folder, prefix string, n int) {
		for j := range n {
			keys = append(keys, Example{Key: fmt.Sprintf("%s/%s_%c.txt", folder, prefix, 'a'+j), Size: 10})
		}
	}
	add("alpha-x", "left", 6)
	add("alpha-x", "middle", 20)
	add("beta-y", "middle", 20)
	add("beta-y", "right", 20)
	add("gamma-z", "right", 20)
	add("gamma-z", "far", 6)
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	checkFolderSummary(t, keys, s)
	rows := folderRows(s)
	if len(rows) != 1 {
		t.Fatalf("want one repeated-folder row, got %v", templates(s.Top))
	}
	f := rows[0].Rule.Folder
	if !slices.Equal(f.Names, []string{"alpha-x", "beta-y"}) || len(f.Tails) != 20 || rows[0].Measure.Count != 40 {
		t.Fatalf("want alpha-x and beta-y with the 20 reports they share, 40 files; got %v with %d shapes, %d files", f.Names, len(f.Tails), rows[0].Measure.Count)
	}
}

// A row of file names that holds a quarter of a repeated folder's bytes
// keeps its files, inside the folders and out, and the repeated-folder row
// holds the rest.
func TestRepeatedFolderKeepsAUsefulRowOfFileNames(t *testing.T) {
	var keys []Example
	for _, s := range []string{"amber", "basil", "cedar", "delta", "ember", "fjord"} {
		keys = append(keys, Example{Key: s + "/aligned.bam", Size: 9000})
		for j, r := range qcReport(30) {
			keys = append(keys, Example{Key: s + "/qc/" + r, Size: int64(700 + j)})
		}
	}
	s, lines := writeReport(t, keys, TableOptions{})
	checkFolderSummary(t, keys, s)
	var bam, folder *Row
	for i := range s.Top {
		switch {
		case s.Top[i].Rule.Folder != nil:
			folder = &s.Top[i]
		case strings.HasSuffix(s.Top[i].Template, "aligned.bam"):
			bam = &s.Top[i]
		}
	}
	if bam == nil || folder == nil || bam.Measure.Count != 6 || folder.Measure.Count != 6*30 {
		t.Fatalf("want the bam row and the folder row:\n%s", strings.Join(lines, "\n"))
	}
}

// A repeated-folder row repeats what lies past its largest member folder,
// not past its first file.
func TestRepeatsOfAFolderRow(t *testing.T) {
	if got := repeats(Row{Measure: Measure{Count: 20}}); got != 19 {
		t.Fatal(got)
	}
	if got := repeats(Row{Measure: Measure{Count: 20}, instance: 11}); got != 9 {
		t.Fatal(got)
	}
}

// word is a name of letters alone, different for each n, so that no two
// spell one shape.
func word(n int) string {
	b := []byte{'a', 'a', 'a', 'a'}
	for i := len(b) - 1; i >= 0; i-- {
		b[i] = byte('a' + n%26)
		n /= 26
	}
	return string(b)
}

// checkFolderCores asserts what a repeated-folder row publishes: every
// member folder has files whose relative shape is one that all members
// have and that the row supports, at least half of its files that the
// row may take: those whose shape the row supports.
func checkFolderCores(t *testing.T, keys []Example, s Summary) {
	t.Helper()
	for r, row := range s.Top {
		f := row.Rule.Folder
		if f == nil {
			continue
		}
		supported := map[string]bool{}
		for _, tail := range f.Tails {
			supported[tail] = true
		}
		shapes := map[string]map[string]int{}
		files := map[string]int{}
		for _, x := range keys {
			if _, ok := eligible(x.Key, x.Size); !ok || !strings.HasPrefix(x.Key, f.Parent) {
				continue
			}
			member, inside, ok := strings.Cut(x.Key[len(f.Parent):], "/")
			if !ok || !slices.Contains(f.Names, member) {
				continue
			}
			held := false
			for o, other := range s.Top {
				if o != r {
					if other.Rule.match(splitPath(x.Key), strings.Split(x.Key, "/")) {
						held = true
					}
				}
			}
			if held {
				continue
			}
			if shape, ok := tailShape(inside, member); ok && supported[shape] {
				files[member]++
				if shapes[member] == nil {
					shapes[member] = map[string]int{}
				}
				shapes[member][shape]++
			}
		}
		for _, member := range f.Names {
			core := 0
			for shape, n := range shapes[member] {
				all := true
				for _, other := range f.Names {
					all = all && shapes[other][shape] > 0
				}
				if all {
					core += n
				}
			}
			if 2*core < files[member] || core < 2 {
				t.Fatalf("%s: member %s has %d of its %d files in shapes every member shares", row.Template, member, core, files[member])
			}
		}
	}
}

// A row of file names spans the repeated folders and folders beside
// them; the sample misses one of its files inside a member, whose shape
// the repeated folder learned from the other members. No two published
// rows may accept that file: each row counts exactly the files its
// predicate accepts.
func TestFolderRowAndARowOfFileNamesNeverShareAFile(t *testing.T) {
	stems := []string{"summary", "coverage", "quality", "inserts", "duplicates", "gc", "mapping", "counts", "reads", "lengths"}
	var keys []Example
	for _, member := range []string{"sample=patient01", "control-x", "case-y"} {
		for _, stem := range stems {
			keys = append(keys, Example{Key: member + "/qc/" + stem + ".txt", Size: 2})
		}
	}
	keys = append(keys,
		Example{Key: "control-x/qc/histogram-00001.json", Size: 2},
		Example{Key: "case-y/qc/histogram-00001.json", Size: 2},
		Example{Key: "sample=other1/qc/histogram-00002.json", Size: 2},
		Example{Key: "sample=other2/qc/histogram-00003.json", Size: 2},
		Example{Key: "sample=patient01/qc/histogram-00001.json", Size: 1},
	)
	for i := range 100000 {
		keys = append(keys, Example{Key: fmt.Sprintf("audit-%06d.log", i), Size: 1})
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	checkFolderSummary(t, keys, s)
	// The repeated folder overlaps the row of file names, so the answer is
	// the one without it.
	if len(folderRows(s)) != 0 {
		t.Fatalf("want the rows of file names alone, got %v", templates(s.Top))
	}
}

// Four sample folders share their assets; two of them share alignment
// reports and two others variant reports. Once the asset rows keep their
// files, sample01 and sample03 share nothing, so no row may join them.
func TestFolderRowCoreHoldsForThePublishedRule(t *testing.T) {
	var keys []Example
	add := func(member, folder string, from, n int) {
		for i := range n {
			keys = append(keys, Example{Key: member + "/" + folder + "/" + word(from+i) + ".txt", Size: 10})
		}
	}
	for _, m := range []string{"sample01", "sample02", "sample03", "sample04"} {
		add(m, "assets", 0, 30)
	}
	add("sample01", "alignment", 100, 9)
	add("sample02", "alignment", 100, 9)
	add("sample02", "variants", 200, 9)
	add("sample03", "variants", 200, 9)
	add("sample04", "other", 300, 40)
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	checkFolderSummary(t, keys, s)
	checkFolderCores(t, keys, s)
}

// An empty component inside the member folders is a component of its
// own, never a copy of the member's name, and fifteen of them in a row
// leave the template within its fields.
func TestEmptyComponentIsNotTheMemberName(t *testing.T) {
	for name, inner := range map[string]string{"one": "qc//", "fifteen": "qc" + strings.Repeat("/", 16)} {
		t.Run(name, func(t *testing.T) {
			var keys []Example
			for _, member := range []string{"replicate_beta", "run-alpha"} {
				for _, f := range []string{"alpha.txt", "bravo.json", "charlie.csv", "delta.tsv", "echo.html", "foxtrot.png"} {
					keys = append(keys, Example{Key: member + "/" + inner + f, Size: 10})
				}
			}
			s, err := Compute(context.Background(), fromRows(keys))
			if err != nil {
				t.Fatal(err)
			}
			checkFolderSummary(t, keys, s)
		})
	}
}

// The files of a repeated-folder row are at many depths. Where the
// row is left out, its examples go to the outside, and they are the same
// whichever order the listing offers the files in: a shallower file
// offered last still displaces a deeper one.
func TestFolderRowExamplesDoNotDependOnOrder(t *testing.T) {
	var keys []string
	for _, member := range []string{"replicate_beta", "run-alpha"} {
		for i := range 8 {
			keys = append(keys, member+"/aardvark/deep/"+word(i)+".dat")
		}
		keys = append(keys, member+"/z-report.txt")
	}
	f := &FolderRule{Names: []string{"replicate_beta", "run-alpha"}}
	for _, k := range keys {
		member, inside, _ := strings.Cut(k, "/")
		shape, _ := tailShape(inside, member)
		if !slices.Contains(f.Tails, shape) {
			f.Tails = append(f.Tails, shape)
		}
	}
	bag := func(keys []string) []string {
		var g tally
		for _, k := range keys {
			member, tail, ok := f.match(k)
			if !ok {
				t.Fatalf("rule does not accept %q", k)
			}
			g.addFolder(f, k, member, tail, Example{Key: k, Size: 2}, Measure{Count: 1, Size: 2}, 1)
		}
		return keyList(g.bag.list())
	}
	reports := slices.Clone(keys)
	slices.SortStableFunc(reports, func(a, b string) int {
		return compareBool(strings.HasSuffix(b, "z-report.txt"), strings.HasSuffix(a, "z-report.txt"))
	})
	if sorted, first := bag(keys), bag(reports); !slices.Equal(sorted, first) {
		t.Fatalf("examples depend on the order:\nsorted %v\nfirst  %v", sorted, first)
	}
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

func keyList(xs []Example) []string {
	var out []string
	for _, x := range xs {
		out = append(out, x.Key)
	}
	return out
}

// skewedSnapshots is one reference folder of 60,000 relative shapes and
// 500 snapshot folders of the same ten files, all of them in the
// reference too.
func skewedSnapshots() []Example {
	var keys []Example
	meta := []string{"manifest.json", "index.html", "README.md", "LICENSE", "config.yaml", "checksums.txt", "schema.json", "notes.txt", "VERSION", "CHANGES.md"}
	for _, m := range meta {
		keys = append(keys, Example{Key: "reference/" + m, Size: 10})
	}
	for i := range 60000 {
		keys = append(keys, Example{Key: "reference/" + word(i) + ".dat", Size: 10})
	}
	for i := range 500 {
		for _, m := range meta {
			keys = append(keys, Example{Key: "snapshot-" + word(1000+i) + "/" + m, Size: 10})
		}
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	return keys
}

// The search for repeated folders is bounded by its work, member
// checks included, so that a skewed listing that fits the sample does not
// make the summary slow. Unbounded, the search here compares the
// reference's 60,000 shapes with each snapshot, about 30 million visits,
// a second on a laptop; bounded, a few hundredths.
func TestFolderSearchIsBounded(t *testing.T) {
	if raceEnabled {
		t.Skip("timing under the race detector")
	}
	keys := skewedSnapshots()
	items := make(sampleHeap, len(keys))
	for i, x := range keys {
		items[i] = sampleItem{x: x}
	}
	reasons := map[string]bool{}
	leaves, distinct, _, _ := discoverRules(context.Background(), items, reasons)
	start := time.Now()
	withFolders(&folderWork{ctx: context.Background()}, items, leaves, distinct, reasons, nil)
	if took := time.Since(start); took > 400*time.Millisecond {
		t.Fatalf("the search for repeated folders took %v", took)
	}
}

// The search for repeated folders ends when its context does.
func TestFolderSearchStopsWithItsContext(t *testing.T) {
	if raceEnabled {
		t.Skip("timing under the race detector")
	}
	keys := skewedSnapshots()
	items := make(sampleHeap, len(keys))
	for i, x := range keys {
		items[i] = sampleItem{x: x}
	}
	reasons := map[string]bool{}
	leaves, distinct, _, _ := discoverRules(context.Background(), items, reasons)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	models, _ := withFolders(&folderWork{ctx: ctx}, items, leaves, distinct, reasons, nil)
	if took := time.Since(start); took > 200*time.Millisecond {
		t.Fatalf("a stopped search took %v", took)
	}
	if len(models) != len(leaves) {
		t.Fatal("a stopped search still added repeated folders")
	}
	if _, err := Compute(ctx, fromRows(keys)); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped compute: %v", err)
	}
}

// methylseqLike is shaped like work/methylseq/: fourteen large series, a
// task folder layout of four .command files in 58 task folders, which is
// one group of four rows, and a MultiQC plot folder that repeats 28 plots
// as pdf, png and svg; with loose notes, the rows of file names just pass
// the bar.
func methylseqLike() []Example {
	var keys []Example
	for k := range 14 {
		for i := range 140 {
			keys = append(keys, Example{Key: fmt.Sprintf("%s/%s_%04d.%s", word(10+k), word(10+k), i+1, word(40+k)), Size: 1000})
		}
	}
	for i := range 58 {
		task := fmt.Sprintf("%02x/%030x", i*4, i*977+12345)
		for _, ext := range []string{"run", "log", "err", "sh"} {
			keys = append(keys, Example{Key: task + "/.command." + ext, Size: 100})
		}
	}
	for _, format := range []string{"pdf", "png", "svg"} {
		for p := range 28 {
			keys = append(keys, Example{Key: "qc/multiqc_plots/" + format + "/" + word(500+p) + "_plot." + format, Size: 100})
		}
	}
	for i := range 1900 {
		keys = append(keys, Example{Key: "notes/" + word(2000+i) + "/" + word(9000+i) + "." + word(5000+i), Size: 10})
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	return keys
}

// A repeated-folder row that takes a group's place must not turn an
// answer that the rows of file names give into an abstention.
func TestFolderRowDoesNotTurnAnAnswerIntoAbstention(t *testing.T) {
	keys := methylseqLike()
	s, lines := writeReport(t, keys, TableOptions{})
	checkFolderSummary(t, keys, s)
	if s.Abstain {
		t.Fatalf("a repeated-folder row turned the answer into an abstention:\n%s", strings.Join(lines, "\n"))
	}
}

// Three sample folders each export four reports as .json, .tsv, .csv
// and .txt; the rows of file names describe all of them in four suffix
// groups, which an answer shows, so no repeated-folder row replaces them.
func TestSuffixGroupsThatFitKeepTheirRows(t *testing.T) {
	var keys []Example
	for _, sample := range []string{"sample01", "sample02", "sample03"} {
		for _, report := range []string{"coverage", "mapping", "quality", "inserts"} {
			for _, ext := range []string{".json", ".tsv", ".csv", ".txt"} {
				keys = append(keys, Example{Key: sample + "/" + report + ext, Size: 10})
			}
		}
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	checkFolderSummary(t, keys, s)
	checkLeafAnswer(t, keys, s)
}

func templates(rows []Row) []string {
	var out []string
	for _, row := range rows {
		out = append(out, row.Display())
	}
	return out
}

// Member folders that share a key= prefix keep it in the template, and
// their field is named by the key.
func TestKeyValueMembersKeepTheirKey(t *testing.T) {
	var keys []Example
	for _, day := range []string{"day=2026-11-24", "day=2026-11-25"} {
		for i := range 16 {
			keys = append(keys, Example{Key: day + "/" + word(i) + "_report." + word(100+i), Size: 10})
		}
	}
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	checkFolderSummary(t, keys, s)
	rows := folderRows(s)
	if len(rows) != 1 || rows[0].Template != "day={1}/{2}" {
		t.Fatalf("want one row day={1}/{2}, got %v", templates(s.Top))
	}
	if name := rows[0].Fields[0].Name; name == nil || *name != "day" {
		t.Fatalf("field 1 name %v", name)
	}
}

// Two repeated folders with one template are no silent loss: the
// summary says that layouts could not be told apart (ambiguous_title).
func TestFolderTitleCollisionIsAmbiguous(t *testing.T) {
	keys := collidingFolders()
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	checkFolderSummary(t, keys, s)
	if !slices.Contains(s.Inference.Reasons, "ambiguous_title") {
		t.Fatalf("two repeated folders of one template, reasons %v, rows %v", s.Inference.Reasons, templates(s.Top))
	}
}

// Two repeated folders of one template that both rank below the rows an
// answer shows leave no row of the answer ambiguous: it has no repeated
// folder and says nothing of their template.
func TestFolderTitleCollisionLeftOutIsNotAmbiguous(t *testing.T) {
	var keys []Example
	for k := range TemplateMaxRows {
		for i := range 200 {
			keys = append(keys, Example{Key: fmt.Sprintf("%s%d.csv", strings.Repeat("v-", k+1), i), Size: 1000})
		}
	}
	keys = append(keys, collidingFolders()...)
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Inference.Reasons, "ambiguous_title") {
		t.Fatalf("reasons %v, rows %v", s.Inference.Reasons, templates(s.Top))
	}
	checkLeafAnswer(t, keys, s)
}

// collidingFolders holds two repeated folders of one template.
func collidingFolders() []Example {
	var keys []Example
	for _, member := range []string{"lane-a", "lane-b"} {
		for i := range 60 {
			keys = append(keys, Example{Key: member + "/" + word(i) + "." + word(300+i), Size: 10})
		}
	}
	for _, member := range []string{"pool-c", "pool-d", "pool-e"} {
		for i := range 59 {
			keys = append(keys, Example{Key: member + "/" + word(1000+i) + "." + word(1300+i), Size: 10})
		}
	}
	return keys
}

// publicListing has a repeated folder whose relative paths each spell the
// member's name, 258 of them, under an empty component (qc//), beside
// key=value folders that repeat 16 reports.
func publicListing() []Example {
	var keys []Example
	for _, member := range []string{"run-alpha", "run-beta"} {
		for i := range 129 {
			keys = append(keys, Example{Key: "runs/" + member + "/qc//" + member + "." + word(i) + ".log", Size: 10})
		}
	}
	for _, day := range []string{"day=2026-11-24", "day=2026-11-25"} {
		for i := range 16 {
			keys = append(keys, Example{Key: "days/" + day + "/" + word(i) + "_report." + word(100+i), Size: 10})
		}
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	return keys
}

// A relative path field counts its literal tails up to the cap of 256,
// keeps an empty component as its own, and prints as {>256 paths}; a
// key=value member keeps its key.
func TestRelativePathFieldThroughTheTable(t *testing.T) {
	keys := publicListing()
	s, lines := writeReport(t, keys, TableOptions{})
	checkFolderSummary(t, keys, s)
	got := map[string]Row{}
	for _, row := range folderRows(s) {
		got[row.Template] = row
	}
	runs, days := got["runs/{1}/qc/{2}"], got["days/day={1}/{2}"]
	if runs.Rule == nil || days.Rule == nil {
		t.Fatalf("rows %v", templates(s.Top))
	}
	if f := runs.Fields[1]; f.Type != "RELATIVE_PATH" || f.Statistics.MoreThan != distinctCap || runs.Measure.Count != 258 {
		t.Fatalf("runs field %+v", f)
	}
	if f := days.Fields[0]; f.Name == nil || *f.Name != "day" || days.Fields[1].Type != "RELATIVE_PATH" || days.Fields[1].Statistics.Distinct != 16 {
		t.Fatalf("days fields %+v", days.Fields)
	}
	for _, want := range []string{"runs/{run-alpha,run-beta}/qc/{>256 paths}", "days/day={2026-11-24,2026-11-25}/{16 paths}"} {
		if !slices.ContainsFunc(lines, func(line string) bool { return strings.HasSuffix(line, "  "+want) }) {
			t.Fatalf("no line %q:\n%s", want, strings.Join(lines, "\n"))
		}
	}
}

// The check of the core once useful groups keep their files is
// charged to the search before it runs: with the budget left short of
// it, the cluster is not admitted and the search stops.
func TestFolderAdmissionIsBounded(t *testing.T) {
	var keys []Example
	for _, member := range []string{"replicate_beta", "run-alpha"} {
		for i := range 300 {
			keys = append(keys, Example{Key: "zz/" + member + "/report-" + word(300+i) + ".txt", Size: 1})
		}
	}
	items := make(sampleHeap, len(keys))
	for i, x := range keys {
		items[i] = sampleItem{x: x}
	}
	leaves, _, _, _ := discoverRules(context.Background(), items, map[string]bool{})
	search := func() (*folderSearch, []*sibling) {
		s := &folderSearch{folderWork: &folderWork{ctx: context.Background()}, items: items, leaves: leaves, owner: make([]int32, len(items))}
		for i := range s.owner {
			s.owner[i] = -1
		}
		for mi, m := range leaves {
			for _, it := range m.items {
				s.owner[it] = int32(mi)
			}
		}
		var members []*sibling
		for k, name := range []string{"replicate_beta", "run-alpha"} {
			m := &sibling{name: name, lo: 300 * k, hi: 300 * (k + 1)}
			m.read(items, len("zz/"))
			members = append(members, m)
		}
		return s, members
	}

	s, members := search()
	if s.admit(members, "zz/") == nil {
		t.Fatal("the run folders make no repeated-folder row; the fixture shows nothing")
	}

	// Leave the budget what admission charged before the check, and less
	// than the check.
	s, members = search()
	s.done = folderWorkLimit - 4*600 - 1
	if m := s.admit(members, "zz/"); m != nil || s.done != folderWorkLimit {
		t.Fatal("admission checked the core past the budget left to it")
	}
}

// The wire oracle reads a relative path with a newline in it.
func TestRelativePathWithANewline(t *testing.T) {
	var keys []Example
	for _, member := range []string{"replicate_beta", "run-alpha"} {
		for i := range 15 {
			keys = append(keys, Example{Key: member + "/report-" + word(i) + ".txt", Size: 10})
		}
		keys = append(keys, Example{Key: member + "/line\nbreak.txt", Size: 10})
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	if rows := folderRows(s); len(rows) != 1 || rows[0].Measure.Count != 32 {
		t.Fatalf("want one row of the 32 files, got %v", templates(s.Top))
	}
	checkFolderSummary(t, keys, s)
}

// overlapListing is the listing of the overlap test: a repeated folder
// whose shape the sample learned overlaps a row of file names on a file
// the sample missed.
func overlapListing() []Example {
	stems := []string{"summary", "coverage", "quality", "inserts", "duplicates", "gc", "mapping", "counts", "reads", "lengths"}
	var keys []Example
	for _, member := range []string{"sample=patient01", "control-x", "case-y"} {
		for _, stem := range stems {
			keys = append(keys, Example{Key: member + "/qc/" + stem + ".txt", Size: 2})
		}
	}
	keys = append(keys,
		Example{Key: "control-x/qc/histogram-00001.json", Size: 2},
		Example{Key: "case-y/qc/histogram-00001.json", Size: 2},
		Example{Key: "sample=other1/qc/histogram-00002.json", Size: 2},
		Example{Key: "sample=other2/qc/histogram-00003.json", Size: 2},
		Example{Key: "sample=patient01/qc/histogram-00001.json", Size: 1},
	)
	for i := range 100000 {
		keys = append(keys, Example{Key: fmt.Sprintf("audit-%06d.log", i), Size: 1})
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	return keys
}

// summaryAndReads computes the summary of keys and returns it with the
// number of times the listing was read.
func summaryAndReads(t *testing.T, keys []Example) (Summary, int) {
	t.Helper()
	reads := 0
	s, err := Compute(context.Background(), func(add func(string, int64) error) error {
		reads++
		return fromRows(keys)(add)
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, reads
}

// checkAnswerWithoutFolders checks that the summary of keys has, after two
// reads, no repeated-folder row, and that the listing less the file named
// has one: the one file is what the answer turns on.
func checkAnswerWithoutFolders(t *testing.T, keys []Example, overlapping string) Summary {
	t.Helper()
	s, reads := summaryAndReads(t, keys)
	if reads != 2 {
		t.Fatalf("the listing was read %d times, want 2", reads)
	}
	checkFolderSummary(t, keys, s)
	checkLeafAnswer(t, keys, s)
	rest := slices.DeleteFunc(slices.Clone(keys), func(x Example) bool { return x.Key == overlapping })
	if len(rest) != len(keys)-1 {
		t.Fatalf("the listing has no %q", overlapping)
	}
	if beside, reads := summaryAndReads(t, rest); len(folderRows(beside)) == 0 || reads != 2 {
		t.Fatalf("the listing less %q: %d reads, rows %v; the fixture no longer has the overlap", overlapping, reads, templates(beside.Top))
	}
	return s
}

// An overlap that the sample did not hold is found by the count. The
// answer is then the one without repeated folders, which the same count
// gives: the listing is read twice, as where there is no overlap, so no
// read that two passes finish runs out of time for a third, and nothing
// in the answer depends on how long a pass takes.
func TestOverlapOutsideTheSampleIsSettledInTwoReads(t *testing.T) {
	checkAnswerWithoutFolders(t, overlapListing(), "sample=patient01/qc/histogram-00001.json")
}

// A repeated-folder row that the answer leaves takes no place in the
// ranking. Twelve rows rank ahead of the 20 plain files by their files,
// so with the row among them, though unpublished, plain would fall to
// the tail that is ranked by files and bytes together, and a row of two
// large files would take its place.
func TestFolderRowLeftOutTakesNoRank(t *testing.T) {
	keys := overlapListing()
	for i, x := range keys {
		if x.Key == "case-y/qc/histogram-00001.json" || x.Key == "sample=other1/qc/histogram-00002.json" {
			keys[i].Size = 3
		}
	}
	for _, stem := range []string{"trim", "filter", "align", "sort", "index", "merge", "report", "count", "dedupe", "classify"} {
		for i := range 64 {
			keys = append(keys, Example{Key: fmt.Sprintf("process-%s-%05d.dat", stem, i+1), Size: 1})
		}
	}
	for i := range 20 {
		keys = append(keys, Example{Key: fmt.Sprintf("plain-%05d.csv", i+1), Size: 1})
	}
	for i, stem := range []string{"reads", "genome", "coding", "segments"} {
		for n := range 2 {
			keys = append(keys, Example{Key: fmt.Sprintf("%s-%05d.bam", stem, n+1), Size: int64(2000 + 1000*i)})
		}
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s := checkAnswerWithoutFolders(t, keys, "sample=patient01/qc/histogram-00001.json")
	if !slices.ContainsFunc(s.Top, func(row Row) bool { return row.Template == "plain-{1}.csv" && row.Measure.Count == 20 }) {
		t.Fatalf("the 20 plain files have no row: %v", templates(s.Top))
	}
}

// The rows of file names that a repeated-folder row replaced come back
// with their files where the answer leaves it: an answer that the rows
// of file names alone show is not turned into an abstention.
func TestFolderRowLeftOutGivesItsFilesBack(t *testing.T) {
	keys := overlapListing()
	for i, x := range keys {
		if strings.HasPrefix(x.Key, "sample=patient01/qc/") && strings.HasSuffix(x.Key, ".txt") {
			keys[i].Size = 5000
		}
	}
	keys = append(keys, Example{Key: "archive.tar", Size: 330000}, Example{Key: "README.md", Size: 10})
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s := checkAnswerWithoutFolders(t, keys, "sample=patient01/qc/histogram-00001.json")
	if s.Abstain || len(s.DescriptorFiles) != 1 {
		t.Fatalf("abstain %v, covered %d of %d bytes, descriptors %v", s.Abstain, s.Matched.Size, s.Total.Size, s.DescriptorFiles)
	}
}

// An overlap among the sample's own files is settled before the count:
// the sample is learned again without that repeated folder, in memory,
// and the other repeated folder keeps its row. One row of file names
// holds index/genome.fa.0123 under every folder of run-alpha, the shared
// references/ and the 20 that run-alpha alone has, so the repeated
// folders of runs/ would share references/index/genome.fa.0123 with it.
func TestOverlapInTheSampleIsSettledBeforeTheCount(t *testing.T) {
	var keys []Example
	for _, member := range []string{"replicate_beta", "run-alpha"} {
		for i := range 40 {
			keys = append(keys, Example{Key: "runs/" + member + "/report-" + word(i) + ".txt", Size: 10})
		}
		keys = append(keys, Example{Key: "runs/" + member + "/references/index/genome.fa.0123", Size: 10})
	}
	for i := range 20 {
		keys = append(keys,
			Example{Key: "runs/run-alpha/" + word(400+i) + "/index/genome.fa.0123", Size: 10},
			Example{Key: "misc/" + word(300+i) + "/notes.md", Size: 10})
	}
	for _, member := range []string{"x-one", "y_two"} {
		for i := range 16 {
			keys = append(keys, Example{Key: "other/" + member + "/" + word(100+i) + ".csv", Size: 10})
		}
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s, reads := summaryAndReads(t, keys)
	if reads != 2 {
		t.Fatalf("the listing was read %d times, want 2", reads)
	}
	checkFolderSummary(t, keys, s)
	want := []string{"other/{1}/{2}", "runs/run-alpha/{1}/index/genome.fa.0123", "misc/{1}/notes.md"}
	var got []string
	for _, row := range s.Top {
		got = append(got, row.Template)
	}
	if !slices.Equal(got, want) || s.Top[1].Measure.Count != 21 {
		t.Fatalf("want %v with the 21 genome files in one row, got %v", want, templates(s.Top))
	}
}

// A row of file names that a repeated-folder row replaced does not hide
// an overlap. The rows 1/reads-{n}.fastq and 2/reads-{n}.fastq are
// replaced, and they accept the reads under 1/ and 2/ before the row
// {1}/reads-{2}.fastq does, which stays for the reads under deadbeef01/
// and deadbeef02/ and accepts all ten. So the repeated-folder row would
// share the eight reads with a row beside it, whichever row of file names
// accepts a file first, and the answer is the one without it. (Those
// three rows of file names accept the eight reads between them with or
// without repeated folders; that is theirs to settle, and not checked
// here.)
func TestReplacedRowDoesNotHideAnOverlap(t *testing.T) {
	var keys []Example
	for _, member := range []string{"1", "2"} {
		for i := range 40 {
			keys = append(keys, Example{Key: member + "/quality-" + word(i) + ".txt", Size: 1})
		}
		for n := range 4 {
			keys = append(keys, Example{Key: fmt.Sprintf("%s/reads-%05d.fastq", member, n+1), Size: 1})
		}
	}
	keys = append(keys,
		Example{Key: "deadbeef01/reads-00001.fastq", Size: 1},
		Example{Key: "deadbeef02/reads-00002.fastq", Size: 1})
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s, reads := summaryAndReads(t, keys)
	if reads != 2 {
		t.Fatalf("the listing was read %d times, want 2", reads)
	}
	checkLeafAnswer(t, keys, s)
}

// The check of the names in repeated folders, which a row of file names
// beside them must not accept, is made whatever work the search left.
// Here the search admits runs/, whose row holds 24,000 files, and spends
// the rest of the work on the 512 snapshots; the answer keeps runs/, and
// a count gives its rows what the check of the sample gave them.
func TestSampleCheckIsMadePastTheBudget(t *testing.T) {
	var keys []Example
	for _, member := range []string{"replicate_beta", "run-alpha"} {
		for i := range 12000 {
			keys = append(keys, Example{Key: "runs/" + member + "/quality-" + word(i) + ".txt", Size: 1})
		}
	}
	for n := range 512 {
		for i := range 40 {
			keys = append(keys, Example{Key: fmt.Sprintf("snapshots/snapshot-%04d/quality-%s.txt", n, word(i)), Size: 1})
		}
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	items := make(sampleHeap, len(keys))
	for i, x := range keys {
		items[i] = sampleItem{x: x}
	}
	reasons := map[string]bool{}
	leaves, distinct, _, _ := discoverRules(context.Background(), items, reasons)
	work := &folderWork{ctx: context.Background()}
	models, _ := withFolders(work, items, leaves, distinct, reasons, nil)
	held := 0
	for _, m := range models {
		if m.folder != nil {
			held += len(m.items)
		}
	}
	if held != 24000 || work.done+held <= folderWorkLimit {
		t.Fatalf("the rows hold %d files and the search left %d units; the fixture no longer runs short", held, folderWorkLimit-work.done)
	}

	s, reads := summaryAndReads(t, keys)
	if reads != 2 || len(folderRows(s)) == 0 {
		t.Fatalf("%d reads, rows %v", reads, templates(s.Top))
	}
	checkFolderSummary(t, keys, s)
	checkDiscoveryIsCount(t, keys)
}

// Where a repeated-folder row leaves the answer short of the bytes
// bar and the rows of file names alone clear it, the answer is theirs.
func TestFolderRowDoesNotFailTheBytesBar(t *testing.T) {
	var keys []Example
	for k := range 14 {
		for i := range 80 {
			keys = append(keys, Example{Key: fmt.Sprintf("%s-%05d.%s", word(10+k), i+1, word(60+k)), Size: 1})
		}
	}
	for _, member := range []string{"replicate_beta", "run-alpha"} {
		for i := range 30 {
			keys = append(keys, Example{Key: member + "/report-" + word(200+i) + ".txt", Size: 1})
		}
	}
	keys = append(keys,
		Example{Key: "aligned-00001.bam", Size: 45},
		Example{Key: "aligned-00002.bam", Size: 45},
		Example{Key: "archive.tar", Size: 3500},
	)
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	checkShownAsWithoutFolders(t, keys)
}

// checkShownAsWithoutFolders checks, for a listing that the rows of file
// names alone show and that repeated-folder rows in their places would
// not, that the answer, after two reads, shows and has no repeated-folder
// row.
func checkShownAsWithoutFolders(t *testing.T, keys []Example) {
	t.Helper()
	s, reads := summaryAndReads(t, keys)
	if reads != 2 {
		t.Fatalf("the listing was read %d times, want 2", reads)
	}
	checkFolderSummary(t, keys, s)
	if s.Abstain {
		t.Fatalf("repeated folders turn an answer into an abstention: covered %d of %d bytes in %v", s.Matched.Size, s.Total.Size, templates(s.Top))
	}
	checkLeafAnswer(t, keys, s)
}

// Two repeated-folder rows each take the place of a group of two large
// files. Giving either place back leaves the answer short of the bytes
// bar, 1,190 of the 1,200 KiB, and giving both back clears it, as the
// rows of file names alone do: the answer is theirs, whatever number of
// places it takes.
func TestTwoFolderRowsDoNotFailTheBytesBar(t *testing.T) {
	const kib = 1024
	var keys []Example
	for k := range 13 {
		for i := range 80 {
			keys = append(keys, Example{Key: fmt.Sprintf("%s-%05d.tsv", word(10+k), i+1), Size: kib})
		}
	}
	for _, member := range []string{"replicate_beta", "run-alpha"} {
		for i := range 30 {
			keys = append(keys,
				Example{Key: "alignmentQC/" + member + "/" + word(200+i) + ".txt", Size: kib},
				Example{Key: "variantQC/" + member + "/" + word(300+i) + ".svg", Size: kib})
		}
	}
	for _, stem := range []string{"aligned", "sorted"} {
		for n := range 2 {
			keys = append(keys, Example{Key: fmt.Sprintf("%s-%05d.bam", stem, n+1), Size: 45 * kib})
		}
	}
	keys = append(keys, Example{Key: "archive.tar", Size: 3460 * kib})
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	checkShownAsWithoutFolders(t, keys)

	// Without the archive the rows of repeated folders clear the bar, so
	// the fixture turns on the bar alone.
	rest := slices.DeleteFunc(slices.Clone(keys), func(x Example) bool { return x.Key == "archive.tar" })
	if s, _ := summaryAndReads(t, rest); len(folderRows(s)) != 2 || s.Abstain {
		t.Fatalf("without the archive: abstained %v, rows %v", s.Abstain, templates(s.Top))
	}
}

// Where the answer with a repeated folder and the baseline both abstain,
// the repeated-folder row stands.
// The rows of the hex folders' reports hold the one-digit folders'
// reports too, as a count gives them, so each repeats over four folders:
// thirteen reports keep the repeated folder repeating more than they do.
func TestAbstainingBaselineKeepsTheFolderAnswer(t *testing.T) {
	const kib = 1024
	var keys []Example
	for _, run := range []string{"1", "2", "9b7e021f", "c88f4b2a"} {
		for n := range 4 {
			keys = append(keys, Example{Key: fmt.Sprintf("%s/reads-%05d.fastq", run, n+1), Size: kib})
		}
		for _, report := range []string{"alignment", "coverage", "depth", "duplication", "flags", "fragments", "gc", "histogram", "inserts", "mapping", "quality", "variants", "yield"} {
			keys = append(keys, Example{Key: run + "/" + report + ".txt", Size: kib})
		}
	}
	keys = append(keys, Example{Key: "cohort.bam", Size: 1024 * kib})
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s, reads := summaryAndReads(t, keys)
	if reads != 2 {
		t.Fatalf("the listing was read %d times, want 2", reads)
	}
	checkFolderSummary(t, keys, s)
	rows := folderRows(s)
	if len(s.Top) != 1 || len(rows) != 1 || rows[0].Measure.Count != 68 || rows[0].Measure.Size != 68*kib {
		t.Fatalf("want the one repeated-folder row of 68 files, got %v", templates(s.Top))
	}
	if !s.Abstain || s.Loose.Measure.Count != 1 || s.Loose.Measure.Size != 1024*kib {
		t.Fatalf("abstained %v, outside %+v; want cohort.bam alone outside an answer that abstains", s.Abstain, s.Loose.Measure)
	}
}

// The recount keeps a folder's matched files from the first file a row
// matches there: a folder directly under the path in which no row matches
// keeps nothing, in either of the two answers.
func TestRecountKeepsNothingForAFolderNoRowMatchesIn(t *testing.T) {
	l := lane(0)
	l.matched = map[string]*routeMeasures{}
	for i := range 100 {
		key := fmt.Sprintf("dataset-%s/%s.parquet", word(i), word(i))
		l.count(key, "", true, Example{Key: key, Size: 1}, Measure{Count: 1, Size: 1}, nil, "dataset-"+word(i), true)
	}
	if len(l.matched) != 0 || l.loose.m.Count != 100 {
		t.Fatalf("%d folders kept for %d files outside the rows, want none for 100", len(l.matched), l.loose.m.Count)
	}
}

// reportsWithAnEmptyMember is six objects under reports// and the same
// six under reports/live/: a member folder whose name is empty.
func reportsWithAnEmptyMember() []Example {
	var keys []Example
	for _, member := range []string{"", "live"} {
		for _, name := range []string{".env", "manifest.json", "counts.tsv", "quality.txt", "index.html", "plot.svg"} {
			keys = append(keys, Example{Key: "reports/" + member + "/" + name, Size: 1})
		}
	}
	return keys
}

// A member folder with an empty name gives its field a value of width 0.
// The values "" and "live" have no one width, whichever is read first,
// and the whole answer is the same in both orders.
func TestEmptyMemberNameHasNoFixedWidthInEitherOrder(t *testing.T) {
	keys := reportsWithAnEmptyMember()
	var answers []string
	for _, order := range []string{"empty member first", "empty member last"} {
		s, err := Compute(context.Background(), fromRows(keys))
		if err != nil {
			t.Fatal(err)
		}
		checkFolderSummary(t, keys, s)
		rows := folderRows(s)
		if len(rows) != 1 || rows[0].Template != "reports/{1}/{2}" || rows[0].Measure.Count != 12 {
			t.Fatalf("%s: want reports/{1}/{2} of the 12 files, got %v", order, templates(s.Top))
		}
		member := rows[0].Fields[0].Statistics
		if member.Width != 0 || member.Distinct != 2 {
			t.Errorf("%s: member field has fixed width %d over %d values, want none over 2", order, member.Width, member.Distinct)
		}
		if path := rows[0].Fields[1].Statistics; path.Width != 0 || path.Distinct != 6 {
			t.Errorf("%s: relative path field has fixed width %d over %d values, want none over 6", order, path.Width, path.Distinct)
		}
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		answers = append(answers, string(data))
		slices.Reverse(keys)
	}
	if answers[0] != answers[1] {
		t.Fatalf("the answer depends on the order read:\n%s\n%s", answers[0], answers[1])
	}
}

// A file of unknown size in a repeated-folder row is one of its files and
// none of its bytes. The figures are written out here: the audits add a
// size as it is given.
func TestFolderRowCountsAFileOfUnknownSize(t *testing.T) {
	keys := reportsWithAnEmptyMember()
	for i, x := range keys {
		if x.Key == "reports/live/counts.tsv" {
			keys[i].Size = UnknownLength
		}
	}
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	rows := folderRows(s)
	if len(rows) != 1 {
		t.Fatalf("want one repeated-folder row, got %v", templates(s.Top))
	}
	want := Measure{Count: 12, Size: 11, Unsized: 1}
	if !measuresEqual(rows[0].Measure, want) || !measuresEqual(s.Matched, want) || !measuresEqual(s.Total, want) {
		t.Fatalf("row %+v, covered %+v, total %+v; want %+v each", rows[0].Measure, s.Matched, s.Total, want)
	}
	if s.Loose.Measure.Count != 0 || s.Loose.Measure.Size != 0 || s.Loose.Measure.Unsized != 0 {
		t.Fatalf("outside %+v, want nothing", s.Loose.Measure)
	}
}

// The names a repeated-folder row may take under a member are those whose
// form two members or more share. sample01 to sample03 share 16 reports
// once the 20 asset rows, which sample04 to sample06 have too, keep their
// files, and each has 26 files of its own: the 16 are all that the row
// may take under each, so the row stays, with the 48.
func TestFolderRowCoreIsMeasuredOverWhatTheRowMayTake(t *testing.T) {
	var keys []Example
	add := func(member string, from, n int) {
		for i := range n {
			keys = append(keys, Example{Key: member + "/" + word(from+i) + ".txt", Size: 10})
		}
	}
	for m, member := range []string{"sample01", "sample02", "sample03"} {
		add(member, 0, 20)
		add(member, 100, 16)
		add(member, 1000+100*m, 26)
	}
	for m, member := range []string{"sample04", "sample05", "sample06"} {
		add(member, 0, 20)
		add(member, 2000+100*m, 60)
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	checkFolderSummary(t, keys, s)
	checkFolderCores(t, keys, s)
	rows := folderRows(s)
	if len(rows) != 1 || rows[0].Measure.Count != 48 || !slices.Equal(rows[0].Rule.Folder.Names, []string{"sample01", "sample02", "sample03"}) || len(rows[0].Rule.Folder.Tails) != 16 {
		t.Fatalf("want one row of the 48 reports under sample01 to sample03, got %v", templates(s.Top))
	}
}

// A nested repeated-folder row whose members are unequal confirms its
// folder only by what it repeats past its largest member: 36 files, 16
// repeats, fewer than half.
func TestNestedFolderRowConfirmsByItsRepeats(t *testing.T) {
	var keys []Example
	for _, member := range []string{"replicate_beta", "run-alpha"} {
		for i := range 16 {
			keys = append(keys, Example{Key: "reports/" + member + "/qc/" + word(i) + "-00001.tsv", Size: 10})
		}
	}
	for i := range 4 {
		keys = append(keys, Example{Key: "reports/replicate_beta/qc/" + word(i) + "-00002.tsv", Size: 10})
	}
	for i := range 20 {
		keys = append(keys, Example{Key: word(500+i) + "." + word(700+i), Size: 10})
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s, lines := writeReport(t, keys, TableOptions{})
	checkFolderSummary(t, keys, s)
	if rows := folderRows(s); len(rows) != 1 || rows[0].Measure.Count != 36 {
		t.Fatalf("want the nested row of 36 files:\n%s", strings.Join(lines, "\n"))
	}
	confirmed, ok := s.FolderLayouts["reports"]
	if !s.Abstain || !ok || confirmed {
		t.Fatalf("reports/ pattern confirmed %v (known %v, abstained %v):\n%s", confirmed, ok, s.Abstain, strings.Join(lines, "\n"))
	}
}

// A row of file names that holds names outside a repeated folder's
// members, but fewer than inside them, does not keep its names from the
// repeated-folder row: the row leaves the answer and the repeated folder
// takes its names. S0 to S3 each hold the same 195 names and anchor.txt;
// S4 holds one more name of each of the 65 rows that the one-digit
// numbers make, which would otherwise take the names from the repeated
// folder, more rows than an answer shows.
func TestFolderRowDisplacesRowsMostlyInside(t *testing.T) {
	keys := displacingFolders()
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	checkFolderSummary(t, keys, s)
	checkRows(t, s, "784 {S0,S1,S2,S3}/{196 paths}")
	if s.Abstain || s.Loose.Measure.Count != 65 {
		t.Fatalf("abstain %v, outside %+v", s.Abstain, s.Loose.Measure)
	}
	checkDiscoveryIsCount(t, keys)
}

// displacingFolders is S0 to S3, each with 195 names of 65 stems and
// anchor.txt, and S4 with one more name of each stem, in key order.
func displacingFolders() []Example {
	var stems []string
	for _, a := range "abc" {
		for b := 'a'; b <= 'z' && len(stems) < 65; b++ {
			stems = append(stems, "p"+string(a)+string(b)+"R")
		}
	}
	var keys []Example
	for s := range 4 {
		for _, stem := range stems {
			for r := 1; r <= 3; r++ {
				keys = append(keys, Example{Key: fmt.Sprintf("S%d/%s%d.dat", s, stem, r), Size: 100})
			}
		}
		keys = append(keys, Example{Key: fmt.Sprintf("S%d/anchor.txt", s), Size: 100})
	}
	for _, stem := range stems {
		keys = append(keys, Example{Key: "S4/" + stem + "4.dat", Size: 100})
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	return keys
}

// A repeated folder that displaces groups of rows of file names is kept
// only where it holds more than the first and the groups an answer would
// show beside it: fourteen of them beside the first, fifteen where there
// is none, the largest first; a tie keeps the first.
func TestDisplacingCountsTheGroupsAnAnswerShows(t *testing.T) {
	ones := func(n int) []int {
		g := make([]int, n)
		for i := range g {
			g[i] = 1
		}
		return g
	}
	for _, c := range []struct {
		taken, held int
		kept        bool
		groups      []int
		want        bool
	}{
		{10, 4, true, []int{3, 3}, false},
		{11, 4, true, []int{3, 3}, true},
		{14, 0, true, ones(15), false},
		{15, 0, true, ones(15), true},
		{15, 0, false, ones(15), false},
		{16, 0, false, ones(15), true},
		{23, 0, true, append(ones(13), 10, 1), false},
		{24, 0, true, append(ones(13), 10, 1), true},
	} {
		if got := displacing(c.taken, c.held, c.kept, c.groups); got != c.want {
			t.Errorf("displacing(%d, %d, %v, %v) = %v", c.taken, c.held, c.kept, c.groups, got)
		}
	}
}

// Admission weighs a cluster once for both of its rules, and charges the
// work of each. Where the work left allows both, the rule that displaces
// groups is the answer; where it allows the first rule but not the one
// that displaces groups, the first is the answer and the search stops.
func TestDisplacingAdmissionIsBounded(t *testing.T) {
	keys := displacingFolders()
	items := make(sampleHeap, len(keys))
	for i, x := range keys {
		items[i] = sampleItem{x: x}
	}
	leaves, _, _, _ := discoverRules(context.Background(), items, map[string]bool{})
	search := func() (*folderSearch, []*sibling) {
		s := &folderSearch{folderWork: &folderWork{ctx: context.Background()}, items: items, leaves: leaves, owner: make([]int32, len(items))}
		for i := range s.owner {
			s.owner[i] = -1
		}
		for mi, m := range leaves {
			for _, it := range m.items {
				s.owner[it] = int32(mi)
			}
		}
		var members []*sibling
		for i := 0; i < len(keys); {
			name, _, _ := strings.Cut(keys[i].Key, "/")
			m := &sibling{name: name, lo: i}
			for i < len(keys) && strings.HasPrefix(keys[i].Key, name+"/") {
				i++
			}
			m.hi = i
			m.read(items, 0)
			if name != "S4" {
				members = append(members, m)
			}
		}
		return s, members
	}

	s, members := search()
	if m := s.admit(members, ""); m == nil || len(m.folder.Tails) != 196 || len(m.displaced) == 0 {
		t.Fatal("the folders make no repeated-folder row that displaces groups")
	}
	// Weighing charges four units a file; each rule charges two a
	// relative path of each member.
	files, paths := 0, 0
	for _, m := range members {
		files += m.hi - m.lo
		paths += len(m.tails)
	}
	first := 4*files + 2*paths

	s, members = search()
	s.done = folderWorkLimit - first - 2*paths
	if m := s.admit(members, ""); m == nil || len(m.folder.Tails) != 196 {
		t.Fatal("admission charged more than one weighing and two rules")
	}

	s, members = search()
	s.done = folderWorkLimit - first
	if m := s.admit(members, ""); m == nil || len(m.folder.Tails) == 196 || s.done != folderWorkLimit {
		t.Fatal("admission went past the work left, or dropped the first rule")
	}
}

// A row of file names that holds none of a cluster's shared names is no
// group of it: the repeated-folder row that displaces the groups of
// S0 to S3 takes none of zz_*.log, which keeps its row, inside S0 and
// outside in S4.
func TestDisplacingKeepsRowsWithoutSharedNames(t *testing.T) {
	var keys []Example
	add := func(format string, args ...any) {
		keys = append(keys, Example{Key: fmt.Sprintf(format, args...), Size: 100})
	}
	for s := range 4 {
		for i := range 30 {
			for r := 1; r <= 3; r++ {
				add("S%d/p%c%cR%d.dat", s, 'a'+i/26, 'a'+i%26, r)
			}
		}
		add("S%d/anchor.txt", s)
	}
	for i := range 30 {
		add("S4/p%c%cR4.dat", 'a'+i/26, 'a'+i%26)
	}
	for n := 1; n <= 20; n++ {
		add("S0/zz_%03d.log", n)
	}
	for n := 21; n <= 25; n++ {
		add("S4/zz_%03d.log", n)
	}
	slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	checkFolderSummary(t, keys, s)
	checkRows(t, s, "25 {S0,S4}/zz_{001..025}.log", "364 {S0,S1,S2,S3}/{91 paths}")
	if s.Loose.Measure.Count != 30 {
		t.Fatalf("outside %+v", s.Loose.Measure)
	}
}
