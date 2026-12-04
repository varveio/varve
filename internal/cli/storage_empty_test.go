// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/service"
)

// TestEmptyStorageListHintsByKind checks kind-specific table and wide hints,
// an empty JSON page, and TSV output with and without the header.
func TestEmptyStorageListHintsByKind(t *testing.T) {
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	run := func(args ...string) (string, string, int) {
		return noteSession(t, home)(args...)
	}
	const filesystemStep = "  to add a folder of this machine: varve storage add PATH\n"
	const bucketStep = "  to add a Bucket: varve storage add s3://BUCKET\n"
	const header = "slug\tkind\turi\tdescription\tid\tfilesystem.machine_id\tprotocol\tlive_listing\tinventory_id\ttags\tregion\tendpoint_url\ts3.profile\tcloud_account_id\tfilesystem.marker_required\tcreated_at\tupdated_at\tstorage_account\tpath_style\tredundancy\taccount_kind\tinventory_retention\tinventory_use.manifest_digest\tinventory_use.published_at\tinventory_use.put_in_use_at\n"
	const emptyJSON = "{\n  \"items\": [],\n  \"next_cursor\": null,\n  \"total\": 0\n}\n"

	for _, test := range []struct {
		kind string
		note string
	}{
		{"", "note: no storage added yet\n" + filesystemStep + bucketStep},
		{"filesystem", "note: no Filesystems added yet\n" + filesystemStep},
		{"bucket", "note: no Buckets added yet\n" + bucketStep},
	} {
		for _, format := range []string{"table", "wide", "tsv", "json"} {
			args := []string{"storage", "list", "-o", format}
			if test.kind != "" {
				args = append(args, "--kind", test.kind)
			}

			wantOut, wantErr := "", test.note
			switch format {
			case "tsv":
				wantOut, wantErr = header, ""
			case "json":
				wantOut, wantErr = emptyJSON, ""
			}
			out, errOut, exit := run(args...)
			if exit != 0 || out != wantOut || errOut != wantErr {
				t.Errorf("%v: exit %d, stdout %q, stderr %q; want 0, %q, %q", args, exit, out, errOut, wantOut, wantErr)
			}
			if format == "tsv" {
				out, errOut, exit := run(append(args, "--no-header")...)
				if exit != 0 || out != "" || errOut != "" {
					t.Errorf("%v --no-header: exit %d, stdout %q, stderr %q", args, exit, out, errOut)
				}
			}
		}
	}
}

func TestStoredBucketListTSVProviderColumns(t *testing.T) {
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	run := func(args ...string) (string, string, int) {
		return noteSession(t, home)(args...)
	}
	for _, args := range [][]string{
		{"storage", "add", "s3://example-archive", "--slug", "archive", "--s3-region", "us-east-1", "--s3-path-style"},
		{"storage", "add", "az://mediastore/images", "--slug", "images", "--azure-region", "eastus", "--azure-account-kind", "StorageV2", "--azure-redundancy", "LRS"},
	} {
		if _, stderr, exit := run(args...); exit != 0 {
			t.Fatalf("%v: exit %d, stderr %q", args, exit, stderr)
		}
	}

	stdout, stderr, exit := run("storage", "list", "-o", "tsv", "--no-header")
	rows := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if exit != 0 || stderr != "" || len(rows) != 2 {
		t.Fatalf("storage list: exit %d, stdout %q, stderr %q", exit, stdout, stderr)
	}
	if !strings.HasPrefix(rows[0], "archive\t") || !strings.HasSuffix(rows[0], "\ttrue\t\\N\t\\N\ttwo\t\\N\t\\N\t\\N") {
		t.Errorf("S3 row = %q, want archive with last cells true, two nulls, two and three trailing \\N cells", rows[0])
	}
	if !strings.HasPrefix(rows[1], "images\t") || !strings.HasSuffix(rows[1], "\t\\N\tLRS\tStorageV2\ttwo\t\\N\t\\N\t\\N") {
		t.Errorf("Azure row = %q, want images with last cells \\N, LRS, StorageV2, two and three trailing \\N cells", rows[1])
	}
}
