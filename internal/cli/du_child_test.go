// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
)

// TestDuRowOfAChildWithoutAPath gives du a child whose bytes are not valid
// UTF-8: the answer has no path for it and its bytes in raw_key. Its row
// shows the bytes with one U+FFFD for each byte that is not text, two
// adjacent ones as two, and its tsv path is the null, because what is shown
// is not its path. A child with a path prints it in both.
func TestDuRowOfAChildWithoutAPath(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	at := resolved{storage: apiv1.Storage{ID: id, Slug: new("archive"), Kind: apiv1.StorageKindBucket}}
	usage := apiv1.PathUsage{StorageID: id, Children: []apiv1.UsageChild{
		{Path: new("a/"), DisplayName: "a/"},
		{RawKey: new([]byte("a/\xff/")), DisplayName: "�/"},
		{RawKey: new([]byte("a/\xff\xfe/")), DisplayName: "�/"},
	}}

	rows := duRows(at, usage, false)
	if len(rows) != 4 {
		t.Fatalf("rows = %+v, want TARGET and three children", rows)
	}
	path := duColumns(usage, apiv1.Storage{Kind: apiv1.StorageKindBucket}, false, false, false, formatTSV, time.Time{})[0]

	if rows[1].label != "a/" || !slices.Equal(path.tsv(rows[1]), []string{id, "a/"}) {
		t.Errorf("child with a path: label %q, tsv %q", rows[1].label, path.tsv(rows[1]))
	}
	if rows[2].label != "a/�/" || !slices.Equal(path.tsv(rows[2]), []string{id, `\N`}) {
		t.Errorf("child without a path: label %q, tsv %q, want the bytes shown and a null path", rows[2].label, path.tsv(rows[2]))
	}
	if rows[3].label != "a/��/" || !slices.Equal(path.tsv(rows[3]), []string{id, `\N`}) {
		t.Errorf("child with two adjacent bytes that are not text: label %q, tsv %q, want one U+FFFD for each and a null path", rows[3].label, path.tsv(rows[3]))
	}
}

// TestDuUnreadableFolderSizes checks the human size columns for each folder issue.
func TestDuUnreadableFolderSizes(t *testing.T) {
	at := resolved{storage: apiv1.Storage{Slug: new("work"), Kind: apiv1.StorageKindFilesystem}}
	for _, issue := range []apiv1.EntryIssue{apiv1.EntryIssuePermissionDenied, apiv1.EntryIssueIoError} {
		usage := apiv1.PathUsage{Coverage: apiv1.CoverageTruncated, Children: []apiv1.UsageChild{
			{Path: new("closed"), Kind: apiv1.EntryKindDirectory, Issue: &issue,
				Subtree: apiv1.Measure{SizeBytes: new(int64), AllocatedBytes: new(int64)}},
		}}

		row := duRows(at, usage, false)[1]
		for _, column := range duColumns(usage, at.storage, false, false, false, formatWide, time.Time{}) {
			if column.header == "ON DISK" || column.header == "SIZE" {
				if got := column.text(row); got != "unreadable" {
					t.Errorf("%s %s = %q, want unreadable", issue, column.header, got)
				}
			}
		}
	}
}
