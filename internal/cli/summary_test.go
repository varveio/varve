// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

func TestSummaryTruncated(t *testing.T) {
	measure := func(count, size int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: &size}
	}
	row := apiv1.LayoutRow{
		Template: "ts/{1}.json",
		Fields:   []apiv1.LayoutField{{Placeholder: 1, Type: "iso_timestamp", Min: new("2026-01-01T00:00:00Z"), Max: new("2026-01-03T00:00:00Z")}},
		Matched:  measure(60, 120390180),
		Examples: []string{"ts/2026-01-01T00:00:00Z.json"},
	}
	file := apiv1.LayoutFile{Path: new("dump"), SizeBytes: new(int64(300000000))}
	report := apiv1.PathLayouts{
		Descriptors: apiv1.Measure{FileCount: new(int64(0))},
		Coverage:    apiv1.CoverageTruncated, Subtree: measure(129, 422500000), Direct: measure(69, 302109820), Caps: []string{"sample_limit"}, SampledFileCount: 100,
		Rows: []apiv1.LayoutRow{row}, Covered: row.Matched, Outside: measure(69, 302109820),
		ImmediateFolders: []apiv1.LayoutFolder{{Name: "ts", Subtree: row.Matched, LayoutConfirmed: new(true)}},
		LargestFiles:     []apiv1.LayoutFile{file}, OutsideExamples: []apiv1.LayoutFile{file},
	}
	for _, tc := range []struct {
		name      string
		path      string
		abstained bool
		body      string
		unread    *apiv1.UnreadEntriesOnly
		stderr    string
	}{
		{"rows", "", false, `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  at least 129 files · at least 402.9 MiB
  1 layout holds at least 60 files (47%) · at least 114.8 MiB (28%) · from 100 sampled names
      FILES        SIZE  LAYOUT
        ≥60  ≥114.8 MiB  ts/{2026-01-01T00:00:00Z..2026-01-03T00:00:00Z · endpoints}.json
                         e.g. ts/2026-01-01T00:00:00Z.json
  Outside the layout: at least 69 files · at least 288.1 MiB
`, nil, "warning: the listing is not complete\n"},
		{"folders", "", true, `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  at least 129 files · at least 402.9 MiB
  No layout sums this prefix up. Default shows 0 layout groups.
  No layout sums this up: 1 found · 47% of the files · 28% of the bytes
      FILES        SIZE  FOLDER
        ≥60  ≥114.8 MiB  ts/  · has a layout
  at least 69 files directly in this folder · at least 288.1 MiB
  Largest files: dump (286.1 MiB)
  Next: varve summary archive:ts/
`, nil, "warning: the listing is not complete\n"},
		{"unread entries only", "", false, `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  129 files · 402.9 MiB
  1 layout holds 60 files (47%) · 114.8 MiB (28%) · from 100 sampled names
      FILES        SIZE  LAYOUT
         60   114.8 MiB  ts/{2026-01-01T00:00:00Z..2026-01-03T00:00:00Z · endpoints}.json
                         e.g. ts/2026-01-01T00:00:00Z.json
  Outside the layout: 69 files · 288.1 MiB
`, new(int64(3)), "note: 3 entries could not be read\n"},
		{"unread entries only below inventory root", "nested/", false, `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:nested/  129 files · 402.9 MiB
  1 layout holds 60 files (47%) · 114.8 MiB (28%) · from 100 sampled names
      FILES        SIZE  LAYOUT
         60   114.8 MiB  ts/{2026-01-01T00:00:00Z..2026-01-03T00:00:00Z · endpoints}.json
                         e.g. ts/2026-01-01T00:00:00Z.json
  Outside the layout: 69 files · 288.1 MiB
`, new(int64(3)), "note: 3 entries could not be read in this inventory\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report.Path = tc.path
			report.Abstained = tc.abstained
			report.UnreadEntriesOnly = tc.unread
			var stdout, stderr bytes.Buffer
			cmd := &cobra.Command{}
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			// The rows hold less than half of the files, so they print
			// only when the layouts are asked for.
			cmd.Flags().Bool("layouts", !tc.abstained, "")
			target := "archive:" + tc.path
			if err := (&app{}).writeSummary(cmd, time.Time{}, target, target, &apiv1.GetLayoutsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
				t.Fatal(err)
			}
			if got, want := stdout.String(), tc.body; got != want {
				t.Errorf("stdout:\n%s\nwant:\n%s", got, want)
			}
			if got := stderr.String(); got != tc.stderr {
				t.Errorf("stderr = %q, want %q", got, tc.stderr)
			}
		})
	}
}

func TestSummaryCounterEndpoints(t *testing.T) {
	measure := apiv1.Measure{FileCount: new(int64(2)), SizeBytes: new(int64(20))}
	report := apiv1.PathLayouts{
		Descriptors: apiv1.Measure{FileCount: new(int64(0))},
		Subtree:     measure, Direct: measure, Covered: measure, Outside: apiv1.Measure{FileCount: new(int64(0))}, SampledFileCount: 2,
		Rows: []apiv1.LayoutRow{{
			Template: "chrom{1}", Matched: measure,
			Fields: []apiv1.LayoutField{{Placeholder: 1, Type: "counter", Min: new("11"), Max: new("20")}},
		}},
	}

	var stdout bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&stdout)
	if err := (&app{}).writeSummary(cmd, time.Time{}, "archive:", "archive:", &apiv1.GetLayoutsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
		t.Fatal(err)
	}
	got := stdout.String()
	if !strings.Contains(got, "  chrom{11..20 · endpoints}\n") {
		t.Errorf("counter endpoints incorrect:\n%s", got)
	}
}

func TestSummaryFolderCommand(t *testing.T) {
	for _, tc := range []struct {
		target, prefix, child, want string
		filesystem                  bool
	}{
		{"g1k:", "", "phase1", "varve summary g1k:phase1/", false},
		{"s3://example", "", "phase1", "varve summary s3://example/phase1/", false},
		{"s3://example//./", "/./", "a b", "varve summary 's3://example//./a b/'", false},
		{"g1k:", "", "a\x00b", "This folder contains NUL and cannot be passed as a command-line argument.", false},
		{"archive:pre", "pre", "fix", "varve summary archive:prefix/", false},
		{"archive:pre//", "pre//", "it's", `varve summary 'archive:pre//it'\''s/'`, false},
		{"work:runs", "runs", "raw", "varve summary work:runs/raw/", true},
		{"work:", "", "raw", "varve summary work:raw/", true},
		{"lab/data", "data", "raw", "varve summary lab/data/raw/", true},
	} {
		if got := summaryFolderCommand(tc.target, tc.prefix, tc.child, tc.filesystem); got != tc.want {
			t.Errorf("command = %q, want %q", got, tc.want)
		}
	}
}

// TestSummaryNextCommand: where the answer cannot name every folder, the
// folders the rows leave unexplained are listed, the next command names
// the first, and the command of du lists them all, each as a shell reads
// it.
func TestSummaryNextCommand(t *testing.T) {
	body := []byte(`{"direct":{"file_count":0},"covered":{"file_count":0},"outside":{"file_count":0},"descriptors":{"file_count":0},"path":"a//","caps":["folder_limit"],"subtree":{"file_count":10,"size_bytes":1000},"uncovered_branches":[{"name":"it's here","subtree":{"file_count":3,"size_bytes":100},"covered":{"file_count":1,"size_bytes":10},"unexplained_bytes":90}]}`)
	var report apiv1.PathLayouts
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	response := &apiv1.GetLayoutsResponse{JSON200: &report, Body: body}
	if err := (&app{}).writeSummary(cmd, time.Time{}, "archive:a//", "s3://bucket/a//", response, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"          3       100 B  it's here/",
		"  More than 32 folders here. To list them by size: varve du s3://bucket/a//",
		`  Next: varve summary 's3://bucket/a//it'\''s here/'`,
	} {
		if !slices.Contains(strings.Split(out.String(), "\n"), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

// TestSummaryNextCommandKeepsEndpoint puts a typed --endpoint in the
// commands of the report, as in a step.
func TestSummaryNextCommandKeepsEndpoint(t *testing.T) {
	body := []byte(`{"direct":{"file_count":0},"covered":{"file_count":0},"outside":{"file_count":0},"descriptors":{"file_count":0},"path":"","caps":["folder_limit"],"subtree":{"file_count":10,"size_bytes":1000},"uncovered_branches":[{"name":"raw","subtree":{"file_count":3,"size_bytes":100},"covered":{"file_count":1,"size_bytes":10},"unexplained_bytes":90}]}`)
	var report apiv1.PathLayouts
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	a := &app{}
	cmd.Flags().StringVar(&a.flags.endpoint, "endpoint", "", "")
	if err := cmd.Flags().Set("endpoint", "unix:/run/my varve"); err != nil {
		t.Fatal(err)
	}

	response := &apiv1.GetLayoutsResponse{JSON200: &report, Body: body}
	if err := a.writeSummary(cmd, time.Time{}, "archive:", "archive:", response, false); err != nil {
		t.Fatal(err)
	}
	endpoint := "'unix:/run/my varve'"
	if runtime.GOOS == "windows" {
		endpoint = `"unix:/run/my varve"`
	}
	for _, want := range []string{
		"\n  Next: varve --endpoint " + endpoint + " summary archive:raw/\n",
		" To list them by size: varve --endpoint " + endpoint + " du archive:\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

func TestSummaryFolderCommandControlByte(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires a POSIX shell")
	}
	const child = "a\n$'`b"
	command := summaryFolderCommand("archive:", "", child, false)
	if strings.Contains(command, "\n") {
		t.Fatalf("multiline command: %q", command)
	}
	script := `varve() { printf '%s' "$2"; }; ` + command
	out, err := exec.Command(sh, "-c", script).Output()
	if err != nil || string(out) != "archive:"+child+"/" {
		t.Fatalf("shell read %q, %v", out, err)
	}
}

func TestSummaryNoHeader(t *testing.T) {
	const body = `{"outside":{"file_count":0},"descriptors":{"file_count":0},"subtree":{"file_count":2,"size_bytes":20},"direct":{"file_count":2,"size_bytes":20},"covered":{"file_count":2,"size_bytes":20},"rows":[{"template":"ts/{1}.json","matched":{"file_count":2,"size_bytes":20},"examples":["ts/01.json"]}]}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"inv_d6jf8q0fctc5g3p2m7k0"}`)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/layouts": {ok(body)},
		"POST /api/v1/paths/query":                            {ok(`{"items":[],"next_cursor":null,"total":0}`)},
	})

	const header = "template\tfile_count\tsize_bytes\texample\tunsized_files\tallocated_bytes\n"
	const row = "ts/{1}.json\t2\t20\tts/01.json\t0\t\\N\n"
	runAgainst(t, server, "summary", "archive:", "-o", "tsv").check(t, commandRun{stdout: header + row})
	runAgainst(t, server, "summary", "archive:", "-o", "tsv", "--no-header").check(t, commandRun{stdout: row})

	table := runAgainst(t, server, "summary", "archive:", "-o", "table")
	if table.exit != 0 || !strings.HasPrefix(table.stdout, withInventoryAge("Inventory as of 0001-01-01 00:00 UTC · @AGE@\narchive:", table.stdout)) {
		t.Fatalf("summary table report = %+v, want a successful report starting with its source line, then archive:", table)
	}
	runAgainst(t, server, "summary", "archive:", "-o", "table", "--no-header").check(t, table)
}

// TestSummaryTimeLimit prints LAYOUTS_TIME_LIMIT with its limit, the
// entries read as a lower bound of what the prefix holds, and two ways on;
// with -o json it is the error as the operation answered it.
func TestSummaryTimeLimit(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	limit := refusal(http.StatusUnprocessableEntity, "LAYOUTS_TIME_LIMIT", `{"entries_read": 21000000, "limit_seconds": 30}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/layouts": {limit},
	})

	runAgainst(t, server, "summary", "archive:lake/").check(t, commandRun{
		stderr: "error: summary exceeded 30 seconds: archive:lake/ holds at least 21,000,000 entries\n" +
			"  to see its folders by size: varve du archive:lake/ --depth 1\n" +
			"  to summarize one folder of it: varve summary archive:lake/FOLDER/\n",
		exit: 1,
	})

	run := runAgainst(t, server, "summary", "archive:lake/", "-o", "json")
	var answer struct {
		Error apiv1.ErrorBody `json:"error"`
	}
	if err := json.Unmarshal([]byte(run.stderr), &answer); err != nil || run.exit != 1 || run.stdout != "" {
		t.Fatalf("json run = %+v: %v", run, err)
	}
	if answer.Error.Code != "LAYOUTS_TIME_LIMIT" || answer.Error.Message != "the server's own words" || answer.Error.Details["entries_read"] != float64(21000000) || answer.Error.Details["limit_seconds"] != float64(30) {
		t.Fatalf("json error = %+v", answer.Error)
	}
}

// TestSummaryRowLimit prints LAYOUTS_ROW_LIMIT with its limit and the same
// two ways on as LAYOUTS_TIME_LIMIT.
func TestSummaryRowLimit(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	limit := refusal(http.StatusUnprocessableEntity, "LAYOUTS_ROW_LIMIT", `{"entries_read": 1000001, "limit_rows": 1000000}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/layouts": {limit},
	})

	runAgainst(t, server, "summary", "archive:lake/").check(t, commandRun{
		stderr: "error: summary reads at most 1,000,000 entries: archive:lake/ holds more\n" +
			"  to see its folders by size: varve du archive:lake/ --depth 1\n" +
			"  to summarize one folder of it: varve summary archive:lake/FOLDER/\n",
		exit: 1,
	})
}

// TestSummaryTimeLimitMappedLocal prints the du step of LAYOUTS_TIME_LIMIT
// for a local path that VARVE_PATH_MAP maps to a Bucket with the path as it
// was typed, and the folder step under the Bucket address it maps to.
func TestSummaryTimeLimitMappedLocal(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	local := filepath.Join(t.TempDir(), "lake")
	t.Setenv("VARVE_PATH_MAP", local+"=archive:lake/")
	limit := refusal(http.StatusUnprocessableEntity, "LAYOUTS_TIME_LIMIT", `{"entries_read": 21000000, "limit_seconds": 30}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/layouts": {limit},
	})

	runAgainst(t, server, "summary", local).check(t, commandRun{
		stderr: "error: summary exceeded 30 seconds: archive:lake/ holds at least 21,000,000 entries\n" +
			"  to see its folders by size: " + commandLine(programName+" du", local, "--depth", "1") + "\n" +
			"  to summarize one folder of it: varve summary archive:lake/FOLDER/\n",
		exit: 1,
	})
}

// TestSummaryTimeLimitStepsQuoteAlike prints the folder step of
// LAYOUTS_TIME_LIMIT as every other step is printed, for the shell of this
// platform, here for a prefix with a control byte.
func TestSummaryTimeLimitStepsQuoteAlike(t *testing.T) {
	details := failureDetails{"entries_read": float64(3), "limit_seconds": float64(30)}
	text := summaryLimitText(apierr.CodeLayoutsTimeLimit, details, "archive:la\x01ke/", "archive:la\x01ke/", "archive:la\x01ke/", "la\x01ke/", false)

	want := commandLine(programName+" summary", "archive:la\x01ke/FOLDER/")
	if got := text.steps[1].text; got != want {
		t.Fatalf("folder step = %q, want %q", got, want)
	}
}

// TestSummaryTimeLimitStepsOfADashTarget: both steps of LAYOUTS_TIME_LIMIT
// for a target that begins with a dash put it after "--", so neither is
// read as flags when pasted.
func TestSummaryTimeLimitStepsOfADashTarget(t *testing.T) {
	details := failureDetails{"entries_read": float64(3), "limit_seconds": float64(30)}
	text := summaryLimitText(apierr.CodeLayoutsTimeLimit, details, "home:/srv/-data/", "-data", "-data", "/srv/-data/", true)

	for index, want := range []string{"varve du --depth 1 -- -data", "varve summary -- -data/FOLDER/"} {
		if got := text.steps[index].text; got != want {
			t.Errorf("step %d = %q, want %q", index, got, want)
		}
	}
}

// TestSummaryGroupsFromAnswer prints the groups the answer gives: rows of one
// group share a line, and rows the answer keeps apart stay apart, whatever
// their templates.
func TestSummaryGroupsFromAnswer(t *testing.T) {
	measure := func(count, size int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: &size}
	}
	rows := []apiv1.LayoutRow{
		{Template: "reads/sample.bam", Group: 1, Matched: measure(6, 5400), Examples: []string{"reads/sample.bam"}},
		{Template: "reads/sample.bam.bai", Group: 1, Matched: measure(6, 540), Examples: []string{"reads/sample.bam.bai"}},
	}
	report := apiv1.PathLayouts{Descriptors: apiv1.Measure{FileCount: new(int64(0))}, Subtree: measure(12, 5940), Direct: measure(12, 5940), Covered: measure(12, 5940), Outside: measure(0, 0), SampledFileCount: 12, Rows: rows}
	print := func() string {
		var stdout bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&stdout)
		if err := (&app{}).writeSummary(cmd, time.Time{}, "archive:", "archive:", &apiv1.GetLayoutsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
			t.Fatal(err)
		}
		return stdout.String()
	}

	const wantFolded = `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  12 files · 5.8 KiB
  1 layout holds 12 files (100%) · 5.8 KiB (100%) · from 12 sampled names
      FILES        SIZE  LAYOUT
         12     5.8 KiB  per suffix: reads/sample{.bam,.bam.bai}
                .bam 6 files · 5.3 KiB | .bam.bai 6 files · 540 B
                         e.g. reads/sample.bam
  Outside the layout: 0 files · 0 B
`
	if got := print(); got != wantFolded {
		t.Errorf("grouped stdout = %q, want %q", got, wantFolded)
	}

	rows[1].Group = 2
	const wantApart = `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  12 files · 5.8 KiB
  2 layouts hold 12 files (100%) · 5.8 KiB (100%) · from 12 sampled names
      FILES        SIZE  LAYOUT
          6     5.3 KiB  reads/sample.bam
                         e.g. reads/sample.bam
          6       540 B  reads/sample.bam.bai
  Outside all 2 layouts: 0 files · 0 B
`
	if got := print(); got != wantApart {
		t.Errorf("separate stdout = %q, want %q", got, wantApart)
	}
}

// TestSummaryAddsKnownSizes prints a group's size as the sum of the sizes
// its rows know, and one note of the files the sizes leave out; with a file
// left out, no file is said to hold a share of the bytes.
func TestSummaryAddsKnownSizes(t *testing.T) {
	measure := func(count int64, size *int64, unsized int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: size, UnsizedFiles: unsized}
	}
	rows := []apiv1.LayoutRow{
		{Template: "reads/sample.bam", Group: 1, Matched: measure(1, new(int64(5400)), 0), Examples: []string{"reads/sample.bam"}},
		{Template: "reads/sample.bam.bai", Group: 1, Matched: measure(1, nil, 1), Examples: []string{"reads/sample.bam.bai"}},
	}
	largest := []apiv1.LayoutFile{{Path: new("reads/sample.bam"), SizeBytes: new(int64(5400))}}
	report := apiv1.PathLayouts{Descriptors: measure(0, new(int64(0)), 0), Subtree: measure(2, new(int64(5400)), 1), Direct: measure(2, new(int64(5400)), 1), Covered: measure(2, new(int64(5400)), 1),
		Outside: measure(0, new(int64(0)), 0), SampledFileCount: 2, Rows: rows, LargestFiles: largest}
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	if err := (&app{}).writeSummary(cmd, time.Time{}, "archive:", "archive:", &apiv1.GetLayoutsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
		t.Fatal(err)
	}

	const want = `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  2 files · 5.3 KiB
  1 layout holds 2 files (100%) · 5.3 KiB (100%) · from 2 sampled names
      FILES        SIZE  LAYOUT
          2     5.3 KiB  per suffix: reads/sample{.bam,.bam.bai}
                .bam 1 file · 5.3 KiB | .bam.bai 1 file · unknown
                         e.g. reads/sample.bam
  Outside the layout: 0 files · 0 B
`
	if got := stdout.String(); got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if got, want := stderr.String(), "note: 1 file under archive: has no recorded length and is not in the sizes\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

// TestSummaryFilesystemPrintsSpaceOnDisk prints a Filesystem's sizes as the
// space on disk, says so after the first line's size and in the column's
// head, prints the space of the folders and other entries on a line of its
// own, says once how many entries have none recorded, and appends the space
// on disk to each row of the TSV.
func TestSummaryFilesystemPrintsSpaceOnDisk(t *testing.T) {
	measure := func(count, length, allocated, unmeasured int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: new(length), AllocatedBytes: new(allocated), UnmeasuredEntries: unmeasured}
	}
	rows := []apiv1.LayoutRow{{Template: "run-{1}.bin", Group: 1, Matched: measure(3, 30, 12288, 0), Examples: []string{"run-01.bin"}}}
	largest := []apiv1.LayoutFile{{Path: new("run-03.bin"), SizeBytes: new(int64(10)), AllocatedBytes: new(int64(4096))}}
	report := apiv1.PathLayouts{StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Descriptors: measure(0, 0, 0, 0), Subtree: measure(4, 1<<30, 20480, 1), Direct: measure(4, 1<<30, 20480, 1), Covered: measure(3, 30, 12288, 0),
		Outside: measure(1, 1<<30, 0, 1), OtherEntries: new(measure(0, 0, 8192, 0)), SampledFileCount: 4, Rows: rows, LargestFiles: largest}
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	if err := (&app{}).writeSummary(cmd, time.Time{}, "work:", "work:", &apiv1.GetLayoutsResponse{JSON200: &report, Body: []byte(`{}`)}, true); err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(stdout.String(), "\n")
	if got, want := lines[1], "work:  4 files · 20.0 KiB on disk"; got != want {
		t.Errorf("header = %q, want %q", got, want)
	}
	if want := "  Folders and other entries: 8.0 KiB on disk"; !slices.Contains(lines, want) {
		t.Errorf("stdout has no line %q:\n%s", want, stdout.String())
	}
	if want := "      FILES     ON DISK  LAYOUT"; !slices.Contains(lines, want) {
		t.Errorf("stdout has no line %q:\n%s", want, stdout.String())
	}
	if got, want := stderr.String(), "note: 1 entry under work: has no recorded space on disk and is not in the sizes\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}

	var tsv bytes.Buffer
	if err := writeSummaryTSV(&tsv, &report, true); err != nil {
		t.Fatal(err)
	}
	if got, want := tsv.String(), "run-{1}.bin\t3\t30\trun-01.bin\t0\t12288\n"; got != want {
		t.Errorf("tsv = %q, want %q", got, want)
	}
}

// TestSummarySpaceKnownUnknownOrPart reads a Filesystem's space as known,
// unknown or partly known by its null alone, whatever its file count: a
// folder of one file of unknown space has its own blocks known.
func TestSummarySpaceKnownUnknownOrPart(t *testing.T) {
	for _, tc := range []struct {
		allocated  *int64
		files      int64
		unmeasured int64
		sizeless   bool
	}{
		{new(int64(4096)), 1, 0, false},
		{new(int64(4096)), 1, 1, false},
		{nil, 1, 2, true},
		{new(int64(0)), 0, 0, false},
	} {
		got := tableMeasure(apiv1.Measure{FileCount: &tc.files, AllocatedBytes: tc.allocated, UnmeasuredEntries: tc.unmeasured}, true)
		if got.Sizeless() != tc.sizeless {
			t.Errorf("%+v: sizeless %t, want %t", got, got.Sizeless(), tc.sizeless)
		}
	}
}

// TestSummaryAllNamesUnknownSpaceOnDisk names the share that --all cannot
// give on a Filesystem whose files have known lengths and no recorded space
// on disk: that of the space on disk, not of the lengths.
func TestSummaryAllNamesUnknownSpaceOnDisk(t *testing.T) {
	measure := func(count, length int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: new(length), UnmeasuredEntries: count}
	}
	rows := []apiv1.LayoutRow{{Template: "run-{1}.bin", Group: 1, Matched: measure(3, 30), Examples: []string{"run-01.bin"}}}
	report := apiv1.PathLayouts{StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Descriptors: measure(0, 0), Subtree: measure(3, 30), Direct: measure(3, 30), Covered: measure(3, 30),
		Outside: measure(0, 0), SampledFileCount: 3, Rows: rows}
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.Flags().Bool("all", true, "")
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	if err := (&app{}).writeSummary(cmd, time.Time{}, "work:", "work:", &apiv1.GetLayoutsResponse{JSON200: &report, Body: []byte(`{}`)}, true); err != nil {
		t.Fatal(err)
	}

	if out := stdout.String(); !strings.Contains(out, "(an unknown share of space on disk)") || strings.Contains(out, "logical bytes") {
		t.Errorf("stdout names the wrong unknown share:\n%s", out)
	}
}

func TestSummaryRejectsNullFileCount(t *testing.T) {
	body := `{"subtree":{"file_count":null},"covered":{"file_count":0},"outside":{"file_count":0},"descriptors":{"file_count":0}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/layouts": {ok(body)},
	})
	runAgainst(t, server, "summary", "archive:").check(t, commandRun{
		exit: 1, stderr: "error: summary response contains a null file count\n  this is a fault in varve; --verbose shows the request\n  report it with varve version output at https://github.com/varveio/varve/issues\n",
	})
}

func TestSummaryNoInventoryOnAnotherMachine(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const filesystem = `{"id":"` + id + `","slug":"work","kind":"filesystem","live_listing":true,"settings":{"machine_id":"mch_d6jc2rofctc5g3p2m7f0","path":"/mnt/work"}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/work":               {ok(filesystem)},
		"GET /api/v1/storage/" + id:              {ok(filesystem)},
		"GET /api/v1/record":                     {ok(`{"own_machine":{"id":"mch_d6jc2rofctc5g3p2m7hg"}}`)},
		"GET /api/v1/storage/" + id + "/layouts": {{status: http.StatusConflict, body: `{"error":{"code":"ON_OTHER_MACHINE","message":"filesystem is on another machine","details":{"machine":"other","storage_id":"` + id + `"},"request_id":null}}`}},
	})
	runAgainst(t, server, "summary", "work:").check(t, commandRun{exit: 1, stderr: "error: work is a disk of the machine other, not of the one this record is on\n  to read it live: run the command on other\n"})
}

// TestSummaryRelativePathField prints a repeated-folder row's relative path
// field by its count of paths, past the cap as a lower bound, and a
// key=value member by its values.
func TestSummaryRelativePathField(t *testing.T) {
	measure := func(count, size int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: &size}
	}
	field := func(placeholder int, typ apiv1.LayoutFieldType, top ...string) apiv1.LayoutField {
		f := apiv1.LayoutField{Placeholder: placeholder, Type: typ, Distinct: new(len(top)), TopValues: []apiv1.LayoutFieldValue{}}
		for _, v := range top {
			f.TopValues = append(f.TopValues, apiv1.LayoutFieldValue{Value: v, FileCount: 16})
		}
		return f
	}
	paths := field(2, apiv1.LayoutFieldTypeRelativePath)
	paths.Distinct, paths.DistinctMoreThan = nil, new(256)
	day := field(1, apiv1.LayoutFieldTypeVar, "2026-11-24", "2026-11-25")
	day.Name = new("day")
	reports := field(2, apiv1.LayoutFieldTypeRelativePath)
	reports.Distinct = new(16)
	rows := []apiv1.LayoutRow{
		{Template: "runs/{1}/qc/{2}", Group: 1, Matched: measure(258, 2580), Examples: []string{"runs/run-alpha/qc//run-alpha.aaaa.log"},
			Fields: []apiv1.LayoutField{field(1, apiv1.LayoutFieldTypeVar, "run-alpha", "run-beta"), paths}},
		{Template: "days/day={1}/{2}", Group: 2, Matched: measure(32, 320), Examples: []string{"days/day=2026-11-24/aaaa_report.adww"},
			Fields: []apiv1.LayoutField{day, reports}},
	}
	report := apiv1.PathLayouts{Descriptors: apiv1.Measure{FileCount: new(int64(0))}, Subtree: measure(290, 2900), Direct: measure(290, 2900), Covered: measure(290, 2900), Outside: measure(0, 0), SampledFileCount: 290, Rows: rows}
	var stdout bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&stdout)
	if err := (&app{}).writeSummary(cmd, time.Time{}, "archive:", "archive:", &apiv1.GetLayoutsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  runs/{run-alpha,run-beta}/qc/{>256 paths}\n", "  days/day={2026-11-24,2026-11-25}/{16 paths}\n"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout = %q, want a line ending %q", stdout.String(), want)
		}
	}
}
