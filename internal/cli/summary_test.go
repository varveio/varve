// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/pathshape"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
)

func TestSummaryFolderCommand(t *testing.T) {
	for _, tc := range []struct {
		target, prefix, child, want string
		filesystem                  bool
	}{
		{"g1k:", "", "phase1", "varve patterns g1k:phase1/", false},
		{"s3://example", "", "phase1", "varve patterns s3://example/phase1/", false},
		{"s3://example//./", "/./", "a b", "varve patterns 's3://example//./a b/'", false},
		{"g1k:", "", "a\x00b", "This folder contains NUL and cannot be passed as a command-line argument.", false},
		{"archive:pre", "pre", "fix", "varve patterns archive:prefix/", false},
		{"archive:pre//", "pre//", "it's", `varve patterns 'archive:pre//it'\''s/'`, false},
		{"work:runs", "runs", "raw", "varve patterns work:runs/raw/", true},
		{"work:", "", "raw", "varve patterns work:raw/", true},
		{"-data", "data", "raw", "varve patterns -- -data/raw/", true},
		{"lab/data", "data", "raw", "varve patterns lab/data/raw/", true},
	} {
		if got := summaryFolderCommand(thisHost(), tc.target, tc.prefix, tc.child, tc.filesystem); got != tc.want {
			t.Errorf("command = %q, want %q", got, tc.want)
		}
	}
}

func TestSummaryFolderCommandControlByte(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires a POSIX shell")
	}
	const child = "a\n$'`b"
	command := summaryFolderCommand(thisHost(), "archive:", "", child, false)
	if strings.Contains(command, "\n") {
		t.Fatalf("multiline command: %q", command)
	}
	script := `varve() { printf '%s' "$2"; }; ` + command
	out, err := exec.Command(sh, "-c", script).Output()
	if err != nil || string(out) != "archive:"+child+"/" {
		t.Fatalf("shell read %q, %v", out, err)
	}
}

// TestSummaryNoHeader checks that --no-header leaves out the header row
// of -o tsv and the column heads of the table.
func TestSummaryNoHeader(t *testing.T) {
	const body = `{"coverage":"full","algorithm_version":"sample-frozen-22","abstained":true,"outside":{"file_count":0},"descriptors":{"file_count":0},"subtree":{"file_count":2,"size_bytes":20},"direct":{"file_count":2,"size_bytes":20},"covered":{"file_count":2,"size_bytes":20},"rows":[{"pattern":"ts/{1}.json","matched":{"file_count":2,"size_bytes":20},"examples":["ts/01.json"]}]}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                               {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"inv_d6jf8q0fctc5g3p2m7k0"}`)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {ok(body)},
		"POST /api/v1/paths/query":                                  {ok(`{"items":[],"next_cursor":null,"total":0}`)},
	})

	const header = "pattern\tdisplay_pattern\tfile_count\tsize_bytes\texample\tunsized_files\tallocated_bytes\tabstained\tcoverage\n"
	const row = "ts/{1}.json\tts/{1}.json\t2\t20\tts/01.json\t0\t\\N\ttrue\tfull\n"
	runAgainst(t, server, "patterns", "archive:", "-o", "tsv").check(t, commandRun{stdout: header + row})
	runAgainst(t, server, "patterns", "archive:", "-o", "tsv", "--no-header").check(t, commandRun{stdout: row})

	table := runAgainst(t, server, "patterns", "archive:")
	const head = "      FILES        SIZE  PATTERN\n"
	if !strings.Contains(table.stdout, head) {
		t.Fatalf("no column heads in\n%s", table.stdout)
	}
	runAgainst(t, server, "patterns", "archive:", "--no-header").check(t, commandRun{
		stdout: strings.Replace(strings.Replace(table.stdout, head, "", 1), "      FILES        SIZE  FOLDER\n", "", 1),
		stderr: table.stderr,
	})
}

// TestSummaryTableFlags refuses the flags of the table with a format for
// programs, before the record is asked anything, and the names two of them
// had before.
func TestSummaryTableFlags(t *testing.T) {
	server, stand := serveRoutes(t, nil)
	for _, format := range []string{"json", "tsv"} {
		for _, flag := range patternsTableFlags {
			got := runAgainst(t, server, "patterns", "archive:", "--"+flag, "-o", format)
			want := "--" + flag + " applies to the table and cannot be used with -o " + format
			if got.exit != 2 || got.stdout != "" || !strings.Contains(got.stderr, want) {
				t.Errorf("--%s -o %s: got %+v, want exit 2 and %q", flag, format, got, want)
			}
		}
	}
	for _, flag := range []string{"--fields", "--all", "--patterns", "--folders"} {
		if got := runAgainst(t, server, "patterns", "archive:", flag); got.exit != 2 || !strings.Contains(got.stderr, "unknown flag "+flag) {
			t.Errorf("%s: got %+v, want an unknown flag", flag, got)
		}
	}
	if len(stand.sent) != 0 {
		t.Errorf("sent %+v, want nothing", stand.sent)
	}
}

// standInInventoried is the stand-in Bucket with an inventory in use, so
// that a summary of it reads the inventory.
var standInInventoried = strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`

// TestSummaryTimeLimitMappedLocal prints the du step of PATH_PATTERNS_TIME_LIMIT
// for a local path that VARVE_PATH_MAP maps to a Bucket with the path as it
// was typed, and the folder step under the Bucket address it maps to.
func TestSummaryTimeLimitMappedLocal(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	local := nativeFixturePath("/data/lake")
	t.Setenv("VARVE_PATH_MAP", local+"=archive:lake/")
	limit := refusal(http.StatusUnprocessableEntity, "PATH_PATTERNS_TIME_LIMIT", `{"entries_read": 21000000, "limit_seconds": 30}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                               {ok(standInInventoried)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {limit},
	})

	runAgainst(t, server, "patterns", local).check(t, commandRun{
		stderr: "error: varve patterns exceeded 30 seconds: archive:lake/ holds at least 21,000,000 entries\n" +
			"  to see its folders by size: varve du " + local + " --depth 1\n" +
			"  to find the patterns of one folder of it: varve patterns archive:lake/FOLDER/\n",
		exit: 1,
	})
}

// TestSummaryTimeLimitStepsQuoteAlike prints the folder step of
// PATH_PATTERNS_TIME_LIMIT as every other step is printed, for the shell of this
// platform, here for a prefix with a control byte.
func TestSummaryTimeLimitStepsQuoteAlike(t *testing.T) {
	details := failureDetails{"entries_read": float64(3), "limit_seconds": float64(30)}
	text := summaryLimitText(thisHost(), apierr.CodePathPatternsTimeLimit, details, "archive:la\x01ke/", "archive:la\x01ke/", "archive:la\x01ke/", "la\x01ke/", false, nil)

	want := `varve patterns $'archive:la\001ke/FOLDER/'`
	if windowsTargetGrammar {
		want = untypable
	}
	if got := text.steps[1].text; got != want {
		t.Fatalf("folder step = %q, want %q", got, want)
	}
}

// TestSummaryTimeLimitStepsOfADashTarget: both steps of PATH_PATTERNS_TIME_LIMIT
// for a target that begins with a dash put it after "--", so neither is
// read as flags when pasted.
func TestSummaryTimeLimitStepsOfADashTarget(t *testing.T) {
	details := failureDetails{"entries_read": float64(3), "limit_seconds": float64(30)}
	text := summaryLimitText(thisHost(), apierr.CodePathPatternsTimeLimit, details, "home:/srv/-data/", "-data", "-data", "/srv/-data/", true, nil)

	for index, want := range []string{"varve du --depth 1 -- -data", "varve patterns -- -data/FOLDER/"} {
		if got := text.steps[index].text; got != want {
			t.Errorf("step %d = %q, want %q", index, got, want)
		}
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

		got := runAgainst(t, server, "--endpoint", server.URL, "patterns", "s3://fixture-bucket/logs/")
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
	work := strings.TrimSuffix(standInWorkAt(nativeFixturePath("/mnt/work")), "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	zero := `{"file_count":0,"size_bytes":0,"allocated_bytes":0,"unmeasured_entries":0}`
	summary := `{"storage_id":"` + id + `","inventory_id":"` + standInInventoryID + `","path":"data/a","observed_at":"2026-11-29T09:06:00.000000000Z","coverage":"full","subtree":` + zero + `,"direct":` + zero + `,"covered":` + zero + `,"outside":` + zero + `,"descriptors":` + zero + `,"sampled_file_count":0,"candidate_count":0,"caps":[],"rows":[],"algorithm_version":"sample-frozen-22","abstained":false}`
	usage := func(inventory, facts string) standInAnswer {
		return ok(`{"storage_id":"` + id + `","inventory_id":"` + inventory + `","path":"data/a","coverage":"full",` + facts + `}`)
	}
	file := usage(standInInventoryID, `"kind":"file","entry":{"size_bytes":6,"allocated_bytes":4096}`)
	inFolder := "\n  to see it in its folder: varve ls work:data\n"
	header := "pattern\tdisplay_pattern\tfile_count\tsize_bytes\texample\tunsized_files\tallocated_bytes\tabstained\tcoverage\n"

	for _, tc := range []struct {
		name  string
		usage standInAnswer
		args  []string
		want  commandRun
	}{
		{name: "file", usage: file, args: []string{"patterns", "work:data/a"}, want: commandRun{exit: 1, stderr: "error: work:data/a is a file (4.0 KiB on disk), not a folder" + inFolder}},
		{name: "file in json", usage: file, args: []string{"patterns", "work:data/a", "-o", "json"}, want: commandRun{exit: 1, stderr: "{\n  \"error\": {\n    \"code\": \"INVALID_PATH\",\n    \"details\": {},\n    \"message\": \"work:data/a is a file (4.0 KiB on disk), not a folder\",\n    \"request_id\": null\n  }\n}\n"}},
		{name: "symbolic link", usage: usage(standInInventoryID, `"kind":"symlink"`), args: []string{"patterns", "work:data/a"}, want: commandRun{exit: 1, stderr: "error: work:data/a is a symbolic link, and Varve does not follow links" + inFolder}},
		{name: "folder on another disk", usage: usage(standInInventoryID, `"kind":"directory","issue":"nested_mount"`), args: []string{"patterns", "work:data/a"}, want: commandRun{exit: 1, stderr: "error: work:data/a is on another disk, which is not recorded\n  to add that disk: varve storage add " + nativeFixturePath("/mnt/work/data/a") + " --mount-only\n"}},
		{name: "missing from a complete listing", usage: usage(standInInventoryID, `"kind":null`), args: []string{"patterns", "work:data/a"}, want: commandRun{exit: 1, stderr: "error: no such path in this inventory: work:data/a\n  to see what is there: varve ls work:data\n"}},
		{name: "another inventory", usage: usage(other, `"kind":"file"`), args: []string{"patterns", "work:data/a", "-o", "tsv"}, want: commandRun{stdout: header}},
		{name: "getUsage failed", usage: refusal(http.StatusConflict, "INVENTORY_REQUIRED", `{}`), args: []string{"patterns", "work:data/a", "-o", "tsv"}, want: commandRun{stdout: header}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/record":                           {ok(`{"own_machine":` + standInMachine + `}`)},
				"GET /api/v1/storage/work":                     {ok(work)},
				"GET /api/v1/storage/" + id:                    {ok(work)},
				"GET /api/v1/storage/" + id + "/path-patterns": {ok(summary)},
				"GET /api/v1/storage/" + id + "/usage":         {tc.usage},
			})
			runAgainst(t, server, tc.args...).check(t, tc.want)
		})
	}
}

type fixedPatternsUsage struct {
	explore.StorageUsageSource
	summary pathshape.Summary
}

func (u fixedPatternsUsage) LiveBucketPatterns(context.Context, storage.BucketRecord, extid.StorageID, string, time.Duration) (pathshape.Summary, explore.LiveRead, error) {
	return u.summary, explore.LiveRead{}, nil
}

// noBucketsStore answers ListBuckets with none so the HTTP handler serializes a
// pathshape.Summary without opening a record.
type noBucketsStore struct {
	explore.Store
}

func (noBucketsStore) ListBuckets(context.Context) ([]storage.BucketRecord, error) {
	return nil, nil
}

type noServerStore struct {
	server.Store
}

// TestSummaryHTTPToCLIParity verifies the 6th leg of the differential matrix:
// a pathshape.Summary serialized through the HTTP server and reconstructed by
// the CLI tableSummary renders identically to direct pathshape.WriteTable.
func TestSummaryHTTPToCLIParity(t *testing.T) {
	ctx := t.Context()

	word := func(n int) string {
		b := []byte{'a', 'a', 'a', 'a'}
		for i := len(b) - 1; i >= 0; i-- {
			b[i] = byte('a' + n%26)
			n /= 26
		}
		return string(b)
	}

	cases := []struct {
		name  string
		files []pathshape.Example
		check func(t *testing.T, sum pathshape.Summary)

		// prints are texts of the report with --values.
		prints []string
	}{
		{
			name: "counted_with_repeated_folders",
			files: func() []pathshape.Example {
				var out []pathshape.Example
				for s := range 8 {
					for f := range 20 {
						out = append(out, pathshape.Example{
							Key:  fmt.Sprintf("runs/sample_%s/report_%s.csv", word(s), word(f)),
							Size: 200,
						})
					}
				}
				for i := range 20 {
					out = append(out, pathshape.Example{Key: fmt.Sprintf("logs/2026-01-%02d.json", i+1), Size: 500})
				}
				out = append(out, pathshape.Example{Key: "README.md", Size: 1200})
				slices.SortFunc(out, func(a, b pathshape.Example) int { return strings.Compare(a.Key, b.Key) })
				return out
			}(),
			check: func(t *testing.T, sum pathshape.Summary) {
				folders := 0
				for _, r := range sum.Top {
					if r.Rule != nil && r.Rule.Folder != nil {
						folders++
					}
				}
				if sum.Abstain || folders != 1 {
					t.Fatalf("precondition failed: abstain=%v folderRows=%d", sum.Abstain, folders)
				}
			},
		},
		{
			name: "abstaining_with_omitted_largest",
			files: func() []pathshape.Example {
				out := []pathshape.Example{
					{Key: "alpha/one.bin", Size: 1000},
					{Key: "beta/two.bin", Size: 1000},
					{Key: "gamma/three.bin", Size: 1000},
					{Key: "delta/four.bin", Size: 1000},
					{Key: "z/" + strings.Repeat("x", pathshape.TemplateKeyBytes) + ".bin", Size: 2000},
				}
				slices.SortFunc(out, func(a, b pathshape.Example) int { return strings.Compare(a.Key, b.Key) })
				return out
			}(),
			check: func(t *testing.T, sum pathshape.Summary) {
				if !sum.Abstain || len(sum.Largest) == 0 || sum.Largest[0].Key != "" {
					t.Fatalf("precondition failed: abstain=%v largest=%+v", sum.Abstain, sum.Largest)
				}
			},
		},
		{
			name: "gaps_combinations_and_escaped_names",
			files: func() []pathshape.Example {
				var out []pathshape.Example
				for run := range 10 {
					for step := range 12 {
						if step != 3 || run > 1 {
							out = append(out, pathshape.Example{Key: fmt.Sprintf(`runs\run-{%02d}/step-%02d.bin`, run, step), Size: 900})
						}
					}
				}
				for i := 1; i <= 30; i++ {
					if i%6 != 0 {
						out = append(out, pathshape.Example{Key: fmt.Sprintf("notes/ch-%02d.md", i), Size: 700})
					}
				}
				// Two spellings of one number, days with a gap, a folder marker, and a
				// name that is compared with no pattern.
				for _, n := range []string{"1", "2", "3", "4", "5", "01", "02", "03"} {
					out = append(out, pathshape.Example{Key: "spelled/x" + n + ".txt", Size: 600})
				}
				for day := 1; day <= 12; day++ {
					if day != 6 {
						out = append(out, pathshape.Example{Key: fmt.Sprintf("days/202401%02d.csv", day), Size: 600})
					}
				}
				out = append(out, pathshape.Example{Key: "notes/", Size: 0},
					pathshape.Example{Key: "z/" + strings.Repeat("x", pathshape.TemplateKeyBytes) + ".bin", Size: 10})
				slices.SortFunc(out, func(a, b pathshape.Example) int { return strings.Compare(a.Key, b.Key) })
				return out
			}(),
			check: func(t *testing.T, sum pathshape.Summary) {
				if sum.Abstain || sum.Outside.Skipped != 1 || sum.Outside.FolderMarkers != 1 {
					t.Fatalf("precondition failed: abstain=%v outside=%+v", sum.Abstain, sum.Outside)
				}
			},
			prints: []string{"118 of 120 possible combinations", "25 values in 01..29, 4 missing: 06, 12, 18, 24", "8 spellings of 5 numbers",
				"11 dates in 20240101..20240112, 1 missing: 20240106", `runs\\run-\{{00..09}\}/step-{00..11}.bin`, "1 name not compared"},
		},
		{
			// big/ holds more patterns than a report prints above the folders.
			name: "next_folder",
			files: func() []pathshape.Example {
				var out []pathshape.Example
				for kind := range 12 {
					for i := range 9 {
						out = append(out, pathshape.Example{Key: fmt.Sprintf("big/%s/part%s-%02d.bin", word(kind), strings.Repeat("_", kind), i), Size: 1000})
					}
				}
				for i := range 130 {
					out = append(out, pathshape.Example{Key: fmt.Sprintf("misc/%c%c%c%s", 'a'+i%26, 'a'+(i*7)%26, 'a'+(i*11)%23, strings.Repeat("-", i%9)), Size: 1000})
				}
				slices.SortFunc(out, func(a, b pathshape.Example) int { return strings.Compare(a.Key, b.Key) })
				return out
			}(),
			check:  func(*testing.T, pathshape.Summary) {},
			prints: []string{"Next: varve patterns archive:big/"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sum, err := pathshape.Compute(ctx, func(emit func(string, int64) error) error {
				for _, f := range tc.files {
					if err := emit(f.Key, f.Size); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, sum)

			exp, err := explore.New(noBucketsStore{}, explore.Readers{
				Usages:    fixedPatternsUsage{summary: sum},
				Placement: func() storage.Placement { return storage.Placement{} },
			}, []byte("test-cursor-secret-0123456789abcd"), nil)
			if err != nil {
				t.Fatal(err)
			}
			handler := server.NewHandler(server.Backend{Store: noServerStore{}, Explore: exp})
			client, err := apiclient.Local(responsecheck.Handler(t, handler))
			if err != nil {
				t.Fatal(err)
			}

			resp, err := client.GetPublicBucketPathPatternsWithResponse(ctx, &apiv1.GetPublicBucketPathPatternsParams{URI: "gs://fixture-gcs/"})
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				t.Fatalf("status=%d body=%s", resp.StatusCode(), resp.Body)
			}
			rebuilt, err := tableSummary(&resp.JSON200.PathPatterns, false)
			if err != nil {
				t.Fatal(err)
			}

			next := func(prefix string) string { return "varve patterns archive:" + prefix }
			for _, opts := range []pathshape.TableOptions{{NextCommand: next}, {Values: true, NextCommand: next}, {Full: true, NextCommand: next}, {Full: true, Values: true, NextCommand: next}, {Width: 60, NoHeader: true}} {
				var directOut, wireOut strings.Builder
				if err := pathshape.WriteTable(&directOut, sum, "archive:", "archive", opts); err != nil {
					t.Fatal(err)
				}
				if err := pathshape.WriteTable(&wireOut, rebuilt, "archive:", "archive", opts); err != nil {
					t.Fatal(err)
				}
				if directOut.String() != wireOut.String() {
					t.Fatalf("HTTP->CLI rendered table differs from direct WriteTable:\n--- direct ---\n%s\n--- wire ---\n%s",
						directOut.String(), wireOut.String())
				}
				if !opts.Values {
					continue
				}
				for _, want := range tc.prints {
					if !strings.Contains(wireOut.String(), want) {
						t.Errorf("no %q in\n%s", want, wireOut.String())
					}
				}
			}
		})
	}
}

// TestSummaryEscapeBeforePlaceholder shows a control character in the names'
// own text by its escape, \u{1}, which is no placeholder though it reads {1}.
func TestSummaryEscapeBeforePlaceholder(t *testing.T) {
	const want = `a\u{1}b-{1,2,3}-{00..09}.bin`
	field := func(placeholder, distinct int, least, most string, values []string) string {
		var top []string
		for _, value := range values {
			top = append(top, fmt.Sprintf(`{"value":%q,"file_count":%d}`, value, 30/distinct))
		}
		return fmt.Sprintf(`{"placeholder":%d,"type":"counter","min":%q,"max":%q,"distinct":%d,"range_status":"complete","missing_count":0,"missing_examples":[],"top_values":[%s]}`,
			placeholder, least, most, distinct, strings.Join(top, ","))
	}
	body := `{"storage_id":"bk_d6jc2u0fctc5g3p2m7hg","path":"","coverage":"full","observed_at":"2026-11-29T09:06:00.000000000Z","current_through":"2026-11-29T09:06:00.000000000Z",` +
		`"algorithm_version":"` + pathshape.AlgorithmVersion + `","abstained":false,"caps":[],"sampled_file_count":30,"candidate_count":1,"subtree":{"file_count":30,"size_bytes":30000},"direct":{"file_count":30,"size_bytes":30000},` +
		`"covered":{"file_count":30,"size_bytes":30000},"outside":{"file_count":0,"size_bytes":0},"descriptors":{"file_count":0,"size_bytes":0},` +
		`"rows":[{"pattern":"a\\u{1}b-{1}-{2}.bin","group":1,"matched":{"file_count":30,"size_bytes":30000},"combination_count":30,"possible_combination_count":30,"examples":["a\u0001b-1-00.bin"],"fields":[` +
		field(1, 3, "1", "3", []string{"1", "2", "3"}) + "," + field(2, 10, "00", "09", []string{"00", "01", "02", "03", "04"}) + `]}]}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                               {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {ok(body)},
		"POST /api/v1/paths/query":                                  {ok(`{"items":[],"next_cursor":null,"total":0}`)},
	})

	if table := runAgainst(t, server, "patterns", "archive:"); table.exit != 0 || !strings.Contains(table.stdout, "  "+want+"\n") {
		t.Errorf("table = %+v, want %s", table, want)
	}
	tsv := runAgainst(t, server, "patterns", "archive:", "-o", "tsv")
	rows := strings.Split(tsv.stdout, "\n")
	if tsv.exit != 0 || len(rows) < 2 {
		t.Fatalf("tsv = %+v", tsv)
	}
	// A TSV cell writes a backslash as two.
	unescape := strings.NewReplacer(`\\`, `\`)
	if cells := strings.Split(rows[1], "\t"); unescape.Replace(cells[0]) != `a\u{1}b-{1}-{2}.bin` || unescape.Replace(cells[1]) != want {
		t.Errorf("tsv row = %q, want display_pattern %s", rows[1], want)
	}
}

// summaryMeasure is a Measure of count files of size bytes.
func summaryMeasure(count, size int64) apiv1.Measure {
	return apiv1.Measure{FileCount: new(count), SizeBytes: &size}
}

// TestWriteSummary is summary's report of each kind of answer: its rows
// and their fields, the groups the answer gives, the folders when no
// pattern sums the prefix up, with the commands that read them, each as
// a shell reads it and keeping a typed --endpoint; lower bounds and a
// warning for an incomplete listing or a read stopped early, a bare report
// and a note where only unread entries fall short; the space on disk of a
// Filesystem; the known sizes added up, with a note of what they leave
// out; an estimate; and the width of the terminal.
func TestWriteSummary(t *testing.T) {
	m := summaryMeasure
	ts := apiv1.PathPatternRow{
		Pattern:  "ts/{1}.json",
		Fields:   []apiv1.PathPatternField{{Placeholder: 1, Type: "iso_timestamp", Min: new("2026-01-01T00:00:00Z"), Max: new("2026-01-03T00:00:00Z")}},
		Matched:  m(60, 120390180),
		Examples: []string{"ts/2026-01-01T00:00:00Z.json"},
	}
	dump := apiv1.PathPatternFile{Path: new("dump"), SizeBytes: new(int64(300000000))}
	// truncated is a report of an incomplete listing whose rows hold more
	// than half of the files, so that they print unless it abstained.
	truncated := func(path string, abstained bool, unread *int64) apiv1.PathPatterns {
		var next *string
		if abstained {
			next = new("ts")
		}
		return apiv1.PathPatterns{
			Path: path, Abstained: &abstained, NextFolder: next, UnreadEntriesOnly: unread,
			Descriptors: apiv1.Measure{FileCount: new(int64(0))},
			Coverage:    apiv1.CoverageTruncated, Subtree: m(100, 422500000), Direct: m(40, 302109820), Caps: []string{"sample_limit"}, SampledFileCount: 100,
			Rows: []apiv1.PathPatternRow{ts}, Covered: ts.Matched, Outside: m(40, 302109820),
			ImmediateFolders: []apiv1.PathPatternFolder{{Name: "ts", Subtree: ts.Matched, PatternConfirmed: new(true)}},
			LargestFiles:     []apiv1.PathPatternFile{dump}, OutsideExamples: []apiv1.PathPatternFile{dump},
		}
	}
	counter := apiv1.PathPatterns{
		Descriptors: apiv1.Measure{FileCount: new(int64(0))},
		Subtree:     m(2, 20), Direct: m(2, 20), Covered: m(2, 20), Outside: apiv1.Measure{FileCount: new(int64(0))}, SampledFileCount: 2,
		Rows: []apiv1.PathPatternRow{{Pattern: "chrom{1}", Matched: m(2, 20), Fields: []apiv1.PathPatternField{{Placeholder: 1, Type: "counter", Min: new("11"), Max: new("20")}}}},
	}
	unexplained := func(path, name string) apiv1.PathPatterns {
		var report apiv1.PathPatterns
		body := `{"direct":{"file_count":0},"covered":{"file_count":0},"outside":{"file_count":0},"descriptors":{"file_count":0},"path":"` + path + `","caps":["folder_limit"],"subtree":{"file_count":10,"size_bytes":1000},"uncovered_branches":[{"name":"` + name + `","subtree":{"file_count":3,"size_bytes":100},"covered":{"file_count":1,"size_bytes":10},"unexplained_bytes":90}],"next_folder":"` + name + `"}`
		if err := json.Unmarshal([]byte(body), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	stopped := func(total *int64) apiv1.PathPatterns {
		row := apiv1.PathPatternRow{Pattern: "run-{1}.bin", Fields: []apiv1.PathPatternField{{Placeholder: 1, Type: "counter"}}, Matched: m(812000, 812000), Examples: []string{"run-1.bin"}}
		return apiv1.PathPatterns{
			Path: "lake/", Coverage: apiv1.CoverageTruncated, Subtree: m(812000, 812000), Direct: m(812000, 812000), SampledFileCount: 65536,
			Abstained: new(false), Rows: []apiv1.PathPatternRow{row}, Covered: row.Matched, Outside: m(0, 0), Descriptors: m(0, 0),
			ReadStopped: &apiv1.PathPatternReadStopped{LimitSeconds: 30, FileCount: total},
		}
	}
	grouped := func(second int) apiv1.PathPatterns {
		return apiv1.PathPatterns{Descriptors: apiv1.Measure{FileCount: new(int64(0))}, Subtree: m(12, 5940), Direct: m(12, 5940), Covered: m(12, 5940), Outside: m(0, 0), SampledFileCount: 12, Rows: []apiv1.PathPatternRow{
			{Pattern: "reads/sample.bam", Group: 1, Matched: m(6, 5400), Examples: []string{"reads/sample.bam"}},
			{Pattern: "reads/sample.bam.bai", Group: second, Matched: m(6, 540), Examples: []string{"reads/sample.bam.bai"}},
		}}
	}
	unsized := func(count int64, size *int64, unsized int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: size, UnsizedFiles: unsized}
	}
	known := apiv1.PathPatterns{
		Descriptors: unsized(0, new(int64(0)), 0), Subtree: unsized(2, new(int64(5400)), 1), Direct: unsized(2, new(int64(5400)), 1), Covered: unsized(2, new(int64(5400)), 1),
		Outside: unsized(0, new(int64(0)), 0), SampledFileCount: 2, LargestFiles: []apiv1.PathPatternFile{{Path: new("reads/sample.bam"), SizeBytes: new(int64(5400))}},
		Rows: []apiv1.PathPatternRow{
			{Pattern: "reads/sample.bam", Group: 1, Matched: unsized(1, new(int64(5400)), 0), Examples: []string{"reads/sample.bam"}},
			{Pattern: "reads/sample.bam.bai", Group: 1, Matched: unsized(1, nil, 1), Examples: []string{"reads/sample.bam.bai"}},
		},
	}
	// runs is the field of run-{1}.bin over run-01.bin to run-03.bin.
	runs := []apiv1.PathPatternField{{
		Placeholder: 1, Type: apiv1.PathPatternFieldTypeCounter, Min: new("01"), Max: new("03"), Distinct: new(3),
		RangeStatus: new(apiv1.PathPatternFieldRangeStatusComplete), MissingCount: new(int64(0)), FixedWidth: new(2),
		TopValues: []apiv1.PathPatternFieldValue{{Value: "01", FileCount: 1}, {Value: "02", FileCount: 1}, {Value: "03", FileCount: 1}},
	}}
	disk := func(count, length, allocated, unmeasured int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: new(length), AllocatedBytes: new(allocated), UnmeasuredEntries: unmeasured}
	}
	onDisk := apiv1.PathPatterns{
		StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Descriptors: disk(0, 0, 0, 0), Subtree: disk(4, 1<<30, 20480, 1), Direct: disk(4, 1<<30, 20480, 1), Covered: disk(3, 30, 12288, 0),
		Outside: disk(1, 1<<30, 0, 1), OtherEntries: new(disk(0, 0, 8192, 0)), SampledFileCount: 4,
		Rows:         []apiv1.PathPatternRow{{Pattern: "run-{1}.bin", Group: 1, Matched: disk(3, 30, 12288, 0), Fields: runs, Examples: []string{"run-01.bin"}}},
		LargestFiles: []apiv1.PathPatternFile{{Path: new("run-03.bin"), SizeBytes: new(int64(10)), AllocatedBytes: new(int64(4096))}},
	}
	lengths := func(count, length int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: new(length), UnmeasuredEntries: count}
	}
	noSpace := apiv1.PathPatterns{
		StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Descriptors: lengths(0, 0), Subtree: lengths(3, 30), Direct: lengths(3, 30), Covered: lengths(3, 30),
		Outside: lengths(0, 0), SampledFileCount: 3, Rows: []apiv1.PathPatternRow{{Pattern: "run-{1}.bin", Group: 1, Matched: lengths(3, 30), Fields: runs, Examples: []string{"run-01.bin"}}},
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
	relative := apiv1.PathPatterns{Descriptors: apiv1.Measure{FileCount: new(int64(0))}, Subtree: m(290, 2900), Direct: m(290, 2900), Covered: m(290, 2900), Outside: m(0, 0), SampledFileCount: 290, Rows: []apiv1.PathPatternRow{
		{Pattern: "runs/{1}/qc/{2}", Group: 1, Matched: m(258, 2580), Examples: []string{"runs/run-alpha/qc//run-alpha.aaaa.log"},
			Fields: []apiv1.PathPatternField{field(1, apiv1.PathPatternFieldTypeVar, "run-alpha", "run-beta"), paths}},
		{Pattern: "days/day={1}/{2}", Group: 2, Matched: m(32, 320), Examples: []string{"days/day=2026-11-24/aaaa_report.adww"},
			Fields: []apiv1.PathPatternField{day, reports}},
	}}
	long := apiv1.PathPatterns{
		Descriptors: apiv1.Measure{FileCount: new(int64(0))}, Coverage: apiv1.CoverageFull, Subtree: m(100, 102400), Direct: m(0, 0), Covered: m(100, 102400), Outside: m(0, 0), SampledFileCount: 100,
		Rows: []apiv1.PathPatternRow{{
			Pattern: "very/deeply/nested/archive/directory/with/long/segment/names/2026-01-01/shard-{1}.parquet",
			Fields:  []apiv1.PathPatternField{{Placeholder: 1, Type: "counter", Min: new("0001"), Max: new("9999")}},
			Matched: m(100, 102400),
		}},
	}
	half := 0.5
	estimate := apiv1.PathPatterns{
		StorageID: "bk_d6jc2u0fctc5g3p2m7hg", Coverage: apiv1.CoverageTruncated,
		Subtree:  apiv1.Measure{FileCount: new(int64(5000)), SizeBytes: new(int64(500000)), UnsizedFiles: 2},
		Direct:   m(0, 0),
		Estimate: &apiv1.PathPatternEstimate{EligibleFileCount: 5000, LargestFileCount: 32, UniformSampleSize: 4064, CoveredFileShare: half},
		Rows:     []apiv1.PathPatternRow{{Pattern: "{1}.log", Group: 1, EstimatedFileShare: &half}},
	}

	share := 0.75
	complete := apiv1.PathPatterns{
		Path:     "logs/",
		Subtree:  apiv1.Measure{FileCount: new(int64(5000)), SizeBytes: new(int64(500000))},
		Estimate: &apiv1.PathPatternEstimate{EligibleFileCount: 5000, LargestFileCount: 32, UniformSampleSize: 4064, CoveredFileShare: 0.75},
		Rows:     []apiv1.PathPatternRow{{Pattern: "{1}.log", Group: 1, EstimatedFileShare: &share, Examples: []string{"00001.log"}}},
	}

	for _, tc := range []struct {
		name          string
		report        apiv1.PathPatterns
		label, target string
		count         string
		disk, live    bool
		flags         []string
		width         int
		want          commandRun
	}{
		{"an incomplete listing", truncated("", false, nil), "archive:", "archive:", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:  at least 100 files · at least 402.9 MiB\n" +
				"  1 pattern holds at least 60 files (60%) · at least 114.8 MiB (28%) · from 100 sampled names\n" +
				"      FILES        SIZE  PATTERN\n" +
				"        ≥60  ≥114.8 MiB  ts/{2026-01-01T00:00:00Z..2026-01-03T00:00:00Z · endpoints}.json\n" +
				"                         e.g. ts/2026-01-01T00:00:00Z.json\n" +
				"  Outside the pattern: at least 40 files · at least 288.1 MiB\n",
			stderr: "warning: the listing is not complete\n",
		}},
		{"an incomplete listing that no pattern sums up", truncated("", true, nil), "archive:", "archive:", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:  at least 100 files · at least 402.9 MiB\n" +
				"  1 pattern holds 60% of the files · 28% of the bytes, too few to sum it up\n" +
				"      FILES        SIZE  PATTERN\n" +
				"        ≥60  ≥114.8 MiB  ts/{2026-01-01T00:00:00Z..2026-01-03T00:00:00Z · endpoints}.json\n" +
				"                         e.g. ts/2026-01-01T00:00:00Z.json\n" +
				"      FILES        SIZE  FOLDER\n" +
				"        ≥60  ≥114.8 MiB  ts/  · has a pattern\n" +
				"  at least 40 files directly in this folder · at least 288.1 MiB\n" +
				"  Largest file: dump (286.1 MiB)\n" +
				"  Next: varve patterns archive:ts/\n",
			stderr: "warning: the listing is not complete\n",
		}},
		{"unread entries only", truncated("", false, new(int64(3))), "archive:", "archive:", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:  100 files · 402.9 MiB\n" +
				"  1 pattern holds 60 files (60%) · 114.8 MiB (28%) · from 100 sampled names\n" +
				"      FILES        SIZE  PATTERN\n" +
				"         60   114.8 MiB  ts/{2026-01-01T00:00:00Z..2026-01-03T00:00:00Z · endpoints}.json\n" +
				"                         e.g. ts/2026-01-01T00:00:00Z.json\n" +
				"  Outside the pattern: 40 files · 288.1 MiB\n",
			stderr: "note: 3 entries could not be read\n",
		}},
		{"unread entries only below the inventory's root", truncated("nested/", false, new(int64(3))), "archive:nested/", "archive:nested/", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:nested/  100 files · 402.9 MiB\n" +
				"  1 pattern holds 60 files (60%) · 114.8 MiB (28%) · from 100 sampled names\n" +
				"      FILES        SIZE  PATTERN\n" +
				"         60   114.8 MiB  ts/{2026-01-01T00:00:00Z..2026-01-03T00:00:00Z · endpoints}.json\n" +
				"                         e.g. ts/2026-01-01T00:00:00Z.json\n" +
				"  Outside the pattern: 40 files · 288.1 MiB\n",
			stderr: "note: 3 entries could not be read in this inventory\n",
		}},
		{"a read stopped early", stopped(new(int64(2345678))), "archive:lake/", "archive:lake/", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:lake/  at least 812,000 files · at least 793.0 KiB\n" +
				"  1 pattern holds at least 812,000 files (100%) · at least 793.0 KiB (100%) · from 65,536 sampled names\n" +
				"      FILES        SIZE  PATTERN\n" +
				"   ≥812,000  ≥793.0 KiB  run-{counter}.bin\n" +
				"                         e.g. run-1.bin\n" +
				"  Outside the pattern: at least 0 files · at least 0 B\n",
			stderr: "warning: the read stopped early to answer within 30 seconds: these are the first 812,000 of 2,345,678 objects by name\n",
		}},
		{"a read stopped early of a count not known", stopped(nil), "archive:lake/", "archive:lake/", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:lake/  at least 812,000 files · at least 793.0 KiB\n" +
				"  1 pattern holds at least 812,000 files (100%) · at least 793.0 KiB (100%) · from 65,536 sampled names\n" +
				"      FILES        SIZE  PATTERN\n" +
				"   ≥812,000  ≥793.0 KiB  run-{counter}.bin\n" +
				"                         e.g. run-1.bin\n" +
				"  Outside the pattern: at least 0 files · at least 0 B\n",
			stderr: "warning: the read stopped early to answer within 30 seconds: these are the first 812,000 objects by name\n",
		}},
		{"a counter's endpoints", counter, "archive:", "archive:", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:  2 files · 20 B\n" +
				"  1 pattern holds 2 files (100%) · 20 B (100%) · from 2 sampled names\n" +
				"      FILES        SIZE  PATTERN\n" +
				"          2        20 B  chrom{11..20 · endpoints}\n" +
				"  Outside the pattern: 0 files · 0 B\n",
		}},
		{"rows of one group", grouped(1), "archive:", "archive:", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:  12 files · 5.8 KiB\n" +
				"  1 pattern holds 12 files (100%) · 5.8 KiB (100%) · from 12 sampled names\n" +
				"      FILES        SIZE  PATTERN\n" +
				"         12     5.8 KiB  per suffix: reads/sample{.bam,.bam.bai}\n" +
				"                .bam 6 files · 5.3 KiB | .bam.bai 6 files · 540 B\n" +
				"                         e.g. reads/sample.bam\n" +
				"  Outside the pattern: 0 files · 0 B\n" +
				"  Key: per suffix = files that differ only in their ending, counted together\n",
		}},
		{"rows of two groups", grouped(2), "archive:", "archive:", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:  12 files · 5.8 KiB\n" +
				"  2 patterns hold 12 files (100%) · 5.8 KiB (100%) · from 12 sampled names\n" +
				"      FILES        SIZE  PATTERN (largest first)\n" +
				"          6     5.3 KiB  reads/sample.bam\n" +
				"                         e.g. reads/sample.bam\n" +
				"          6       540 B  reads/sample.bam.bai\n" +
				"  Outside all 2 patterns: 0 files · 0 B\n",
		}},
		{"known sizes", known, "archive:", "archive:", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:  2 files · 5.3 KiB\n" +
				"  1 pattern holds 2 files (100%) · 5.3 KiB (100%) · from 2 sampled names\n" +
				"      FILES        SIZE  PATTERN\n" +
				"          2     5.3 KiB  per suffix: reads/sample{.bam,.bam.bai}\n" +
				"                .bam 1 file · 5.3 KiB | .bam.bai 1 file · unknown\n" +
				"                         e.g. reads/sample.bam\n" +
				"  Outside the pattern: 0 files · 0 B\n" +
				"  Key: per suffix = files that differ only in their ending, counted together\n",
			stderr: "note: 1 file under archive: has no recorded length and is not in the sizes\n",
		}},
		{"space on disk", onDisk, "work:", "work:", "", true, true, nil, 0, commandRun{
			// The coverage line's "of known space on disk (1 unsized
			// file)" is what the build prints today, from pathshape. The
			// contract (api/v1/spec/cli/commands/patterns-rows.md, Print
			// pattern coverage) words it "(known bytes; N unsized files)".
			// The two disagree, and which one changes awaits a maintainer's
			// decision; this literal pins the current output until then.
			stdout: "Listed live at 00:00 UTC\n" +
				"work:  4 files · 20.0 KiB on disk\n" +
				"  1 pattern holds 3 files (75%) · 12.0 KiB of known space on disk (1 unsized file) · from 4 sampled names\n" +
				"      FILES     ON DISK  PATTERN\n" +
				"          3    12.0 KiB  run-{01,02,03}.bin\n" +
				"                         e.g. run-01.bin\n" +
				"  Outside the pattern: 1 file · 0 B\n" +
				"  Folders and other entries: 8.0 KiB on disk\n",
			stderr: "note: 1 entry under work: has no recorded space on disk and is not in the sizes\n",
		}},
		{"space on disk not known, with --full", noSpace, "work:", "work:", "", true, true, []string{"full"}, 0, commandRun{
			stdout: "Listed live at 00:00 UTC\n" +
				"work:  3 files · unknown on disk\n" +
				"  1 pattern holds 3 files (100%) · unknown (an unknown share of space on disk) · from 3 sampled names\n" +
				"      FILES     ON DISK  PATTERN\n" +
				"          3     unknown  run-{01,02,03}.bin\n" +
				"                         e.g. run-01.bin\n" +
				"  Outside the pattern: 0 files · 0 B\n",
			stderr: "note: 3 entries under work: have no recorded space on disk and are not in the sizes\n",
		}},
		{"sizes of a Filesystem that records no space on disk", noSpace, "hd:", "hd:", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"hd:  3 files · 30 B\n" +
				"  1 pattern holds 3 files (100%) · 30 B (100%) · from 3 sampled names\n" +
				"      FILES        SIZE  PATTERN\n" +
				"          3        30 B  run-{01,02,03}.bin\n" +
				"                         e.g. run-01.bin\n" +
				"  Outside the pattern: 0 files · 0 B\n",
		}},
		{"fields of relative paths", relative, "archive:", "archive:", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:  290 files · 2.8 KiB\n" +
				"  2 patterns hold 290 files (100%) · 2.8 KiB (100%) · from 290 sampled names\n" +
				"      FILES        SIZE  PATTERN (largest first)\n" +
				"        258     2.5 KiB  runs/{run-alpha,run-beta}/qc/{>256 paths}\n" +
				"                         e.g. runs/run-alpha/qc//run-alpha.aaaa.log\n" +
				"         32       320 B  days/day={2026-11-24,2026-11-25}/{16 paths}\n" +
				"  Outside all 2 patterns: 0 files · 0 B\n" +
				"  Key: {N paths} = N different paths inside those folders\n",
		}},
		{"folders the rows leave unexplained", unexplained("a//", "it's here"), "archive:a//", "s3://bucket/a//", "", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:a//  10 files · 1000 B\n" +
				"  No pattern repeats here.\n" +
				"      FILES        SIZE  FOLDER (each holds 5% of the bytes or more)\n" +
				"          3       100 B  it's here/\n" +
				"  + other folders · 7 files · 900 B\n" +
				"  More than 32 folders here. To list them by size: varve du s3://bucket/a//\n" +
				"  Next: varve patterns 's3://bucket/a//it'\\''s here/'\n",
		}},
		{"folders with a typed --endpoint", unexplained("", "raw"), "archive:", "archive:", "", false, false, []string{"endpoint"}, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:  10 files · 1000 B\n" +
				"  No pattern repeats here.\n" +
				"      FILES        SIZE  FOLDER (each holds 5% of the bytes or more)\n" +
				"          3       100 B  raw/\n" +
				"  + other folders · 7 files · 900 B\n" +
				"  More than 32 folders here. To list them by size: varve --endpoint 'unix:/run/my varve' du archive:\n" +
				"  Next: varve --endpoint 'unix:/run/my varve' patterns archive:raw/\n",
		}},
		{"a narrow terminal", long, "archive:", "archive:", "", false, false, nil, 60, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"archive:  100 files · 100.0 KiB\n" +
				"  1 pattern holds 100 files (100%) · 100.0 KiB (100%)\n" +
				"    from 100 sampled names\n" +
				"      FILES        SIZE  PATTERN\n" +
				"        100   100.0 KiB  very/deeply/nested/archive/\n" +
				"                           directory/with/long/segment/\n" +
				"                           names/2026-01-01/\n" +
				"                           shard-{#}.parquet\n" +
				"  Outside the pattern: 0 files · 0 B\n" +
				"  Key: {#} = a number; --values shows ranges and counts\n",
		}},
		{"an estimate of a complete listing", complete, "lake:logs/", "lake:logs/", "varve inventory analyze lake --pattern-counts fresh", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"lake:logs/: 5,000 files, 488.3 KiB. Patterns estimated from a sample of 4,096 names; no file of a pattern was counted.\n" +
				"\n" +
				"  FILES  PATTERN\n" +
				"    ~75%  {1}.log\n" +
				"\n" +
				"Together about 75% of the files. No share of the bytes is estimated, so whether these patterns describe lake:logs/ is not decided.\n" +
				"To count them exactly: varve inventory analyze lake --pattern-counts fresh\n",
		}},
		{"an estimate", estimate, "lake:logs/", "lake:logs/", "varve inventory analyze lake --pattern-counts fresh", false, false, nil, 0, commandRun{
			stdout: "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
				"lake:logs/: at least 5,000 files, at least 488.3 KiB. Patterns estimated from a sample of 4,096 names; no file of a pattern was counted.\n" +
				"\n" +
				"  FILES  PATTERN\n" +
				"    ~50%  {1}.log\n" +
				"\n" +
				"Together about 50% of the files. No share of the bytes is estimated, so whether these patterns describe lake:logs/ is not decided.\n" +
				"To count them exactly: varve inventory analyze lake --pattern-counts fresh\n",
			stderr: "warning: the listing is not complete\n" +
				"note: 2 files under lake:logs/ have no recorded length and are not in the sizes\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			command := &cobra.Command{}
			command.SetOut(&stdout)
			command.SetErr(&stderr)
			a := &app{host: thisHost()}
			a.screen.width = tc.width
			for _, flag := range patternsTableFlags {
				command.Flags().Bool(flag, slices.Contains(tc.flags, flag), "")
			}
			command.Flags().StringVar(&a.flags.endpoint, "endpoint", "", "")
			if slices.Contains(tc.flags, "endpoint") {
				if err := command.Flags().Set("endpoint", "unix:/run/my varve"); err != nil {
					t.Fatal(err)
				}
			}
			tc.report.AlgorithmVersion = pathshape.AlgorithmVersion
			response := &apiv1.GetPathPatternsResponse{JSON200: &tc.report, Body: []byte(`{}`)}
			if err := a.writeSummary(command, time.Time{}, tc.label, tc.target, tc.count, response, tc.disk, tc.live); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS == "windows" {
				// The shell of the platform quotes the endpoint.
				tc.want.stdout = strings.ReplaceAll(tc.want.stdout, "'unix:/run/my varve'", `"unix:/run/my varve"`)
			}
			commandRun{stdout: stdout.String(), stderr: stderr.String()}.check(t, tc.want)
		})
	}
}

// TestSummaryRefusals is summary's text of each refusal: a time limit
// and a read limit with their two ways on, on the source it read, live
// where it read live; a large path with the step that reads it anyway
// and the step its reason gives; --read-large sent, and refused with a
// live read and where no inventory is in use; and an answer it cannot
// print or a disk of another machine.
func TestSummaryRefusals(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const filesystem = `{"id":"` + id + `","slug":"work","kind":"filesystem","live_listing":true,"filesystem":{"machine_id":"mch_d6jc2rofctc5g3p2m7f0","path":"/mnt/work"}}`
	timeLimit := refusal(http.StatusUnprocessableEntity, "PATH_PATTERNS_TIME_LIMIT", `{"entries_read": 21000000, "limit_seconds": 30}`)
	large := func(reason string) standInAnswer {
		return refusal(http.StatusUnprocessableEntity, "PATH_PATTERNS_READ_LIMIT", `{"entries_read": 0, "limit_entries": 1000000, "file_count": 2345678, "reason": "`+reason+`"}`)
	}
	// archive answers summary with answer, from storage.
	archive := func(storage string, answer standInAnswer) map[string][]standInAnswer {
		return map[string][]standInAnswer{
			"GET /api/v1/storage":                                       {ok(`{"items": [], "next_cursor": null, "total": 0}`)},
			"GET /api/v1/storage/archive":                               {ok(storage)},
			"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {answer},
			"GET /api/v1/public-bucket/path-patterns":                   {answer},
		}
	}
	live := strings.TrimSuffix(standInInventoried, "}") + `, "live_listing": true}`
	notListed := strings.TrimSuffix(standInArchive, "}") + `, "live_listing": true}`

	for _, tc := range []struct {
		name   string
		routes map[string][]standInAnswer
		args   []string
		want   commandRun
	}{
		{"a time limit", archive(standInInventoried, timeLimit), []string{"patterns", "archive:lake/"}, commandRun{
			exit: 1,
			stderr: "error: varve patterns exceeded 30 seconds: archive:lake/ holds at least 21,000,000 entries\n" +
				"  to see its folders by size: varve du archive:lake/ --depth 1\n" +
				"  to find the patterns of one folder of it: varve patterns archive:lake/FOLDER/\n",
		}},
		{"a time limit in json", archive(standInInventoried, timeLimit), []string{"patterns", "archive:lake/", "-o", "json"}, commandRun{
			exit: 1,
			stderr: "{\n" +
				"  \"error\": {\n" +
				"    \"code\": \"PATH_PATTERNS_TIME_LIMIT\",\n" +
				"    \"details\": {\n" +
				"      \"entries_read\": 21000000,\n" +
				"      \"limit_seconds\": 30\n" +
				"    },\n" +
				"    \"message\": \"the server's own words\",\n" +
				"    \"request_id\": null\n" +
				"  }\n" +
				"}\n",
		}},
		{"a time limit of a live read", archive(live, timeLimit), []string{"patterns", "archive:public/", "--live"}, commandRun{
			exit: 1,
			stderr: "error: varve patterns exceeded 30 seconds: archive:public/ holds at least 21,000,000 entries\n" +
				"  to see its folders by size: varve du --live archive:public/ --depth 1\n" +
				"  to find the patterns of one folder of it: varve patterns --live archive:public/FOLDER/\n",
		}},
		{"a time limit of an unrecorded Bucket", archive(live, timeLimit), []string{"patterns", "s3://example-public/public/", "--anonymous", "--s3-region", "eu-west-1", "--max-duration", "3s"}, commandRun{
			exit: 1,
			stderr: "error: varve patterns exceeded 30 seconds: s3://example-public/public/ holds at least 21,000,000 entries\n" +
				"  to see its folders by size: varve du --anonymous --s3-region eu-west-1 --max-duration 3s s3://example-public/public/ --depth 1\n" +
				"  to find the patterns of one folder of it: varve patterns --anonymous --s3-region eu-west-1 --max-duration 3s s3://example-public/public/FOLDER/\n",
		}},
		{"a time limit of a Bucket read live for want of an inventory", archive(notListed, timeLimit), []string{"patterns", "archive:public/"}, commandRun{
			exit: 1,
			stderr: "error: varve patterns exceeded 30 seconds: archive:public/ holds at least 21,000,000 entries\n" +
				"  to see its folders by size: varve du --live archive:public/ --depth 1\n" +
				"  to find the patterns of one folder of it: varve patterns --live archive:public/FOLDER/\n",
		}},
		{"a read limit", archive(standInInventoried, refusal(http.StatusUnprocessableEntity, "PATH_PATTERNS_READ_LIMIT", `{"entries_read": 1000001, "limit_entries": 1000000}`)), []string{"patterns", "archive:lake/"}, commandRun{
			exit: 1,
			stderr: "error: varve patterns reads at most 1,000,000 entries: archive:lake/ holds more\n" +
				"  to see its folders by size: varve du archive:lake/ --depth 1\n" +
				"  to find the patterns of one folder of it: varve patterns archive:lake/FOLDER/\n",
		}},
		{"a large path not registered", archive(standInInventoried, large("not_registered")), []string{"patterns", "archive:lake/"}, commandRun{
			exit: 1,
			stderr: "error: finding the patterns of archive:lake/ means reading 2,345,678 objects, more than the 1,000,000 read on request\n" +
				"  to read it anyway, within 30 seconds: varve patterns archive:lake/ --read-large\n" +
				"  to see its folders by size: varve du archive:lake/ --depth 1\n" +
				"  to store its patterns: varve inventory analyze archive\n" +
				"  if they are still not stored: varve register archive:lake/\n",
		}},
		{"a large path not analyzed", archive(standInInventoried, large("not_analyzed")), []string{"patterns", "archive:lake/"}, commandRun{
			exit: 1,
			stderr: "error: finding the patterns of archive:lake/ means reading 2,345,678 objects, more than the 1,000,000 read on request\n" +
				"  to read it anyway, within 30 seconds: varve patterns archive:lake/ --read-large\n" +
				"  to see its folders by size: varve du archive:lake/ --depth 1\n" +
				"  to store its patterns: varve inventory analyze archive\n",
		}},
		{"a large path of a prefix listing", archive(standInInventoried, large("prefix_listing")), []string{"patterns", "archive:lake/"}, commandRun{
			exit: 1,
			stderr: "error: finding the patterns of archive:lake/ means reading 2,345,678 objects, more than the 1,000,000 read on request\n" +
				"  to read it anyway, within 30 seconds: varve patterns archive:lake/ --read-large\n" +
				"  to see its folders by size: varve du archive:lake/ --depth 1\n" +
				"  to list what it holds, a page at a time: varve ls archive:lake/\n",
		}},
		{"a large path for a later reason", archive(standInInventoried, large("a_later_reason")), []string{"patterns", "archive:lake/"}, commandRun{
			exit: 1,
			stderr: "error: finding the patterns of archive:lake/ means reading 2,345,678 objects, more than the 1,000,000 read on request\n" +
				"  to read it anyway, within 30 seconds: varve patterns archive:lake/ --read-large\n" +
				"  to see its folders by size: varve du archive:lake/ --depth 1\n",
		}},
		{"a large path read anyway", archive(standInInventoried, timeLimit), []string{"patterns", "archive:lake/", "--read-large"}, commandRun{
			exit: 1,
			stderr: "error: varve patterns exceeded 30 seconds: archive:lake/ holds at least 21,000,000 entries\n" +
				"  to see its folders by size: varve du archive:lake/ --depth 1\n" +
				"  to find the patterns of one folder of it: varve patterns archive:lake/FOLDER/\n",
		}},
		{"--read-large of a live read", archive(standInInventoried, timeLimit), []string{"patterns", "archive:lake/", "--read-large", "--live"}, commandRun{
			exit: 2,
			stderr: "error: --read-large and --live cannot be used together: --read-large reads the inventory in use\n" +
				"  see: varve patterns --help\n",
		}},
		{"--read-large of an anonymous read", archive(standInInventoried, timeLimit), []string{"patterns", "archive:lake/", "--read-large", "--anonymous"}, commandRun{
			exit: 2,
			stderr: "error: --read-large and --anonymous cannot be used together: --read-large reads an inventory, which an unrecorded Bucket does not have\n" +
				"  see: varve patterns --help\n",
		}},
		{"--read-large with no inventory in use", archive(standInArchive, timeLimit), []string{"patterns", "archive:lake/", "--read-large"}, commandRun{
			exit: 2,
			stderr: "error: --read-large reads the inventory in use\n" +
				"  see: varve patterns --help\n",
		}},
		{"a null file count", archive(standInArchive, ok(`{"subtree":{"file_count":null},"covered":{"file_count":0},"outside":{"file_count":0},"descriptors":{"file_count":0}}`)), []string{"patterns", "archive:"}, commandRun{
			exit: 1,
			stderr: "error: the patterns answer contains a null file count\n" +
				"  this is a fault in varve; --verbose shows the request\n" +
				"  report it with varve version output at https://github.com/varveio/varve/issues\n",
		}},
		{"a disk of another machine", map[string][]standInAnswer{
			"GET /api/v1/storage/work":                      {ok(filesystem)},
			"GET /api/v1/storage/" + id:                     {ok(filesystem)},
			"GET /api/v1/record":                            {ok(`{"own_machine":{"id":"mch_d6jc2rofctc5g3p2m7hg"}}`)},
			"GET /api/v1/storage/" + id + "/path-patterns":  {{status: http.StatusConflict, body: `{"error":{"code":"ON_OTHER_MACHINE","message":"filesystem is on another machine","details":{"machine_id":"mch_d6jc2rofctc5g3p2m7f0","storage_id":"` + id + `"},"request_id":null}}`}},
			"GET /api/v1/machines/mch_d6jc2rofctc5g3p2m7f0": {ok(`{"id":"mch_d6jc2rofctc5g3p2m7f0","slug":"other"}`)},
		}, []string{"patterns", "work:"}, commandRun{
			exit: 1,
			stderr: "error: work is a disk of the machine other, not of the one this record is on\n" +
				"  to list it on other: varve inventory create work\n",
		}},
		{"a disk of another machine the server does not find", map[string][]standInAnswer{
			"GET /api/v1/storage/work":                      {ok(filesystem)},
			"GET /api/v1/storage/" + id:                     {ok(filesystem)},
			"GET /api/v1/record":                            {ok(`{"own_machine":{"id":"mch_d6jc2rofctc5g3p2m7hg"}}`)},
			"GET /api/v1/storage/" + id + "/path-patterns":  {{status: http.StatusConflict, body: `{"error":{"code":"ON_OTHER_MACHINE","message":"filesystem is on another machine","details":{"machine_id":"mch_d6jc2rofctc5g3p2m7f0","storage_id":"` + id + `"},"request_id":null}}`}},
			"GET /api/v1/machines/mch_d6jc2rofctc5g3p2m7f0": {refusal(http.StatusNotFound, "MACHINE_NOT_FOUND", `{"machine": "mch_d6jc2rofctc5g3p2m7f0"}`)},
		}, []string{"patterns", "work:"}, commandRun{
			exit: 1,
			stderr: "error: work is a disk of the machine mch_d6jc2rofctc5g3p2m7f0, not of the one this record is on\n" +
				"  to list it on mch_d6jc2rofctc5g3p2m7f0: varve inventory create work\n",
		}},
		{"a disk of another machine, as an older server names it", map[string][]standInAnswer{
			"GET /api/v1/storage/work":                     {ok(filesystem)},
			"GET /api/v1/storage/" + id:                    {ok(filesystem)},
			"GET /api/v1/record":                           {ok(`{"own_machine":{"id":"mch_d6jc2rofctc5g3p2m7hg"}}`)},
			"GET /api/v1/storage/" + id + "/path-patterns": {{status: http.StatusConflict, body: `{"error":{"code":"ON_OTHER_MACHINE","message":"filesystem is on another machine","details":{"machine":"other","storage_id":"` + id + `"},"request_id":null}}`}},
		}, []string{"patterns", "work:"}, commandRun{
			exit: 1,
			stderr: "error: work is a disk of the machine other, not of the one this record is on\n" +
				"  to list it on other: varve inventory create work\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, stand := serveRoutes(t, tc.routes)
			got := runAgainst(t, server, tc.args...)
			got.check(t, tc.want)
			if read := slices.Contains(tc.args, "--read-large"); got.exit != 2 && read != strings.Contains(stand.sent[len(stand.sent)-1].query, "read_large=true") {
				t.Errorf("--read-large %t sent %q", read, stand.sent[len(stand.sent)-1].query)
			}
		})
	}
}

// TestWriteSummaryTSV writes a row of each pattern, as the answer has it and
// as the table shows it, with the verdict and coverage of the answer: with
// its space on disk for a Filesystem, and with nothing counted for an
// estimate.
func TestWriteSummaryTSV(t *testing.T) {
	disk := apiv1.Measure{FileCount: new(int64(3)), SizeBytes: new(int64(30)), AllocatedBytes: new(int64(12288))}
	share := 0.75
	complete, distinct := apiv1.PathPatternFieldRangeStatusComplete, 30
	row := apiv1.PathPatternRow{
		Pattern: "run-{1}.bin", Group: 1, Matched: disk, Examples: []string{"run-01.bin"},
		Fields: []apiv1.PathPatternField{{Placeholder: 1, Type: apiv1.PathPatternFieldTypeCounter, Min: new("01"), Max: new("30"), Distinct: &distinct, RangeStatus: &complete}},
	}
	for _, tc := range []struct {
		report apiv1.PathPatterns
		want   string
	}{
		{apiv1.PathPatterns{StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Coverage: apiv1.CoverageFull, Abstained: new(false), Rows: []apiv1.PathPatternRow{row}},
			"run-{1}.bin\trun-{01..30}.bin\t3\t30\trun-01.bin\t0\t12288\tfalse\tfull\n"},
		// Patterns that do not sum the folder up are rows as well.
		{apiv1.PathPatterns{StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Coverage: apiv1.CoverageTruncated, Abstained: new(true), Rows: []apiv1.PathPatternRow{row}},
			"run-{1}.bin\trun-{01..30}.bin\t3\t30\trun-01.bin\t0\t12288\ttrue\ttruncated\n"},
		{apiv1.PathPatterns{Coverage: apiv1.CoverageFull, Estimate: &apiv1.PathPatternEstimate{CoveredFileShare: share}, Rows: []apiv1.PathPatternRow{{Pattern: "{1}.log", Group: 1, EstimatedFileShare: &share, Examples: []string{"00001.log"}}}},
			"{1}.log\t{1}.log\t\\N\t\\N\t00001.log\t\\N\t\\N\t\\N\tfull\n"},
	} {
		var tsv bytes.Buffer
		if err := writeSummaryTSV(&tsv, &tc.report, true); err != nil {
			t.Fatal(err)
		}
		if tsv.String() != tc.want {
			t.Errorf("tsv = %q, want %q", tsv.String(), tc.want)
		}
	}
}

// TestSummaryFolderCommandsReadAsAsked keeps the source flags of a live
// read in the commands of the report, and the flags of the table in the one
// that prints another, and reads live in them a Bucket
// read live for want of an inventory.
func TestSummaryFolderCommandsReadAsAsked(t *testing.T) {
	const report = `{"path":"public/","direct":{"file_count":0},"covered":{"file_count":0},"outside":{"file_count":10},"descriptors":{"file_count":0},
		"coverage":"full","algorithm_version":"sample-frozen-22","next_folder":"raw","abstained":true,"caps":["folder_limit"],"subtree":{"file_count":10,"size_bytes":1000},
		"uncovered_branches":[{"name":"raw","subtree":{"file_count":3,"size_bytes":100},"covered":{"file_count":0},"unexplained_bytes":100}]}`
	for _, tc := range []struct {
		storage, target, flags, typed string
	}{
		{strings.TrimSuffix(standInInventoried, "}") + `,"live_listing":true}`, "archive:public/", "--live", "--live"},
		{standInInventoried, "s3://example-public/public/", "--anonymous --s3-region eu-west-1 --max-duration 3s", "--anonymous --s3-region eu-west-1 --max-duration 3s"},
		{strings.TrimSuffix(standInArchive, "}") + `,"live_listing":true}`, "archive:public/", "", "--live"},
	} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage":                                       {ok(`{"items":[],"next_cursor":null,"total":0}`)},
			"GET /api/v1/public-bucket/path-patterns":                   {ok(report)},
			"GET /api/v1/storage/archive":                               {ok(tc.storage)},
			"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {ok(report)},
		})
		got := runAgainst(t, server, append([]string{"patterns", tc.target, "--values", "--outside"}, strings.Fields(tc.flags)...)...)
		if got.exit != 0 || !strings.Contains(got.stdout, "Next: varve patterns "+tc.typed+" --values --outside "+tc.target+"raw/\n") ||
			!strings.Contains(got.stdout, "To list them by size: varve du "+tc.typed+" "+tc.target+"\n") {
			t.Errorf("%s %s: want both commands to read with %q, got %+v", tc.target, tc.flags, tc.typed, got)
		}
	}
}

// TestSummaryLargePathSteps leaves out the steps that write the record for
// a read-only server, and every step for a typed target that names a
// secret, as the other summary limits do; a target that begins with a
// dash follows every flag, after "--".
func TestSummaryLargePathSteps(t *testing.T) {
	details := failureDetails{"entries_read": float64(0), "limit_entries": float64(1000000), "file_count": float64(2345678), "reason": "not_registered"}
	for _, tc := range []struct {
		text     failureText
		sentence string
		steps    []string
	}{
		{summaryLargeText(thisHost(), details, "archive:lake/", "archive:lake/", "archive", true),
			"finding the patterns of archive:lake/ means reading 2,345,678 objects, more than the 1,000,000 read on request",
			[]string{"varve patterns archive:lake/ --read-large", "varve du archive:lake/ --depth 1"}},
		{summaryLargeText(thisHost(), failureDetails{"limit_entries": float64(1000000), "file_count": float64(5000000), "reason": "not_registered"}, "archive:lake/", "archive:lake/", "archive", true),
			"finding the patterns of archive:lake/ means reading 5,000,000 objects, more than the 1,000,000 read on request",
			[]string{"varve patterns archive:lake/ --read-large", "varve du archive:lake/ --depth 1"}},
		{summaryLargeText(thisHost(), failureDetails{"limit_entries": float64(1000000), "file_count": float64(100000000), "reason": "not_analyzed"}, "archive:lake/", "archive:lake/", "archive", false),
			"finding the patterns of archive:lake/ means reading 100,000,000 objects, more than the 1,000,000 read on request",
			[]string{"varve patterns archive:lake/ --read-large", "varve du archive:lake/ --depth 1", "varve inventory analyze archive"}},
		{summaryLargeText(thisHost(), failureDetails{"limit_entries": float64(1000000), "file_count": float64(5000001), "reason": "not_registered"}, "archive:lake/", "archive:lake/", "archive", true),
			"finding the patterns of archive:lake/ means reading 5,000,001 objects, more than the 1,000,000 read on request",
			[]string{"varve patterns archive:lake/ --read-large"}},
		{summaryLargeText(thisHost(), failureDetails{"limit_entries": float64(1000000), "file_count": float64(100000001), "reason": "not_analyzed"}, "archive:lake/", "archive:lake/", "archive", false),
			"finding the patterns of archive:lake/ means reading 100,000,001 objects, more than the 1,000,000 read on request",
			[]string{"varve patterns archive:lake/ --read-large", "varve inventory analyze archive"}},
		{summaryLargeText(thisHost(), details, "s3://[redacted]@bucket/lake/", "s3://key:secret@bucket/lake/", "archive", false),
			"finding the patterns of s3://[redacted]@bucket/lake/ means reading 2,345,678 objects, more than the 1,000,000 read on request", nil},
		{summaryLargeText(thisHost(), details, "-lake/", "-lake/", "archive", false),
			"finding the patterns of -lake/ means reading 2,345,678 objects, more than the 1,000,000 read on request",
			[]string{"varve patterns --read-large -- -lake/", "varve du --depth 1 -- -lake/", "varve inventory analyze archive", "varve register -- -lake/"}},
	} {
		var steps []string
		for _, step := range tc.text.steps {
			steps = append(steps, step.text)
		}
		if tc.text.sentence != tc.sentence || !slices.Equal(steps, tc.steps) {
			t.Errorf("text = %q %q, want %q %q", tc.text.sentence, steps, tc.sentence, tc.steps)
		}
	}
}

// TestSummaryOutside verifies that --outside appends every retained
// outside_examples entry and every descriptor_files entry at full width,
// respects inventory vs live lower bounds, unread_entries_only, Filesystem
// on-disk sizes, --full, empty lists, and estimates.
func TestSummaryOutside(t *testing.T) {
	measure := func(count, size int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: &size}
	}
	row := apiv1.PathPatternRow{
		Pattern:  "runs/run-{1}.bin",
		Fields:   []apiv1.PathPatternField{{Placeholder: 1, Type: "counter", Min: new("01"), Max: new("20")}},
		Matched:  measure(20, 20000),
		Examples: []string{"runs/run-01.bin"},
	}
	outsideExamples := []apiv1.PathPatternFile{
		{Path: new("README.md"), SizeBytes: new(int64(1208))},
		{Path: new("LICENSE"), SizeBytes: new(int64(512))},
		{Path: new("manifest.json"), SizeBytes: new(int64(24000))},
		{Path: new("notes/changelog.txt"), SizeBytes: new(int64(4096))},
		{Path: new("very/deeply/nested/archive/directory/with/long/segment/names/outlier-1.tar.gz"), SizeBytes: new(int64(10 * 1024 * 1024))},
		{Path: new("outlier-2.bin"), SizeBytes: nil},
		{Path: nil, SizeBytes: new(int64(2048))},
		{Path: new("outlier-4.dat"), SizeBytes: new(int64(300))},
	}
	descriptorFiles := []apiv1.PathPatternDescriptor{
		{Name: "COPYING", Nearest: nil, Matched: apiv1.Measure{FileCount: new(int64(1)), SizeBytes: nil}},
		{Name: "LICENSE", Nearest: new("LICENSE"), Matched: measure(1, 512)},
		{Name: "README.md", Nearest: new("README.md"), Matched: measure(3, 3600)},
		{Name: "manifest.json", Nearest: new("nested/manifest.json"), Matched: measure(2, 48000)},
	}
	report := apiv1.PathPatterns{
		StorageID:        "bk_d6jc2u0fctc5g3p2m7hg",
		Coverage:         apiv1.CoverageFull,
		Subtree:          measure(28, 10550000),
		Direct:           measure(8, 10530000),
		Covered:          row.Matched,
		Outside:          measure(8, 10530000),
		OutsideExamples:  outsideExamples,
		Descriptors:      measure(7, 52112),
		DescriptorFiles:  descriptorFiles,
		ImmediateFolders: []apiv1.PathPatternFolder{{Name: "runs", Subtree: row.Matched, PatternConfirmed: new(true)}},
		AlgorithmVersion: pathshape.AlgorithmVersion,
		NextFolder:       new("runs"),
		LargestFiles:     []apiv1.PathPatternFile{{Path: new("outlier-1.tar.gz"), SizeBytes: new(int64(10 * 1024 * 1024))}},
		SampledFileCount: 28,
		Rows:             []apiv1.PathPatternRow{row},
	}

	type opts struct {
		outside bool
		full    bool
		live    bool
		width   int
	}
	render := func(r apiv1.PathPatterns, o opts) (string, string) {
		var stdout, stderr bytes.Buffer
		cmd := &cobra.Command{}
		cmd.Flags().Bool("outside", o.outside, "")
		cmd.Flags().Bool("full", o.full, "")
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		a := &app{host: thisHost()}
		a.screen.width = o.width
		if err := a.writeSummary(cmd, time.Time{}, "archive:", "archive:", "", &apiv1.GetPathPatternsResponse{JSON200: &r, Body: []byte(`{}`)}, strings.HasPrefix(string(r.StorageID), "fs_"), o.live); err != nil {
			t.Fatal(err)
		}
		return stdout.String(), stderr.String()
	}

	const wantOutsideBlock = "  Outside examples:\n" +
		"    README.md (1.2 KiB)\n" +
		"    LICENSE (512 B)\n" +
		"    manifest.json (23.4 KiB)\n" +
		"    notes/changelog.txt (4.0 KiB)\n" +
		"    very/deeply/nested/archive/directory/with/long/segment/names/outlier-1.tar.gz (10.0 MiB)\n" +
		"    outlier-2.bin (unknown)\n" +
		"    [path omitted] (2.0 KiB)\n" +
		"    outlier-4.dat (300 B)\n" +
		"  README, LICENSE and similar files, in the patterns or outside them:\n" +
		"    COPYING · 1 file · unknown · nearest [path omitted]\n" +
		"    LICENSE · 1 file · 512 B · nearest LICENSE\n" +
		"    README.md · 3 files · 3.5 KiB · nearest README.md\n" +
		"    manifest.json · 2 files · 46.9 KiB · nearest nested/manifest.json\n"

	// The patterns hold under 1% of the bytes, so the default is the
	// folders view.
	const wantReport = `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  28 files · 10.1 MiB
  1 pattern holds 71% of the files · <1% of the bytes, too few to sum it up
      FILES        SIZE  PATTERN
         20    19.5 KiB  runs/run-{01..20 · endpoints}.bin
                         e.g. runs/run-01.bin
      FILES        SIZE  FOLDER
         20    19.5 KiB  runs/  · has a pattern
  8 files directly in this folder · 10.0 MiB
  Largest file: outlier-1.tar.gz (10.0 MiB)
  Next: varve patterns archive:runs/
`
	// The command of another folder keeps the flag.
	wantWithOutside := strings.Replace(wantReport, "varve patterns ", "varve patterns --outside ", 1) + wantOutsideBlock

	const wantFullReport = `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  28 files · 10.1 MiB
  1 pattern holds 20 files (71%) · 19.5 KiB (<1%) · from 28 sampled names
  Ranges show the smallest and largest values seen. A name with letters in place of a numeric range, such as chrX among chr1 to chr22, is in another row or outside the rows.
      FILES        SIZE  PATTERN
         20    19.5 KiB  runs/run-{01..20 · endpoints}.bin
                         e.g. runs/run-01.bin
  Outside the pattern: 8 files · 10.0 MiB
  Outside, e.g. README.md (1.2 KiB), LICENSE (512 B), manifest.json (23.4 KiB), notes/changelog.txt (4.0 KiB), very/deeply/nested/archive/directory/with/long/segment/names/outlier-1.tar.gz (10.0 MiB), outlier-2.bin (unknown), [path omitted] (2.0 KiB), outlier-4.dat (300 B)
  One file is 99% of the bytes: outlier-1.tar.gz (10.0 MiB)
  README, LICENSE and similar files, in the patterns or outside them · 7 files · 50.9 KiB · e.g. LICENSE, README.md, nested/manifest.json
  Next: varve patterns --full --outside archive:runs/
`

	invTrunc := report
	invTrunc.Coverage = apiv1.CoverageTruncated

	unreadOnly := invTrunc
	unreadOnly.UnreadEntriesOnly = new(int64(3))

	fsReport := apiv1.PathPatterns{
		AlgorithmVersion: pathshape.AlgorithmVersion,
		StorageID:        "fs_d6jc2s8fctc5g3p2m7g0",
		Coverage:         apiv1.CoverageFull,
		Subtree:          apiv1.Measure{FileCount: new(int64(2)), SizeBytes: new(int64(100)), AllocatedBytes: new(int64(8192))},
		Direct:           apiv1.Measure{FileCount: new(int64(2)), SizeBytes: new(int64(100)), AllocatedBytes: new(int64(8192))},
		Covered:          apiv1.Measure{FileCount: new(int64(0)), SizeBytes: new(int64(0)), AllocatedBytes: new(int64(0))},
		Outside:          apiv1.Measure{FileCount: new(int64(2)), SizeBytes: new(int64(100)), AllocatedBytes: new(int64(8192))},
		OutsideExamples:  []apiv1.PathPatternFile{{Path: new("README.md"), SizeBytes: new(int64(100)), AllocatedBytes: new(int64(4096))}},
		Descriptors:      apiv1.Measure{FileCount: new(int64(1)), SizeBytes: new(int64(100)), AllocatedBytes: new(int64(4096))},
		DescriptorFiles:  []apiv1.PathPatternDescriptor{{Name: "README.md", Nearest: new("README.md"), Matched: apiv1.Measure{FileCount: new(int64(1)), SizeBytes: new(int64(100)), AllocatedBytes: new(int64(4096))}}},
		SampledFileCount: 2,
	}

	empty := report
	empty.OutsideExamples = nil
	empty.DescriptorFiles = nil

	share := 0.75
	estimate := apiv1.PathPatterns{
		StorageID:       "bk_d6jc2u0fctc5g3p2m7hg",
		Subtree:         measure(5000, 500000),
		Estimate:        &apiv1.PathPatternEstimate{EligibleFileCount: 5000, LargestFileCount: 32, UniformSampleSize: 4064, CoveredFileShare: share},
		Rows:            []apiv1.PathPatternRow{{Pattern: "{1}.log", Group: 1, EstimatedFileShare: &share}},
		OutsideExamples: outsideExamples[:1],
		DescriptorFiles: descriptorFiles[:1],
	}

	const notComplete = "warning: the listing is not complete\n"
	for _, tc := range []struct {
		name   string
		report apiv1.PathPatterns
		opts   opts
		stdout string
		stderr string
	}{
		{"without --outside", report, opts{}, wantReport, ""},
		{"after Next:", report, opts{outside: true}, wantWithOutside, ""},
		// The longest outside path is wider than the terminal; the lines of
		// the report before it all fit.
		{"full width in a terminal of 80", report, opts{outside: true, width: 80}, wantWithOutside, ""},
		// Descriptor counts and known sizes are lower bounds; an unknown
		// size and the size of one outside example are not.
		{"truncated inventory", invTrunc, opts{outside: true}, `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  at least 28 files · at least 10.1 MiB
  1 pattern holds 71% of the files · <1% of the bytes, too few to sum it up
      FILES        SIZE  PATTERN
        ≥20   ≥19.5 KiB  runs/run-{01..20 · endpoints}.bin
                         e.g. runs/run-01.bin
      FILES        SIZE  FOLDER
        ≥20   ≥19.5 KiB  runs/  · has a pattern
  at least 8 files directly in this folder · at least 10.0 MiB
  Largest file: outlier-1.tar.gz (10.0 MiB)
  Next: varve patterns --outside archive:runs/
  Outside examples:
    README.md (1.2 KiB)
    LICENSE (512 B)
    manifest.json (23.4 KiB)
    notes/changelog.txt (4.0 KiB)
    very/deeply/nested/archive/directory/with/long/segment/names/outlier-1.tar.gz (10.0 MiB)
    outlier-2.bin (unknown)
    [path omitted] (2.0 KiB)
    outlier-4.dat (300 B)
  README, LICENSE and similar files, in the patterns or outside them:
    COPYING · at least 1 file · unknown · nearest [path omitted]
    LICENSE · at least 1 file · at least 512 B · nearest LICENSE
    README.md · at least 3 files · at least 3.5 KiB · nearest README.md
    manifest.json · at least 2 files · at least 46.9 KiB · nearest nested/manifest.json
`, notComplete},
		{"truncated live listing", invTrunc, opts{outside: true, live: true}, `Listed live at 00:00 UTC
archive:  ≥28 files · ≥10.1 MiB
  1 pattern holds 71% of the files · <1% of the bytes, too few to sum it up
      FILES        SIZE  PATTERN
        ≥20   ≥19.5 KiB  runs/run-{01..20 · endpoints}.bin
                         e.g. runs/run-01.bin
      FILES        SIZE  FOLDER
        ≥20   ≥19.5 KiB  runs/  · has a pattern
  ≥8 files directly in this folder · ≥10.0 MiB
  Largest file: outlier-1.tar.gz (10.0 MiB)
  Next: varve patterns --live --outside archive:runs/
  Outside examples:
    README.md (1.2 KiB)
    LICENSE (512 B)
    manifest.json (23.4 KiB)
    notes/changelog.txt (4.0 KiB)
    very/deeply/nested/archive/directory/with/long/segment/names/outlier-1.tar.gz (10.0 MiB)
    outlier-2.bin (unknown)
    [path omitted] (2.0 KiB)
    outlier-4.dat (300 B)
  README, LICENSE and similar files, in the patterns or outside them:
    COPYING · ≥1 file · unknown · nearest [path omitted]
    LICENSE · ≥1 file · ≥512 B · nearest LICENSE
    README.md · ≥3 files · ≥3.5 KiB · nearest README.md
    manifest.json · ≥2 files · ≥46.9 KiB · nearest nested/manifest.json
`, notComplete},
		{"unread entries only", unreadOnly, opts{outside: true}, wantWithOutside, "note: 3 entries could not be read\n"},
		{"--full", report, opts{outside: true, full: true}, wantFullReport + wantOutsideBlock, ""},
		{"Filesystem space on disk", fsReport, opts{outside: true}, `Inventory as of 0001-01-01 00:00 UTC · 0s ago
archive:  2 files · 8.0 KiB on disk
  No pattern repeats here.
  All 2 files are directly in this folder, in no folder under it.
  Outside examples:
    README.md (4.0 KiB)
  README, LICENSE and similar files, in the patterns or outside them:
    README.md · 1 file · 4.0 KiB · nearest README.md
`, ""},
		{"empty lists", empty, opts{outside: true}, strings.TrimSuffix(wantWithOutside, wantOutsideBlock), ""},
		{"estimate", estimate, opts{outside: true}, "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
			"archive:: 5,000 files, 488.3 KiB. Patterns estimated from a sample of 4,096 names; no file of a pattern was counted.\n\n" +
			"  FILES  PATTERN\n    ~75%  {1}.log\n\n" +
			"Together about 75% of the files. No share of the bytes is estimated, so whether these patterns describe archive: is not decided.\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr := render(tc.report, tc.opts)
			if stdout != tc.stdout {
				t.Errorf("stdout:\n%s\nwant:\n%s", stdout, tc.stdout)
			}
			if stderr != tc.stderr {
				t.Errorf("stderr = %q, want %q", stderr, tc.stderr)
			}
		})
	}
}

// TestSummaryOutsideHostileEscaping escapes control characters, ANSI
// sequences, bidi controls and component-end spaces in outside_examples
// and descriptor_files.
func TestSummaryOutsideHostileEscaping(t *testing.T) {
	measure := func(count, size int64) apiv1.Measure {
		return apiv1.Measure{FileCount: new(count), SizeBytes: &size}
	}
	report := apiv1.PathPatterns{
		StorageID:        "bk_d6jc2u0fctc5g3p2m7hg",
		Coverage:         apiv1.CoverageFull,
		Subtree:          measure(2, 200),
		Direct:           measure(2, 200),
		Covered:          measure(0, 0),
		Outside:          measure(2, 200),
		OutsideExamples:  []apiv1.PathPatternFile{{Path: new("bad\x1b[31m/line\nbreak/end "), SizeBytes: new(int64(100))}},
		Descriptors:      measure(1, 100),
		DescriptorFiles:  []apiv1.PathPatternDescriptor{{Name: "README\u202emd ", Nearest: new(" dir/README\u202emd "), Matched: measure(1, 100)}},
		SampledFileCount: 2,
		AlgorithmVersion: pathshape.AlgorithmVersion,
	}

	var stdout bytes.Buffer
	cmd := &cobra.Command{}
	cmd.Flags().Bool("outside", true, "")
	cmd.SetOut(&stdout)
	if err := (&app{host: thisHost()}).writeSummary(cmd, time.Time{}, "archive:", "archive:", "", &apiv1.GetPathPatternsResponse{JSON200: &report, Body: []byte(`{}`)}, false, false); err != nil {
		t.Fatal(err)
	}
	got := stdout.String()
	for _, forbidden := range []string{"\x1b", "\u202e", "line\nbreak"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("raw hostile sequence %q leaked into output:\n%q", forbidden, got)
		}
	}
	want := "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
		"archive:  2 files · 200 B\n" +
		"  No pattern repeats here.\n" +
		"  All 2 files are directly in this folder, in no folder under it.\n" +
		"  Outside examples:\n" +
		`    bad\u{1B}[31m/line\u{A}break/end\u{20} (100 B)` + "\n" +
		"  README, LICENSE and similar files, in the patterns or outside them:\n" +
		`    README\u{202E}md\u{20} · 1 file · 100 B · nearest \u{20}dir/README\u{202E}md\u{20}` + "\n"
	if got != want {
		t.Errorf("hostile escaping stdout:\n%s\nwant:\n%s", got, want)
	}
}

// TestSummaryOutsideCommand exercises --outside through the full CLI flag
// parser and HTTP client: table prints the extra sections while sending the
// same request query as without --outside, as TSV and JSON do.
func TestSummaryOutsideCommand(t *testing.T) {
	const wantQuery = "path="
	const body = `{"storage_id":"bk_d6jc2u0fctc5g3p2m7hg","path":"","coverage":"full","algorithm_version":"sample-frozen-24","subtree":{"file_count":3,"size_bytes":1300},"direct":{"file_count":3,"size_bytes":1300},"covered":{"file_count":2,"size_bytes":1000},"outside":{"file_count":1,"size_bytes":300},"outside_examples":[{"path":"README.md","size_bytes":300,"allocated_bytes":null}],"descriptors":{"file_count":1,"size_bytes":300},"descriptor_files":[{"name":"README.md","nearest":"README.md","matched":{"file_count":1,"size_bytes":300}}],"sampled_file_count":3,"rows":[{"pattern":"part-{1}.bin","fields":[{"placeholder":1,"type":"counter","min":"1","max":"2"}],"group":1,"matched":{"file_count":2,"size_bytes":1000,"unsized_files":0,"allocated_bytes":null},"examples":["part-1.bin"]}]}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                               {ok(standInInventoried)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns": {ok(body)},
		"POST /api/v1/paths/query":                                  {ok(`{"items":[],"next_cursor":null,"total":0}`)},
	})

	const wantReport = `Inventory as of 0001-01-01 00:00 UTC · @AGE@
archive:  3 files · 1.3 KiB
  1 pattern holds 2 files (67%) · 1000 B (77%) · from 3 sampled names
      FILES        SIZE  PATTERN
          2      1000 B  part-{1..2 · endpoints}.bin
                         e.g. part-1.bin
  Outside the pattern: 1 file · 300 B
`
	const wantAdded = "  Outside examples:\n" +
		"    README.md (300 B)\n" +
		"  README, LICENSE and similar files, in the patterns or outside them:\n" +
		"    README.md · 1 file · 300 B · nearest README.md\n"

	// -o json is the answer whole, indented by two spaces.
	var wantJSON bytes.Buffer
	if err := json.Indent(&wantJSON, []byte(body), "", "  "); err != nil {
		t.Fatal(err)
	}
	wantJSON.WriteByte('\n')

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"table", nil, wantReport},
		{"table --outside", []string{"--outside"}, wantReport + wantAdded},
		{"tsv", []string{"-o", "tsv"}, "pattern\tdisplay_pattern\tfile_count\tsize_bytes\texample\tunsized_files\tallocated_bytes\tabstained\tcoverage\n" +
			"part-{1}.bin\tpart-{1..2 · endpoints}.bin\t2\t1000\tpart-1.bin\t0\t\\N\t\\N\tfull\n"},
		{"json", []string{"-o", "json"}, wantJSON.String()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(stand.sent)
			run := runAgainst(t, server, append([]string{"patterns", "archive:"}, tc.args...)...)
			run.check(t, commandRun{stdout: withInventoryAge(tc.want, run.stdout)})

			// The flag sends nothing: every run asks for the same answer.
			var queries []string
			for _, req := range stand.sent[before:] {
				if req.route == "GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns" {
					queries = append(queries, req.query)
				}
			}
			if !slices.Equal(queries, []string{wantQuery}) {
				t.Errorf("queries = %q, want %q", queries, wantQuery)
			}
		})
	}
}
