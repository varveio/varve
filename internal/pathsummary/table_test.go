// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A line too wide loses whole components from its middle to one …,
// keeping its first component and its file name, and is cut at its end
// only when that is not enough.
func TestFitKeepsFirstAndLastComponents(t *testing.T) {
	title := "phase3/data/HG00096/sequence_read/SRR062634_1.filt.fastq.gz"
	if got := fit(title, 40); got != "phase3/data/…/SRR062634_1.filt.fastq.gz" {
		t.Errorf("fit = %q", got)
	}
	if got := fit(title, 20); got != "phase3/…/SRR062634_…" || cells(got) != 20 {
		t.Errorf("fit = %q", got)
	}
	if got := fit(title, len(title)); got != title {
		t.Errorf("a line that fits changed: %q", got)
	}
}

func TestFoldedFieldCardinalityIsPerSuffix(t *testing.T) {
	names := strings.Fields("amber azure beige black brown coral green ivory lilac ochre peach white")
	r, err := Compute(context.Background(), func(add func(string, int64) error) error {
		for i, name := range names {
			ext := ".bam"
			if i >= len(names)/2 {
				ext = ".bam.bai"
			}
			for _, n := range []string{"10", "11"} {
				if err := add(name+"/part-"+n+ext, 1); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	groups := tableGroups(r.Top)
	if len(groups) != 1 || len(groups[0].rows) != 2 {
		t.Fatalf("unexpected groups: %v", groups)
	}
	if got := groups[0].display(0); got != "per suffix: {name · 6 values}/part-{10,11}{.bam,.bam.bai}" {
		t.Fatalf("12 distinct directories across the group: %s", got)
	}

	// Each part is in 12 files of the group and 6 of each suffix, which
	// the lines name.
	var out strings.Builder
	if err := WriteTable(&out, r, "fixture", "fixture", TableOptions{Fields: true}); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"         24        24 B  per suffix: {name · 6 values}/part-{10,11}{.bam,.bam.bai}\n",
		"\n                in the .bam files:\n",
		"\n                {10,11}            number  2 values, 10..11, none missing · 6 files each\n",
	} {
		if !strings.Contains(out.String(), line) {
			t.Fatalf("missing %q in %s", line, out.String())
		}
	}
}

func TestGroupRetainsMemberSpelling(t *testing.T) {
	dir := strings.Repeat("z", 104)
	r, err := Compute(context.Background(), func(add func(string, int64) error) error {
		for _, n := range []string{"10", "11", "12"} {
			for _, ext := range []string{".bam", ".bam.bai"} {
				if err := add(dir+"/.bam 777 files · 9 PB | part-"+n+ext, 1); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	groups := tableGroups(r.Top)
	if len(groups) != 1 || len(groups[0].rows) != 2 {
		t.Fatalf("unexpected groups: %v", groups)
	}
	if got := groups[0].display(0); got != "per suffix: "+dir+"/.bam 777 files · 9 PB | part-{10,11,12}{.bam,.bam.bai}" {
		t.Fatalf("group lost its template: %q", got)
	}
}

func TestFieldProfile(t *testing.T) {
	keys := []Example{{Key: "chrom11-run01.csv", Size: 1}, {Key: "chrom20-run01.csv", Size: 1}, {Key: "chrom20-run02.csv", Size: 1}}
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := WriteTable(&out, s, "chrom", "fixture", TableOptions{Fields: true}); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"  chrom{11,20}-run{01,02}.csv\n", "\n                {11,20}  number  2 values, 11..20, 8 missing · commonest 20 (2 files), 11 (1 file)\n"} {
		if !strings.Contains(out.String(), line) {
			t.Fatalf("missing %q in %s", line, out.String())
		}
	}
}

func TestWriteTableOneObservedPath(t *testing.T) {
	m := Measure{Count: 1, Size: 17}
	s := Summary{
		Total: m, Matched: m, Inference: Inference{SampleSize: new(int64(1))},
		Top: []Row{{Template: "part-{1}", Measure: m, Examples: []string{"part-11"}}},
	}

	var out strings.Builder
	if err := WriteTable(&out, s, "archive:", "fixture", TableOptions{}); err != nil {
		t.Fatal(err)
	}
	const want = "          1        17 B  part-11"
	if !slices.Contains(strings.Split(out.String(), "\n"), want) {
		t.Errorf("missing whole row %q in:\n%s", want, out.String())
	}
}

// The summary note's --fields example: one line for each field that
// varies, named by its brace, and the files of each value where every
// value has as many.
func TestFieldLinesOfARegularLayout(t *testing.T) {
	var keys []Example
	for year := 2024; year <= 2026; year++ {
		for month := 1; month <= 12; month++ {
			for day := 1; day <= 28; day++ {
				for hour := range 24 {
					keys = append(keys, Example{Key: fmt.Sprintf("logs/%d/%02d/%02d/app-%02d.log.gz", year, month, day, hour), Size: 1})
				}
			}
		}
	}
	_, lines := writeReport(t, keys, TableOptions{Fields: true})

	at := slices.Index(lines, "     24,192    23.6 KiB  logs/{2024,2025,2026}/{01..12}/{01..28}/app-{00..23}.log.gz")
	want := []string{
		"                {2024,2025,2026}  year    3 values, 2024..2026, none missing · 8,064 files each",
		"                {01..12}          number  12 values, 01..12, none missing · 2,016 files each",
		"                {01..28}          number  28 values, 01..28, none missing · 864 files each",
		"                {00..23}          number  24 values, 00..23, none missing · 1,008 files each",
	}
	if at < 0 || len(lines) < at+5 || !slices.Equal(lines[at+1:at+5], want) {
		t.Fatalf("want the row and under it:\n%s\nin:\n%s", strings.Join(want, "\n"), strings.Join(lines, "\n"))
	}
}

// --all prints every group and fits no line, and a forced view is printed
// whatever the layouts hold.
func TestAllAndForcedViews(t *testing.T) {
	high, err := Compute(context.Background(), tsvScan("1000G_2504_high_coverage"))
	if err != nil {
		t.Fatal(err)
	}
	release, err := Compute(context.Background(), tsvScan("release"))
	if err != nil {
		t.Fatal(err)
	}
	report := func(s Summary, options TableOptions) string {
		var out strings.Builder
		if err := WriteTable(&out, s, "fixture:", "fixture", options); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	all := report(high, TableOptions{Width: 80, All: true})
	if !strings.Contains(all, "\n  11 patterns hold ") || strings.Contains(all, "smaller patterns") || strings.Contains(all, "…") || strings.Contains(all, "{#}") {
		t.Errorf("--all does not print every group whole:\n%s", all)
	}
	// The folders of an abstained answer follow its layouts with --all,
	// every one of them, as with --all and --folders.
	smallest := "\n          1       256 B  2010_11/\n"
	if got := report(release, TableOptions{Width: 80, All: true}); !strings.Contains(got, "  PATTERN\n") || !strings.Contains(got, smallest) || strings.Contains(got, "smaller folder") {
		t.Errorf("--all does not show the patterns and every folder where auto shows the folders:\n%s", got)
	}
	if got := report(release, TableOptions{Width: 80, All: true, View: ViewFolders}); !strings.Contains(got, "  FOLDER\n") || strings.Contains(got, "PATTERN") || strings.Contains(got, "…") || !strings.Contains(got, smallest) || strings.Contains(got, "smaller folder") {
		t.Errorf("--all with --folders does not print every folder whole:\n%s", got)
	}

	// release abstains, and its branches are measured against one family
	// at most, not against the layouts the outside line counts.
	if !release.Abstain || len(release.UncoveredBranches) == 0 {
		t.Fatalf("release no longer abstains with branches: %+v", release.UncoveredBranches)
	}
	if got := report(release, TableOptions{View: ViewLayouts}); !strings.Contains(got, "  PATTERN\n") || strings.Contains(got, "largest share in") {
		t.Errorf("forced patterns are not printed, or name branches of an abstained answer:\n%s", got)
	}
	if got := report(high, TableOptions{View: ViewFolders}); !strings.Contains(got, "  FOLDER\n") || strings.Contains(got, "PATTERN") {
		t.Errorf("forced folders are not printed:\n%s", got)
	}
}

// A size above 100 PiB, or a share of a size of several EiB, is compared
// with its threshold without overflowing.
func TestThresholdsOfHugeSizes(t *testing.T) {
	const pib, eib = int64(1) << 50, int64(1) << 60
	report := func(s Summary, view View) string {
		var out strings.Builder
		if err := WriteTable(&out, s, "fixture:", "fixture", TableOptions{View: view}); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	// One file of 120 PiB is less than 1% of the files and 60% of the
	// bytes: a group and a folder of its own.
	huge := Measure{Count: 1, Size: 120 * pib}
	rest := Measure{Count: 999, Size: 80 * pib}
	s := Summary{
		Total:   plus(huge, rest),
		Matched: plus(huge, rest),
		Top: []Row{
			{Template: "huge/{1}.bin", Measure: huge, Examples: []string{"huge/a.bin"}},
			{Template: "rest/part-{1}.bin", Measure: rest, Examples: []string{"rest/part-1.bin"}},
		},
		Folders: []NamedMeasure{{Name: "huge", Measure: huge}, {Name: "rest", Measure: rest}},
	}
	if got := report(s, ViewLayouts); !strings.Contains(got, "  huge/a.bin\n") || strings.Contains(got, "smaller") {
		t.Errorf("a pattern of 60%% of the bytes is not selected:\n%s", got)
	}
	if got := report(s, ViewFolders); !strings.Contains(got, "  huge/\n") || strings.Contains(got, "smaller") {
		t.Errorf("a folder of 60%% of the bytes is not listed:\n%s", got)
	}

	// A layout of 2 EiB is a third of 6 EiB, and a file of 4 EiB two
	// thirds of it.
	row := Measure{Count: 1000, Size: 2 * eib}
	file := Measure{Count: 1, Size: 4 * eib}
	s = Summary{
		Total:   plus(row, file),
		Matched: row,
		Top:     []Row{{Template: "rest/part-{1}.bin", Measure: row, Examples: []string{"rest/part-1.bin"}}},
		Outside: OutsideSummary{Measure: file},
		Largest: []Example{{Key: "dump.tar", Size: file.Size}},
	}
	got := report(s, ViewAuto)
	if !strings.Contains(got, "\n  1 pattern holds 1,000 files (>99%) · 2.0 EiB (33%)\n") || !strings.Contains(got, "\n  One file is 67% of the bytes: dump.tar (4.0 EiB)\n") {
		t.Errorf("a pattern of a third of the bytes or a file of two thirds is missed:\n%s", got)
	}
}

// A group under 1% of the files and of the bytes goes to the rest, with a
// total that is no multiple of 100: 1 file of 150 is less than 1%, so 1%
// of 150 rounds up to 2. The rest counts it.
func TestAGroupUnderOnePercentGoesToTheRest(t *testing.T) {
	small := Measure{Count: 1, Size: 1}
	big := Measure{Count: 149, Size: 149}
	s := Summary{
		Total:   plus(small, big),
		Matched: plus(small, big),
		Top: []Row{
			{Template: "big/part-{1}.bin", Measure: big, Examples: []string{"big/part-1.bin"}},
			{Template: "small/{1}.bin", Measure: small, Examples: []string{"small/a.bin"}},
		},
	}
	var out strings.Builder
	if err := WriteTable(&out, s, "fixture:", "fixture", TableOptions{View: ViewLayouts}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.Contains(got, "small/a.bin") || !strings.Contains(got, "big/part-1.bin") {
		t.Errorf("a group of 1 file of 150 has a line of its own:\n%s", got)
	}
	if !strings.Contains(got, "+ 1 smaller pattern · 1 file · 1 B ·") {
		t.Errorf("the rest does not count the group of 1 file:\n%s", got)
	}
}

// Next: is never cut: a command wider than the terminal is left out, and
// --all prints it whole.
func TestNextIsWholeOrNone(t *testing.T) {
	var keys []Example
	for n := range 40 {
		keys = append(keys, Example{Key: fmt.Sprintf("runs/run-%03d.bin", n), Size: 10})
	}
	long := strings.Repeat("a", 40) + " " + strings.Repeat("b", 40)
	keys = append(keys, Example{Key: long + "/x.txt", Size: 50}, Example{Key: long + "/y.csv", Size: 60})
	command := "varve summary 'archive:runs/" + long + "/'"
	options := TableOptions{Width: 80, FolderCommand: func(string) string { return command }}

	_, lines := writeReport(t, keys, options)
	if slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "  Next:") }) {
		t.Errorf("a command wider than the terminal is printed:\n%s", strings.Join(lines, "\n"))
	}
	options.All = true
	if _, lines := writeReport(t, keys, options); !slices.Contains(lines, "  Next: "+command) {
		t.Errorf("--all does not print the command whole:\n%s", strings.Join(lines, "\n"))
	}
}

// A field printed as its one value, outside braces, has no --fields line;
// the numbered field beside it keeps its line.
func TestFieldLinesSkipLiteralValues(t *testing.T) {
	var keys []Example
	for n := range 40 {
		keys = append(keys, Example{Key: fmt.Sprintf("day=2026-11-24/part-%03d.csv", n), Size: 1})
	}
	_, lines := writeReport(t, keys, TableOptions{Fields: true})

	var details []string
	for _, line := range lines {
		if strings.HasPrefix(line, strings.Repeat(" ", 16)) && !strings.Contains(line, "e.g. ") {
			details = append(details, strings.TrimSpace(line))
		}
	}
	if len(details) != 1 || !strings.HasPrefix(details[0], "{000..039}") {
		t.Errorf("want one line, for the part number, under the pattern; got %q in:\n%s", details, strings.Join(lines, "\n"))
	}
}

// A share or a size is rounded from its integers, not from a float that
// loses the bytes past its 53 bits.
func TestSharesAndSizesRoundExactly(t *testing.T) {
	const k, eib = int64(1) << 54, int64(1) << 60
	shares := []struct {
		n, d int64
		want string
	}{
		{505000000000000001, 1000000000000000000, "51%"},
		{101*k + 1, 200 * k, "51%"},
		{101 * k, 200 * k, "51%"},
		{101*k - 1, 200 * k, "50%"},
	}
	for _, c := range shares {
		if got := share(c.n, c.d); got != c.want {
			t.Errorf("share(%d, %d) = %s, want %s", c.n, c.d, got, c.want)
		}
	}

	sizes := []struct {
		n    int64
		want string
	}{
		{5*eib/4 - 1, "1.2 EiB"},
		{5 * eib / 4, "1.3 EiB"},
	}
	for _, c := range sizes {
		if got := sizeText(c.n); got != c.want {
			t.Errorf("sizeText(%d) = %s, want %s", c.n, got, c.want)
		}
	}
}

// Every value has as many files only where the files of the row divide
// into them: five values of 2^60 files among 23 in 7×2^60 files do not,
// though 23×2^60 wraps to 7×2^60.
func TestEvenValuesDoNotOverflow(t *testing.T) {
	const each = int64(1) << 60
	st := &FieldStatistics{Distinct: 23}
	for n := range 5 {
		st.Top = append(st.Top, ValueFrequency{Value: fmt.Sprint(n), Paths: each})
	}
	detail, values := fieldDetail(Evidence{Statistics: st}, 7*each)
	if strings.Contains(detail, "files each") || len(values) != 5 {
		t.Errorf("fieldDetail = %q, %q; want the commonest values", detail, values)
	}
}

// The reviewers' 1000 Genomes inventory at 80 columns: each suffix
// group keeps its sum on its line and gives the files and the size of each
// ending under it, as main printed them, and the layouts line says how
// many names the rows were learned from, though no sample was capped.
func TestSuffixGroupKeepsEachEndingsFigures(t *testing.T) {
	r, err := Compute(context.Background(), tsvScan("1000G_2504_high_coverage"))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := WriteTable(&out, r, "1000G", "fixture", TableOptions{Width: 80}); err != nil {
		t.Fatal(err)
	}

	got := out.String()
	for _, line := range []string{
		"\n      3,312    24.8 TiB  per suffix: data/ERR{#}/HG{#}.final{.cram,.cram.crai}\n",
		"\n                .cram 1,656 files · 24.8 TiB | .cram.crai 1,656 files · 2.1 GiB\n",
		"\n  11 patterns hold 6,624 files (99%) · 49.2 TiB (>99%)\n    from 6,659 sampled names\n",
	} {
		if !strings.Contains(got, line) {
			t.Errorf("missing %q in:\n%s", line, got)
		}
	}
	if r.Inference.Capped {
		t.Errorf("the fixture was capped: %v", r.Inference.Reasons)
	}
}

// Where the two endings do not fit on one line, each has its own.
func TestSuffixGroupMembersWrap(t *testing.T) {
	g := group{
		rows: []Row{
			{Measure: Measure{Count: 2504, Size: 16_489_616_613 * 2504}},
			{Measure: Measure{Count: 2504, Size: 1_389_776 * 2504}},
		},
		suffixes: []string{".cram", ".cram.crai"},
	}
	p := page{width: 60}
	p.members(g)
	want := []string{"                .cram 2,504 files · 37.6 TiB", "                .cram.crai 2,504 files · 3.2 GiB"}
	if !slices.Equal(p.lines, want) {
		t.Errorf("members = %q, want %q", p.lines, want)
	}
}

// report1000G is the report of the reviewers' 1000 Genomes inventory with
// options, and its lines.
func report1000G(t *testing.T, options TableOptions) (string, []string) {
	t.Helper()
	r, err := Compute(context.Background(), tsvScan("1000G_2504_high_coverage"))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := WriteTable(&out, r, "1000G_2504_high_coverage", "2026-11-24 03:10 UTC", options); err != nil {
		t.Fatal(err)
	}
	return out.String(), strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
}

// Rule (a): the coverage line counts every layout of the answer, those
// folded into one line included, in files and in bytes.
func TestCoverageCountsEveryLayout(t *testing.T) {
	for _, width := range []int{60, 80} {
		got, _ := report1000G(t, TableOptions{Width: width})
		if !strings.Contains(got, "\n  11 patterns hold 6,624 files (99%) · 49.2 TiB (>99%)") {
			t.Errorf("at %d columns, no coverage of all 11 patterns:\n%s", width, got)
		}
	}
}

// Rule (b): the line that folds the small layouts says how many, their
// files and their bytes, and the flag that shows them.
func TestFoldedLayoutsLineNamesItsFigures(t *testing.T) {
	for width, want := range map[int]string{
		60: "\n  + 6 smaller patterns · 176 files · 76.1 GiB\n    --all shows them\n",
		80: "\n  + 6 smaller patterns · 176 files · 76.1 GiB · --all shows them\n",
	} {
		if got, _ := report1000G(t, TableOptions{Width: width}); !strings.Contains(got, want) {
			t.Errorf("at %d columns, missing %q in:\n%s", width, want, got)
		}
	}
}

// Rule (c): --all prints every figure that the report of main printed for
// this inventory, and --fields the fields of every ending.
func TestAllPrintsEveryFigure(t *testing.T) {
	got, _ := report1000G(t, TableOptions{Width: 80, All: true, Fields: true})
	for _, want := range []string{
		"\n  11 patterns hold 6,624 files (99%) · 49.2 TiB (>99%) · from 6,659 sampled names\n",
		"\n                .cram 1,656 files · 24.8 TiB | .cram.crai 1,656 files · 2.1 GiB\n",
		"\n                .cram 848 files · 12.8 TiB | .cram.crai 848 files · 1.1 GiB\n",
		"\n                .cram 502 files · 7.3 TiB | .cram.crai 502 files · 664.0 MiB\n",
		"\n                .cram 196 files · 2.8 TiB | .cram.crai 196 files · 252.5 MiB\n",
		"\n                .gz 22 files · 1.5 TiB | .gz.tbi 22 files · 2.9 MiB\n",
		"\n         22    55.1 GiB  working/",
		"\n                .gz 22 files · 20.3 GiB | .gz.tbi 22 files · 2.6 MiB\n",
		"\n         22   354.1 MiB  working/",
		"\n         22   342.7 MiB  working/",
		"\n         22     8.3 MiB  working/",
		"\n                .gz 22 files · 0 B | .gz.tbi 22 files · 0 B\n",
		"\n  Outside all 11 patterns: 35 files · 80.3 GiB\n",
		"\n  Outside, e.g. 1000G_2504_high_coverage.sequence.index (947.8 KiB), additional_698_related/1000G_698_related_high_coverage.sequence.index (286.1 KiB), working/20201028_3202_raw_GT_with_annot/20201028_CCDG_14151_B01_GRM_WGS_2020-08-05_chrX.recalibrated_variants.vcf.gz (56.5 GiB)\n",
		"\n                         e.g. data/ERR3240114/HG00096.final.cram\n",
		"\n                in the .cram.crai files:\n",
		"\n                Field 1 · COUNTER · 22 distinct · range 1..22 (complete) · top values 1 (1 file), 10 (1 file), 11 (1 file), 12 (1 file), 13 (1 file)\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("--all is missing %q in:\n%s", want, got)
		}
	}
}

// Rule (d): at 60 and 80 columns no line is wider than the terminal, no
// number is cut, and a phrase that does not fit starts a line of its own.
func TestNoNumberIsCut(t *testing.T) {
	cut := regexp.MustCompile(`[0-9]…`)
	for _, width := range []int{60, 80} {
		got, lines := report1000G(t, TableOptions{Width: width})
		for _, line := range lines {
			if cells(line) > width || cut.MatchString(line) {
				t.Errorf("at %d columns, line %q", width, line)
			}
		}
		for _, want := range []string{"6,659 files", "from 6,659 sampled names", "--all shows them", "--fields shows ranges and counts", "inventory of 2026-11-24 03:10 UTC"} {
			if !strings.Contains(got, want) {
				t.Errorf("at %d columns, %q is cut in:\n%s", width, want, got)
			}
		}
	}

	if got := fit("working/chr{1..22}.vcf", 15); got != "working/chr{…" {
		t.Errorf("fit = %q, want the cut before the number", got)
	}
}

func TestFullReportNamesLargestRepeatedFamilyShare(t *testing.T) {
	s, err := Compute(context.Background(), tsvScan("release"))
	if err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if err := WriteTable(&out, s, "release", "fixture", TableOptions{All: true}); err != nil {
		t.Fatal(err)
	}
	const want = "  Largest repeated family (36% of scope): 20130502/supporting/genotype_likelihoods/shapeit2/ALL.chr{1..22}.phase3_bc_union.20130502.biallelic_svm_snps_indelsAF0.005_svs.gl.vcf.gz"
	if !slices.Contains(strings.Split(out.String(), "\n"), want) {
		t.Fatalf("full report missing %q", want)
	}
}

func TestFullReportShowsCappedImmediateFolders(t *testing.T) {
	var keys []Example
	for i := range 42 {
		keys = append(keys, Example{Key: fmt.Sprintf("folder-%02d/README", i), Size: 100})
	}
	options := TableOptions{All: true, View: ViewFolders, FolderSizes: "varve du archive:runs"}
	s, lines := writeReport(t, keys, options)
	if !s.FoldersCapped || len(s.Folders) != 32 {
		t.Fatalf("fixture yielded %d folders, capped = %t", len(s.Folders), s.FoldersCapped)
	}

	var folders int
	for _, line := range lines {
		if strings.HasSuffix(line, "/") {
			folders++
		}
	}
	if folders != 32 || !slices.Contains(lines, "          1       100 B  folder-31/") {
		t.Errorf("full report printed %d immediate folders, want 32 including folder-31/", folders)
	}
	if !slices.Contains(lines, "  More than 32 folders here. To list them by size: varve du archive:runs") {
		t.Error("full report missing the folder cap notice")
	}
}

func TestFullFieldReportNamesEvenTopValues(t *testing.T) {
	var keys []Example
	for i := range 8 {
		sample := 3 + 7*i
		for _, chromosome := range []int{11, 20, 22} {
			keys = append(keys, Example{Key: fmt.Sprintf("sample-%04d/sample-%04d.chrom%d.vcf.gz", sample, sample, chromosome), Size: 100})
		}
	}
	_, lines := writeReport(t, keys, TableOptions{All: true, Fields: true, Width: 60})

	const want = " · top values 0003 (3 files), 0010 (3 files), 0017 (3 files), 0024 (3 files), 0031 (3 files)"
	if !slices.ContainsFunc(lines, func(line string) bool { return strings.HasSuffix(line, want) }) {
		t.Fatalf("full field report missing %q in:\n%s", want, strings.Join(lines, "\n"))
	}
}

func TestComputeNumbersSuffixGroups(t *testing.T) {
	var keys []Example
	for _, n := range []string{"01", "02", "03", "04", "05", "06"} {
		keys = append(keys,
			Example{Key: "reads/sample-" + n + ".bam", Size: 900},
			Example{Key: "reads/sample-" + n + ".bam.bai", Size: 90},
			Example{Key: "logs/run-" + n + ".txt", Size: 10},
		)
	}
	s, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}

	groups := map[string]int{}
	for _, row := range s.Top {
		groups[row.Template] = row.Group
	}
	want := map[string]int{"reads/sample-{1}.bam": 1, "reads/sample-{1}.bam.bai": 1, "logs/run-{1}.txt": 2}
	if !maps.Equal(groups, want) {
		t.Fatalf("groups = %v, want %v", groups, want)
	}
}

func TestFullFieldReportIncludesLiteralField(t *testing.T) {
	var rows []Example
	for i := 1; i <= 6; i++ {
		rows = append(rows, Example{Key: fmt.Sprintf("day=2026-11-24/run-%02d.txt", i), Size: 15})
	}
	_, lines := writeReport(t, rows, TableOptions{All: true, Fields: true})

	const want = "                Field 1 · VAR · 1 distinct · range 2026-11-24..2026-11-24 (unknown) · top values 2026-11-24 (6 files)"
	if !slices.Contains(lines, want) {
		t.Fatalf("full report lacks literal field profile %q:\n%s", want, strings.Join(lines, "\n"))
	}
}

func TestFullEmptyReportIncludesSampleAndGroupCounts(t *testing.T) {
	for _, fields := range []bool{false, true} {
		_, lines := writeReport(t, nil, TableOptions{All: true, Fields: fields})
		body := strings.Join(lines[1:], "\n")
		const want = "  0 names sampled · 0 pattern groups shown\n  No files here.\n"
		if body != want {
			t.Errorf("Fields=%v: full empty report body = %q, want %q", fields, body, want)
		}
	}
}

func TestFullReportIncludesEveryBranchCommand(t *testing.T) {
	s, err := Compute(context.Background(), tsvScan("release"))
	if err != nil {
		t.Fatal(err)
	}
	options := TableOptions{
		All: true,
		FolderCommand: func(name string) string {
			return "varve summary release:" + name + "/"
		},
	}
	var out strings.Builder
	if err := WriteTable(&out, s, "release", "fixture", options); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"20130502", "20100804"} {
		if want := options.FolderCommand(name); !strings.Contains(out.String(), want) {
			t.Errorf("full report lacks branch command %q", want)
		}
	}
}

func TestFullReportExplainsCoverageAndRanges(t *testing.T) {
	r := Summary{
		Total:     Measure{Count: 8},
		Matched:   Measure{Count: 6},
		Inference: Inference{Reasons: []string{"ambiguous_title"}},
	}
	options := TableOptions{All: true}
	var out strings.Builder
	if err := WriteTable(&out, r, "archive:", "fixture", options); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"Some families share a title. At most one is shown per title.",
		"0 B of 0 B",
		"Ranges show the smallest and largest values seen.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("full report lacks %q:\n%s", want, out.String())
		}
	}

	r.Total.Unsized = r.Total.Count
	out.Reset()
	if err := WriteTable(&out, r, "archive:", "fixture", options); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "an unknown share of logical bytes") {
		t.Errorf("full report lacks unknown byte share:\n%s", out.String())
	}
}

func TestAbstainingReleaseExplainsDisplayedRanges(t *testing.T) {
	s, err := Compute(context.Background(), tsvScan("release"))
	if err != nil {
		t.Fatal(err)
	}
	if !s.Abstain {
		t.Fatal("release fixture did not abstain")
	}

	for _, tc := range []struct {
		name    string
		options TableOptions
	}{
		{"all", TableOptions{All: true}},
		{"patterns", TableOptions{View: ViewLayouts}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			if err := WriteTable(&out, s, "release", "fixture", tc.options); err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(out.String(), "\n")
			if !slices.Contains(lines, "  Ranges show the smallest and largest values seen. A name with letters in place of a numeric range, such as chrX among chr1 to chr22, is in another row or outside the rows.") {
				t.Error("release report lacks the range legend")
			}
			if tc.options.All && !strings.Contains(out.String(), "{1..22}") {
				t.Error("full release report lacks the chromosome range")
			}
		})
	}
}

func TestAbstainingLayoutsExplainSharedLetters(t *testing.T) {
	s := Summary{
		Abstain: true,
		Total:   Measure{Count: 8},
		Top: []Row{{
			Template: "{1}/{2}.txt",
			Measure:  Measure{Count: 3},
			Fields:   []Evidence{{Position: 1, Type: "COUNTER"}, {Position: 2, Type: "COUNTER", SameAsField: 1}},
		}},
	}
	var out strings.Builder
	if err := WriteTable(&out, s, "archive:", "fixture", TableOptions{All: true}); err != nil {
		t.Fatal(err)
	}

	const want = "  A shared letter means the two fields have the same spelling on every path in that row."
	if !slices.Contains(strings.Split(out.String(), "\n"), want) {
		t.Errorf("abstaining pattern report lacks the shared-letter legend:\n%s", out.String())
	}
}

// A field line says of the whole numbers its range misses none, how many
// where that is known, some where it is not, or that they were not
// checked; and nothing of a range of no status.
func TestFieldLineSaysWhatIsMissing(t *testing.T) {
	missing := func(n int64) *int64 { return &n }
	for _, c := range []struct {
		st   FieldStatistics
		want string
	}{
		{FieldStatistics{Distinct: 40, Range: "complete", Missing: missing(0)}, "40 values, 0000..0039, none missing"},
		{FieldStatistics{Distinct: 6, Range: "incomplete", Missing: missing(7)}, "6 values, 0000..0039, 7 missing"},
		{FieldStatistics{MoreThan: 256, Range: "incomplete", Missing: missing(12_345)}, "more than 256 values, 0000..0039, 12,345 missing"},
		{FieldStatistics{MoreThan: 256, Range: "incomplete"}, "more than 256 values, 0000..0039, some missing"},
		{FieldStatistics{MoreThan: 256, Range: "unchecked"}, "more than 256 values, 0000..0039, not checked for gaps"},
		{FieldStatistics{Distinct: 3}, "3 values, 0000..0039"},
	} {
		st := c.st
		detail, _ := fieldDetail(Evidence{Statistics: &st, Complete: true, Min: "0000", Max: "0039"}, 0)
		if detail != c.want {
			t.Errorf("%+v: %q, want %q", c.st, detail, c.want)
		}
	}
}

func TestFitDisplayWidthAndCombiningMarks(t *testing.T) {
	// Combining acute accent (U+0301) has width 0 and must stay attached to its
	// base rune when fit truncates.
	combining := "a/e\u0301e\u0301e\u0301e\u0301"
	if got := cells(combining); got != 6 {
		t.Fatalf("cells(%q) = %d, want 6", combining, got)
	}
	if got := fit(combining, 6); got != combining {
		t.Fatalf("fit(%q, 6) = %q, want unchanged", combining, got)
	}
	if got := fit(combining, 5); got != "a/e\u0301e\u0301…" || cells(got) != 5 {
		t.Fatalf("fit(%q, 5) = %q (cells=%d), want %q", combining, got, cells(got), "a/e\u0301e\u0301…")
	}

	// East Asian Wide (CJK) and Fullwidth runes take 2 columns each; fit must
	// never overflow room columns.
	wide := "日本語ファイル"
	if got := cells(wide); got != 14 {
		t.Fatalf("cells(%q) = %d, want 14", wide, got)
	}
	if got := fit(wide, 6); got != "日本…" || cells(got) > 6 {
		t.Fatalf("fit(%q, 6) = %q (cells=%d), want %q", wide, got, cells(got), "日本…")
	}
	if got := fit(wide, 5); got != "日本…" || cells(got) != 5 {
		t.Fatalf("fit(%q, 5) = %q (cells=%d), want %q", wide, got, cells(got), "日本…")
	}
	if got := fit("ＡＢＣＤ", 5); got != "ＡＢ…" || cells(got) != 5 {
		t.Fatalf("fit(fullwidth, 5) = %q (cells=%d)", got, cells(got))
	}
	if got := fit(wide, 1); got != "…" || cells(got) != 1 {
		t.Fatalf("fit(wide, 1) = %q (cells=%d), want ellipsis", got, cells(got))
	}
	// Leading zero-width mark with room == 1 or followed by a wide rune that
	// does not fit must emit plain ellipsis rather than attaching the mark to ….
	if got := fit("\u0301abcdef", 1); got != "…" {
		t.Fatalf("fit(leading-mark, 1) = %q, want ellipsis", got)
	}
	if got := fit("\u0301日本", 2); got != "…" {
		t.Fatalf("fit(leading-mark+wide, 2) = %q, want ellipsis", got)
	}

	// Trailing ZWJ (Cf) is dropped before ellipsis, and combining marks inside
	// a number still move the cut back before the number.
	if got := fit("👨\u200d👩", 3); got != "👨…" || cells(got) != 3 {
		t.Fatalf("fit(zwj, 3) = %q (cells=%d), want %q", got, cells(got), "👨…")
	}
	if got := fit("ab1\u0301234", 4); got != "ab…" {
		t.Fatalf("fit(number-with-mark, 4) = %q, want %q", got, "ab…")
	}

	// Unicode 17.0 wide/neutral distinctions match internal/cli's cells().
	if got := fit("a/🟠🟠🟠🟠", 6); cells(got) > 6 || got != "a/🟠…" {
		t.Fatalf("fit(orange-circle, 6) = %q (cells=%d)", got, cells(got))
	}
	if cell('🟠') != 2 || cell('🌡') != 1 || cell(-1) != 1 {
		t.Fatalf("unexpected cell widths: orange=%d therm=%d neg=%d", cell('🟠'), cell('🌡'), cell(-1))
	}

	// compact() measures braces in characters per summary-patterns.md, so a
	// 10-rune CJK brace stays unshortened even though it spans 17 columns.
	if got := compact("dir/{データ,ファイル,一}.txt", 1); got != "dir/{データ,ファイル,一}.txt" {
		t.Fatalf("compact shortened 10-rune brace: %q", got)
	}

	// Middle-component elision also measures display columns, not runes.
	cjkPath := "データ/中間フォルダ/最終ファイル.csv"
	for _, room := range []int{10, 16, 22, 30} {
		got := fit(cjkPath, room)
		if cells(got) > room {
			t.Errorf("fit(%q, %d) = %q exceeds %d cells (%d)", cjkPath, room, got, room, cells(got))
		}
	}
}

func TestGenericSidecarFolding(t *testing.T) {
	t.Run("non-genomics sidecar pairs fold and render", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			dir     string
			baseExt string
			sideExt string
			want    string
		}{
			{"video subtitles", "clips", ".mp4", ".mp4.srt", "per suffix: clips/part-{01..06}{.mp4,.mp4.srt}"},
			{"parquet checksum", "tables", ".parquet", ".parquet.crc", "per suffix: tables/part-{01..06}{.parquet,.parquet.crc}"},
			{"tarball md5", "archives", ".tar.gz", ".tar.gz.md5", "per suffix: archives/part-{01..06}.tar{.gz,.gz.md5}"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var rows []Example
				for i := 1; i <= 6; i++ {
					rows = append(rows,
						Example{Key: fmt.Sprintf("%s/part-%02d%s", tc.dir, i, tc.baseExt), Size: 1000},
						Example{Key: fmt.Sprintf("%s/part-%02d%s", tc.dir, i, tc.sideExt), Size: 10},
					)
				}
				s, err := Compute(context.Background(), fromRows(rows))
				if err != nil {
					t.Fatal(err)
				}
				groups := tableGroups(s.Top)
				if len(groups) != 1 || len(groups[0].rows) != 2 {
					t.Fatalf("groups = %d (rows=%d), want 1 group of 2", len(groups), len(s.Top))
				}
				if got := groups[0].display(0); got != tc.want {
					t.Fatalf("display = %q, want %q", got, tc.want)
				}
			})
		}
	})

	t.Run("reverse rank order keeps base header", func(t *testing.T) {
		rows := []Row{
			{Template: "clips/part-{1}.mp4.srt", Measure: Measure{Count: 10, Size: 5000}},
			{Template: "clips/part-{1}.mp4", Measure: Measure{Count: 10, Size: 1000}},
		}
		groups := TableGroups(rows)
		if len(groups) != 1 || len(groups[0]) != 2 {
			t.Fatalf("groups = %v, want single 2-row group", groups)
		}
		header, labels := groupFolded(rows)
		if header != "clips/part-{1}{suffix}" || !slices.Equal(labels, []string{".mp4.srt", ".mp4"}) {
			t.Fatalf("groupFolded = (%q, %v)", header, labels)
		}
	})

	t.Run("standalone sidecar does not strip", func(t *testing.T) {
		rows := []Row{
			{Template: "clips/part-{1}.mp4.srt", Measure: Measure{Count: 10, Size: 100}},
			{Template: "clips/part-{1}.mkv", Measure: Measure{Count: 10, Size: 5000}},
		}
		groups := TableGroups(rows)
		if len(groups) != 2 {
			t.Fatalf("groups = %v, want 2 separate groups without base .mp4", groups)
		}
	})

	t.Run("primary file with own sidecar stays its own base", func(t *testing.T) {
		rows := []Row{
			{Template: "a/part-{1}.bam", Measure: Measure{Count: 10, Size: 5000}},
			{Template: "a/part-{1}.bam.cram", Measure: Measure{Count: 10, Size: 2000}},
			{Template: "a/part-{1}.bam.bai", Measure: Measure{Count: 10, Size: 200}},
			{Template: "a/part-{1}.bam.cram.crai", Measure: Measure{Count: 10, Size: 100}},
			{Template: "a/part-{1}.bam.bas", Measure: Measure{Count: 10, Size: 10}},
		}
		groups := TableGroups(rows)
		if len(groups) != 2 {
			t.Fatalf("groups = %v, want 2 groups (.bam family and .bam.cram family)", groups)
		}
		var g0, g1 []Row
		for _, idx := range groups[0] {
			g0 = append(g0, rows[idx])
		}
		for _, idx := range groups[1] {
			g1 = append(g1, rows[idx])
		}
		h0, l0 := groupFolded(g0)
		h1, l1 := groupFolded(g1)
		if h0 != "a/part-{1}{suffix}" || !slices.Equal(l0, []string{".bam", ".bam.bai", ".bam.bas"}) {
			t.Fatalf("group 0 = (%q, %v)", h0, l0)
		}
		if h1 != "a/part-{1}.bam{suffix}" || !slices.Equal(l1, []string{".cram", ".cram.crai"}) {
			t.Fatalf("group 1 = (%q, %v)", h1, l1)
		}
	})

	t.Run("overflow group of sidecars computes valid common stem", func(t *testing.T) {
		rows := []Row{
			{Template: "a/part-{1}.a", Measure: Measure{Count: 10, Size: 100}},
			{Template: "a/part-{1}.b", Measure: Measure{Count: 10, Size: 100}},
			{Template: "a/part-{1}.c", Measure: Measure{Count: 10, Size: 100}},
			{Template: "a/part-{1}.d", Measure: Measure{Count: 10, Size: 100}},
			{Template: "a/part-{1}.a.idx", Measure: Measure{Count: 10, Size: 10}},
			{Template: "a/part-{1}.b.idx", Measure: Measure{Count: 10, Size: 10}},
		}
		groups := TableGroups(rows)
		if len(groups) != 2 || len(groups[1]) != 2 {
			t.Fatalf("groups = %v, want 2 groups with 2 overflow sidecars", groups)
		}
		overflow := []Row{rows[groups[1][0]], rows[groups[1][1]]}
		header, labels := groupFolded(overflow)
		if header != "a/part-{1}{suffix}" || !slices.Equal(labels, []string{".a.idx", ".b.idx"}) {
			t.Fatalf("overflow groupFolded = (%q, %v)", header, labels)
		}
		for i, r := range overflow {
			if strings.Replace(header, "{suffix}", labels[i], 1) != r.Display() {
				t.Fatalf("member %d mismatch: %q + %q != %q", i, header, labels[i], r.Display())
			}
		}
	})

	t.Run("unrelated rows return empty from groupFolded", func(t *testing.T) {
		rows := []Row{
			{Template: "a/foo.txt", Measure: Measure{Count: 10}},
			{Template: "b/bar.csv", Measure: Measure{Count: 10}},
		}
		if h, l := groupFolded(rows); h != "" || l != nil {
			t.Fatalf("groupFolded(unrelated) = (%q, %v), want empty", h, l)
		}
	})

	t.Run("duplicate display rows do not collide in TableGroups", func(t *testing.T) {
		rows := []Row{
			{Template: "a/part-{1}.txt", Measure: Measure{Count: 10}},
			{Template: "a/part-{1}.txt", Measure: Measure{Count: 5}},
		}
		if groups := TableGroups(rows); len(groups) != 2 {
			t.Fatalf("duplicate displays merged into %v, want 2 separate groups", groups)
		}
	})

	t.Run("literal suffix directory stays safe", func(t *testing.T) {
		g := group{title: "a/{suffix}/part-{1}{suffix}", suffixes: []string{".mp4", ".mp4.srt"}}
		if got := g.display(0); got != "per suffix: a/{suffix}/part-{1}{.mp4,.mp4.srt}" {
			t.Fatalf("literal {suffix} corrupted: %q", got)
		}
	})

	t.Run("widenSiblingFields widens long and compressed parquet sidecars", func(t *testing.T) {
		var sample sampleHeap
		for _, key := range []string{
			"run-01/part-01.parquet",
			"run-01/part-02.parquet",
			"run-02/part-01.parquet",
			"run-02/part-02.parquet",
			"run-01/part-01.parquet.checksums",
			"run-01/part-02.parquet.checksums",
			"run-01/chunk-01.snappy.parquet",
			"run-01/chunk-02.snappy.parquet",
			"run-02/chunk-01.snappy.parquet",
			"run-02/chunk-02.snappy.parquet",
			"run-01/chunk-01.snappy.parquet.gz",
			"run-01/chunk-02.snappy.parquet.gz",
		} {
			sample = append(sample, sampleItem{x: Example{Key: key, Size: 10}})
		}
		models, _ := discoverRefusing(sample, map[string]bool{}, nil)
		for _, m := range models {
			m.row.Rule = m.predicate()
		}
		widenSiblingFields(models)
		seenChecksum, seenGz := false, false
		for _, m := range models {
			leaf := m.path[len(m.path)-1].Shape
			if strings.HasSuffix(leaf, ".checksums") {
				seenChecksum = true
				if m.row.Rule.Fixed[0] != "" {
					t.Errorf("sidecar %q kept fixed dir guard %q after widening", leaf, m.row.Rule.Fixed[0])
				}
			}
			if strings.HasSuffix(leaf, ".snappy.parquet.gz") {
				seenGz = true
				if m.row.Rule.Fixed[0] != "" {
					t.Errorf("sidecar %q kept fixed dir guard %q after widening", leaf, m.row.Rule.Fixed[0])
				}
			}
		}
		if !seenChecksum || !seenGz {
			t.Fatalf("expected both .checksums (%v) and .snappy.parquet.gz (%v) models", seenChecksum, seenGz)
		}
	})

	t.Run("publishRows never exceeds TemplateMaxRows when sidecar bases are evicted", func(t *testing.T) {
		var rows []Example
		// 4 sidecar families paired with 4 matching-stem bases of lower size.
		// All 4 sidecars join group 0 (hitting the 4-member cap) while their 4
		// bases overflow to group 15 and are evicted by selectGroups. Recomputing
		// TableGroups(r.Top) post-eviction would shatter group 0 into 4 separate
		// groups (18 > TemplateMaxRows).
		for _, ext := range []string{".aa", ".bbb", ".cccc", ".ddddd"} {
			for i := 1; i <= 40; i++ {
				rows = append(rows,
					Example{Key: fmt.Sprintf("shared/item-%02d%s.idx", i, ext), Size: 50000},
					Example{Key: fmt.Sprintf("shared/item-%02d%s", i, ext), Size: 1},
				)
			}
		}
		// 14 distinct root leaf patterns with Count=200 (> 4*40 combined base group)
		// so they outrank the base group while the high-size sidecar group still wins.
		for _, prefix := range []string{
			"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf",
			"hotel", "india", "juliet", "kilo", "lima", "mike", "november",
		} {
			for i := 1; i <= 200; i++ {
				rows = append(rows, Example{Key: fmt.Sprintf("%s-%03d.dat", prefix, i), Size: 300})
			}
		}
		s, err := Compute(context.Background(), fromRows(rows))
		if err != nil {
			t.Fatal(err)
		}
		maxGroup := 0
		for _, row := range s.Top {
			if row.Group > maxGroup {
				maxGroup = row.Group
			}
		}
		if maxGroup > TemplateMaxRows {
			t.Fatalf("published max Row.Group = %d, exceeds TemplateMaxRows (%d)", maxGroup, TemplateMaxRows)
		}
		// Without publishRows keeping selectGroups's assignments, TableGroups(s.Top)
		// shatters the orphaned sidecars past TemplateMaxRows.
		if got := len(TableGroups(s.Top)); got <= TemplateMaxRows {
			t.Fatalf("expected post-eviction TableGroups(s.Top) to exceed %d (proving bases were evicted), got %d: %v", TemplateMaxRows, got, rowTitles(s))
		}
		verifyOracle(t, rows)
	})

	t.Run("checksum sidecar folds with compressed archive", func(t *testing.T) {
		var rows []Example
		for i := 1; i <= 8; i++ {
			base := fmt.Sprintf("releases/app-%02d.tar.gz", i)
			rows = append(rows,
				Example{Key: base, Size: 1000},
				Example{Key: base + ".sha256", Size: 64},
			)
		}
		s := checkedSummary(t, rows)
		if s.Outside.Measure.Count != 0 {
			t.Fatalf("loose count = %d, want 0", s.Outside.Measure.Count)
		}
		groups := TableGroups(s.Top)
		if len(groups) != 1 || len(groups[0]) != 2 {
			t.Fatalf("got %d groups (%v), want 1 group of 2 rows", len(groups), rowTitles(s))
		}
		header, labels := groupFolded(s.Top)
		if header != "releases/app-{01..08}.tar{suffix}" || !slices.Equal(labels, []string{".gz", ".gz.sha256"}) {
			t.Fatalf("groupFolded = (%q, %v), want (%q, [.gz .gz.sha256])", header, labels, "releases/app-{01..08}.tar{suffix}")
		}
		verifyOracle(t, rows)
	})

	t.Run("legacy unfoldable group renders each row with its own measure", func(t *testing.T) {
		rows := []Row{
			{Template: "crawl/wet/part-{1}.warc.wet.gz", Group: 1, Measure: Measure{Count: 3, Size: 300}},
			{Template: "crawl/wat/part-{1}.warc.wat.gz", Group: 1, Measure: Measure{Count: 3, Size: 200}},
			{Template: "crawl/warc/part-{1}.warc.gz", Group: 1, Measure: Measure{Count: 3, Size: 100}},
		}
		groups := tableGroups(rows)
		if len(groups) != 3 {
			t.Fatalf("got %d groups, want 3 separate rows", len(groups))
		}
		for i, want := range rows {
			if groups[i].measure != want.Measure || groups[i].title != want.Display() {
				t.Errorf("group %d = (%q, %+v), want (%q, %+v)", i, groups[i].title, groups[i].measure, want.Display(), want.Measure)
			}
		}
	})
}
