// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

// TestSortNamesAField reads each built-in word of sort as the field a
// query names, KEY as a tag, @KEY as an attribute, and refuses the rest
// with what to write instead.
func TestSortNamesAField(t *testing.T) {
	for text, want := range map[string]storage.PathQuerySortField{
		"path": storage.PathQuerySortPath, "size": storage.PathQuerySortShownBytes,
		"file_size": storage.PathQuerySortSizeBytes, "on_disk": storage.PathQuerySortAllocatedBytes,
		"files": storage.PathQuerySortFileCount, "modified": storage.PathQuerySortModifiedAt,
		"registered": storage.PathQuerySortRegisteredAt, "refreshed": storage.PathQuerySortObservedAt,
	} {
		if got, key, err := sortFromWire("sort", text); err != nil || got != want || key != "" {
			t.Errorf("sort %s = %s %q, %v; want %s", text, got, key, err, want)
		}
	}
	for text, want := range map[string]struct {
		field storage.PathQuerySortField
		key   string
	}{
		"@task.realtime-s": {storage.PathQuerySortAttribute, "task.realtime-s"},
		"params.threads":   {storage.PathQuerySortTag, "params.threads"},
		`"size"`:           {storage.PathQuerySortTag, "size"},
	} {
		if got, key, err := sortFromWire("sort", text); err != nil || got != want.field || key != want.key {
			t.Errorf("sort %s = %s %q, %v; want %v", text, got, key, err, want)
		}
	}

	for text, want := range map[string]string{
		"refresh":     `sort: "refresh" orders nothing; sort by path, size, file_size, on_disk, files, modified, registered, refreshed, a tag KEY or @KEY`,
		"size_bytes":  "sort: size_bytes is the response's name; in a query write file_size",
		"observed_at": "sort: observed_at is the response's name; in a query write refreshed",
		"file-size":   "sort: file-size is written file_size",
	} {
		_, _, err := sortFromWire("sort", text)
		var refused *apierr.Error
		if !errors.As(err, &refused) || refused.Code() != apierr.CodeInvalidRequest || refused.Message() != want {
			t.Errorf("sort %s = %v, want %q", text, err, want)
		}
	}
}

// TestQueryPathsSortsByTag orders paths of a Filesystem and a Bucket by
// their effective value of a tag, numbers first by value, a path with no
// value last in either direction, ties by storage ID and path; pages
// through them by cursor; and refuses a cursor of another sort.
func TestQueryPathsSortsByTag(t *testing.T) {
	record := newQueryRecord(t)
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: slug, Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	record.register(t, "work", "runs", `,"tags":{"threads":"16","size":"big"},"refresh":false`)
	record.register(t, "work", "runs/a", `,"refresh":false`)
	record.register(t, "work", "runs/b", `,"tags":{"threads":"2","size":"small"},"refresh":false`)
	record.register(t, "work", "runs/c", `,"refresh":false`)
	record.register(t, "work", "runs/c/d", `,"tags":{"threads":"none"},"refresh":false`)
	record.register(t, slug, "runs/", `,"tags":{"threads":"2"},"refresh":false`)
	record.register(t, slug, "loose", `,"refresh":false`)

	// The Bucket's ID comes before the Filesystem's.
	const scope = `"filter":{"query":"path:*runs* OR path:loose"}`
	for _, test := range []struct{ sort, direction, want string }{
		{"threads", "asc", "runs/,runs/b,runs,runs/a,runs/c,runs/c/d,loose"},
		{"threads", "desc", "runs/c/d,runs,runs/a,runs/c,runs/,runs/b,loose"},
		{`\"size\"`, "asc", "runs,runs/a,runs/c,runs/c/d,runs/b,loose,runs/"},
	} {
		base := fmt.Sprintf(`{%s,"sort":"%s","direction":%q`, scope, test.sort, test.direction)
		if whole := record.query(t, base+`}`); paths(whole) != test.want {
			t.Errorf("%s %s = %s, want %s", test.sort, test.direction, paths(whole), test.want)
		}
		if got := queryPathsAcrossPages(t, record, base+`,"limit":3`); got != test.want {
			t.Errorf("%s %s by pages = %s, want %s", test.sort, test.direction, got, test.want)
		}
	}

	first := record.query(t, `{`+scope+`,"sort":"threads","limit":2}`)
	for _, other := range []string{`"sort":"stage"`, `"sort":"@threads"`, `"sort":"path"`, `"sort":"threads","direction":"desc"`} {
		record.refused(t, http.MethodPost, "/api/v1/paths/query", `{`+scope+`,`+other+`,"limit":2,"cursor":"`+*first.NextCursor+`"}`, apierr.CodeInvalidCursor, nil)
	}
}

// TestListPathsSortsByModified orders listPaths by the time each path's
// file was last modified, oldest first ascending and newest first
// descending, across pages of two.
func TestListPathsSortsByModified(t *testing.T) {
	record := newQueryRecord(t)
	for name, month := range map[string]time.Month{"a": time.March, "b": time.January, "c": time.April, "d": time.February} {
		writeTree(t, record.root, map[string]string{"runs/" + name: "x"})
		modified := time.Date(2026, month, 1, 12, 0, 0, 0, time.UTC)
		if err := os.Chtimes(filepath.Join(record.root, "runs", name), modified, modified); err != nil {
			t.Fatal(err)
		}
		record.register(t, "work", "runs/"+name, "")
	}

	for _, tc := range []struct{ direction, want string }{
		{"asc", "runs/b,runs/d,runs/a,runs/c"},
		{"desc", "runs/c,runs/a,runs/d,runs/b"},
	} {
		got := record.listAll(t, "work", values("under_path", "runs", "sort", "modified", "direction", tc.direction), 2)
		if strings.Join(got, ",") != tc.want {
			t.Errorf("sort modified %s = %v, want %s", tc.direction, got, tc.want)
		}
	}
}
