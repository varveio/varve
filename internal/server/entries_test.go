// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	swathlisting "github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

// writeTree writes each file under root with its content, making folders.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// symlink makes a symbolic link, or skips a test on a system that does not
// let this process make one.
func symlink(t *testing.T, target, link string) {
	t.Helper()
	testtemp.Symlink(t, target, link)
}

// register registers path in work with tags, taking no observation.
func register(t *testing.T, client *apiv1.ClientWithResponses, path string, tags map[string]string) {
	t.Helper()
	values := map[string]*string{}
	for key, value := range tags {
		values[key] = &value
	}
	off := false
	response, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: path, Tags: wire.Of(values), Refresh: &off})
	if err != nil || (response.JSON201 == nil && response.JSON200 == nil) {
		t.Fatalf("register %q = %v %s", path, err, response.Body)
	}
}

func entryNames(page *apiv1.EntryPage) []string {
	names := []string{}
	for _, item := range page.Items {
		names = append(names, item.DisplayName)
	}
	return names
}

// TestListEntriesLive lists a Filesystem folder live, as the contract's
// example does: a registered folder with the tags it inherits, a file with
// its length and space on disk, a symbolic link that is not followed, and
// a name that is not UTF-8. A registered sibling's tags, and those of a
// path that only starts with the same characters, reach no other entry.
func TestListEntriesLive(t *testing.T) {
	record := newTestRecord(t)
	config := "seed: 7\nruns: 42\n"
	writeTree(t, record.root, map[string]string{
		"atlas/runs/config.yaml":  config,
		"atlas/run/notes.txt":     "not above atlas/runs/42\n",
		"atlas/runs/42/other.txt": "x",
	})
	symlink(t, "42", filepath.Join(record.root, "atlas/runs/latest"))
	notUTF8 := "notes-\xff.txt"
	writable := false
	if runtime.GOOS == "windows" {
		t.Log("NTFS uses UTF-16 filenames and cannot preserve the invalid UTF-8 fixture bytes")
	} else if err := os.WriteFile(filepath.Join(record.root, "atlas/runs", notUTF8), []byte("x"), 0o644); errors.Is(err, syscall.EILSEQ) {
		t.Logf("this filesystem refuses the non-UTF-8 fixture name: %v", err)
	} else if err != nil {
		t.Fatal(err)
	} else {
		writable = true
	}

	handler := responsecheck.Handler(t, NewHandler(record.backend))
	local, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}
	register(t, local, "", map[string]string{"site": "lab-2"})
	register(t, local, "atlas", map[string]string{"project": "atlas", "retention": "keep"})
	register(t, local, "atlas/run", map[string]string{"team": "not-inherited"})
	register(t, local, "atlas/runs/42", map[string]string{"retention": "scratch"})
	register(t, local, "atlas/runs/config.yaml", map[string]string{"owner": "sibling"})

	for name, client := range clients(t, handler) {
		t.Run(name, func(t *testing.T) {
			path := "atlas/runs"
			response, err := client.ListEntriesWithResponse(t.Context(), "work", &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path})
			if err != nil {
				t.Fatal(err)
			}
			page := response.JSON200
			want := []string{"42", "config.yaml", "latest"}
			if writable {
				want = append(want, "notes-�.txt")
			}
			if page == nil || !slices.Equal(entryNames(page), want) {
				t.Fatalf("entries = %s", response.Body)
			}
			if page.Total == nil || *page.Total != int64(len(want)) || page.NextCursor != nil || len(page.Warnings) != 0 {
				t.Fatalf("page = %s", response.Body)
			}
			if listing := page.Listing; listing.Source != apiv1.SourceLive || listing.InventoryID != nil || listing.Coverage != apiv1.CoverageFull || listing.ObservedAt.IsZero() {
				t.Fatalf("listing = %+v", listing)
			}

			folder := page.Items[0]
			if folder.Path == nil || *folder.Path != "atlas/runs/42" || folder.Kind != apiv1.EntryKindDirectory || folder.Entry != nil || folder.Subtree != nil || folder.RawKey != nil {
				t.Fatalf("folder = %s", response.Body)
			}
			if folder.Registration == nil || folder.Registration.Path != "atlas/runs/42" {
				t.Fatalf("folder registration = %s", response.Body)
			}
			effective := folder.Registration.EffectiveTags
			if len(effective) != 3 || effective["retention"].Value != "scratch" || effective["retention"].Inherited ||
				effective["project"].InheritedFrom == nil || *effective["project"].InheritedFrom != "atlas" ||
				effective["site"].InheritedFrom == nil || *effective["site"].InheritedFrom != "" {
				t.Fatalf("folder effective tags = %+v", effective)
			}

			file := page.Items[1]
			if file.Kind != apiv1.EntryKindFile || file.Entry == nil || file.Entry.SizeBytes == nil || *file.Entry.SizeBytes != int64(len(config)) || file.Entry.AllocatedBytes == nil || file.Entry.LastModifiedAt == nil || file.Subtree != nil {
				t.Fatalf("file = %s", response.Body)
			}
			if file.Registration == nil || file.Registration.Tags["owner"] != "sibling" || len(file.Registration.EffectiveTags) != 4 {
				t.Fatalf("file registration = %s", response.Body)
			}

			link := page.Items[2]
			if link.Kind != apiv1.EntryKindSymlink || link.Entry != nil || link.Subtree != nil || link.Registration != nil || link.RawLinkTarget != nil {
				t.Fatalf("link = %s", response.Body)
			}

			if writable {
				odd := page.Items[3]
				if odd.Path != nil || odd.RawKey == nil || string(*odd.RawKey) != "atlas/runs/"+notUTF8 || odd.Kind != apiv1.EntryKindFile || odd.Registration != nil {
					t.Fatalf("name that is not UTF-8 = %s", response.Body)
				}
			}
		})
	}
}

// TestListEntriesSortsAndPages orders a level by size, largest first, with
// equal sizes by name and entries that have no size last, and walks it one
// entry a page. A cursor is good only for the request that issued it: each
// parameter changed alone refuses it, the limit and the live budget among
// them.
func TestListEntriesSortsAndPages(t *testing.T) {
	record := newTestRecord(t)
	writeTree(t, record.root, map[string]string{
		"sorted/a.bin":       "abc",
		"sorted/b.bin":       "0123456789",
		"sorted/c.bin":       "9876543210",
		"sorted/d/inner.txt": "inside",
		"sorted/e/inner.txt": "inside",
	})
	client := localClient(t, record.backend)
	ctx := t.Context()

	path, sort, direction, limit := "sorted", apiv1.EntrySortFileSize, apiv1.DirectionDesc, 1
	params := apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path, Sort: &sort, Direction: &direction, Limit: &limit}
	var names []string
	var first string
	for range 6 {
		response, err := client.ListEntriesWithResponse(ctx, "work", &params)
		if err != nil {
			t.Fatal(err)
		}
		page := response.JSON200
		if page == nil || len(page.Items) != 1 || page.Total == nil || *page.Total != 5 {
			t.Fatalf("page = %s", response.Body)
		}
		names = append(names, page.Items[0].DisplayName)
		if page.NextCursor == nil {
			break
		}
		if first == "" {
			first = *page.NextCursor
		}
		params.Cursor = page.NextCursor
	}
	if want := []string{"b.bin", "c.bin", "a.bin", "d", "e"}; !slices.Equal(names, want) {
		t.Fatalf("order = %v, want %v", names, want)
	}

	ascending := apiv1.DirectionAsc
	_, err := client.ListEntriesWithResponse(ctx, "work", &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path, Sort: &sort, Direction: &ascending, Limit: &limit, Cursor: &first})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
	other := "atlas"
	_, err = client.ListEntriesWithResponse(ctx, "work", &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &other, Sort: &sort, Direction: &direction, Limit: &limit, Cursor: &first})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
	larger := 2
	_, err = client.ListEntriesWithResponse(ctx, "work", &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path, Sort: &sort, Direction: &direction, Limit: &larger, Cursor: &first})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
	budget := 5
	_, err = client.ListEntriesWithResponse(ctx, "work", &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path, Sort: &sort, Direction: &direction, Limit: &limit, MaxDurationSeconds: &budget, Cursor: &first})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
	garbage := "not a cursor"
	_, err = client.ListEntriesWithResponse(ctx, "work", &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path, Cursor: &garbage})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)

	// By name, the default, a folder sorts by its name alone.
	response, err := client.ListEntriesWithResponse(ctx, "work", &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("by name = %v", err)
	}
	if want := []string{"a.bin", "b.bin", "c.bin", "d", "e"}; !slices.Equal(entryNames(response.JSON200), want) {
		t.Fatalf("by name = %v", entryNames(response.JSON200))
	}

	// By name the other way, in pages of two, the names run backwards.
	byName, pageSize := apiv1.EntrySortName, 2
	if want := []string{"e", "d", "c.bin", "b.bin", "a.bin"}; !slices.Equal(walkEntries(t, client, apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path, Sort: &byName, Direction: &direction, Limit: &pageSize}), want) {
		t.Fatalf("by name, descending, want %v", want)
	}
}

// walkEntries follows the cursors of a listing to its last page and
// returns the names in the order the pages gave them.
func walkEntries(t *testing.T, client *apiv1.ClientWithResponses, params apiv1.ListEntriesParams) []string {
	t.Helper()
	names := []string{}
	for range 10 {
		response, err := client.ListEntriesWithResponse(t.Context(), "work", &params)
		if err != nil || response.JSON200 == nil {
			t.Fatalf("page = %v %s", err, response.Body)
		}
		names = append(names, entryNames(response.JSON200)...)
		if response.JSON200.NextCursor == nil {
			return names
		}
		params.Cursor = response.JSON200.NextCursor
	}
	t.Fatalf("no last page after %v", names)
	return nil
}

// TestListEntriesNeverFollowsALink lists a folder holding a symbolic link
// to a folder outside the storage, then asks for the link's own level: the
// link is listed as a link, and below it nothing is read.
func TestListEntriesNeverFollowsALink(t *testing.T) {
	record := newTestRecord(t)
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"secret.txt": "outside the storage"})
	if err := os.MkdirAll(filepath.Join(record.root, "links"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlink(t, outside, filepath.Join(record.root, "links/escape"))
	client := localClient(t, record.backend)

	path := "links"
	response, err := client.ListEntriesWithResponse(t.Context(), "work", &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path})
	if err != nil || response.JSON200 == nil || len(response.JSON200.Items) != 1 {
		t.Fatalf("links = %v %s", err, response.Body)
	}
	if link := response.JSON200.Items[0]; link.Kind != apiv1.EntryKindSymlink || link.Entry != nil || link.Subtree != nil {
		t.Fatalf("link = %s", response.Body)
	}

	below := "links/escape"
	_, err = client.ListEntriesWithResponse(t.Context(), "work", &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &below})
	failure := wantFailure(t, err, apierr.CodeInvalidPath, http.StatusBadRequest)
	wantFailureDetails(t, failure, map[string]any{"path": below})
}

// liveBucketLookup supplies the HTTP fixture's Bucket reader through the
// same provider lister used by the local backend.
type liveBucketLookup struct {
	storage.BucketChildrenSource
}

func (liveBucketLookup) BucketObjectPresent(ctx context.Context, _ extid.StorageID, bucket storage.BucketRecord, key string, _ *storage.InventoryHandleRecord, anonymous bool) (bool, error) {
	lister, err := swathsource.Open(ctx, swathsource.Request{Bucket: &bucket, Anonymous: anonymous})
	if err != nil {
		return false, err
	}
	defer func() { _ = lister.Close() }()

	answer, err := lister.Lookup(ctx, []byte(key))
	return err == nil && answer.State == swathlisting.LookupPresent, err
}

// TestListEntriesRefusals answers each refusal with its code and details.
func TestListEntriesRefusals(t *testing.T) {
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Region: &region})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead && r.URL.Path == "/live-archive/special/dense-3MB.bin" {
			w.Header().Set("Content-Length", "3145728")
			w.WriteHeader(http.StatusOK)
			return
		}
		t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(provider.Close)
	addTestBucket(t, record.backend.Service, storage.NewBucket{
		Provider: storage.BucketProviderS3, Name: "live-archive", Region: &region,
		EndpointURL: &provider.URL, PathStyle: new(true), Anonymous: new(true), LiveListing: new(true),
	})
	client := localClient(t, record.backend)
	bucketBackend := record.backend
	bucketBackend.Service = teststorage.New(record.store, storage.Machine{}, storage.Readers{Buckets: liveBucketLookup{}}, nil, nil)
	bucketClient := localClient(t, bucketBackend)
	ctx := t.Context()
	text := func(value string) *string { return &value }
	number := func(value int) *int { return &value }
	inventory := apiv1.SourceInventory
	badSort := apiv1.EntrySort("owner")

	for _, test := range []struct {
		name    string
		storage string
		params  apiv1.ListEntriesParams
		code    apierr.Code
		status  int
		details map[string]any
	}{
		{"limit below one", "work", apiv1.ListEntriesParams{Limit: number(0)}, apierr.CodeInvalidRequest, 400, map[string]any{"field": "limit"}},
		{"limit above the most", "work", apiv1.ListEntriesParams{Limit: number(1001)}, apierr.CodeInvalidRequest, 400, map[string]any{"field": "limit"}},
		{"no time to read", "work", apiv1.ListEntriesParams{MaxDurationSeconds: number(0)}, apierr.CodeInvalidRequest, 400, map[string]any{"field": "max_duration_seconds"}},
		{"unknown sort", "work", apiv1.ListEntriesParams{Sort: &badSort}, apierr.CodeInvalidRequest, 400, map[string]any{"field": "sort"}},
		{"a response's name for a sort", "work", apiv1.ListEntriesParams{Sort: new(apiv1.EntrySort("last_modified_at"))}, apierr.CodeInvalidRequest, 400, map[string]any{"field": "sort"}},
		{"the cost, which entries are not ordered by", "work", apiv1.ListEntriesParams{Sort: new(apiv1.EntrySort("monthly_usd"))}, apierr.CodeInvalidRequest, 400, map[string]any{"field": "sort"}},
		{"no inventory in use", "work", apiv1.ListEntriesParams{Source: &inventory}, apierr.CodeInventoryRequired, 409, map[string]any{"storage_id": record.id.String(), "reason": "no_inventory"}},
		{"a file", "work", apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: text("atlas/README.md")}, apierr.CodeInvalidPath, 400, map[string]any{"path": "atlas/README.md", "reason": "not_a_folder"}},
		{"nothing there", "work", apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: text("atlas/missing")}, apierr.CodeInvalidPath, 400, map[string]any{"path": "atlas/missing"}},
		{"not a path", "work", apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: text("atlas/../atlas")}, apierr.CodeInvalidPath, 400, map[string]any{"path": "atlas/../atlas"}},
		{"no such storage", "wrok", apiv1.ListEntriesParams{}, apierr.CodeStorageNotFound, 404, map[string]any{"storage": "wrok"}},
		{"a Bucket object", "live-archive", apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: text("special/dense-3MB.bin")}, apierr.CodeInvalidPath, 400, map[string]any{"path": "special/dense-3MB.bin", "reason": "not_a_folder"}},
		{"a Bucket key that is no prefix", "archive", apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: text("runs")}, apierr.CodeInvalidPath, 400, map[string]any{"path": "runs"}},
		{"a Bucket with live listing off and no inventory", "archive", apiv1.ListEntriesParams{}, apierr.CodeInventoryRequired, 409, nil},
		{"anonymous without source", "archive", apiv1.ListEntriesParams{Anonymous: new(true)}, apierr.CodeInvalidRequest, 400, map[string]any{"field": "anonymous"}},
		{"anonymous from the inventory", "archive", apiv1.ListEntriesParams{Source: &inventory, Anonymous: new(true)}, apierr.CodeInvalidRequest, 400, map[string]any{"field": "anonymous"}},
		{"anonymous for a Filesystem", "work", apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Anonymous: new(false)}, apierr.CodeInvalidRequest, 400, map[string]any{"field": "anonymous"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := client
			if test.storage == "live-archive" {
				reader = bucketClient
			}
			_, err := reader.ListEntriesWithResponse(ctx, test.storage, &test.params)
			failure := wantFailure(t, err, test.code, test.status)
			if test.code == apierr.CodeInvalidPath {
				wantFailureDetails(t, failure, test.details)
				if test.storage == "live-archive" && (failure.Message() != "selected path is not a container" || failure.RequestID() != nil) {
					t.Fatalf("object refusal message = %q, request ID = %v", failure.Message(), failure.RequestID())
				}
				return
			}
			if want := map[string]string{
				"a response's name for a sort":               "sort: last_modified_at is the response's name; write modified",
				"the cost, which entries are not ordered by": "sort is not a field entries are ordered by",
			}[test.name]; want != "" && failure.Message() != want {
				t.Fatalf("message %q, want %q", failure.Message(), want)
			}
			for key, value := range test.details {
				if failure.Details()[key] != value {
					t.Fatalf("details = %v, want %s = %v", failure.Details(), key, value)
				}
			}
		})
	}
}

// TestListEntriesBadParameterOverHTTP sends a source the contract does not
// have, which the generated client cannot.
func TestListEntriesBadParameterOverHTTP(t *testing.T) {
	listener := httptest.NewServer(responsecheck.Handler(t, NewHandler(newTestRecord(t).backend)))
	t.Cleanup(listener.Close)

	response, err := listener.Client().Get(listener.URL + "/api/v1/storage/work/entries?source=disk")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	var envelope apiv1.Error
	if err := json.Unmarshal(body, &envelope); err != nil || response.StatusCode != http.StatusBadRequest || envelope.Error.Code != apiv1.ErrorCode(apierr.CodeInvalidRequest) || envelope.Error.Details["field"] != "source" {
		t.Fatalf("status %d: %s", response.StatusCode, body)
	}
}

func TestListEntriesRestoredSorts(t *testing.T) {
	record := newQueryRecord(t)
	writeTree(t, record.root, map[string]string{
		"sort/a": "abc", "sort/b": "abcd", "sort/c": "abcde",
		"sort/d/inside": "directory",
	})
	record.register(t, "work", "sort", `,"tags":{"owner":"zoe"},"refresh":false`)
	record.register(t, "work", "sort/b", `,"tags":{"owner":"ana"},"refresh":false`)
	client := localClient(t, record.backend)

	for _, tc := range []struct {
		sort      apiv1.EntrySort
		direction apiv1.Direction
		want      string
	}{
		{apiv1.EntrySortRegistered, apiv1.DirectionDesc, "b,a,c,d"},
		{apiv1.EntrySortTags, apiv1.DirectionDesc, "a,c,d,b"},
		{apiv1.EntrySortOnDisk, apiv1.DirectionDesc, "a,b,c,d"},
		{apiv1.EntrySortIssue, apiv1.DirectionDesc, "a,b,c,d"},
	} {
		t.Run(string(tc.sort), func(t *testing.T) {
			params := apiv1.ListEntriesParams{
				Path: ptr("sort"), Source: ptr(apiv1.SourceLive), Sort: &tc.sort, Direction: &tc.direction, Limit: ptr(1),
			}
			var names []string
			for range 4 {
				response, err := client.ListEntriesWithResponse(t.Context(), "work", &params)
				if err != nil {
					t.Fatal(err)
				}
				page := response.JSON200
				if page == nil || len(page.Items) != 1 || page.Total == nil || *page.Total != 4 {
					t.Fatalf("sorted page = %s, want one entry of four", response.Body)
				}
				names = append(names, page.Items[0].DisplayName)
				params.Cursor = page.NextCursor
			}
			if strings.Join(names, ",") != tc.want || params.Cursor != nil {
				t.Fatalf("ordered pages = %v, next %v; want %s and no next page", names, params.Cursor, tc.want)
			}
		})
	}
}

func TestContentsIncludesInheritedTagsOfAnUnregisteredEntry(t *testing.T) {
	record := newQueryRecord(t)
	writeTree(t, record.root, map[string]string{"tagged/child": "x"})
	record.register(t, "work", "tagged", `,"tags":{"team":"core"},"refresh":false`)
	client := localClient(t, record.backend)
	response, err := client.ListEntriesWithResponse(t.Context(), "work", &apiv1.ListEntriesParams{
		Source: new(apiv1.SourceLive), Path: new("tagged"),
	})
	if err != nil || response.JSON200 == nil || len(response.JSON200.Items) != 1 {
		t.Fatalf("listing = %+v, %v", response, err)
	}

	child := response.JSON200.Items[0]
	if child.Registration != nil || child.EffectiveTags == nil {
		t.Fatalf("unregistered child = %+v", child)
	}
	tag := (*child.EffectiveTags)["team"]
	if tag.Value != "core" || !tag.Inherited || tag.InheritedFrom == nil || *tag.InheritedFrom != "tagged" {
		t.Fatalf("inherited team tag = %+v", tag)
	}
}
