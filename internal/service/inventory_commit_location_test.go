// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// newLocationFixture is a commit fixture that also has the Bucket archive, which
// the server reads, of the listing swathtest.S3Objects.
func newLocationFixture(t *testing.T) commitFixture {
	t.Helper()
	fixture := newCommitFixture(t)
	added := mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage", `{"slug": "archive", "uri": "s3://fixture-bucket", "options": {"region": "us-east-1"}}`, http.StatusCreated)
	fixture.id, fixture.inPlace = added["storage"].(map[string]any)["id"].(string), true
	return fixture
}

// inArchive names the listing at location for the Bucket archive.
func inArchive(location string) namedListing {
	return namedListing{storage: "archive", location: location}
}

var datasetsRun = inArchive("s3://datasets/run/")

// serving makes the fixture's server one that reads for others, whose clients
// may name the locations under from.
func (fixture commitFixture) serving(from string) {
	fixture.record.backend.Service.SetPlacement(storage.Placement{ClientsRead: true, ImportFrom: from})
}

// TestCommitOfALocationKeepsItInPlace commits a listing by its address. It is
// recorded where it is, and nothing is copied.
func TestCommitOfALocationKeepsItInPlace(t *testing.T) {
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	digest := manifestDigest(t, swathtest.Dataset(t, swathtest.S3Objects))
	inventory := committed(t, fixture.record.Handler, namedListing{storage: "archive", location: "s3://datasets/run", digest: digest}, nil, true)
	for name, want := range map[string]any{
		"origin": "imported", "files_kept": "in_place", "refreshable": false, "imported_from": nil, "location": "s3://datasets/run/",
		"status": "completed", "in_use": true, "use_error": nil, "scope_prefix": nil, "storage_id": fixture.id, "storage_match": "name_only",
	} {
		if inventory[name] != want {
			t.Errorf("%s = %v, want %v", name, inventory[name], want)
		}
	}
	result := inventory["result"].(map[string]any)
	if result["manifest_digest"] != digest || result["size_bytes"] != nil || result["unsized_files"] != nil {
		t.Errorf("result = %v, want the digest %s and no size", result, digest)
	}
	if left := fixture.left(t, fixture.id); len(left) != 0 {
		t.Errorf("the storage's folder holds %q, want no copy", left)
	}

	// Another object in the place of the manifest is not read.
	remote.Replace("manifest.json", nil, `"another"`)
	status, answer := call(t.Context(), t, fixture.record.Handler, http.MethodGet, "/api/v1/storage/archive/entries", "", "")
	wantRefusal(t, status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{"storage_id": fixture.id, "inventory_id": inventory["id"], "reason": "unreadable"})
	removed := mustCall(t, fixture.record.Handler, http.MethodDelete, "/api/v1/storage/archive?force=true", "", http.StatusOK)
	if got := removed["in_place_inventory_locations"]; !reflect.DeepEqual(got, []any{"s3://datasets/run/"}) {
		t.Errorf("in_place_inventory_locations = %v", got)
	}
}

// TestCommitOfALocationAgain commits a place again by both of its spellings,
// the same listing at another place, and another listing at the first.
func TestCommitOfALocationAgain(t *testing.T) {
	listing := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	remote := swathtest.ServeS3(t, listing)
	remote.ServeAlso(t, "other", listing)
	fixture := newLocationFixture(t)
	first := committed(t, fixture.record.Handler, datasetsRun, unused, true)
	reads := remote.PartReads()
	repeat := committed(t, fixture.record.Handler, inArchive("s3://datasets/run"), unused, false)
	if !reflect.DeepEqual(repeat, first) || first["in_use"] != false || first["use_error"] != nil {
		t.Fatalf("the repeat = %v, want %v, not in use", repeat, first)
	}
	if repeat := committed(t, fixture.record.Handler, datasetsRun, nil, false); !reflect.DeepEqual(repeat, first) {
		t.Fatalf("a repeat with use = %v, want %v unchanged", repeat, first)
	}
	if remote.PartReads() != reads {
		t.Errorf("the repeats read %d parts, want none", remote.PartReads()-reads)
	}
	other := committed(t, fixture.record.Handler, inArchive("s3://datasets/other/"), unused, true)

	swathtest.EditManifest(t, listing, func(manifest map[string]any) {
		swathtest.Extension(manifest)["published_at"] = "2026-01-02T03:04:05Z"
	})
	changed, err := os.ReadFile(filepath.Join(listing, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	remote.Replace("manifest.json", changed, `"changed"`)
	replaced := committed(t, fixture.record.Handler, datasetsRun, unused, true)
	want := []string{first["id"].(string), other["id"].(string), replaced["id"].(string)}
	slices.Sort(want)
	if got := slices.Sorted(slices.Values(fixture.inventories(t, "archive"))); !slices.Equal(got, want) {
		t.Fatalf("the record holds %q, want %q", got, want)
	}
}

// TestWhatLocationAClientMayName asks each kind of server for a location. A
// refusal reads nothing and records nothing.
func TestWhatLocationAClientMayName(t *testing.T) {
	const own, unstated = "the client itself", "a placement that states nothing"
	notAllowed := map[string]any{"field": "location", "reason": "location_not_allowed"}
	malformed := map[string]any{"field": "location"}
	for _, test := range []struct {
		name, from, location string
		refusal              map[string]any
	}{
		{"any, by the client itself", own, "s3://datasets/run/", nil},
		{"none, by a server that states nothing", unstated, "s3://datasets/run/", notAllowed},
		{"none without a prefix", "", "s3://datasets/run/", notAllowed},
		{"the prefix itself", "s3://datasets/run/", "s3://datasets/run", nil},
		{"under a bucket", "s3://datasets", "s3://datasets/run/", nil},
		{"under a prefix with no final slash", "s3://datasets/ru", "s3://datasets/run/", notAllowed},
		{"above the prefix", "s3://datasets/run/", "s3://datasets/", notAllowed},
		{"a name that begins as the prefix", "s3://datasets/ru/", "s3://datasets/run/", notAllowed},
		{"another bucket", "s3://datasets/", "s3://datasets-old/run/", notAllowed},
		{"another scheme", "s3://datasets/", "gs://datasets/run/", notAllowed},
		{"a relative path", "s3://datasets/", "foo/bar", malformed},
		{"a folder", own, "/data/listing", malformed},
		{"a URL", own, "http://datasets/run/", malformed},
		{"no container", own, "az://account", malformed},
		{"a query", own, "s3://datasets/run/?X-Amz-Signature=secret", malformed},
		{"a credential", own, "s3://key:secret@datasets/run/", malformed},
	} {
		t.Run(test.name, func(t *testing.T) {
			remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
			fixture := newLocationFixture(t)
			switch test.from {
			case own:
			case unstated:
				fixture.record.backend.Service.SetPlacement(storage.Placement{})
			default:
				fixture.serving(test.from)
			}
			status, answer := commit(t.Context(), t, fixture.record.Handler, inArchive(test.location), nil)
			if test.refusal == nil {
				if status != http.StatusCreated {
					t.Fatalf("commitInventory = %d %v, want 201", status, answer)
				}
				return
			}
			wantRefusal(t, status, answer, http.StatusBadRequest, "INVALID_REQUEST", test.refusal)
			if message := answer["error"].(map[string]any)["message"].(string); strings.Contains(message, "secret") {
				t.Errorf("the message has the secret: %s", message)
			}
			if ids, requests := fixture.inventories(t, "archive"), remote.RequestCount(); len(ids) != 0 || requests != 0 {
				t.Errorf("after the refusal there are the inventories %q, and %d requests were made", ids, requests)
			}
		})
	}
}

// TestCommitOfALocationInAClientsBucket names a listing inside a Bucket whose
// reader is client. A server that reads for others refuses it, and one that is
// the client itself takes it.
func TestCommitOfALocationInAClientsBucket(t *testing.T) {
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	// Of the same name at another endpoint, which is treated as the same.
	added := mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage", `{"slug": "datasets", "uri": "s3://datasets", "reader": "client", "options": {"region": "eu-west-1", "endpoint_url": "https://objects.example"}}`, http.StatusCreated)
	fixture.serving("s3://datasets/")
	refused(t, fixture.record.Handler, datasetsRun, nil, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "location", "reason": "client_reader", "storage_id": added["storage"].(map[string]any)["id"]})
	if ids := fixture.inventories(t, "archive"); len(ids) != 0 || remote.RequestCount() != 0 {
		t.Errorf("after the refusal there are the inventories %q, and %d requests were made", ids, remote.RequestCount())
	}

	fixture.record.backend.Service.SetPlacement(ownClient)
	committed(t, fixture.record.Handler, datasetsRun, nil, true)
}

// TestTheOrderOfALocationsChecks refuses for the earlier of two faults.
func TestTheOrderOfALocationsChecks(t *testing.T) {
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	fixture.serving("s3://datasets/")
	for _, test := range []struct {
		name, storage string
		members       map[string]any
		status        int
		code          string
		details       map[string]any
	}{
		{"the storage before the location", "missing", map[string]any{"location": "foo/bar"}, http.StatusNotFound, "STORAGE_NOT_FOUND", map[string]any{"storage": "missing"}},
		{"imported_from before the storage", "missing", map[string]any{"location": "foo/bar", "imported_from": "/old"}, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "imported_from"}},
		{"both before imported_from", "archive", map[string]any{"location": "foo/bar", "handle": "h", "imported_from": "/old"}, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "location"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			refused(t, fixture.record.Handler, namedListing{storage: test.storage}, test.members, test.status, test.code, test.details)
		})
	}
	if ids := fixture.inventories(t, "archive"); len(ids) != 0 || remote.RequestCount() != 0 {
		t.Errorf("after the refusals there are the inventories %q, and %d requests were made", ids, remote.RequestCount())
	}
}

// TestALocationAtFaultFailsItsInventory commits places with no listing to take.
// Whatever is wrong there is the inventory's to tell, and no part is read.
func TestALocationAtFaultFailsItsInventory(t *testing.T) {
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	for _, test := range []struct{ location, digest, reason string }{
		{"s3://datasets/run/", "sha256:" + strings.Repeat("0", 64), "digest_mismatch"},
		{"s3://datasets/nothing/", "", "not_a_listing"},
	} {
		at := inArchive(test.location)
		at.digest = test.digest
		inventory := failed(t, fixture.record.Handler, at, nil, "INVALID_INVENTORY", map[string]any{"storage_id": fixture.id, "location": test.location, "reason": test.reason})
		if inventory["location"] != test.location || inventory["files_kept"] != "in_place" {
			t.Errorf("the inventory failed = %v, want it to name %s", inventory, test.location)
		}
	}
	if remote.PartReads() != 0 {
		t.Errorf("%d parts were read, want none", remote.PartReads())
	}
}

// TestAStoreThatDoesNotAnswer has an object store fail the manifest, and then only
// the parts. Neither is a fault of the listing: the first refuses the commit and
// leaves no inventory, the second fails the inventory, and both say to commit it
// again, which records it once the store answers.
func TestAStoreThatDoesNotAnswer(t *testing.T) {
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	fixture := newLocationFixture(t)
	const body = "<Error><Code>InternalError</Code></Error>"
	remote.FailAll(http.StatusInternalServerError, body, false)
	refused(t, fixture.record.Handler, datasetsRun, nil, http.StatusServiceUnavailable, "UNAVAILABLE", nil)
	fixture.wantNothing(t, "archive", fixture.id)

	remote.FailAll(http.StatusInternalServerError, body, true)
	inventory := failed(t, fixture.record.Handler, datasetsRun, nil, "UNAVAILABLE", map[string]any{})

	remote.FailAll(0, "", false)
	if again := committed(t, fixture.record.Handler, datasetsRun, nil, true); again["id"] == inventory["id"] || again["in_use"] != true {
		t.Errorf("the same commit again = %v, want another inventory, in use", again)
	}
}

// TestTwoCommitsOfOneLocationRecordItOnce sends one to each of two servers of the
// record, and holds both before the write.
func TestTwoCommitsOfOneLocationRecordItOnce(t *testing.T) {
	swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	reached, proceed := make(chan struct{}), make(chan struct{})
	answers := make(chan map[string]any, 2)
	for range 2 {
		held := fixture.over(t, eventStore{Store: fixture.record.store, insert: func(context.Context) error {
			reached <- struct{}{}
			<-proceed
			return nil
		}}, nil)
		go func() {
			_, answer := commit(context.Background(), t, held, datasetsRun, nil)
			answers <- answer
		}()
	}
	<-reached
	<-reached
	close(proceed)
	first, second := <-answers, <-answers
	id := func(answer map[string]any) any { return answer["inventory"].(map[string]any)["id"] }
	if first["created"] == second["created"] || id(first) != id(second) {
		t.Errorf("the two answers are %v and %v, want one inventory, created by one", first, second)
	}
	if ids := fixture.inventories(t, "archive"); len(ids) != 1 {
		t.Errorf("the record holds %q, want one inventory", ids)
	}
}

// TestAListingKeptInAClientsBucketIsNotRead makes the client the reader of the
// Bucket that holds the listings in use. A server that reads for others then
// reads nothing of them, whatever asks, until the reader is changed back. One
// that is the client itself reads them.
func TestAListingKeptInAClientsBucketIsNotRead(t *testing.T) {
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	handler := fixture.record.Handler
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "lab", "a"), "hello")
	remote.ServeAlso(t, "disk", swathtest.OneFilesystemListing(t, root))
	disk := mustCall(t, handler, http.MethodPost, "/api/v1/storage", `{"slug": "work", "filesystem": {"path": `+swathtest.JSONFilesystemPath(root)+`}}`, http.StatusCreated)["storage"].(map[string]any)["id"]
	held := mustCall(t, handler, http.MethodPost, "/api/v1/storage", `{"slug": "datasets", "uri": "s3://datasets", "options": {"region": "us-east-1"}}`, http.StatusCreated)["storage"].(map[string]any)["id"]
	mustCall(t, handler, http.MethodPost, "/api/v1/storage/work/paths", `{"path": "lab", "refresh": false}`, http.StatusCreated)
	mustCall(t, handler, http.MethodPost, "/api/v1/storage/archive/paths", `{"path": "a/", "refresh": false}`, http.StatusCreated)
	fixture.serving("s3://datasets/")
	bucketListing := committed(t, handler, datasetsRun, nil, true)["id"]
	diskListing := committed(t, handler, namedListing{storage: "work", location: "s3://datasets/disk/"}, nil, true)["id"]
	reader := func(reader string) {
		mustCall(t, handler, http.MethodPatch, "/api/v1/storage/datasets", `{"reader": "`+reader+`"}`, http.StatusOK)
	}

	reads := []struct {
		name, method, target, body string
		storage, inventory         any
	}{
		{"listEntries", http.MethodGet, "/storage/archive/entries?source=inventory", "", fixture.id, bucketListing},
		{"getUsage", http.MethodGet, "/storage/archive/usage?source=inventory&depth=2", "", fixture.id, bucketListing},
		{"getPathPatterns", http.MethodGet, "/storage/archive/path-patterns?source=inventory&path=a/", "", fixture.id, bucketListing},
		{"refreshPath", http.MethodPost, "/storage/archive/path/refresh?path=a/", `{"source": "inventory"}`, fixture.id, bucketListing},
		{"queryPaths", http.MethodPost, "/paths/query", `{"include": ["groups"], "group_by": ["owner"]}`, disk, diskListing},
		{"refreshPath, named", http.MethodPost, "/storage/work/path/refresh?path=lab", `{"source": "inventory", "inventory_id": "` + diskListing.(string) + `"}`, disk, diskListing},
		{"getUsage of a Filesystem", http.MethodGet, "/storage/work/usage?source=inventory", "", disk, diskListing},
	}
	ask := func(t *testing.T, method, target, body string) (int, map[string]any) {
		t.Helper()
		media := ""
		if body != "" {
			media = "application/json"
		}
		return call(t.Context(), t, handler, method, "/api/v1"+target, media, body)
	}
	refusal := func(storage, inventory any) map[string]any {
		return map[string]any{"storage_id": storage, "inventory_id": inventory, "reason": "unreadable", "cause": "client_reader", "bucket_storage_id": held}
	}
	reader("client")
	requests := remote.RequestCount()
	for _, read := range reads {
		t.Run(read.name, func(t *testing.T) {
			status, answer := ask(t, read.method, read.target, read.body)
			wantRefusal(t, status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", refusal(read.storage, read.inventory))
		})
	}
	analysis := swathtest.Analyze(t, fixture.record.serving(t), "archive", "")
	if failure, _ := analysis["error"].(map[string]any); analysis["status"] != "failed" || failure["code"] != "INVENTORY_NOT_USABLE" || !reflect.DeepEqual(failure["details"], refusal(fixture.id, bucketListing)) {
		t.Errorf("the analysis ended as %v, want it failed for INVENTORY_NOT_USABLE %v", analysis, refusal(fixture.id, bucketListing))
	}
	mustCall(t, handler, http.MethodPatch, "/api/v1/storage/archive", `{"inventory_id": null}`, http.StatusOK)
	status, answer := call(t.Context(), t, handler, http.MethodPatch, "/api/v1/storage/archive", "application/merge-patch+json", `{"inventory_id": "`+bucketListing.(string)+`"}`)
	wantRefusal(t, status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", refusal(fixture.id, bucketListing))
	if after := remote.RequestCount(); after != requests {
		t.Errorf("the refused reads made %d requests, want none", after-requests)
	}

	// The client itself reads them, and so does the server once it is the reader.
	fixture.record.backend.Service.SetPlacement(ownClient)
	mustCall(t, handler, http.MethodPatch, "/api/v1/storage/archive", `{"inventory_id": "`+bucketListing.(string)+`"}`, http.StatusOK)
	fixture.serving("s3://datasets/")
	reader("server")
	for _, read := range reads {
		status, answer := ask(t, read.method, read.target, read.body)
		if status != http.StatusOK {
			t.Errorf("%s by the reader = %d %v", read.name, status, answer)
		}
	}
	if analysis := swathtest.Analyze(t, fixture.record.serving(t), "archive", ""); analysis["status"] != "completed" {
		t.Errorf("the analysis by the reader ended as %v, want it completed", analysis)
	}
}

// TestTheReaderChangesBeforeALocationIsInUse makes the client the reader of
// the Bucket that holds the listing once it has been read, before its use is
// prepared.
func TestTheReaderChangesBeforeALocationIsInUse(t *testing.T) {
	swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	held := mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage", `{"slug": "datasets", "uri": "s3://datasets", "options": {"region": "us-east-1"}}`, http.StatusCreated)["storage"].(map[string]any)["id"]
	fixture.serving("s3://datasets/")
	fixture.uses = usesAfter{fixture.record.backend.Refresher, func() {
		mustCall(t, fixture.record.Handler, http.MethodPatch, "/api/v1/storage/datasets", `{"reader": "client"}`, http.StatusOK)
	}}
	handler := fixture.over(t, fixture.record.store, nil)
	inventory := committed(t, handler, datasetsRun, nil, true)
	useError, _ := inventory["use_error"].(map[string]any)
	want := map[string]any{"storage_id": fixture.id, "inventory_id": inventory["id"], "reason": "unreadable", "cause": "client_reader", "bucket_storage_id": held}
	if inventory["in_use"] != false || !reflect.DeepEqual(useError["details"], want) {
		t.Errorf("inventory = %v, want it not in use for %v", inventory, want)
	}
}

// s3ListingAt copies the listing swathtest.S3Objects as one made at at, which says
// whether it is complete.
func s3ListingAt(t *testing.T, at time.Time, complete bool) string {
	t.Helper()
	return s3ListingCovering(t, at, map[string]any{"complete": complete})
}

// s3ListingCovering copies the listing swathtest.S3Objects as one made at at, with
// the members of its manifest's coverage that covering has.
func s3ListingCovering(t *testing.T, at time.Time, covering map[string]any) string {
	t.Helper()
	folder := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	swathtest.EditManifest(t, folder, func(manifest map[string]any) {
		swath := swathtest.Extension(manifest)
		coverage := swath["coverage"].(map[string]any)
		coverage["listing_started_at"], coverage["listing_finished_at"] = at.Format(time.RFC3339Nano), at.Format(time.RFC3339Nano)
		maps.Copy(coverage, covering)
		swath["published_at"] = at.Format(time.RFC3339Nano)
	})
	return folder
}

// TestAnIncompleteListingOfManyFilesIsRefused commits, on each route, a listing
// that says it ended early and holds more files than a use reads
// (storage.ScanFileLimit), with a complete one in use and with none. It is
// refused as incomplete, then and when it is asked for by name, and what is in
// use stays.
func TestAnIncompleteListingOfManyFilesIsRefused(t *testing.T) {
	inUseSince := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)

	for _, test := range []struct {
		name string
		// origin is that of the drop-off, "" for a listing named by location.
		origin string
		at     time.Time
	}{
		{"imported, newer", "imported", inUseSince.Add(time.Hour)},
		{"imported, older", "imported", inUseSince.Add(-time.Hour)},
		{"made by the client", "client", inUseSince.Add(time.Hour)},
		{"in place", "", inUseSince.Add(time.Hour)},
	} {
		for _, withFull := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, a complete one in use %t", test.name, withFull), func(t *testing.T) {
				partial := s3ListingAt(t, test.at, false)
				swathtest.ServeS3(t, partial)
				fixture := commitFixture{sendFixture: sendFixture{record: newWiredRecordReadingWithLimits(t, listingread.Options{}, new(int64(1)))}}
				handler := fixture.record.Handler
				reader := "server"
				if test.origin == "client" {
					reader = "client"
				}
				added := mustCall(t, handler, http.MethodPost, "/api/v1/storage", `{"slug": "archive", "uri": "s3://fixture-bucket", "reader": "`+reader+`", "options": {"region": "us-east-1"}}`, http.StatusCreated)
				id := added["storage"].(map[string]any)["id"]
				var inUse any
				if withFull {
					full := committed(t, handler, fixture.drop(t, "archive", "upload", "imported", s3ListingAt(t, inUseSince, true)), nil, true)
					if full["in_use"] != true {
						t.Fatalf("the complete listing = %v, want it in use", full)
					}
					inUse = full["id"]
				}

				at := datasetsRun
				if test.origin != "" {
					at = fixture.drop(t, "archive", "upload", test.origin, partial)
				}
				inventory := committed(t, handler, at, nil, true)
				refusal, _ := inventory["use_error"].(map[string]any)
				details := map[string]any{"storage_id": id, "inventory_id": inventory["id"], "reason": "unreadable", "cause": "incomplete"}
				if inventory["in_use"] != false || refusal["code"] != "INVENTORY_NOT_USABLE" || !reflect.DeepEqual(refusal["details"], details) {
					t.Errorf("the partial listing has in_use %v and use_error %v, want it refused with %v", inventory["in_use"], refusal, details)
				}

				status, answer := call(t.Context(), t, handler, http.MethodPatch, "/api/v1/storage/archive", "application/merge-patch+json", `{"inventory_id": "`+inventory["id"].(string)+`"}`)
				wantRefusal(t, status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", details)
				if shown := mustCall(t, handler, http.MethodGet, "/api/v1/storage/archive", "", http.StatusOK); shown["inventory_id"] != inUse {
					t.Errorf("in use is %v, want %v", shown["inventory_id"], inUse)
				}
			})
		}
	}
}

// incompleteUse puts in use whatever listing is committed, reading none of it, as
// a record that has an incomplete one in use does.
type incompleteUse struct{ storage.InventoryUsePreparer }

func (incompleteUse) PrepareAutomaticUse(_ context.Context, inventory storage.UsableInventory, location string) (storage.InventoryUse, error) {
	id, result := inventory.Record.ID, inventory.Record.Result
	handle := storage.InventoryHandleRecord{InventoryID: &id, Location: location, PublishedAt: result.ListingFinishedAt, ManifestSHA256: result.ManifestSHA256, Received: true}
	return storage.InventoryUse{StorageID: inventory.Record.StorageID, InventoryID: id, Handle: handle, Read: storage.PathRead{
		StorageID: inventory.Record.StorageID, Source: storage.ObservationSourceInventory, InventoryID: &id, Run: handle.ManifestSHA256,
		BeganAt: *result.ListingStartedAt, EndedAt: result.ListingFinishedAt, LeftOut: true, Captured: map[string]bool{},
	}}, nil
}

// TestReadsSayTheListingInUseIsIncomplete reads a storage that already has an
// incomplete listing in use. Each read refuses it with that cause, and a
// complete listing put in use by name answers again.
func TestReadsSayTheListingInUseIsIncomplete(t *testing.T) {
	fixture := newLocationFixture(t)
	at := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage/archive/paths", `{"path": "nulls/", "refresh": false}`, http.StatusCreated)
	fixture.uses = incompleteUse{}
	partial := committed(t, fixture.over(t, fixture.record.store, nil), fixture.drop(t, "archive", "upload", "imported", s3ListingAt(t, at, false)), nil, true)
	if partial["in_use"] != true {
		t.Fatalf("the partial listing = %v, want it in use", partial)
	}
	handler := fixture.record.Handler
	refusal := map[string]any{"storage_id": fixture.id, "inventory_id": partial["id"], "reason": "unreadable", "cause": "incomplete"}
	reads := []struct{ method, target, body string }{
		{http.MethodGet, "/api/v1/storage/archive/entries", ""},
		{http.MethodGet, "/api/v1/storage/archive/usage?path=&depth=1", ""},
		{http.MethodGet, "/api/v1/storage/archive/path-patterns?path=", ""},
		{http.MethodPost, "/api/v1/storage/archive/path/refresh?path=nulls/", `{"source": "inventory"}`},
	}
	for _, read := range reads {
		status, answer := call(t.Context(), t, handler, read.method, read.target, "application/json", read.body)
		wantRefusal(t, status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", refusal)
	}

	full := committed(t, handler, fixture.drop(t, "archive", "upload", "imported", s3ListingAt(t, at.Add(-time.Hour), true)), nil, true)
	mustCall(t, handler, http.MethodPatch, "/api/v1/storage/archive", `{"inventory_id": "`+full["id"].(string)+`"}`, http.StatusOK)
	for _, read := range reads {
		if status, answer := call(t.Context(), t, handler, read.method, read.target, "application/json", read.body); status != http.StatusOK {
			t.Errorf("%s %s = %d %v, want 200", read.method, read.target, status, answer)
		}
	}
}

// TestUseAndReadAgreeOnWhatAListingCovers commits a Bucket's listing of each
// coverage, with more files than a use reads (storage.ScanFileLimit) and with
// fewer, and reads the same listing where a record has it in use whatever it
// says. The use takes it if and only if the read does, and both name one cause.
func TestUseAndReadAgreeOnWhatAListingCovers(t *testing.T) {
	at := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	const usable = "usable"
	for _, test := range []struct {
		name     string
		covering map[string]any
		empty    bool
		// cause is that of the refusal, nil for one without, and usable for none.
		cause any
	}{
		{"complete", nil, false, usable},
		{"complete and empty", nil, true, usable},
		{"stopped early", map[string]any{"complete": false, "stop_reason": "max_keys"}, false, "incomplete"},
		{"stopped early and said to be complete", map[string]any{"stop_reason": "max_keys"}, false, "incomplete"},
		{"stopped early and empty", map[string]any{"complete": false, "stop_reason": "max_keys"}, true, "incomplete"},
		{"stopped early with unread entries", map[string]any{"complete": false, "stop_reason": "max_keys", "unreadable": 3}, false, "incomplete"},
		{"not complete", map[string]any{"complete": false}, false, "incomplete"},
		{"unread entries", map[string]any{"complete": false, "unreadable": 3}, false, "unread_entries"},
		{"unread entries and said to be complete", map[string]any{"unreadable": 3}, false, "unread_entries"},
		{"unread entries and empty", map[string]any{"complete": false, "unreadable": 3}, true, "unread_entries"},
		{"filtered", map[string]any{"filters": []any{map[string]any{"filter": "min_size", "value": "1"}}}, false, nil},
	} {
		for _, limit := range []int64{1, storage.DefaultScanFileLimit} {
			t.Run(fmt.Sprintf("%s, over %d files", test.name, limit), func(t *testing.T) {
				listing := s3ListingCovering(t, at, test.covering)
				if test.empty {
					swathtest.KeepParts(t, listing, 0)
				}
				open := func() (commitFixture, string) {
					fixture := commitFixture{sendFixture: sendFixture{record: newWiredRecordReadingWithLimits(t, listingread.Options{}, &limit)}}
					added := mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage", `{"slug": "archive", "uri": "s3://fixture-bucket", "options": {"region": "us-east-1"}}`, http.StatusCreated)
					return fixture, added["storage"].(map[string]any)["id"].(string)
				}
				refusal := func(id string, inventory map[string]any) map[string]any {
					details := map[string]any{"storage_id": id, "inventory_id": inventory["id"], "reason": "unreadable"}
					if test.cause != nil {
						details["cause"] = test.cause
					}
					return details
				}

				fixture, id := open()
				used := committed(t, fixture.record.Handler, fixture.drop(t, "archive", "upload", "imported", listing), nil, true)
				useError, _ := used["use_error"].(map[string]any)
				if test.cause == usable {
					if used["in_use"] != true || useError != nil {
						t.Errorf("the use has in_use %v and use_error %v, want it in use", used["in_use"], useError)
					}
				} else if details := refusal(id, used); used["in_use"] != false || !reflect.DeepEqual(useError["details"], details) {
					t.Errorf("the use has in_use %v and use_error %v, want it refused with %v", used["in_use"], useError, details)
				}

				fixture, id = open()
				fixture.uses = incompleteUse{}
				held := committed(t, fixture.over(t, fixture.record.store, nil), fixture.drop(t, "archive", "upload", "imported", listing), nil, true)
				if held["in_use"] != true {
					t.Fatalf("the listing = %v, want it in use whatever it says", held)
				}
				status, answer := call(t.Context(), t, fixture.record.Handler, http.MethodGet, "/api/v1/storage/archive/entries", "", "")
				if test.cause != usable {
					wantRefusal(t, status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", refusal(id, held))
				} else if status != http.StatusOK {
					t.Errorf("the read = %d %v, want 200", status, answer)
				}
			})
		}
	}
}
