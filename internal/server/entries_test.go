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
	"syscall"
	"testing"
	"time"

	swathlisting "github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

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
	explore.InventoryReader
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
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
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
		Provider: storage.BucketProviderS3, Name: "live-archive", Options: map[string]string{storage.OptionRegion: region, storage.OptionEndpointURL: provider.URL, storage.OptionPathStyle: "true"}, Anonymous: new(true), LiveListing: new(true),
	})
	client := localClient(t, record.backend)
	bucketBackend := record.backend
	bucketBackend.Explore = teststorage.NewExplore(record.store, explore.Readers{Buckets: liveBucketLookup{}}, nil)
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

// inventoryInUse is the record with one inventory in use for one storage.
// No reader of an inventory can be built in this package, so the handle is
// given here and the listing it names is held in memory (memoryInventory).
type inventoryInUse struct {
	*sqlite.Store
	id     extid.StorageID
	handle storage.InventoryHandleRecord
}

func (record inventoryInUse) GetInventoryHandle(ctx context.Context, id extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	if id == record.id {
		return record.handle, true, nil
	}
	return record.Store.GetInventoryHandle(ctx, id)
}

// StoredFigures is the record's, read in the snapshot of record.handle,
// which no stored totals are counted for.
func (record inventoryInUse) StoredFigures(ctx context.Context, id extid.StorageID, path string, every bool) (storage.StoredFigures, error) {
	figures, err := record.Store.StoredFigures(ctx, id, path, every)
	if err == nil && id == record.id {
		figures.InventoryID, figures.ManifestSHA256 = record.handle.InventoryID, record.handle.ManifestSHA256
	}
	return figures, err
}

// memoryPrefixes is a Bucket inventory's listing of one level, held in
// memory, served in pages of two. Like the inventory's reader it says it
// observed the level at the inventory's publication. It refuses a read
// given a live budget (liveBudget).
type memoryPrefixes struct {
	explore.InventoryReader
	children []explore.BucketChild
	at       time.Time
}

func (listing memoryPrefixes) ListBucketChildren(ctx context.Context, _ storage.BucketRecord, request explore.BucketChildrenRequest) (explore.BucketChildrenResult, error) {
	if request.Live {
		return explore.BucketChildrenResult{}, errors.New("not read live")
	}
	if liveBudget(ctx) {
		return explore.BucketChildrenResult{}, errors.New("an inventory's read was given the live budget")
	}
	start := 0
	if request.Cursor != nil {
		start = int((*request.Cursor)[0] - '0')
	}
	end := min(start+2, len(listing.children))
	result := explore.BucketChildrenResult{Items: listing.children[start:end], ObservedAt: listing.at, Source: storage.EntrySourceInventory}
	if end < len(listing.children) {
		next := string(rune('0' + end))
		result.NextCursor = &next
	}

	return result, nil
}

// TestListEntriesOfABucketFromItsInventory lists a Bucket prefix from the
// inventory in use, read in several pages: lengths and no space on disk, a
// key that is an object and a prefix as one entry (the reader's navigable
// object row), a key that is not UTF-8, and the inventory named in the
// listing with the end of its listing, not its publication. The live budget
// does not bound the read. A page in name order reads that page alone, so
// the first page of two has no total. A cursor is good only while that
// inventory is in use.
func TestListEntriesOfABucketFromItsInventory(t *testing.T) {
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	inventory := extid.Payload{4, 5, 6}
	finished := time.Date(2026, 11, 24, 3, 9, 41, 192735911, time.UTC)
	published := time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)
	repository := &inventoryInUse{Store: record.store, id: bucket, handle: storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: published, ListingFinishedAt: &finished}}
	size, files, subtreeSize := int64(1024), int64(310), int64(8246337208)
	stats := &storage.ListingStats{Count: files, Bytes: &subtreeSize}
	listing := memoryPrefixes{at: published, children: []explore.BucketChild{
		{Path: "atlas/2026/", Type: explore.EntryKindPrefix, Navigable: true, ListingStats: stats},
		{Path: "atlas/drafts/", Type: explore.EntryKindObject, Navigable: true, ExactBytes: &size, ListingStats: stats},
		{Path: "atlas/notes.txt", Type: explore.EntryKindObject, ExactBytes: &size},
		{Path: "atlas/\xff", Type: explore.EntryKindObject, ExactBytes: &size},
	}}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	explorer := teststorage.NewExplore(repository, explore.Readers{Buckets: listing}, nil)
	client := localClient(t, Backend{Service: service, Explore: explorer, Store: record.backend.Store})

	path, limit, budget := "atlas/", 2, 1
	response, err := client.ListEntriesWithResponse(t.Context(), "archive", &apiv1.ListEntriesParams{Path: &path, Limit: &limit, MaxDurationSeconds: &budget})
	if err != nil {
		t.Fatal(err)
	}
	page := response.JSON200
	if page == nil || !slices.Equal(entryNames(page), []string{"2026/", "drafts/"}) || page.Total != nil || page.NextCursor == nil {
		t.Fatalf("first page = %s", response.Body)
	}
	if page.Listing.Source != apiv1.SourceInventory || page.Listing.InventoryID == nil || *page.Listing.InventoryID != (extid.ID{Type: extid.Inventory, Payload: inventory}).String() {
		t.Fatalf("listing = %s", response.Body)
	}
	if !page.Listing.ObservedAt.Equal(finished) || page.Listing.Coverage != apiv1.CoverageFull {
		t.Fatalf("listing = %+v, want observed at %s, the end of the listing", page.Listing, finished)
	}
	if prefix := page.Items[0]; prefix.Kind != apiv1.EntryKindPrefix || prefix.Entry != nil || prefix.Subtree == nil || prefix.Subtree.SizeBytes == nil || *prefix.Subtree.SizeBytes != subtreeSize || prefix.Subtree.AllocatedBytes != nil {
		t.Fatalf("prefix = %s", response.Body)
	}
	if both := page.Items[1]; both.Kind != apiv1.EntryKindObjectAndPrefix || both.Entry == nil || both.Entry.SizeBytes == nil || *both.Entry.SizeBytes != size || both.Subtree == nil || both.Subtree.SizeBytes == nil || *both.Subtree.SizeBytes != subtreeSize {
		t.Fatalf("object and prefix = %s", response.Body)
	}

	cursor := page.NextCursor
	next, err := client.ListEntriesWithResponse(t.Context(), "archive", &apiv1.ListEntriesParams{Path: &path, Limit: &limit, MaxDurationSeconds: &budget, Cursor: cursor})
	if err != nil || next.JSON200 == nil || !slices.Equal(entryNames(next.JSON200), []string{"notes.txt", "\uFFFD"}) || next.JSON200.NextCursor != nil {
		t.Fatalf("second page = %v %s", err, next.Body)
	}
	if object := next.JSON200.Items[0]; object.Kind != apiv1.EntryKindObject || object.Entry == nil || object.Entry.AllocatedBytes != nil || object.Subtree != nil {
		t.Fatalf("object = %s", next.Body)
	}
	if odd := next.JSON200.Items[1]; odd.Path != nil || odd.RawKey == nil || string(*odd.RawKey) != "atlas/\xff" {
		t.Fatalf("key that is not UTF-8 = %s", next.Body)
	}

	replaced := extid.Payload{7, 8, 9}
	repository.handle.InventoryID = &replaced
	_, err = client.ListEntriesWithResponse(t.Context(), "archive", &apiv1.ListEntriesParams{Path: &path, Limit: &limit, MaxDurationSeconds: &budget, Cursor: cursor})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
}

// memoryFolders is a Filesystem inventory's listing, held in memory by
// folder, read in one page. Like the inventory's reader it says it observed
// the folder at the inventory's publication, and it counts the entries the
// whole listing could not read. It refuses a read given a live budget
// (liveBudget).
type memoryFolders struct {
	explore.InventoryReader
	folders map[string][]storage.FilesystemEntry
	unread  int64
}

func (memoryFolders) ListBucketChildren(context.Context, storage.BucketRecord, explore.BucketChildrenRequest) (explore.BucketChildrenResult, error) {
	return explore.BucketChildrenResult{}, errors.New("no Bucket")
}

func (listing memoryFolders) ListFilesystemInventoryChildren(ctx context.Context, _ storage.FilesystemRecord, handle storage.InventoryHandleRecord, request storage.FilesystemContentsRequest) (storage.FilesystemContentsResult, error) {
	if liveBudget(ctx) {
		return storage.FilesystemContentsResult{}, errors.New("an inventory's read was given the live budget")
	}
	entries, ok := listing.folders[request.Scope]
	if !ok {
		return storage.FilesystemContentsResult{}, apierr.New(apierr.CodeInvalidPath, "no such folder", nil)
	}

	return storage.FilesystemContentsResult{Items: entries, ObservedAt: handle.PublishedAt, UnreadEntries: listing.unread}, nil
}

// TestListEntriesOfAFilesystemFromItsInventory lists a Filesystem folder
// from the inventory in use. It preserves allocation and file counts when
// lengths are unknown, and reports unread entries and unknown lengths together.
func TestListEntriesOfAFilesystemFromItsInventory(t *testing.T) {
	record := newTestRecord(t)
	inventory := extid.Payload{4, 5, 6}
	finished := time.Date(2026, 11, 24, 3, 9, 41, 192735911, time.UTC)
	published := time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)
	repository := inventoryInUse{Store: record.store, id: record.id, handle: storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: published, ListingFinishedAt: &finished}}
	length, blocks := int64(19), int64(4096)
	listing := memoryFolders{unread: 2, folders: map[string][]storage.FilesystemEntry{
		"atlas": {
			{Key: []byte("atlas/README.md"), Kind: "file", Length: &length, Size: &blocks},
			{Key: []byte("atlas/runs/"), Kind: "dir", Size: &blocks, Stats: &storage.ListingStats{Count: 1, Bytes: &blocks}},
		},
		"atlas/runs": {
			{Key: []byte("atlas/runs/42"), Kind: "file", Size: &blocks},
		},
	}}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	explorer := teststorage.NewExplore(repository, explore.Readers{Buckets: listing}, nil)
	client := localClient(t, Backend{Service: service, Explore: explorer, Store: record.backend.Store})

	path, budget := "atlas", 1
	response, err := client.ListEntriesWithResponse(t.Context(), "work", &apiv1.ListEntriesParams{Path: &path, MaxDurationSeconds: &budget})
	if err != nil {
		t.Fatal(err)
	}
	page := response.JSON200
	if page == nil || !slices.Equal(entryNames(page), []string{"README.md", "runs"}) || page.Total == nil || *page.Total != 2 {
		t.Fatalf("entries = %s", response.Body)
	}
	wantWarnings := []apiv1.EntryWarning{
		{Code: apiv1.EntryWarningCodeUnreadEntries, Count: 2},
		{Code: apiv1.EntryWarningCodeUnknownLengths, Count: 1},
	}
	if page.Listing.Coverage != apiv1.CoverageTruncated || !slices.Equal(page.Warnings, wantWarnings) {
		t.Fatalf("coverage and warnings = %s", response.Body)
	}
	if !page.Listing.ObservedAt.Equal(finished) {
		t.Fatalf("observed at %s, want %s, the end of the listing", page.Listing.ObservedAt, finished)
	}
	if file := page.Items[0]; file.Entry == nil || file.Entry.SizeBytes == nil || *file.Entry.SizeBytes != length || file.Entry.AllocatedBytes == nil || *file.Entry.AllocatedBytes != blocks {
		t.Fatalf("file = %s", response.Body)
	}
	folder := page.Items[1]
	if folder.Kind != apiv1.EntryKindDirectory || folder.Entry != nil || folder.Subtree == nil ||
		folder.Subtree.FileCount != 1 || folder.Subtree.SizeBytes != nil ||
		folder.Subtree.AllocatedBytes == nil || *folder.Subtree.AllocatedBytes != blocks {
		t.Fatalf("folder = %s", response.Body)
	}

	below := "atlas/runs"
	response, err = client.ListEntriesWithResponse(t.Context(), "work", &apiv1.ListEntriesParams{Path: &below})
	if err != nil {
		t.Fatal(err)
	}
	page = response.JSON200
	if page == nil || !slices.Equal(entryNames(page), []string{"42"}) || !slices.Equal(page.Warnings, wantWarnings) {
		t.Fatalf("entries and warnings = %s", response.Body)
	}
	if file := page.Items[0]; file.Entry == nil || file.Entry.SizeBytes != nil ||
		file.Entry.AllocatedBytes == nil || *file.Entry.AllocatedBytes != blocks {
		t.Fatalf("file = %s", response.Body)
	}
}

// TestListEntriesCarryAnUnwritableTimeAsUnknown lists a Filesystem file and
// a Bucket object whose listed time is in the year 10000, which no
// timestamp the API writes can hold. The listing still answers, with the
// entry and its time unknown.
func TestListEntriesCarryAnUnwritableTimeAsUnknown(t *testing.T) {
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	inventory := extid.Payload{4, 5, 6}
	finished := time.Date(2026, 11, 24, 3, 9, 41, 0, time.UTC)
	published := time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)
	handle := storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: published, ListingFinishedAt: &finished}
	modified := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	size := int64(1)

	files := memoryFolders{folders: map[string][]storage.FilesystemEntry{
		"atlas": {{Key: []byte("atlas/f"), Kind: "file", Length: &size, Size: &size, LastModified: &modified}},
	}}
	objects := memoryPrefixes{at: published, children: []explore.BucketChild{
		{Path: "atlas/o", Type: explore.EntryKindObject, ExactBytes: &size, ExactModifiedAt: &modified},
	}}
	for _, test := range []struct {
		name     string
		storage  string
		path     string
		explore  *explore.Service
		wantName string
	}{
		{"Filesystem file", "work", "atlas", teststorage.NewExplore(inventoryInUse{Store: record.store, id: record.id, handle: handle}, explore.Readers{Buckets: files}, nil), "f"},
		{"Bucket object", "archive", "atlas/", teststorage.NewExplore(inventoryInUse{Store: record.store, id: bucket, handle: handle}, explore.Readers{Buckets: objects}, nil), "o"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := localClient(t, Backend{Service: record.backend.Service, Explore: test.explore, Store: record.backend.Store})

			response, err := client.ListEntriesWithResponse(t.Context(), test.storage, &apiv1.ListEntriesParams{Path: &test.path})
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode() != http.StatusOK || response.JSON200 == nil || !slices.Equal(entryNames(response.JSON200), []string{test.wantName}) {
				t.Fatalf("entries = %d %s, want the one entry", response.StatusCode(), response.Body)
			}

			var page struct {
				Items []struct {
					Entry map[string]json.RawMessage `json:"entry"`
				} `json:"items"`
			}
			if err := json.Unmarshal(response.Body, &page); err != nil {
				t.Fatal(err)
			}
			if at, present := page.Items[0].Entry["last_modified_at"]; !present || string(at) != "null" {
				t.Fatalf("entry = %s, want last_modified_at null", response.Body)
			}
		})
	}
}

// liveBudget reports whether ctx ends as soon as the tests' live budget,
// a few seconds, would end it: the time limit a read-only server sets every
// read of an inventory (InventoryReadLimit) is longer.
func liveBudget(ctx context.Context) bool {
	deadline, bounded := ctx.Deadline()
	return bounded && time.Until(deadline) < time.Minute
}
