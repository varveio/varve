// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// list answers a listPaths request of storageParam with query, which must
// succeed.
func (record queryRecord) list(t *testing.T, storageParam string, query url.Values) apiv1.PathPage {
	t.Helper()
	status, answer := record.call(t, http.MethodGet, "/api/v1/storage/"+storageParam+"/paths?"+query.Encode(), "")
	var page apiv1.PathPage
	if status != http.StatusOK || json.Unmarshal(answer, &page) != nil {
		t.Fatalf("list %s %s = %d %s", storageParam, query.Encode(), status, answer)
	}
	return page
}

// listed is the paths of a page joined by commas, and its total.
func listed(page apiv1.PathPage) string {
	names := make([]string, len(page.Items))
	for index, item := range page.Items {
		names[index] = item.Path
	}
	return fmt.Sprintf("%s (%d)", strings.Join(names, ","), page.Total)
}

// listAll pages through a listPaths request limit paths at a time and
// returns every path read, checking each page's total.
func (record queryRecord) listAll(t *testing.T, storageParam string, query url.Values, limit int) []string {
	t.Helper()
	query.Set("limit", fmt.Sprint(limit))
	var all []string
	var total int64 = -1
	for pages := 0; ; pages++ {
		if total >= 0 && int64(pages) > total+1 {
			t.Fatalf("%d pages of %d paths and no last page", pages, total)
		}
		page := record.list(t, storageParam, query)
		if total >= 0 && page.Total != total {
			t.Fatalf("total changed from %d to %d between pages", total, page.Total)
		}
		total = page.Total
		for _, item := range page.Items {
			all = append(all, item.Path)
		}
		if page.NextCursor == nil {
			break
		}
		if len(page.Items) != limit {
			t.Fatalf("a page of %d before the last has %d paths", limit, len(page.Items))
		}
		query.Set("cursor", *page.NextCursor)
	}
	if int64(len(all)) != total {
		t.Fatalf("pages read %d paths, total %d", len(all), total)
	}
	return all
}

// TestListPathsOfAFilesystem selects by whole components, never by a
// string prefix or a pattern, in byte order, and with nearest keeps the
// first registered path on each branch.
func TestListPathsOfAFilesystem(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"tags":{"project":"atlas"}`)
	for _, path := range []string{"atlas/runs", "atlas/runs/42", "atlas-old", "atlas2", "atlas%", "atl_s"} {
		record.register(t, "work", path, `,"refresh":false`)
	}

	for _, test := range []struct {
		query url.Values
		want  string
	}{
		{values(), ",atl_s,atlas,atlas%,atlas-old,atlas/runs,atlas/runs/42,atlas2 (8)"},
		{values("under_path", ""), ",atl_s,atlas,atlas%,atlas-old,atlas/runs,atlas/runs/42,atlas2 (8)"},
		{values("under_path", "atlas"), "atlas,atlas/runs,atlas/runs/42 (3)"},
		{values("under_path", "atl_s"), "atl_s (1)"},
		{values("under_path", "atlas%"), "atlas% (1)"},
		{values("under_path", "atlas/runs/42"), "atlas/runs/42 (1)"},
		{values("under_path", "atlas", "nearest_descendants", "true"), "atlas/runs (1)"},
		{values("under_path", "atlas/runs", "nearest_descendants", "true"), "atlas/runs/42 (1)"},
		{values("under_path", "", "nearest_descendants", "true"), "atl_s,atlas,atlas%,atlas-old,atlas2 (5)"},
		{values("nearest_descendants", "true"), "atl_s,atlas,atlas%,atlas-old,atlas2 (5)"},
		{values("under_path", "atlas/runs/42", "nearest_descendants", "true"), " (0)"},
		{values("under_path", "atlas/missing", "nearest_descendants", "true"), " (0)"},
		{values("under_path", "missing"), " (0)"},
		{values("nearest_descendants", "false"), ",atl_s,atlas,atlas%,atlas-old,atlas/runs,atlas/runs/42,atlas2 (8)"},
	} {
		page := record.list(t, "work", test.query)
		if got := listed(page); got != test.want || page.NextCursor != nil {
			t.Errorf("%s = %s, want %s", test.query.Encode(), got, test.want)
		}
	}

	record.refused(t, http.MethodGet, "/api/v1/storage/work/paths?under_path=%2Fatlas", "", apierr.CodeInvalidPath, map[string]any{"path": "/atlas"})
	record.refused(t, http.MethodGet, "/api/v1/storage/work/paths?under_path=atlas%2F", "", apierr.CodeInvalidPath, map[string]any{"path": "atlas/"})
	record.refused(t, http.MethodGet, "/api/v1/storage/work/paths?under_path=atlas%2F..%2Fx", "", apierr.CodeInvalidPath, nil)
	record.refused(t, http.MethodGet, "/api/v1/storage/wrok/paths", "", apierr.CodeStorageNotFound, map[string]any{"storage": "wrok"})
	missing := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.id.Payload}}.String()
	record.refused(t, http.MethodGet, "/api/v1/storage/"+missing+"/paths", "", apierr.CodeStorageNotFound, map[string]any{"storage": missing})
	record.refused(t, http.MethodGet, "/api/v1/storage/work/paths?limit=0", "", apierr.CodeInvalidRequest, map[string]any{"field": "limit"})
	record.refused(t, http.MethodGet, "/api/v1/storage/work/paths?limit=1001", "", apierr.CodeInvalidRequest, map[string]any{"field": "limit"})
	if page := record.list(t, "work", values("limit", "1000")); page.Total != 8 || len(page.Items) != 8 || page.NextCursor != nil {
		t.Fatalf("limit=1000 = %s", listed(page))
	}
}

// TestListPathsItemIsGetPath answers each item exactly as getPath answers
// that path: the root, a measured path with its own tags, and a path that
// inherits them.
func TestListPathsItemIsGetPath(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"description":"Atlas","tags":{"project":"atlas"},"attributes":{"seed":7}`)
	record.register(t, "work", "atlas/runs", `,"refresh":false`)

	page := record.list(t, record.id.String(), values())
	if listed(page) != ",atlas,atlas/runs (3)" {
		t.Fatalf("list = %s", listed(page))
	}
	if page.Items[1].Observation == nil || !page.Items[2].EffectiveTags["project"].Inherited {
		t.Fatalf("items = %+v", page.Items)
	}
	for _, item := range page.Items {
		status, shown := record.call(t, http.MethodGet, "/api/v1/storage/work/path?path="+url.QueryEscape(item.Path), "")
		if status != http.StatusOK {
			t.Fatalf("getPath %q = %d %s", item.Path, status, shown)
		}
		got, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		var want apiv1.Path
		if err := json.Unmarshal(shown, &want); err != nil {
			t.Fatal(err)
		}
		if !sameJSON(t, item, want) {
			t.Fatalf("list item\n%s\nwant getPath's\n%s", got, shown)
		}
	}
}

// TestListPathsOfABucket keeps the literal spelling of keys: a/ beside a
// and a//, run selecting runs/42 by its leading characters, and % and _ as
// characters like any other. Above is a key ending in /.
func TestListPathsOfABucket(t *testing.T) {
	record := newQueryRecord(t)
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})

	empty := record.list(t, "archive", values())
	if listed(empty) != " (1)" || empty.Items[0].StorageID[:3] != "bk_" {
		t.Fatalf("a Bucket with only its root = %s", listed(empty))
	}
	if nearest := record.list(t, "archive", values("nearest_descendants", "true")); listed(nearest) != " (0)" {
		t.Fatalf("nearest of a Bucket with only its root = %s", listed(nearest))
	}

	for _, key := range []string{"run", "run/7", "runs/", "runs/42", "run2", "a", "a/", "a//", "a/b", "a_/b", "ax/b", "a%/c"} {
		record.register(t, "archive", key, ``)
	}
	for _, test := range []struct {
		query url.Values
		want  string
	}{
		{values(), ",a,a%/c,a/,a//,a/b,a_/b,ax/b,run,run/7,run2,runs/,runs/42 (13)"},
		{values("under_path", "run"), "run,run/7 (2)"},
		{values("under_path", "run", "nearest_descendants", "true"), "run/7 (1)"},
		{values("under_path", "runs"), "runs/,runs/42 (2)"},
		{values("under_path", "runs", "nearest_descendants", "true"), "runs/ (1)"},
		{values("under_path", "a/"), "a/,a//,a/b (3)"},
		{values("under_path", "a/", "nearest_descendants", "true"), "a//,a/b (2)"},
		{values("under_path", "a_"), "a_/b (1)"},
		{values("under_path", "a%"), "a%/c (1)"},
		{values("nearest_descendants", "true"), "a,a%/c,a/,a_/b,ax/b,run,run/7,run2,runs/ (9)"},
	} {
		page := record.list(t, "archive", test.query)
		if got := listed(page); got != test.want {
			t.Errorf("%s = %s, want %s", test.query.Encode(), got, test.want)
		}
	}
	record.refused(t, http.MethodGet, "/api/v1/storage/archive/paths?under_path=a%00", "", apierr.CodeInvalidPath, nil)
}

// TestListPathsPages reads every path once across pages, the root and a
// boundary between two paths that share a long prefix included, with and
// without nearest, and keeps any byte a Bucket key admits through the
// cursor.
func TestListPathsPages(t *testing.T) {
	record := newQueryRecord(t)
	long := strings.Repeat("segment/", 40) + "leaf"
	want := []string{""}
	for _, path := range []string{long, long + "-a", long + "/a", long + "/b", long + "/b/c", long + "a"} {
		record.register(t, "work", path, `,"refresh":false`)
	}
	want = append(want, long, long+"-a", long+"/a", long+"/b", long+"/b/c", long+"a")
	for _, limit := range []int{1, 2, 3, 7, 100} {
		if got := record.listAll(t, "work", values(), limit); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("limit %d read %q", limit, got)
		}
	}
	nearest := strings.Join([]string{long + "/a", long + "/b"}, "|")
	if got := record.listAll(t, "work", values("under_path", long, "nearest_descendants", "true"), 1); strings.Join(got, "|") != nearest {
		t.Fatalf("nearest by one read %q", got)
	}
	whole := strings.Join([]string{long, long + "-a", long + "a"}, "|")
	if got := record.listAll(t, "work", values("nearest_descendants", "true"), 1); strings.Join(got, "|") != whole {
		t.Fatalf("nearest of the whole storage by one read %q", got)
	}

	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	keys := []string{"", "\x01", "\t/x", "a\"b\\c", "a+b c", "a/", "a//", "a<&>", "a b", "é/ü", "\U0001F600"}
	for _, key := range keys[1:] {
		body, _ := json.Marshal(map[string]string{"path": key})
		status, answer := record.call(t, http.MethodPost, "/api/v1/storage/archive/paths", string(body))
		if status != http.StatusCreated {
			t.Fatalf("register %q = %d %s", key, status, answer)
		}
	}
	if got := record.listAll(t, "archive", values(), 1); strings.Join(got, "|") != strings.Join(keys, "|") {
		t.Fatalf("Bucket keys by one read %q, want %q", got, keys)
	}
}

// TestListPathsCursorBindsItsRequest refuses a cursor with any request but
// the one that issued it, and one that ends where no page of the request
// ends.
func TestListPathsCursorBindsItsRequest(t *testing.T) {
	record := newQueryRecord(t)
	for _, path := range []string{"atlas", "atlas/runs", "atlas/runs/42", "atlas-old"} {
		record.register(t, "work", path, `,"refresh":false`)
	}
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})

	first := record.list(t, "work", values("under_path", "atlas", "limit", "1"))
	if listed(first) != "atlas (3)" || first.NextCursor == nil {
		t.Fatalf("first page = %s", listed(first))
	}
	cursor := *first.NextCursor
	next := record.list(t, record.id.String(), values("under_path", "atlas", "limit", "1", "cursor", cursor))
	if listed(next) != "atlas/runs (3)" {
		t.Fatalf("the next page, the storage named by its ID = %s", listed(next))
	}

	for _, other := range []struct{ storage, query string }{
		{"work", "under_path=atlas&limit=2"},
		{"work", "limit=1"},
		{"work", "under_path=&limit=1"},
		{"work", "under_path=atlas%2Fruns&limit=1"},
		{"archive", "under_path=atlas&limit=1"},
		{"work", "under_path=atlas"},
	} {
		target := "/api/v1/storage/" + other.storage + "/paths?" + other.query + "&cursor=" + cursor
		record.refused(t, http.MethodGet, target, "", apierr.CodeInvalidCursor, nil)
	}
	// This cursor ends at atlas/runs, where a page with nearest also ends.
	if next.NextCursor == nil {
		t.Fatal("the second page has no next cursor")
	}
	record.refused(t, http.MethodGet, "/api/v1/storage/work/paths?under_path=atlas&nearest_descendants=true&limit=1&cursor="+url.QueryEscape(*next.NextCursor), "", apierr.CodeInvalidCursor, nil)
	// Go's base64 decoder skips line breaks: a cursor with one is not the
	// encoder's spelling.
	for _, garbage := range []string{"", "x", cursor + "A", cursor[:len(cursor)-2], cursor + "\n", cursor[:8] + "\r\n" + cursor[8:]} {
		record.refused(t, http.MethodGet, "/api/v1/storage/work/paths?under_path=atlas&limit=1&cursor="+url.QueryEscape(garbage), "", apierr.CodeInvalidCursor, nil)
	}

	// The fingerprint is not secret: a cursor built for the request but
	// ending where none of its pages ends is refused all the same.
	params := apiv1.ListPathsParams{UnderPath: ptr("atlas"), NearestDescendants: ptr(true), Limit: ptr(1)}
	_, request, _, err := pathList(record.id, params, newAnchorSealer([32]byte{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"atlas", "atlas-old", "atlas2", "", "/atlas/runs", "atlas/runs/"} {
		forged := url.QueryEscape(*request.next(key))
		record.refused(t, http.MethodGet, "/api/v1/storage/work/paths?under_path=atlas&nearest_descendants=true&limit=1&cursor="+forged, "", apierr.CodeInvalidCursor, nil)
	}
	issued := *request.next("atlas/runs")
	if page := record.list(t, "work", values("under_path", "atlas", "nearest_descendants", "true", "limit", "1", "cursor", issued)); listed(page) != " (1)" || page.NextCursor != nil {
		t.Fatalf("after the only nearest path = %s", listed(page))
	}
}

// TestListPathsShowsVarvesOwnPaths lists the paths at or under Varve's home
// as any other: the operation names its storage.
func TestListPathsShowsVarvesOwnPaths(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "home", `,"refresh":false`)
	record.register(t, "work", "home/db", `,"refresh":false`)
	if _, err := record.store.ApplyRegistrationsAtomically(t.Context(), record.id, []storage.RegistrationWrite{{
		Path:  "home/db",
		Input: storage.RegisterPathInput{Tags: map[string]string{storage.OwnContentsTag: "database"}},
	}}, time.Now()); err != nil {
		t.Fatal(err)
	}

	if page := record.list(t, "work", values()); listed(page) != ",home,home/db (3)" {
		t.Fatalf("list = %s", listed(page))
	}
	if page := record.list(t, "work", values("nearest_descendants", "true")); listed(page) != "home (1)" {
		t.Fatalf("nearest = %s", listed(page))
	}
}

func ptr[T any](value T) *T {
	return &value
}

func TestListPathsSortBeforePaging(t *testing.T) {
	record := newQueryRecord(t)
	writeTree(t, record.root, map[string]string{
		"sc%ope/a": "x", "sc%ope/b": strings.Repeat("longer", 4096), "sc%ope/c/child": "longer", "sc%ope/c/empty": "",
		"sc%ope-old/outside": "outside",
	})
	record.register(t, "work", "sc%ope", `,"tags":{"owner":"zoe"},"refresh":false`)
	record.register(t, "work", "sc%ope/a", `,"tags":{"owner":"ana"}`)
	record.register(t, "work", "sc%ope/b", "")
	record.register(t, "work", "sc%ope/c", "")
	record.register(t, "work", "sc%ope/c/child", "")
	record.register(t, "work", "sc%ope/d", `,"refresh":false`)
	record.register(t, "work", "sc%ope-old/outside", "")

	for _, tc := range []struct{ sort, direction, want string }{
		{"file_size", "desc", "b,c,a,d"},
		{"files", "desc", "c,a,b,d"},
		{"kind", "desc", "c,a,b,d"},
		{"tags", "asc", "a,b,c,d"},
		{"tags", "desc", "b,c,d,a"},
		{"path", "desc", "d,c,b,a"},
	} {
		t.Run(tc.sort+"/"+tc.direction, func(t *testing.T) {
			query := values("under_path", "sc%ope", "nearest_descendants", "true", "sort", tc.sort, "direction", tc.direction)
			got := record.listAll(t, "work", query, 1)
			for i := range got {
				got[i] = strings.TrimPrefix(got[i], "sc%ope/")
			}
			if strings.Join(got, ",") != tc.want {
				t.Fatalf("ordered pages = %v, want %s", got, tc.want)
			}
		})
	}

	first := record.list(t, "work", values("sort", "file_size", "direction", "desc", "limit", "1"))
	if first.NextCursor == nil {
		t.Fatal("sorted first page has no cursor")
	}
	for _, order := range []string{"sort=file_size&direction=asc", "sort=kind&direction=desc"} {
		record.refused(t, http.MethodGet, "/api/v1/storage/work/paths?limit=1&"+order+"&cursor="+url.QueryEscape(*first.NextCursor), "", apierr.CodeInvalidCursor, nil)
	}
}
