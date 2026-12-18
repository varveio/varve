// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
)

func TestDuWideEscapesRunOnChild(t *testing.T) {
	const typed = "s3://fixture-bucket/key"
	usage := `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "key", "kind": "prefix", "inventory_id": "` + standInInventoryID + `", "observed_at": "2999-01-01T00:00:00Z", "coverage": "full", "subtree": {"file_count": 2, "size_bytes": 2048}, "children": [` +
		`{"path": "keyabc/", "kind": "prefix", "subtree": {"file_count": 1, "size_bytes": 1024}, "children": []}, ` +
		`{"path": "key\u0007/", "kind": "prefix", "subtree": {"file_count": 1, "size_bytes": 1024}, "children": []}], "classes": [], "registered": []}`
	routes := lsRedactRoutes(nil, []standInAnswer{ok(`{"items": [], "next_cursor": null, "total": 0}`)})
	routes["GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/usage"] = []standInAnswer{ok(usage)}
	server, _ := serveRoutes(t, routes)

	got := runAgainst(t, server, "du", typed, "-o", "wide")
	if got.exit != 0 || (formsToType && !strings.Contains(got.stdout, "TYPE AS")) {
		t.Fatalf("du wide = %+v, want exit 0 and TYPE AS", got)
	}
	for _, row := range strings.Split(got.stdout, "\n") {
		if strings.HasPrefix(row, `key\u{7}/ `) && (!formsToType || strings.HasSuffix(row, `$'sample:key\007/'`)) {
			return
		}
	}
	t.Errorf("du wide stdout = %q, want escaped PATH and TYPE AS on the BEL child row", got.stdout)
}

func TestDuViewSlashlessPrefixChildren(t *testing.T) {
	var stdout bytes.Buffer
	command := &cobra.Command{}
	command.SetOut(&stdout)
	s := &session{app: &app{format: formatTable, flags: globals{noColor: true}, screen: screen{width: 100, outTerminal: true}}, command: command}
	slug := "sample"
	bucket := apiv1.Storage{ID: "bk_d6jc2u0fctc5g3p2m7hg", Slug: &slug, Kind: apiv1.StorageKindBucket}
	at := resolved{storage: bucket, path: "key"}

	total := largestItem(at.path, apiv1.EntryKindPrefix, 3072, 3, 2, "", 0)
	runOn := largestItem(at.path+"abc/", apiv1.EntryKindPrefix, 2048, 2, 2, "", 0)
	runOn.Registered = true
	below := largestItem(at.path+"/", apiv1.EntryKindPrefix, 1024, 1, 1, "", 0)
	usage := apiv1.PathUsage{Path: at.path, Coverage: apiv1.CoverageFull, Largest: &[]apiv1.UsageLargestEntry{total, runOn, below}}
	if err := s.writeDu(t.Context(), time.Time{}, at, usage, false, nil, func() error { return nil }); err != nil {
		t.Fatal(err)
	}

	want := "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
		"    size  files  share                        REG  path\n" +
		"3.00 KiB      3   100%  ████████████████████       sample:key\n" +
		"2.00 KiB      2  66.7%  █████████████▎        yes    keyabc/\n" +
		"1.00 KiB      1  33.3%  ██████▋                      key/\n"
	if got := stdout.String(); got != want {
		t.Errorf("view = %q, want %q", got, want)
	}
}

// TestDuFilesystemFigures prints a Filesystem's sizes as the answer has
// them, each a sum of what is known, and one note, from the subtree, of the
// entries ON DISK leaves out and, with wide, of the files SIZE leaves out;
// the row of a folder with no known space on disk keeps its dash.
func TestDuFilesystemFigures(t *testing.T) {
	slug := "work"
	at := resolved{storage: apiv1.Storage{Slug: &slug, Kind: apiv1.StorageKindFilesystem}}
	listed := apiv1.Timestamp{Time: time.Date(2026, 12, 1, 15, 2, 0, 0, time.UTC)}
	path := "unknown"
	usage := apiv1.PathUsage{
		ObservedAt: listed,
		Coverage:   apiv1.CoverageFull,
		Subtree: apiv1.Measure{FileCount: new(int64(4)), SizeBytes: new(int64(1048583)), AllocatedBytes: new(int64(4096)),
			UnsizedFiles: 2, UnmeasuredEntries: 1},
		Children: []apiv1.UsageChild{{
			Path:    &path,
			Subtree: apiv1.Measure{FileCount: new(int64(1)), SizeBytes: new(int64(7))},
		}},
	}

	for _, tc := range []struct {
		name   string
		format outputFormat
		want   []string
		note   string
	}{
		{"table", formatTable, []string{"UTC · 1m ago PATH FILES ON DISK work: 4 4.0 KiB unknown 1 —"},
			"note: 1 entry under work: has no recorded space on disk and is not in ON DISK"},
		{"wide", formatWide, []string{"UTC · 1m ago PATH FILES ON DISK SIZE COVERAGE UNPRICED work: 4 4.0 KiB 1.0 MiB full unknown 1 — 7 B full"},
			"note: 1 entry under work: has no recorded space on disk and is not in ON DISK, and 2 files have no recorded length and are not in SIZE"},
		{"tsv", formatTSV, []string{"\t4\t1048583\t\\N\t2026-12-01T15:02:00.000000000Z\t4096\t", "\t\\N\t2\t1\n", "\t1\t7\t\\N\t2026-12-01T15:02:00.000000000Z\t\\N\t"}, ""},
	} {
		for _, to := range []string{"terminal", "redirected"} {
			t.Run(tc.name+"/"+to, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				command := &cobra.Command{}
				command.SetOut(&stdout)
				command.SetErr(&stderr)
				a := &app{format: tc.format, now: func() time.Time { return listed.Add(time.Minute) }}
				if to == "terminal" {
					a.screen.width, a.screen.height, a.screen.outTerminal = 100, 40, true
				}
				s := &session{app: a, command: command}
				if err := s.writeDu(t.Context(), a.now(), at, usage, false, nil, func() error { return nil }); err != nil {
					t.Fatal(err)
				}

				out := stdout.String()
				if tc.format != formatTSV {
					out = strings.Join(strings.Fields(out), " ")
				}
				for _, want := range tc.want {
					if !strings.Contains(out, want) {
						t.Errorf("du output missing %q:\n%s", want, &stdout)
					}
				}
				if right := "PATH     FILES  ON DISK\nwork:        4  4.0 KiB\nunknown      1        —\n"; tc.format == formatTable && !strings.HasSuffix(stdout.String(), right) {
					t.Errorf("du table = %q, want ON DISK right-aligned, ending %q", &stdout, right)
				}
				if strings.TrimSpace(stderr.String()) != tc.note {
					t.Errorf("stderr = %q, want %q", &stderr, tc.note)
				}
			})
		}
	}
}

// TestDuNotesFolderMarkers says once, from the answer, how many folder
// markers FILES counts, under the fixed table and the adaptive view alike,
// with is for one; TSV has no note, and an answer with none has none.
func TestDuNotesFolderMarkers(t *testing.T) {
	slug := "lake"
	at := resolved{storage: apiv1.Storage{ID: "bk_d6jc2u0fctc5g3p2m7hg", Slug: &slug, Kind: apiv1.StorageKindBucket}, path: "runs/"}
	total := largestItem("runs/", apiv1.EntryKindPrefix, 3000, 3, 2, "", 0)
	part := largestItem("runs/a/part-0", apiv1.EntryKindObject, 3000, 1, 0, "", 0)

	for _, tc := range []struct {
		name    string
		format  outputFormat
		largest bool
		markers int64
		note    string
	}{
		{"table", formatTable, false, 2, "note: 2 folder markers under lake:runs/ are counted in FILES"},
		{"one", formatWide, false, 1, "note: 1 folder marker under lake:runs/ is counted in FILES"},
		{"view", formatTable, true, 2, "note: 2 folder markers under lake:runs/ are counted in FILES"},
		{"tsv", formatTSV, false, 2, ""},
		{"none", formatTable, false, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			command := &cobra.Command{}
			command.SetOut(&stdout)
			command.SetErr(&stderr)
			s := &session{app: &app{format: tc.format, flags: globals{noColor: true}, screen: screen{width: 100, outTerminal: true}}, command: command}
			usage := apiv1.PathUsage{
				Path: "runs/", Coverage: apiv1.CoverageFull, FolderMarkers: tc.markers,
				Subtree: apiv1.Measure{FileCount: new(int64(3)), SizeBytes: new(int64(3000))},
			}
			if tc.largest {
				usage.Largest = &[]apiv1.UsageLargestEntry{total, part}
			}
			if err := s.writeDu(t.Context(), time.Time{}, at, usage, false, nil, func() error { return nil }); err != nil {
				t.Fatal(err)
			}

			if got := strings.TrimSpace(stderr.String()); got != tc.note {
				t.Errorf("stderr = %q, want %q", got, tc.note)
			}
		})
	}
}

// TestDuFolderLimitStepsOfADashTarget: the steps of du's folder limit for a
// target that begins with a dash put every flag before "--", so the line
// can be pasted as it is.
func TestDuFolderLimitStepsOfADashTarget(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                       {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/usage": {refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "data/", "limit_folders": 300000, "reason": "many_folders"}`)},
	})
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VARVE_PATH_MAP", filepath.Join(working, "-data")+"=archive:data/")
	runAgainst(t, server, "du", "--", "-data/").check(t, commandRun{
		stderr: "error: archive:data/ has more folders than a read holds, 300,000 at once\n" +
			"  to list its folders by name: varve ls -- -data/\n" +
			"  to see its totals alone: varve du --depth 0 -- -data/\n",
		exit: 1,
	})
}

// TestDuFolderLimitStepsOfADeeperRequest: the folder limit of a request
// of more than one level prints the same steps, from the refusal alone,
// with no second usage request.
func TestDuFolderLimitStepsOfADeeperRequest(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	usage := "GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/usage"
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(standInArchive)},
		usage:                         {refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "data/", "limit_folders": 300000, "reason": "many_folders"}`)},
	})
	runAgainst(t, server, "du", "--depth", "2", "archive:data/").check(t, commandRun{
		stderr: "error: archive:data/ has more folders within 2 levels than a read holds, 300,000 at once\n" +
			"  to list its folders by name: varve ls archive:data/\n" +
			"  to see its totals alone: varve du archive:data/ --depth 0\n",
		exit: 1,
	})
	asked := 0
	for _, sent := range stand.sent {
		if sent.route == usage {
			asked++
		}
	}
	if asked != 1 {
		t.Fatalf("du asked for usage %d times, want once", asked)
	}
}
