// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// TestQueryPathsRefusesAQuery names filter.query, and where there is one
// the part at fault, counted in characters, in details and the message.
func TestQueryPathsRefusesAQuery(t *testing.T) {
	record := newQueryRecord(t)
	refuse := func(query string, details map[string]any) {
		t.Helper()
		details["field"] = "filter.query"
		record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"query":`+strconv.Quote(query)+`}}`, apierr.CodeInvalidRequest, details)
	}
	refuse("a b OR c", map[string]any{"start": float64(4), "end": float64(6)})
	refuse("café a OR b", map[string]any{"start": float64(7), "end": float64(9)})
	refuse("a:😀 b OR c", map[string]any{"start": float64(6), "end": float64(8)})
	refuse("modified:<90d", map[string]any{"start": float64(10), "end": float64(13)})
	refuse("   ", map[string]any{"start": nil})
	refuse(strings.Repeat("x ", 33), map[string]any{})
	refuse(strings.Repeat("a", 4097), map[string]any{})

	var keys []string
	for index := range 33 {
		keys = append(keys, fmt.Sprintf("-k%d:x", index))
	}
	refuse(strings.Join(keys, " "), map[string]any{"start": nil})
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"query":""}}`, apierr.CodeInvalidRequest, nil)

	_, answer := record.call(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"query":"café \"x"}}`)
	var envelope apiv1.Error
	if err := json.Unmarshal(answer, &envelope); err != nil || envelope.Error.Message != `filter.query: a quote is not closed (at character 6)` {
		t.Errorf("the message does not say where: %s", answer)
	}
}

// TestQueryPathsPagesAQuery pages with cursors, and refuses a cursor
// with another query.
func TestQueryPathsPagesAQuery(t *testing.T) {
	record := newAttributeRecord(t)
	base := `{"filter":{"query":"@task.status:*"},"limit":2`
	first := record.query(t, base+`}`)
	if paths(first) != "runs/a,runs/b" || first.Total != 3 || first.NextCursor == nil {
		t.Fatalf("first page = %s of %d", paths(first), first.Total)
	}
	second := record.query(t, base+fmt.Sprintf(`,"cursor":%q}`, *first.NextCursor))
	if paths(second) != "runs/c" || second.NextCursor != nil {
		t.Errorf("second page = %s", paths(second))
	}

	other := fmt.Sprintf(`{"filter":{"query":"@task.cached:*"},"limit":2,"cursor":%q}`, *first.NextCursor)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", other, apierr.CodeInvalidCursor, nil)
}

// TestQueryPathsCursorNamesTheRequest continues a request written with a
// default spelled out or its keys in another order, and refuses a cursor
// with a request that asks for another answer.
func TestQueryPathsCursorNamesTheRequest(t *testing.T) {
	record := newAttributeRecord(t)
	base := `{"filter":{"under_path":"runs"},"limit":2,"include":["items","summary"],"group_attributes":["task.status","task.realtime-s"]`
	first := record.query(t, base+`}`)
	if first.NextCursor == nil {
		t.Fatalf("first page = %s of %d", paths(first), first.Total)
	}
	cursor := fmt.Sprintf(`,"cursor":%q}`, *first.NextCursor)

	for _, same := range []string{
		`{"filter":{"under_path":"runs","strictly_under":false},"limit":2,"include":["items","summary"],"group_attributes":["task.status","task.realtime-s"]`,
		`{"filter":{"under_path":"runs"},"limit":2,"include":["summary","items"],"group_attributes":["task.realtime-s","task.status"]`,
	} {
		if page := record.query(t, same+cursor); paths(page) != "runs/b,runs/c" {
			t.Errorf("%s: page = %s", same, paths(page))
		}
	}
	for _, other := range []string{
		`{"filter":{"under_path":"runs"},"limit":2,"include":["items"]`,
		`{"filter":{"under_path":"runs"},"limit":2,"include":["items","summary","attribute_keys"],"group_attributes":["task.status","task.realtime-s"]`,
		base + `,"item_attributes":["task.status"]`,
		base + `,"item_attributes":[]`,
	} {
		record.refused(t, http.MethodPost, "/api/v1/paths/query", other+cursor, apierr.CodeInvalidCursor, nil)
	}
}

// TestQueryPathsRefusesRemovedMembers refuses a filter's attributes and
// expression members as unknown members: filter.query carries a condition.
func TestQueryPathsRefusesRemovedMembers(t *testing.T) {
	record := newAttributeRecord(t)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"attributes":[{"key":"task.status","present":true}]}}`, apierr.CodeInvalidRequest, nil)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"filter":{"expression":"true"}}`, apierr.CodeInvalidRequest, nil)
}

// TestQueryPathsPagesReadOneNow continues a query that reads now with the
// first page's now: a path registered after it is not on a later page.
func TestQueryPathsPagesReadOneNow(t *testing.T) {
	record := newAttributeRecord(t)
	base := `{"filter":{"under_path":"runs","query":"registered:<now"},"limit":2`
	page := record.query(t, base+`}`)
	got := []string{paths(page)}
	record.register(t, "work", "runs/f", `,"refresh":false`)
	for page.NextCursor != nil {
		page = record.query(t, base+fmt.Sprintf(`,"cursor":%q}`, *page.NextCursor))
		got = append(got, paths(page))
	}
	if joined := strings.Join(got, ","); joined != "runs,runs/a,runs/b,runs/c,runs/d,runs/e" {
		t.Errorf("pages = %s", joined)
	}
	if total := record.query(t, base+`}`).Total; total != 7 {
		t.Errorf("a new request counts %d paths, want 7", total)
	}
}

// TestQueryNowIsAnInstantOfTheRecord reads now as a time the record can hold,
// so that a path registered at the same reading of the clock is not before it.
func TestQueryNowIsAnInstantOfTheRecord(t *testing.T) {
	instant := time.Date(2026, 12, 30, 9, 0, 0, 5000, time.UTC)
	text := "registered:<now"
	query, err := pathQueryFromWire(apiv1.PathQuery{Filter: &apiv1.PathFilter{Query: &text}}, instant.Add(500*time.Nanosecond), anchorSealer{})
	if err != nil {
		t.Fatal(err)
	}
	if bound := query.request.Filter.RegisteredAt.LT; bound == nil || !bound.Equal(instant) {
		t.Fatalf("registered:<now is before %v, want %v", bound, instant)
	}
}

// TestQueryFieldsReadTheirOwnFigures matches each built-in figure of a
// query against the figure it names, on figures that set the four apart:
// a Filesystem folder of 3 files, 100 bytes long and 8192 on disk, a
// Filesystem file 5000 bytes long and 4096 on disk, a Bucket object of
// 6000 bytes, which takes no space on disk, and a path never refreshed.
// size is the space on disk on a Filesystem and the length on a Bucket.
func TestQueryFieldsReadTheirOwnFigures(t *testing.T) {
	record := newQueryRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: slug, Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	for _, path := range []string{"dir", "file", "never"} {
		record.register(t, "work", path, `,"refresh":false`)
	}
	record.register(t, "archive", "obj", `,"refresh":false`)

	observed := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	bytes := func(n int64) *int64 { return &n }
	for _, figure := range []struct {
		id       extid.StorageID
		path     string
		observed storage.ObservationRecord
	}{
		{record.id, "dir", storage.ObservationRecord{Kind: observation.KindDirectory, Stats: &storage.StatsRecord{Count: 3, Bytes: 8192, SizeBytes: bytes(100), AllocatedBytes: bytes(8192)}}},
		{record.id, "file", storage.ObservationRecord{Kind: observation.KindFile, Exact: &storage.ExactRecord{Bytes: 4096, SizeBytes: bytes(5000), AllocatedBytes: bytes(4096)}}},
		{bucket, "obj", storage.ObservationRecord{Kind: observation.KindObject, Exact: &storage.ExactRecord{Bytes: 6000, SizeBytes: bytes(6000)}}},
	} {
		found := figure.observed
		found.Coverage, found.Source, found.ObservedAt = observation.CoverageFull, storage.ObservationSourceLive, observed
		read := storage.PathRead{
			StorageID: figure.id, Path: figure.path, Source: found.Source, BeganAt: observed, EndedAt: observed,
			LeftOut: true, Found: map[string]storage.ObservationRecord{figure.path: found},
		}
		if result, err := record.store.PublishPathRefresh(t.Context(), figure.id, read); err != nil || result.UpdatedCount != 1 {
			t.Fatalf("refresh %s = %+v, %v", figure.path, result, err)
		}
	}

	for _, test := range []struct{ query, want string }{
		{"file_size:>=1000", "archive:obj,work:file"},
		{"size:>=5000", "archive:obj,work:dir"},
		{"on_disk:>=5000", "work:dir"},
		{"files:>=2", "work:dir"},
	} {
		result := record.query(t, `{"filter":{"query":`+strconv.Quote(test.query)+`}}`)
		var got []string
		for _, item := range result.Items {
			name := "work"
			if item.StorageID == bucket.String() {
				name = "archive"
			}
			got = append(got, name+":"+item.Path)
		}
		slices.Sort(got)
		if strings.Join(got, ",") != test.want {
			t.Errorf("%s = %q, want %s", test.query, got, test.want)
		}
	}
}

// TestQuerySizeBoundsMatchPartlyMeasuredPath checks which size bounds and
// refresh statuses match a folder whose refresh read only part of it.
func TestQuerySizeBoundsMatchPartlyMeasuredPath(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "a", `,"refresh":false`)
	observed := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	found := storage.ObservationRecord{
		Kind:       observation.KindDirectory,
		Coverage:   observation.CoverageTruncated,
		Source:     storage.ObservationSourceLive,
		ObservedAt: observed,
		Stats:      &storage.StatsRecord{Count: 2, Bytes: 8192, SizeBytes: new(int64(8)), AllocatedBytes: new(int64(8192))},
	}
	read := storage.PathRead{
		StorageID: record.id, Path: "a", Source: found.Source, BeganAt: observed, EndedAt: observed,
		LeftOut: true, Found: map[string]storage.ObservationRecord{"a": found},
	}
	if result, err := record.store.PublishPathRefresh(t.Context(), record.id, read); err != nil || result.UpdatedCount != 1 {
		t.Fatalf("refresh a = %+v, %v", result, err)
	}

	for _, tc := range []struct {
		query string
		want  int64
	}{
		{"file_size:>=0 file_size:<=8", 1},
		{"size:>=0 size:<=1099511627776", 1},
		{"refresh:truncated size:>=0", 1},
		{"refresh:full size:>=0", 0},
	} {
		result := record.query(t, `{"filter":{"storage_ids":[`+strconv.Quote(record.id.String())+`],"under_path":"a","query":`+strconv.Quote(tc.query)+`}}`)
		if result.Total != tc.want || int64(len(result.Items)) != tc.want {
			t.Errorf("%s: got %d matches, want %d", tc.query, result.Total, tc.want)
		}
		for _, item := range result.Items {
			if item.Observation == nil || item.Observation.Coverage != apiv1.CoverageTruncated {
				t.Errorf("%s: want a truncated observation, got %+v", tc.query, item.Observation)
			}
		}
	}
}

// TestFreeTextWithNULMatchesNothing reads a word that holds U+0000,
// which nothing the record holds can contain, as matching no path, alone
// and beside a condition the query lowers to members.
func TestFreeTextWithNULMatchesNothing(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "p/a", `,"refresh":false`)
	for _, query := range []string{`\"p/a\u0000zzzz\"`, `\"p/a\u0000zzzz\" -owner:*`} {
		if got := record.query(t, `{"filter":{"query":"`+query+`"}}`); got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("%s = %d paths, want none", query, got.Total)
		}
	}
}

func TestSearchReturnsStorageSlug(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"refresh":false`)
	result := record.query(t, `{"filter":{"query":"atlas"}}`)
	if len(result.Items) != 1 || result.Items[0].Path != "atlas" || result.Items[0].StorageSlug == nil || *result.Items[0].StorageSlug != "work" {
		t.Fatalf("search matches = %+v", result.Items)
	}
}

// TestSearchIsInPathOrder reads free text with no sort in path order,
// storage ID and then path, as every query without one is: a match is
// not ordered by its storage's slug.
func TestSearchIsInPathOrder(t *testing.T) {
	record := newQueryRecord(t)
	slug, region := "z-archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: slug, Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	unnamed, err := record.backend.Service.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	record.register(t, unnamed.Resource.ID().String(), "atlas-unnamed", `,"refresh":false`)
	record.register(t, "work", "atlas", `,"refresh":false`)
	record.register(t, "work", "atlas-old", `,"refresh":false`)
	record.register(t, slug, "atlas-archive/", "")

	const base = `{"filter":{"query":"atlas"},"limit":1`
	// Path order is by storage ID, then by path: the Bucket's bk_ ID
	// first, then the two Filesystems by their IDs.
	want := "atlas-archive/,atlas,atlas-old,atlas-unnamed"
	if unnamed.Resource.ID().String() < record.id.String() {
		want = "atlas-archive/,atlas-unnamed,atlas,atlas-old"
	}
	explicit := queryPathsAcrossPages(t, record, base+`,"sort":"path"`)
	if explicit != want {
		t.Fatalf("explicit path search = %q, want %q", explicit, want)
	}
	if got := queryPathsAcrossPages(t, record, base); got != explicit {
		t.Errorf("search with no sort = %q, want %q", got, explicit)
	}
	reversed := strings.Split(explicit, ",")
	slices.Reverse(reversed)
	if got := queryPathsAcrossPages(t, record, base+`,"direction":"desc"`); got != strings.Join(reversed, ",") {
		t.Errorf("search with no sort, descending = %q, want %q", got, reversed)
	}
}

func queryPathsAcrossPages(t *testing.T, record queryRecord, base string) string {
	t.Helper()
	var listed []string
	query := base + "}"
	for range 5 {
		page := record.query(t, query)
		listed = append(listed, paths(page))
		if page.NextCursor == nil {
			return strings.Join(listed, ",")
		}
		query = fmt.Sprintf(`%s,"cursor":%q}`, base, *page.NextCursor)
	}
	t.Fatalf("query did not finish paging: %v", listed)
	return ""
}

// TestFilterFromWireNormalizesTimeBoundsToMicroseconds checks that the server
// normalizes PathFilter time bounds (>, >=, <, <=, exact, and sub-microsecond
// empty windows) to microsecond Instants before passing the filter to any
// store adapter.
func TestFilterFromWireNormalizesTimeBoundsToMicroseconds(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 23, 40, 998079000, time.UTC)
	t0 := now
	t1 := t0.Add(time.Microsecond)

	equalTimePtr := func(a, b *time.Time) bool {
		if a == nil || b == nil {
			return a == b
		}
		return a.Equal(*b)
	}

	for _, tc := range []struct {
		query          string
		wantGTE        *time.Time
		wantLT         *time.Time
		matchesNothing bool
	}{
		{"refreshed:>2026-11-25T12:23:40.998079Z", &t1, nil, false},
		{"refreshed:>=2026-11-25T12:23:40.998079001Z", &t1, nil, false},
		{"refreshed:>=2026-11-25T12:23:40.998079999Z", &t1, nil, false},
		{"refreshed:>=2026-11-25T12:23:40.998079Z", &t0, nil, false},
		{"refreshed:<=2026-11-25T12:23:40.998079Z", nil, &t1, false},
		{"refreshed:<2026-11-25T12:23:40.998079001Z", nil, &t1, false},
		{"refreshed:<2026-11-25T12:23:40.998079999Z", nil, &t1, false},
		{"refreshed:<2026-11-25T12:23:40.998079Z", nil, &t0, false},
		{"refreshed:2026-11-25T12:23:40.998079Z", &t0, &t1, false},
		{"refreshed:>=2026-11-25T12:23:40.998079001Z refreshed:<2026-11-25T12:23:40.998079999Z", nil, nil, true},
	} {
		q := tc.query
		got, err := filterFromWire(apiv1.PathFilter{Query: &q}, now)
		if err != nil {
			t.Fatalf("%s: filterFromWire = %v", tc.query, err)
		}
		if got.matchesNothing != tc.matchesNothing {
			t.Errorf("%s: matchesNothing = %t, want %t", tc.query, got.matchesNothing, tc.matchesNothing)
		}
		if tc.matchesNothing {
			continue
		}
		obs := got.filter.ObservedAt
		if !obs.Given || !equalTimePtr(obs.GTE, tc.wantGTE) || !equalTimePtr(obs.LT, tc.wantLT) {
			t.Errorf("%s: ObservedAt = %+v, want GTE=%v LT=%v Given=true", tc.query, obs, tc.wantGTE, tc.wantLT)
		}
	}
}
