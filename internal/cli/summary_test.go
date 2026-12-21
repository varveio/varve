// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	row := apiv1.PathPatternRow{
		Pattern:  "ts/{1}.json",
		Fields:   []apiv1.PathPatternField{{Placeholder: 1, Type: "iso_timestamp", Min: new("2026-01-01T00:00:00Z"), Max: new("2026-01-03T00:00:00Z")}},
		Matched:  measure(60, 120390180),
		Examples: []string{"ts/2026-01-01T00:00:00Z.json"},
	}
	file := apiv1.PathPatternFile{Path: new("dump"), SizeBytes: new(int64(300000000))}
	report := apiv1.PathPatterns{
		Descriptors: apiv1.Measure{FileCount: new(int64(0))},
		Coverage:    apiv1.CoverageTruncated, Subtree: measure(129, 422500000), Direct: measure(69, 302109820), Caps: []string{"sample_limit"}, SampledFileCount: 100,
		Rows: []apiv1.PathPatternRow{row}, Covered: row.Matched, Outside: measure(69, 302109820),
		ImmediateFolders: []apiv1.PathPatternFolder{{Name: "ts", Subtree: row.Matched, PatternConfirmed: new(true)}},
		LargestFiles:     []apiv1.PathPatternFile{file}, OutsideExamples: []apiv1.PathPatternFile{file},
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
  1 pattern holds at least 60 files (47%) · at least 114.8 MiB (28%) · from 100 sampled names
      FILES        SIZE  PATTERN
        ≥60  ≥114.8 MiB  ts/{2026-01-01T00:00:00Z..2026-01-03T00:00:00Z · endpoints}.json
                         e.g. ts/2026-01-01T00:00:00Z.json
  Outside the pattern: at least 69 files · at least 288.1 MiB
`, nil, "warning: the listing is not complete\n"},
		{"folders", "", true, `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  at least 129 files · at least 402.9 MiB
  No pattern sums this prefix up. Default shows 0 pattern groups.
  No pattern sums this up: 1 found · 47% of the files · 28% of the bytes
      FILES        SIZE  FOLDER
        ≥60  ≥114.8 MiB  ts/  · has a pattern
  at least 69 files directly in this folder · at least 288.1 MiB
  Largest files: dump (286.1 MiB)
  Next: varve summary archive:ts/
`, nil, "warning: the listing is not complete\n"},
		{"unread entries only", "", false, `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  129 files · 402.9 MiB
  1 pattern holds 60 files (47%) · 114.8 MiB (28%) · from 100 sampled names
      FILES        SIZE  PATTERN
         60   114.8 MiB  ts/{2026-01-01T00:00:00Z..2026-01-03T00:00:00Z · endpoints}.json
                         e.g. ts/2026-01-01T00:00:00Z.json
  Outside the pattern: 69 files · 288.1 MiB
`, new(int64(3)), "note: 3 entries could not be read\n"},
		{"unread entries only below inventory root", "nested/", false, `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:nested/  129 files · 402.9 MiB
  1 pattern holds 60 files (47%) · 114.8 MiB (28%) · from 100 sampled names
      FILES        SIZE  PATTERN
         60   114.8 MiB  ts/{2026-01-01T00:00:00Z..2026-01-03T00:00:00Z · endpoints}.json
                         e.g. ts/2026-01-01T00:00:00Z.json
  Outside the pattern: 69 files · 288.1 MiB
`, new(int64(3)), "note: 3 entries could not be read in this inventory\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report.Path = tc.path
			report.Abstained = &tc.abstained
			report.UnreadEntriesOnly = tc.unread
			var stdout, stderr bytes.Buffer
			cmd := &cobra.Command{}
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			// The rows hold less than half of the files, so they print
			// only when the patterns are asked for.
			cmd.Flags().Bool("patterns", !tc.abstained, "")
			target := "archive:" + tc.path
			if err := (&app{}).writeSummary(cmd, time.Time{}, target, target, "", &apiv1.GetPathPatternsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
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
	report := apiv1.PathPatterns{
		Descriptors: apiv1.Measure{FileCount: new(int64(0))},
		Subtree:     measure, Direct: measure, Covered: measure, Outside: apiv1.Measure{FileCount: new(int64(0))}, SampledFileCount: 2,
		Rows: []apiv1.PathPatternRow{{
			Pattern: "chrom{1}", Matched: measure,
			Fields: []apiv1.PathPatternField{{Placeholder: 1, Type: "counter", Min: new("11"), Max: new("20")}},
		}},
	}

	var stdout bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&stdout)
	if err := (&app{}).writeSummary(cmd, time.Time{}, "archive:", "archive:", "", &apiv1.GetPathPatternsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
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
		{"-data", "data", "raw", "varve summary -- -data/raw/", true},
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
	var report apiv1.PathPatterns
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	response := &apiv1.GetPathPatternsResponse{JSON200: &report, Body: body}
	if err := (&app{}).writeSummary(cmd, time.Time{}, "archive:a//", "s3://bucket/a//", "", response, false); err != nil {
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
	var report apiv1.PathPatterns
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

	response := &apiv1.GetPathPatternsResponse{JSON200: &report, Body: body}
	if err := a.writeSummary(cmd, time.Time{}, "archive:", "archive:", "", response, false); err != nil {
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

func TestSummaryLiveFolderCommands(t *testing.T) {
	const report = `{"path":"public/","direct":{"file_count":0},"covered":{"file_count":0},"outside":{"file_count":10},"descriptors":{"file_count":0},
		"coverage":"full","abstained":true,"caps":["folder_limit"],"subtree":{"file_count":10,"size_bytes":1000},
		"immediate_folders":[{"name":"raw","subtree":{"file_count":3,"size_bytes":100}}]}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage":                                       {ok(`{"items":[],"next_cursor":null,"total":0}`)},
		"GET /api/v1/public-bucket/path-patterns":                   {ok(report)},
		"GET /api/v1/storage/archive":                               {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `","live_listing":true}`)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {ok(report)},
	})
	for _, tc := range []struct{ target, flags string }{
		{"archive:public/", "--live"},
		{"s3://example-public/public/", "--anonymous --s3-region eu-west-1 --max-duration 3s"},
	} {
		got := runAgainst(t, server, append([]string{"summary", tc.target, "--all", "--folders"}, strings.Fields(tc.flags)...)...)
		if got.exit != 0 || !strings.Contains(got.stdout, "Next: varve summary "+tc.flags+" "+tc.target+"raw/\n") ||
			!strings.Contains(got.stdout, "To list them by size: varve du "+tc.flags+" "+tc.target+"\n") {
			t.Errorf("%s: expected both commands to keep %q, got %+v", tc.target, tc.flags, got)
		}
	}
}

// A live read that the time limit stops suggests its two steps on the
// same live source.
func TestSummaryLiveTimeLimitSteps(t *testing.T) {
	limit := refusal(http.StatusUnprocessableEntity, "PATH_PATTERNS_TIME_LIMIT", `{"entries_read": 21000000, "limit_seconds": 30}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage":                                       {ok(`{"items":[],"next_cursor":null,"total":0}`)},
		"GET /api/v1/public-bucket/path-patterns":                   {limit},
		"GET /api/v1/storage/archive":                               {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `","live_listing":true}`)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {limit},
	})
	for _, tc := range []struct{ target, flags string }{
		{"archive:public/", "--live"},
		{"s3://example-public/public/", "--anonymous --s3-region eu-west-1 --max-duration 3s"},
	} {
		got := runAgainst(t, server, append([]string{"summary", tc.target}, strings.Fields(tc.flags)...)...)
		if got.exit != 1 || !strings.Contains(got.stderr, "  to see its folders by size: varve du "+tc.flags+" "+tc.target+" --depth 1\n") ||
			!strings.Contains(got.stderr, "  to summarize one folder of it: varve summary "+tc.flags+" "+tc.target+"FOLDER/\n") {
			t.Errorf("%s: expected both steps to keep %q, got %+v", tc.target, tc.flags, got)
		}
	}
}

// A Bucket with no inventory selected is read live without a source flag;
// the suggested commands read it live too.
func TestSummaryImplicitLiveSteps(t *testing.T) {
	const report = `{"path":"public/","direct":{"file_count":0},"covered":{"file_count":0},"outside":{"file_count":10},"descriptors":{"file_count":0},
		"coverage":"full","abstained":true,"caps":["folder_limit"],"subtree":{"file_count":10,"size_bytes":1000},
		"immediate_folders":[{"name":"raw","subtree":{"file_count":3,"size_bytes":100}}]}`
	archive := strings.TrimSuffix(standInArchive, "}") + `,"live_listing":true}`
	limit := refusal(http.StatusUnprocessableEntity, "PATH_PATTERNS_TIME_LIMIT", `{"entries_read": 21000000, "limit_seconds": 30}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                               {ok(archive), ok(archive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {ok(report), limit},
	})
	got := runAgainst(t, server, "summary", "archive:public/", "--all", "--folders")
	if got.exit != 0 || !strings.Contains(got.stdout, "Next: varve summary --live archive:public/raw/\n") ||
		!strings.Contains(got.stdout, "To list them by size: varve du --live archive:public/\n") {
		t.Errorf("report: %+v", got)
	}
	got = runAgainst(t, server, "summary", "archive:public/")
	if got.exit != 1 || !strings.Contains(got.stderr, "  to see its folders by size: varve du --live archive:public/ --depth 1\n") ||
		!strings.Contains(got.stderr, "  to summarize one folder of it: varve summary --live archive:public/FOLDER/\n") {
		t.Errorf("time limit: %+v", got)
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
	const body = `{"outside":{"file_count":0},"descriptors":{"file_count":0},"subtree":{"file_count":2,"size_bytes":20},"direct":{"file_count":2,"size_bytes":20},"covered":{"file_count":2,"size_bytes":20},"rows":[{"pattern":"ts/{1}.json","matched":{"file_count":2,"size_bytes":20},"examples":["ts/01.json"]}]}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                               {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"inv_d6jf8q0fctc5g3p2m7k0"}`)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {ok(body)},
		"POST /api/v1/paths/query":                                  {ok(`{"items":[],"next_cursor":null,"total":0}`)},
	})

	const header = "pattern\tfile_count\tsize_bytes\texample\tunsized_files\tallocated_bytes\n"
	const row = "ts/{1}.json\t2\t20\tts/01.json\t0\t\\N\n"
	runAgainst(t, server, "summary", "archive:", "-o", "tsv").check(t, commandRun{stdout: header + row})
	runAgainst(t, server, "summary", "archive:", "-o", "tsv", "--no-header").check(t, commandRun{stdout: row})

	table := runAgainst(t, server, "summary", "archive:", "-o", "table")
	if table.exit != 0 || !strings.HasPrefix(table.stdout, withInventoryAge("Inventory as of 0001-01-01 00:00 UTC · @AGE@\narchive:", table.stdout)) {
		t.Fatalf("summary table report = %+v, want a successful report starting with its source line, then archive:", table)
	}
	runAgainst(t, server, "summary", "archive:", "-o", "table", "--no-header").check(t, table)
}

// standInInventoried is the stand-in Bucket with an inventory in use, so
// that a summary of it reads the inventory.
var standInInventoried = strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`

// TestSummaryTimeLimit prints PATH_PATTERNS_TIME_LIMIT with its limit, the
// entries read as a lower bound of what the prefix holds, and two ways on;
// with -o json it is the error as the operation answered it.
func TestSummaryTimeLimit(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	limit := refusal(http.StatusUnprocessableEntity, "PATH_PATTERNS_TIME_LIMIT", `{"entries_read": 21000000, "limit_seconds": 30}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                               {ok(standInInventoried)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {limit},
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
	if answer.Error.Code != "PATH_PATTERNS_TIME_LIMIT" || answer.Error.Message != "the server's own words" || answer.Error.Details["entries_read"] != float64(21000000) || answer.Error.Details["limit_seconds"] != float64(30) {
		t.Fatalf("json error = %+v", answer.Error)
	}
}

// TestSummaryRowLimit prints PATH_PATTERNS_READ_LIMIT with its limit and the same
// two ways on as PATH_PATTERNS_TIME_LIMIT.
func TestSummaryRowLimit(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	limit := refusal(http.StatusUnprocessableEntity, "PATH_PATTERNS_READ_LIMIT", `{"entries_read": 1000001, "limit_entries": 1000000}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                               {ok(standInInventoried)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {limit},
	})

	runAgainst(t, server, "summary", "archive:lake/").check(t, commandRun{
		stderr: "error: summary reads at most 1,000,000 entries: archive:lake/ holds more\n" +
			"  to see its folders by size: varve du archive:lake/ --depth 1\n" +
			"  to summarize one folder of it: varve summary archive:lake/FOLDER/\n",
		exit: 1,
	})
}

// TestSummaryLargePath prints PATH_PATTERNS_READ_LIMIT with a reason, a
// path of a Bucket not read on request, with its count, or without one,
// the step that reads it anyway and the step that stores its patterns by
// the reason; --read-large sends read_large, and is refused with --live
// and where no inventory is in use.
func TestSummaryLargePath(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	archive := `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket", "inventory_id": "` + standInInventoryID + `"}`
	for _, tc := range []struct {
		details, sentence, step string
	}{
		{`{"entries_read": 0, "limit_entries": 1000000, "file_count": 2345678, "reason": "not_registered"}`,
			"summary does not read archive:lake/ on request: it holds 2,345,678 objects, more than 1,000,000",
			"  to store its patterns: varve inventory analyze archive\n" +
				"  if they are still not stored: varve register archive:lake/\n"},
		{`{"entries_read": 0, "limit_entries": 1000000, "file_count": 2345678, "reason": "not_analyzed"}`,
			"summary does not read archive:lake/ on request: it holds 2,345,678 objects, more than 1,000,000",
			"  to store its patterns: varve inventory analyze archive\n"},
		{`{"entries_read": 0, "limit_entries": 1000000, "file_count": 2345678, "reason": "prefix_listing"}`,
			"summary does not read archive:lake/ on request: it holds 2,345,678 objects, more than 1,000,000",
			"  to list what it holds, a page at a time: varve ls archive:lake/\n"},
		{`{"entries_read": 0, "limit_entries": 1000000, "file_count": 2345678, "reason": "a_later_reason"}`,
			"summary does not read archive:lake/ on request: it holds 2,345,678 objects, more than 1,000,000",
			""},
	} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":                               {ok(archive)},
			"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {refusal(http.StatusUnprocessableEntity, "PATH_PATTERNS_READ_LIMIT", tc.details)},
		})
		runAgainst(t, server, "summary", "archive:lake/").check(t, commandRun{
			stderr: "error: " + tc.sentence + "\n" +
				"  to read it anyway, within 30 seconds: varve summary archive:lake/ --read-large\n" + tc.step,
			exit: 1,
		})
	}

	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                               {ok(archive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {refusal(http.StatusUnprocessableEntity, "PATH_PATTERNS_TIME_LIMIT", `{"entries_read": 21000000, "limit_seconds": 30}`)},
	})
	runAgainst(t, server, "summary", "archive:lake/", "--read-large").check(t, commandRun{
		stderr: "error: summary exceeded 30 seconds: archive:lake/ holds at least 21,000,000 entries\n" +
			"  to see its folders by size: varve du archive:lake/ --depth 1\n" +
			"  to summarize one folder of it: varve summary archive:lake/FOLDER/\n",
		exit: 1,
	})
	if sent := stand.sent[len(stand.sent)-1]; !strings.Contains(sent.query, "read_large=true") {
		t.Errorf("--read-large sent %q", sent.query)
	}
	if run := runAgainst(t, server, "summary", "archive:lake/", "--read-large", "--live"); run.exit != 2 || !strings.Contains(run.stderr, "--read-large and --live cannot be used together") {
		t.Errorf("--read-large --live = %+v", run)
	}
	if run := runAgainst(t, server, "summary", "archive:lake/", "--read-large", "--anonymous"); run.exit != 2 || !strings.Contains(run.stderr, "--read-large and --anonymous cannot be used together") {
		t.Errorf("--read-large --anonymous = %+v", run)
	}

	none, _ := serveRoutes(t, map[string][]standInAnswer{"GET /api/v1/storage/archive": {ok(standInArchive)}})
	if run := runAgainst(t, none, "summary", "archive:lake/", "--read-large"); run.exit != 2 || !strings.HasPrefix(run.stderr, "error: --read-large reads the inventory in use\n") {
		t.Errorf("--read-large with no inventory in use = %+v", run)
	}
}

// TestSummaryLargePathSteps leaves out the steps that write the record for
// a read-only server, and every step for a typed target that names a
// secret, as the other summary limits do.
func TestSummaryLargePathSteps(t *testing.T) {
	details := failureDetails{"entries_read": float64(0), "limit_entries": float64(1000000), "file_count": float64(2345678), "reason": "not_registered"}
	text := summaryLargeText(details, "archive:lake/", "archive:lake/", "archive", true)
	if len(text.steps) != 1 || !strings.HasSuffix(text.steps[0].text, "--read-large") {
		t.Errorf("read-only steps = %+v", text.steps)
	}
	secret := summaryLargeText(details, "s3://[redacted]@bucket/lake/", "s3://key:secret@bucket/lake/", "archive", false)
	if len(secret.steps) != 0 || strings.Contains(secret.sentence, "secret") {
		t.Errorf("secret target = %+v", secret)
	}

	// A target that begins with a dash follows every flag, after "--".
	dash := summaryLargeText(details, "-lake/", "-lake/", "archive", false)
	var lines []string
	for _, step := range dash.steps {
		lines = append(lines, step.text)
	}
	if want := []string{"varve summary --read-large -- -lake/", "varve inventory analyze archive", "varve register -- -lake/"}; !slices.Equal(lines, want) {
		t.Errorf("steps of a dash target = %q, want %q", lines, want)
	}
}

// TestSummaryReadStopped prints a summary whose read stopped early as lower
// bounds, with the warning that names how many objects it read, of how many.
func TestSummaryReadStopped(t *testing.T) {
	measure := func(count, size int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: &size}
	}
	row := apiv1.PathPatternRow{Pattern: "run-{1}.bin", Fields: []apiv1.PathPatternField{{Placeholder: 1, Type: "counter"}}, Matched: measure(812000, 812000), Examples: []string{"run-1.bin"}}
	report := apiv1.PathPatterns{
		Path: "lake/", Coverage: apiv1.CoverageTruncated, Subtree: measure(812000, 812000), Direct: measure(812000, 812000), SampledFileCount: 65536,
		Abstained: new(false), Rows: []apiv1.PathPatternRow{row}, Covered: row.Matched, Outside: measure(0, 0), Descriptors: measure(0, 0),
		ReadStopped: &apiv1.PathPatternReadStopped{LimitSeconds: 30, FileCount: new(int64(2345678))},
	}
	for _, tc := range []struct {
		total  *int64
		stderr string
	}{
		{new(int64(2345678)), "warning: the read stopped early to answer within 30 seconds: these are the first 812,000 of 2,345,678 objects by name\n"},
		{nil, "warning: the read stopped early to answer within 30 seconds: these are the first 812,000 objects by name\n"},
	} {
		report.ReadStopped.FileCount = tc.total
		var stdout, stderr bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		if err := (&app{}).writeSummary(cmd, time.Time{}, "archive:lake/", "archive:lake/", "", &apiv1.GetPathPatternsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stdout.String(), "archive:lake/  at least 812,000 files") {
			t.Errorf("stdout:\n%s", stdout.String())
		}
		if got := stderr.String(); got != tc.stderr {
			t.Errorf("stderr = %q, want %q", got, tc.stderr)
		}
	}
}

// TestSummaryTimeLimitMappedLocal prints the du step of PATH_PATTERNS_TIME_LIMIT
// for a local path that VARVE_PATH_MAP maps to a Bucket with the path as it
// was typed, and the folder step under the Bucket address it maps to.
func TestSummaryTimeLimitMappedLocal(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	local := filepath.Join(t.TempDir(), "lake")
	t.Setenv("VARVE_PATH_MAP", local+"=archive:lake/")
	limit := refusal(http.StatusUnprocessableEntity, "PATH_PATTERNS_TIME_LIMIT", `{"entries_read": 21000000, "limit_seconds": 30}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                               {ok(standInInventoried)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {limit},
	})

	runAgainst(t, server, "summary", local).check(t, commandRun{
		stderr: "error: summary exceeded 30 seconds: archive:lake/ holds at least 21,000,000 entries\n" +
			"  to see its folders by size: " + commandLine(programName+" du", local, "--depth", "1") + "\n" +
			"  to summarize one folder of it: varve summary archive:lake/FOLDER/\n",
		exit: 1,
	})
}

// TestSummaryTimeLimitStepsQuoteAlike prints the folder step of
// PATH_PATTERNS_TIME_LIMIT as every other step is printed, for the shell of this
// platform, here for a prefix with a control byte.
func TestSummaryTimeLimitStepsQuoteAlike(t *testing.T) {
	details := failureDetails{"entries_read": float64(3), "limit_seconds": float64(30)}
	text := summaryLimitText(apierr.CodePathPatternsTimeLimit, details, "archive:la\x01ke/", "archive:la\x01ke/", "archive:la\x01ke/", "la\x01ke/", false, nil)

	want := commandLine(programName+" summary", "archive:la\x01ke/FOLDER/")
	if got := text.steps[1].text; got != want {
		t.Fatalf("folder step = %q, want %q", got, want)
	}
}

// TestSummaryTimeLimitStepsOfADashTarget: both steps of PATH_PATTERNS_TIME_LIMIT
// for a target that begins with a dash put it after "--", so neither is
// read as flags when pasted.
func TestSummaryTimeLimitStepsOfADashTarget(t *testing.T) {
	details := failureDetails{"entries_read": float64(3), "limit_seconds": float64(30)}
	text := summaryLimitText(apierr.CodePathPatternsTimeLimit, details, "home:/srv/-data/", "-data", "-data", "/srv/-data/", true, nil)

	for index, want := range []string{"varve du --depth 1 -- -data", "varve summary -- -data/FOLDER/"} {
		if got := text.steps[index].text; got != want {
			t.Errorf("step %d = %q, want %q", index, got, want)
		}
	}
}

// TestSummaryGroupsFromAnswer prints the groups the answer gives: rows of one
// group share a line, and rows the answer keeps apart stay apart, whatever
// their patterns.
func TestSummaryGroupsFromAnswer(t *testing.T) {
	measure := func(count, size int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: &size}
	}
	rows := []apiv1.PathPatternRow{
		{Pattern: "reads/sample.bam", Group: 1, Matched: measure(6, 5400), Examples: []string{"reads/sample.bam"}},
		{Pattern: "reads/sample.bam.bai", Group: 1, Matched: measure(6, 540), Examples: []string{"reads/sample.bam.bai"}},
	}
	report := apiv1.PathPatterns{Descriptors: apiv1.Measure{FileCount: new(int64(0))}, Subtree: measure(12, 5940), Direct: measure(12, 5940), Covered: measure(12, 5940), Outside: measure(0, 0), SampledFileCount: 12, Rows: rows}
	print := func() string {
		var stdout bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&stdout)
		if err := (&app{}).writeSummary(cmd, time.Time{}, "archive:", "archive:", "", &apiv1.GetPathPatternsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
			t.Fatal(err)
		}
		return stdout.String()
	}

	const wantFolded = `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  12 files · 5.8 KiB
  1 pattern holds 12 files (100%) · 5.8 KiB (100%) · from 12 sampled names
      FILES        SIZE  PATTERN
         12     5.8 KiB  per suffix: reads/sample{.bam,.bam.bai}
                .bam 6 files · 5.3 KiB | .bam.bai 6 files · 540 B
                         e.g. reads/sample.bam
  Outside the pattern: 0 files · 0 B
`
	if got := print(); got != wantFolded {
		t.Errorf("grouped stdout = %q, want %q", got, wantFolded)
	}

	rows[1].Group = 2
	const wantApart = `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  12 files · 5.8 KiB
  2 patterns hold 12 files (100%) · 5.8 KiB (100%) · from 12 sampled names
      FILES        SIZE  PATTERN
          6     5.3 KiB  reads/sample.bam
                         e.g. reads/sample.bam
          6       540 B  reads/sample.bam.bai
  Outside all 2 patterns: 0 files · 0 B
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
	rows := []apiv1.PathPatternRow{
		{Pattern: "reads/sample.bam", Group: 1, Matched: measure(1, new(int64(5400)), 0), Examples: []string{"reads/sample.bam"}},
		{Pattern: "reads/sample.bam.bai", Group: 1, Matched: measure(1, nil, 1), Examples: []string{"reads/sample.bam.bai"}},
	}
	largest := []apiv1.PathPatternFile{{Path: new("reads/sample.bam"), SizeBytes: new(int64(5400))}}
	report := apiv1.PathPatterns{Descriptors: measure(0, new(int64(0)), 0), Subtree: measure(2, new(int64(5400)), 1), Direct: measure(2, new(int64(5400)), 1), Covered: measure(2, new(int64(5400)), 1),
		Outside: measure(0, new(int64(0)), 0), SampledFileCount: 2, Rows: rows, LargestFiles: largest}
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	if err := (&app{}).writeSummary(cmd, time.Time{}, "archive:", "archive:", "", &apiv1.GetPathPatternsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
		t.Fatal(err)
	}

	const want = `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  2 files · 5.3 KiB
  1 pattern holds 2 files (100%) · 5.3 KiB (100%) · from 2 sampled names
      FILES        SIZE  PATTERN
          2     5.3 KiB  per suffix: reads/sample{.bam,.bam.bai}
                .bam 1 file · 5.3 KiB | .bam.bai 1 file · unknown
                         e.g. reads/sample.bam
  Outside the pattern: 0 files · 0 B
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
	rows := []apiv1.PathPatternRow{{Pattern: "run-{1}.bin", Group: 1, Matched: measure(3, 30, 12288, 0), Examples: []string{"run-01.bin"}}}
	largest := []apiv1.PathPatternFile{{Path: new("run-03.bin"), SizeBytes: new(int64(10)), AllocatedBytes: new(int64(4096))}}
	report := apiv1.PathPatterns{StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Descriptors: measure(0, 0, 0, 0), Subtree: measure(4, 1<<30, 20480, 1), Direct: measure(4, 1<<30, 20480, 1), Covered: measure(3, 30, 12288, 0),
		Outside: measure(1, 1<<30, 0, 1), OtherEntries: new(measure(0, 0, 8192, 0)), SampledFileCount: 4, Rows: rows, LargestFiles: largest}
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	if err := (&app{}).writeSummary(cmd, time.Time{}, "work:", "work:", "", &apiv1.GetPathPatternsResponse{JSON200: &report, Body: []byte(`{}`)}, true); err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(stdout.String(), "\n")
	if got, want := lines[1], "work:  4 files · 20.0 KiB on disk"; got != want {
		t.Errorf("header = %q, want %q", got, want)
	}
	if want := "  Folders and other entries: 8.0 KiB on disk"; !slices.Contains(lines, want) {
		t.Errorf("stdout has no line %q:\n%s", want, stdout.String())
	}
	if want := "      FILES     ON DISK  PATTERN"; !slices.Contains(lines, want) {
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
	rows := []apiv1.PathPatternRow{{Pattern: "run-{1}.bin", Group: 1, Matched: measure(3, 30), Examples: []string{"run-01.bin"}}}
	report := apiv1.PathPatterns{StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Descriptors: measure(0, 0), Subtree: measure(3, 30), Direct: measure(3, 30), Covered: measure(3, 30),
		Outside: measure(0, 0), SampledFileCount: 3, Rows: rows}
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.Flags().Bool("all", true, "")
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	if err := (&app{}).writeSummary(cmd, time.Time{}, "work:", "work:", "", &apiv1.GetPathPatternsResponse{JSON200: &report, Body: []byte(`{}`)}, true); err != nil {
		t.Fatal(err)
	}

	if out := stdout.String(); !strings.Contains(out, "(an unknown share of space on disk)") || strings.Contains(out, "logical bytes") {
		t.Errorf("stdout names the wrong unknown share:\n%s", out)
	}
}

func TestSummaryRejectsNullFileCount(t *testing.T) {
	body := `{"subtree":{"file_count":null},"covered":{"file_count":0},"outside":{"file_count":0},"descriptors":{"file_count":0}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                               {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {ok(body)},
	})
	runAgainst(t, server, "summary", "archive:").check(t, commandRun{
		exit: 1, stderr: "error: summary response contains a null file count\n  this is a fault in varve; --verbose shows the request\n  report it with varve version output at https://github.com/varveio/varve/issues\n",
	})
}

func TestSummaryNoInventoryOnAnotherMachine(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const filesystem = `{"id":"` + id + `","slug":"work","kind":"filesystem","live_listing":true,"settings":{"machine_id":"mch_d6jc2rofctc5g3p2m7f0","path":"/mnt/work"}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/work":                     {ok(filesystem)},
		"GET /api/v1/storage/" + id:                    {ok(filesystem)},
		"GET /api/v1/record":                           {ok(`{"own_machine":{"id":"mch_d6jc2rofctc5g3p2m7hg"}}`)},
		"GET /api/v1/storage/" + id + "/path-patterns": {{status: http.StatusConflict, body: `{"error":{"code":"ON_OTHER_MACHINE","message":"filesystem is on another machine","details":{"machine":"other","storage_id":"` + id + `"},"request_id":null}}`}},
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
	field := func(placeholder int, typ apiv1.PathPatternFieldType, top ...string) apiv1.PathPatternField {
		f := apiv1.PathPatternField{Placeholder: placeholder, Type: typ, Distinct: new(len(top)), TopValues: []apiv1.PathPatternFieldValue{}}
		for _, v := range top {
			f.TopValues = append(f.TopValues, apiv1.PathPatternFieldValue{Value: v, FileCount: 16})
		}
		return f
	}
	paths := field(2, apiv1.PathPatternFieldTypeRelativePath)
	paths.Distinct, paths.DistinctMoreThan = nil, new(256)
	day := field(1, apiv1.PathPatternFieldTypeVar, "2026-11-24", "2026-11-25")
	day.Name = new("day")
	reports := field(2, apiv1.PathPatternFieldTypeRelativePath)
	reports.Distinct = new(16)
	rows := []apiv1.PathPatternRow{
		{Pattern: "runs/{1}/qc/{2}", Group: 1, Matched: measure(258, 2580), Examples: []string{"runs/run-alpha/qc//run-alpha.aaaa.log"},
			Fields: []apiv1.PathPatternField{field(1, apiv1.PathPatternFieldTypeVar, "run-alpha", "run-beta"), paths}},
		{Pattern: "days/day={1}/{2}", Group: 2, Matched: measure(32, 320), Examples: []string{"days/day=2026-11-24/aaaa_report.adww"},
			Fields: []apiv1.PathPatternField{day, reports}},
	}
	report := apiv1.PathPatterns{Descriptors: apiv1.Measure{FileCount: new(int64(0))}, Subtree: measure(290, 2900), Direct: measure(290, 2900), Covered: measure(290, 2900), Outside: measure(0, 0), SampledFileCount: 290, Rows: rows}
	var stdout bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&stdout)
	if err := (&app{}).writeSummary(cmd, time.Time{}, "archive:", "archive:", "", &apiv1.GetPathPatternsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  runs/{run-alpha,run-beta}/qc/{>256 paths}\n", "  days/day={2026-11-24,2026-11-25}/{16 paths}\n"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout = %q, want a line ending %q", stdout.String(), want)
		}
	}
}

// An estimate prints each pattern's share of the files and no size, that
// whether the patterns describe the target is not decided, and the step
// that counts them; its TSV rows count nothing.
func TestSummaryEstimate(t *testing.T) {
	share := 0.75
	r := &apiv1.PathPatterns{
		Path:     "logs/",
		Subtree:  apiv1.Measure{FileCount: new(int64(5000)), SizeBytes: new(int64(500000))},
		Estimate: &apiv1.PathPatternEstimate{EligibleFileCount: 5000, LargestFileCount: 32, UniformSampleSize: 4064, CoveredFileShare: 0.75},
		Rows:     []apiv1.PathPatternRow{{Pattern: "{1}.log", Group: 1, EstimatedFileShare: &share, Examples: []string{"00001.log"}}},
	}
	var table, tsv bytes.Buffer
	if err := writeEstimate(&table, "", "lake:logs/", false, "varve inventory analyze lake --pattern-counts fresh", r); err != nil {
		t.Fatal(err)
	}
	want := "lake:logs/: 5,000 files, 488.3 KiB. Patterns estimated from a sample of 4,096 names; no file of a pattern was counted.\n\n" +
		"  FILES  PATTERN\n    ~75%  {1}.log\n\n" +
		"Together about 75% of the files. No share of the bytes is estimated, so whether these patterns describe lake:logs/ is not decided.\n" +
		"To count them exactly: varve inventory analyze lake --pattern-counts fresh\n"
	if table.String() != want {
		t.Errorf("table =\n%s\nwant\n%s", table.String(), want)
	}
	if err := writeSummaryTSV(&tsv, r, true); err != nil {
		t.Fatal(err)
	}
	if tsv.String() != "{1}.log\t\\N\t\\N\t00001.log\t\\N\t\\N\n" {
		t.Errorf("tsv = %q", tsv.String())
	}
}

// An estimate's report has the notes of every summary around its rows: an
// incomplete listing, and files whose length the listing leaves out of a
// size.
func TestSummaryEstimateNotes(t *testing.T) {
	share := 0.5
	report := apiv1.PathPatterns{
		StorageID: "bk_d6jc2u0fctc5g3p2m7hg",
		Coverage:  apiv1.CoverageTruncated,
		Subtree:   apiv1.Measure{FileCount: new(int64(5000)), SizeBytes: new(int64(500000)), UnsizedFiles: 2},
		Direct:    apiv1.Measure{FileCount: new(int64(0)), SizeBytes: new(int64(0))},
		Estimate:  &apiv1.PathPatternEstimate{EligibleFileCount: 5000, LargestFileCount: 32, UniformSampleSize: 4064, CoveredFileShare: share},
		Rows:      []apiv1.PathPatternRow{{Pattern: "{1}.log", Group: 1, EstimatedFileShare: &share}},
	}
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.Flags().Bool("fields", false, "")
	cmd.Flags().Bool("all", false, "")
	cmd.Flags().Bool("patterns", false, "")
	cmd.Flags().Bool("folders", false, "")
	if err := (&app{}).writeSummary(cmd, time.Time{}, "lake:logs/", "lake:logs/", "varve inventory analyze lake --pattern-counts fresh", &apiv1.GetPathPatternsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "~50%  {1}.log") || !strings.Contains(stdout.String(), "varve inventory analyze lake --pattern-counts fresh") {
		t.Errorf("stdout = %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "not complete") || !strings.Contains(stderr.String(), "2 files") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

// An estimate of a Bucket typed by its URI names the storage's slug in its
// step, with the connection it was asked over; a listing that is not
// complete prints its totals as lower bounds; a pattern keeps a space at
// the end of a component visible; and a read-only server gets no step.
func TestSummaryEstimateTypedByURI(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	const estimate = `{"storage_id": "` + id + `", "path": "logs/", "coverage": "truncated", "unread_entries_only": null, "outside": {"file_count": 0}, "descriptors": {"file_count": 0}, "direct": {"file_count": 0, "size_bytes": 0}, "covered": {"file_count": 0}, "subtree": {"file_count": 5000, "size_bytes": 500000}, "estimate": {"eligible_file_count": 5000, "largest_file_count": 32, "uniform_sample_size": 4064, "covered_file_share": 0.5}, "rows": [{"pattern": "run /{1}.log", "group": 1, "estimated_file_share": 0.5, "examples": ["run /1.log"]}]}`
	for _, readOnly := range []bool{false, true} {
		routes := lsRedactRoutes(nil, nil)
		routes["GET /api/v1/storage/"+id+"/path-patterns"] = []standInAnswer{ok(estimate)}
		routes["GET /api/v1/record"] = []standInAnswer{ok(fmt.Sprintf(`{"server": {"read_only": %t, "features": ["path-patterns"]}}`, readOnly))}
		server, _ := serveRoutes(t, routes)

		got := runAgainst(t, server, "--endpoint", server.URL, "summary", "s3://fixture-bucket/logs/")
		if !strings.Contains(got.stdout, ": at least 5,000 files, at least 488.3 KiB.") || !strings.Contains(got.stdout, "  run\\u{20}/{1}.log\n") {
			t.Errorf("read-only %t: stdout = %q, want lower bounds and the space escaped", readOnly, got.stdout)
		}
		step := "To count them exactly: varve --endpoint " + server.URL + " inventory analyze sample --pattern-counts fresh\n"
		if readOnly == strings.Contains(got.stdout, step) || strings.Contains(got.stdout, "inventory analyze s3") {
			t.Errorf("read-only %t: stdout = %q, want the step %q only on a server that writes", readOnly, got.stdout, step)
		}
	}
}

// A field's range status and the numbers it misses come back into the
// engine's evidence as the answer gives them, an unchecked range included.
func TestTableFieldReadsMissingNumbers(t *testing.T) {
	seven := int64(7)
	for _, c := range []struct {
		status  apiv1.PathPatternFieldRangeStatus
		missing *int64
	}{
		{apiv1.PathPatternFieldRangeStatusIncomplete, &seven},
		{apiv1.PathPatternFieldRangeStatusIncomplete, nil},
		{apiv1.PathPatternFieldRangeStatusUnchecked, nil},
	} {
		distinct := 6
		e := tableField(apiv1.PathPatternField{Placeholder: 1, Type: apiv1.PathPatternFieldTypeCounter, Min: new("1"), Max: new("13"), Distinct: &distinct, RangeStatus: &c.status, MissingCount: c.missing})
		if st := e.Statistics; st == nil || st.Range != string(c.status) || st.Missing != c.missing {
			t.Errorf("%s, %v: %+v", c.status, c.missing, e.Statistics)
		}
	}
}

// TestSummaryRefusesAFileOfItsInventory refuses, as du does, a Filesystem
// path that getPathPatterns answered with counts of 0 from the inventory in
// use and that getUsage says is no folder: a file, a symbolic link, a
// folder on another disk, or a path a complete listing does not have:
// exit 1, nothing on standard output, whatever the format. Where getUsage
// read another inventory, which says nothing of the one summarized, or
// failed, the summary is printed as answered.
func TestSummaryRefusesAFileOfItsInventory(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const other = "inv_d6jf8q0fctc5g3p2m7kg"
	work := strings.TrimSuffix(standInWork, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	zero := `{"file_count":0,"size_bytes":0,"allocated_bytes":0,"unmeasured_entries":0}`
	summary := `{"storage_id":"` + id + `","inventory_id":"` + standInInventoryID + `","path":"data/a","observed_at":"2026-11-29T09:06:00.000000000Z","coverage":"full","subtree":` + zero + `,"direct":` + zero + `,"covered":` + zero + `,"outside":` + zero + `,"descriptors":` + zero + `,"sampled_file_count":0,"candidate_count":0,"caps":[],"rows":[],"abstained":false}`
	usage := func(inventory, facts string) standInAnswer {
		return ok(`{"storage_id":"` + id + `","inventory_id":"` + inventory + `","path":"data/a","coverage":"full",` + facts + `}`)
	}
	file := usage(standInInventoryID, `"kind":"file","entry":{"size_bytes":6,"allocated_bytes":4096}`)
	inFolder := "\n  to see it in its folder: varve ls work:data\n"
	header := "pattern\tfile_count\tsize_bytes\texample\tunsized_files\tallocated_bytes\n"

	for _, tc := range []struct {
		name  string
		usage standInAnswer
		args  []string
		want  commandRun
	}{
		{name: "file", usage: file, args: []string{"summary", "work:data/a"}, want: commandRun{exit: 1, stderr: "error: work:data/a is a file (4.0 KiB on disk), not a folder" + inFolder}},
		{name: "file in json", usage: file, args: []string{"summary", "work:data/a", "-o", "json"}, want: commandRun{exit: 1, stderr: "{\n  \"error\": {\n    \"code\": \"INVALID_PATH\",\n    \"details\": {},\n    \"message\": \"work:data/a is a file (4.0 KiB on disk), not a folder\",\n    \"request_id\": null\n  }\n}\n"}},
		{name: "symbolic link", usage: usage(standInInventoryID, `"kind":"symlink"`), args: []string{"summary", "work:data/a"}, want: commandRun{exit: 1, stderr: "error: work:data/a is a symbolic link, and Varve does not follow links" + inFolder}},
		{name: "folder on another disk", usage: usage(standInInventoryID, `"kind":"directory","issue":"nested_mount"`), args: []string{"summary", "work:data/a"}, want: commandRun{exit: 1, stderr: "error: work:data/a is on another disk\n  to add that disk: varve storage add /mnt/work/data/a\n"}},
		{name: "missing from a complete listing", usage: usage(standInInventoryID, `"kind":null`), args: []string{"summary", "work:data/a"}, want: commandRun{exit: 1, stderr: "error: no such path in this inventory: work:data/a\n  to see what is there: varve ls work:data\n"}},
		{name: "another inventory", usage: usage(other, `"kind":"file"`), args: []string{"summary", "work:data/a", "-o", "tsv"}, want: commandRun{stdout: header}},
		{name: "getUsage failed", usage: refusal(http.StatusConflict, "INVENTORY_REQUIRED", `{}`), args: []string{"summary", "work:data/a", "-o", "tsv"}, want: commandRun{stdout: header}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work":                     {ok(work)},
				"GET /api/v1/storage/" + id:                    {ok(work)},
				"GET /api/v1/storage/" + id + "/path-patterns": {ok(summary)},
				"GET /api/v1/storage/" + id + "/usage":         {tc.usage},
			})
			runAgainst(t, server, tc.args...).check(t, tc.want)
		})
	}
}

// TestSummaryNoTruncate verifies that --no-truncate passes unlimited width to
// pathshape.WriteTable even when the terminal is narrow.
func TestSummaryNoTruncate(t *testing.T) {
	measure := func(count, size int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: &size}
	}
	longPattern := "very/deeply/nested/archive/directory/with/long/segment/names/2026-01-01/shard-{1}.parquet"
	row := apiv1.PathPatternRow{
		Pattern: longPattern,
		Fields:  []apiv1.PathPatternField{{Placeholder: 1, Type: "counter", Min: new("0001"), Max: new("9999")}},
		Matched: measure(100, 102400),
	}
	report := apiv1.PathPatterns{
		Descriptors:      apiv1.Measure{FileCount: new(int64(0))},
		Coverage:         apiv1.CoverageFull,
		Subtree:          measure(100, 102400),
		Direct:           measure(0, 0),
		Covered:          measure(100, 102400),
		Outside:          measure(0, 0),
		SampledFileCount: 100,
		Rows:             []apiv1.PathPatternRow{row},
	}

	render := func(noTruncate bool) string {
		var stdout, stderr bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		a := &app{}
		a.screen.width = 60
		a.flags.noTruncate = noTruncate
		if err := a.writeSummary(cmd, time.Time{}, "archive:", "archive:", "", &apiv1.GetPathPatternsResponse{JSON200: &report, Body: []byte(`{}`)}, false); err != nil {
			t.Fatal(err)
		}
		return stdout.String()
	}

	narrow := render(false)
	if !strings.Contains(narrow, "…") {
		t.Fatalf("expected narrow summary without --no-truncate to truncate:\n%s", narrow)
	}
	full := render(true)
	want := "very/deeply/nested/archive/directory/with/long/segment/names/2026-01-01/shard-{0001..9999 · endpoints}.parquet"
	if !strings.Contains(full, want) {
		t.Fatalf("--no-truncate still truncated the pattern:\n%s", full)
	}
}
