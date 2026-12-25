// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// newLocationFixture is a commit fixture that also has the Bucket archive, which
// the server reads, of the listing swathtest.S3Objects.
func newLocationFixture(t *testing.T) commitFixture {
	t.Helper()
	fixture := newCommitFixture(t)
	added := mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage", `{"slug": "archive", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "fixture-bucket", "region": "us-east-1"}}`, http.StatusCreated)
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
	repeat := committed(t, fixture.record.Handler, inArchive("s3://datasets/run"), unused, false)
	if !reflect.DeepEqual(repeat, first) || first["in_use"] != false || first["use_error"] != nil {
		t.Fatalf("the repeat = %v, want %v, not in use", repeat, first)
	}
	if used := committed(t, fixture.record.Handler, datasetsRun, nil, false); used["id"] != first["id"] || used["in_use"] != true {
		t.Fatalf("a repeat with use = %v, want %v in use", used, first["id"])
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
	added := mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage", `{"slug": "datasets", "kind": "bucket", "protocol": "s3", "reader": "client", "settings": {"bucket": "datasets", "region": "eu-west-1", "endpoint_url": "https://objects.example"}}`, http.StatusCreated)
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
	wrong := "sha256:" + strings.Repeat("0", 64)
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
		{"the digest of the manifest", "archive", map[string]any{"location": "s3://datasets/run/", "manifest_digest": wrong}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"storage_id": fixture.id, "location": "s3://datasets/run/", "reason": "digest_mismatch"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			refused(t, fixture.record.Handler, namedListing{storage: test.storage}, test.members, test.status, test.code, test.details)
		})
	}
	if ids := fixture.inventories(t, "archive"); len(ids) != 0 || remote.PartReads() != 0 {
		t.Errorf("after the refusals there are the inventories %q, and %d parts were read", ids, remote.PartReads())
	}
}

// TestRequestsDuringACommitOfALocation holds two commits: a third is refused
// at once, by a location and by a handle, and reads nothing.
func TestRequestsDuringACommitOfALocation(t *testing.T) {
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	remote.ServeAlso(t, "other", swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	reached, proceed := make(chan struct{}), make(chan struct{})
	held := fixture.over(t, eventStore{Store: fixture.record.store, insert: func(context.Context) error {
		reached <- struct{}{}
		<-proceed
		return nil
	}}, nil)
	answers := make(chan int, 2)
	for _, location := range []string{"s3://datasets/run/", "s3://datasets/other/"} {
		go func() {
			status, _ := commit(context.Background(), t, held, inArchive(location), unused)
			answers <- status
		}()
		<-reached
	}

	requests := remote.RequestCount()
	refused(t, fixture.record.Handler, datasetsRun, nil, http.StatusServiceUnavailable, "UNAVAILABLE", nil)
	if after := remote.RequestCount(); after != requests {
		t.Errorf("the refused commit made %d requests, want none", after-requests)
	}
	at := fixture.drop(t, "scratch", "upload", "client", fixture.list(t))
	refused(t, fixture.record.Handler, at, nil, http.StatusServiceUnavailable, "UNAVAILABLE", nil)

	close(proceed)
	for range 2 {
		if status := <-answers; status != http.StatusCreated {
			t.Errorf("a commit that was held = %d, want 201", status)
		}
	}
	committed(t, fixture.record.Handler, at, nil, true)
}

// TestTwoCommitsOfOneLocationRecordItOnce holds both before the write.
func TestTwoCommitsOfOneLocationRecordItOnce(t *testing.T) {
	swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	reached, proceed := make(chan struct{}), make(chan struct{})
	held := fixture.over(t, eventStore{Store: fixture.record.store, insert: func(context.Context) error {
		reached <- struct{}{}
		<-proceed
		return nil
	}}, nil)
	answers := make(chan map[string]any, 2)
	for range 2 {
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

// TestALocationWhoseWriteIsUncertain writes the row and loses the answer.
func TestALocationWhoseWriteIsUncertain(t *testing.T) {
	swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	lost := fixture.over(t, eventStore{Store: fixture.record.store, lost: errLostAcknowledgement}, nil)
	if inventory := committed(t, lost, datasetsRun, nil, true); inventory["in_use"] != true {
		t.Errorf("inventory = %v, want it in use", inventory)
	}
}

// TestARepeatOfALocationSaysItsUseDidNotFinish lets the time of a repeat run
// out before it puts the inventory in use.
func TestARepeatOfALocationSaysItsUseDidNotFinish(t *testing.T) {
	folder := swathtest.Dataset(t, swathtest.S3Objects)
	synctest.Test(t, func(t *testing.T) {
		fixture := newLocationFixture(t)
		fixture.listings = folderReader{folder: folder}
		first := committed(t, fixture.over(t, fixture.record.store, nil), datasetsRun, unused, true)
		if first["use_error"] != nil {
			t.Fatalf("use_error = %v, want none", first["use_error"])
		}
		handler := fixture.over(t, eventStore{Store: fixture.record.store, usable: timeEnds}, nil)
		began := time.Now()
		repeat := committed(t, handler, datasetsRun, nil, false)
		if took := time.Since(began); took != 2*time.Hour {
			t.Errorf("the repeat took %s, want 2h", took)
		}
		if repeat["in_use"] != false || useErrorOf(repeat) != "use_not_finished" {
			t.Errorf("the repeat = %v, want the use_error use_not_finished", repeat)
		}
	})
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
	disk := mustCall(t, handler, http.MethodPost, "/api/v1/storage", `{"slug": "work", "kind": "filesystem", "settings": {"path": `+swathtest.JSONFilesystemPath(root)+`}}`, http.StatusCreated)["storage"].(map[string]any)["id"]
	held := mustCall(t, handler, http.MethodPost, "/api/v1/storage", `{"slug": "datasets", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "datasets", "region": "us-east-1"}}`, http.StatusCreated)["storage"].(map[string]any)["id"]
	mustCall(t, handler, http.MethodPost, "/api/v1/storage/work/paths", `{"path": "lab", "refresh": false}`, http.StatusCreated)
	mustCall(t, handler, http.MethodPost, "/api/v1/storage/archive/paths", `{"path": "a/", "refresh": false}`, http.StatusCreated)
	fixture.serving("s3://datasets/")
	bucketListing := committed(t, handler, datasetsRun, nil, true)["id"]
	status, answer := commit(t.Context(), t, handler, namedListing{storage: "work", location: "s3://datasets/disk/"}, nil)
	if status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, answer)
	}
	diskListing := answer["inventory"].(map[string]any)["id"]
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
		{"analyzeInventory", http.MethodPost, "/storage/archive/analysis", "", fixture.id, bucketListing},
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
	mustCall(t, handler, http.MethodPatch, "/api/v1/storage/archive", `{"inventory_id": null}`, http.StatusOK)
	status, answer = call(t.Context(), t, handler, http.MethodPatch, "/api/v1/storage/archive", "application/merge-patch+json", `{"inventory_id": "`+bucketListing.(string)+`"}`)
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
		if status, answer := ask(t, read.method, read.target, read.body); status != http.StatusOK {
			t.Errorf("%s by the reader = %d %v", read.name, status, answer)
		}
	}
}

// TestTheReaderChangesBeforeALocationIsInUse makes the client the reader of
// the Bucket that holds the listing between its recording and its use.
func TestTheReaderChangesBeforeALocationIsInUse(t *testing.T) {
	swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	held := mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage", `{"slug": "datasets", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "datasets", "region": "us-east-1"}}`, http.StatusCreated)["storage"].(map[string]any)["id"]
	fixture.serving("s3://datasets/")
	handler := fixture.over(t, eventStore{Store: fixture.record.store, inserted: func() {
		mustCall(t, fixture.record.Handler, http.MethodPatch, "/api/v1/storage/datasets", `{"reader": "client"}`, http.StatusOK)
	}}, nil)
	inventory := committed(t, handler, datasetsRun, nil, true)
	useError, _ := inventory["use_error"].(map[string]any)
	want := map[string]any{"storage_id": fixture.id, "inventory_id": inventory["id"], "reason": "unreadable", "cause": "client_reader", "bucket_storage_id": held}
	if inventory["in_use"] != false || !reflect.DeepEqual(useError["details"], want) {
		t.Errorf("inventory = %v, want it not in use for %v", inventory, want)
	}
}
