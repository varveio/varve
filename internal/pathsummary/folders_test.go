// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// qcReport is the relative paths of one per-sample QC report: many file
// names, each once, as a sample folder of nf-core/sarek's Reports/ has.
func qcReport(n int) []string {
	rel := []string{"genome_results.txt", "qualimapReport.html", "css/agogo.css", "css/basic.css", "css/jquery.js", "css/doctools.js"}
	for i := 0; len(rel) < n; i++ {
		rel = append(rel, fmt.Sprintf("images_qualimapReport/genome_%s_histogram.png", strings.Repeat(string(rune('a'+i%26)), 1+i/26)))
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

// withoutFolders computes a summary with the rows of file names alone, as
// before repeated folders.
func withoutFolders(t *testing.T, keys []Example) Summary {
	t.Helper()
	s, err := computeBucket(context.Background(), fromRows(keys), false)
	if err != nil {
		t.Fatal(err)
	}
	return s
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

	if before := withoutFolders(t, keys); !before.Abstain {
		t.Fatal("the rows of file names alone sum the reports up; the fixture no longer shows the gap")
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
	if before := withoutFolders(t, keys); !before.Abstain {
		t.Fatal("the rows of file names alone sum the folders up")
	}
}

// Siblings that are not repeats of one another keep exactly the rows that
// the rows of file names gave them.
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
			if rows := folderRows(s); len(rows) != 0 {
				t.Fatalf("unlike siblings make a repeated-folder row %q", rows[0].Template)
			}
			before := withoutFolders(t, keys)
			if !reflect.DeepEqual(before.Top, s.Top) || before.Abstain != s.Abstain || before.Loose.Measure != s.Loose.Measure {
				t.Fatalf("rows differ from the rows of file names alone:\nwant %+v\ngot  %+v", before.Top, s.Top)
			}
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
