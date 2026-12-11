// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

func TestFindGroupedBelowUnrefreshedRoot(t *testing.T) {
	for _, tc := range []struct {
		name           string
		measuredParent bool
		paths          int64
	}{
		{name: "measured folder contributes", paths: 2},
		{name: "measured parent hides its descendant", measuredParent: true, paths: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testtemp.ResolvedDir(t)
			child := filepath.Join(root, "parent", "child")
			if err := os.MkdirAll(child, 0o755); err != nil {
				t.Fatal(err)
			}
			const size = 65536
			file := filepath.Join(child, "data")
			if err := os.WriteFile(file, make([]byte, size), 0o600); err != nil {
				t.Fatal(err)
			}

			backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(filepath.Join(t.TempDir(), "home")), "test")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := closeRecord(); err != nil {
					t.Error(err)
				}
			})
			client, err := apiclient.Local(service.NewAPIHandler(backend))
			if err != nil {
				t.Fatal(err)
			}
			connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
				return client, func() error { return nil }, nil
			}
			run := func(args ...string) (string, string) {
				t.Helper()
				var stdout, stderr bytes.Buffer
				command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
				if exit := cli.Run(t.Context(), command, args); exit != 0 {
					t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", args, exit, &stdout, &stderr)
				}
				return stdout.String(), stderr.String()
			}

			run("storage", "add", root, "--slug", "lab", "--no-refresh")
			run("tag", root, "set=keep")
			run("register", child, "--tag", "set=keep")
			wantSize := int64(size)
			if tc.measuredParent {
				wantSize++
				if err := os.Truncate(file, wantSize); err != nil {
					t.Fatal(err)
				}
				run("register", filepath.Dir(child), "--tag", "set=keep")
			}

			_, stderr := run("find", root, "--group-by", "set")
			if want := "note: set: 1 path was never refreshed and is not in FILES or SIZE\n"; !strings.Contains(stderr, want) {
				t.Errorf("want %q in standard error, got %q", want, stderr)
			}

			stdout, _ := run("find", root, "--group-by", "set", "-o", "json")
			var result apiv1.PathQueryResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatal(err)
			}
			group := result.Groups["set"]
			if group.TotalValues != 1 || len(group.Values) != 1 || group.Overlaps {
				t.Fatalf("unexpected grouping: %s", stdout)
			}
			value := group.Values[0]
			if value.Value == nil || *value.Value != "keep" || value.PathCount != tc.paths ||
				value.FileCount == nil || *value.FileCount != 1 || value.SizeBytes == nil || *value.SizeBytes != wantSize || value.UnobservedCount != 1 {
				t.Errorf("want keep with %d paths, 1 file, %d bytes and 1 unobserved path, got %s", tc.paths, wantSize, stdout)
			}
		})
	}
}

// TestFindGroupUnmeasuredIsDash prints a value no path of which is measured
// with no figure, never a zero, and keeps the zero of a measured empty path.
func TestFindGroupUnmeasuredIsDash(t *testing.T) {
	root, run := findNotesRecord(t)
	if err := os.Mkdir(filepath.Join(root, "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	run("register", filepath.Join(root, "c"), "--tag", "set=c")

	table, _ := run("find", root, "--group-by", "set")
	want := `set: overlapping registered-path totals; exclusive totals come only from an inventory
KEY  VALUE  PATHS  FILES  SIZE
set  c          1      0   0 B
set  a          1      —     —
set  b          1      —     —
set  —          1      —     —
`
	if table != want {
		t.Errorf("table: want\n%s\ngot\n%s", want, table)
	}

	// The measured row stops after monthly_usd: an empty folder's allocated
	// bytes are those of its own block on most filesystems.
	tsv, _ := run("find", root, "--group-by", "set", "-o", "tsv")
	for _, row := range []string{
		"set\tc\t1\t0\t0\t\\N\t",
		"set\ta\t1\t\\N\t\\N\t\\N\t\\N\t\\N\t1\t0\t\\N\t\\N\t",
	} {
		if !strings.Contains(tsv, "\n"+row) {
			t.Errorf("tsv: want a row beginning %q, got\n%s", row, tsv)
		}
	}

	stdout, _ := run("find", root, "--group-by", "set", "-o", "json")
	var result struct {
		Groups map[string]struct {
			Values []map[string]json.RawMessage `json:"values"`
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	figures := map[string]map[string]string{}
	for _, value := range result.Groups["set"].Values {
		figures[string(value["value"])] = map[string]string{
			"file_count":             string(value["file_count"]),
			"size_bytes":             string(value["size_bytes"]),
			"allocated_bytes":        string(value["allocated_bytes"]),
			"estimated_storage_cost": string(value["estimated_storage_cost"]),
		}
	}
	if len(figures) != 4 {
		t.Fatalf("json: want the values c, a, b and null, got %s", stdout)
	}
	if got := figures[`"c"`]; got["file_count"] != "0" || got["size_bytes"] != "0" {
		t.Errorf("json: want 0 files and 0 bytes for the measured empty value c, got %v", got)
	}
	for _, name := range []string{`"a"`, `"b"`, "null"} {
		value, ok := figures[name]
		if !ok {
			t.Errorf("json: want the value %s, got %s", name, stdout)
		}
		for member, got := range value {
			if got != "null" {
				t.Errorf("json: value %s: want %s null, got %q", name, member, got)
			}
		}
	}

	cut, _ := run("find", root, "--group-by", "set", "--group-sort", "files", "--group-limit", "1", "-o", "tsv")
	if !strings.Contains(cut, "\nset\tc\t") {
		t.Errorf("--group-sort files --group-limit 1: want the measured value c before the unmeasured ones, got\n%s", cut)
	}
}

func TestFindSizeBoundsMatchPartlyMeasuredPath(t *testing.T) {
	root, run := findNotesRecord(t)
	path := filepath.Join(root, "a")
	for _, name := range []string{"first", "second", "third"} {
		if err := os.WriteFile(filepath.Join(path, name), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run("refresh", path, "--max-entries", "2")

	for _, tc := range []struct {
		args []string
		want int64
	}{
		{[]string{"--min-file-size", "0", "--max-file-size", "8"}, 1},
		{[]string{"--min-size", "0", "--max-size", "1TiB"}, 1},
		{[]string{"--min-size", "0", "--refresh-status", "truncated"}, 1},
		{[]string{"--min-size", "0", "--refresh-status", "full"}, 0},
	} {
		stdout, _ := run(append([]string{"find", path, "-o", "json"}, tc.args...)...)
		var result apiv1.PathQueryResult
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		if result.Total != tc.want || int64(len(result.Items)) != tc.want {
			t.Errorf("%v: got %d matches, want %d: %s", tc.args, result.Total, tc.want, stdout)
		}
		for _, item := range result.Items {
			if item.Observation == nil || item.Observation.Coverage != apiv1.CoverageTruncated {
				t.Errorf("%v: want a truncated observation: %s", tc.args, stdout)
			}
		}
	}
}
