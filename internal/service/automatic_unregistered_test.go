// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

// automaticCase is one request of an operation that takes or answers a
// path, made without include_automatic.
type automaticCase struct {
	operation, method, target, body string
}

// automaticElsewhere are the operations no case of
// TestAnAutomaticRegistrationIsAFolderThatIsNotRegistered calls, each
// with why. An operation the contract adds fails that test until it is
// given a case or a reason here.
var automaticElsewhere = map[string]string{
	"analyzeInventory":              "it makes and removes automatic registrations",
	"getPublicBucketUsage":          "a public Bucket has no record",
	"getPublicBucketPathPatterns":   "a public Bucket has no record",
	"listPublicBucketEntries":       "a public Bucket has no record",
	"listProtocols":                 "it reads no record",
	"listReportFormats":             "it reads no record",
	"listStorage":                   "it answers no path",
	"checkNewStorage":               "it answers no path",
	"checkStorage":                  "it answers no path",
	"addStorage":                    "a new storage has no registration",
	"updateStorage":                 "it answers no path",
	"removeStorage":                 "it removes every registration of the storage, automatic or not",
	"unregisterPath":                "it removes an automatic registration as a manual one with no metadata",
	"writeStorageMarker":            "only a Filesystem has a marker, and only a Bucket automatic registrations",
	"updateRecordMachine":           "it answers no path",
	"listMachines":                  "it answers no path",
	"getMachine":                    "it answers no path",
	"updateMachine":                 "it answers no path",
	"getMachineUsage":               "a machine has Filesystems, and only a Bucket has automatic registrations",
	"listMachineMounts":             "it answers no path",
	"checkMachineFilesystemMarkers": "a machine has Filesystems, and only a Bucket has automatic registrations",
	"refreshMachine":                "a machine has Filesystems, and only a Bucket has automatic registrations",
	"listCloudAccounts":             "it answers no path",
	"addCloudAccount":               "it answers no path",
	"getCloudAccount":               "it answers no path",
	"updateCloudAccount":            "it answers no path",
	"removeCloudAccount":            "it answers no path",
	"createInventory":               "it lists the storage, whatever is registered",
	"listInventories":               "it answers no path",
	"getInventory":                  "it answers no path",
	"deleteInventory":               "it answers no path",
	"cancelInventory":               "it answers no path",
	"resumeInventory":               "it answers no path",
	"addMachine":                    "it answers no path",
	"commitInventory":               "it records a listing, whatever is registered",
	"reserveDropOff":                "it makes a place for a listing, whatever is registered",
	"uploadDropOffFile":             "it keeps a file of a listing, whatever is registered",
	"beginPathRefresh":              "a client's refresh of a Bucket read by the client: its plan reads an automatic registration as refreshPath does (storage.Refresher.BeginPathRefresh)",
	"completePathRefresh":           "it publishes what beginPathRefresh planned, settled as refreshPath settles a read",
}

// automaticReads are requests that change nothing, the refusals of a
// write among them: each must answer the same bytes whether auto/ is an
// automatic registration or not registered at all.
func automaticReads(lake string) []automaticCase {
	location := url.QueryEscape(`{"storage_id": "` + lake + `", "path": "auto/sub/"}`)
	at := url.QueryEscape(`{"storage_id": "` + lake + `", "path": "auto/"}`)
	return []automaticCase{
		{"getPath", http.MethodGet, "/api/v1/storage/lake/path?path=auto/", ""},
		{"getPath", http.MethodGet, "/api/v1/storage/lake/path?path=auto", ""},
		{"getPath", http.MethodGet, "/api/v1/storage/lake/path?path=auto/sub/", ""},
		{"listPaths", http.MethodGet, "/api/v1/storage/lake/paths", ""},
		{"listPaths", http.MethodGet, "/api/v1/storage/lake/paths?under_path=auto/", ""},
		{"listPaths", http.MethodGet, "/api/v1/storage/lake/paths?nearest_descendants=true", ""},
		{"listPaths", http.MethodGet, "/api/v1/storage/lake/paths?sort=registered", ""},
		{"queryPathsGet", http.MethodGet, "/api/v1/paths?storage_ids=" + lake + "&include=items&include=summary&include=groups&group_by=team", ""},
		{"queryPathsGet", http.MethodGet, "/api/v1/paths?storage_ids=" + lake + "&under_path=auto/&include=items&include=summary", ""},
		{"queryPaths", http.MethodPost, "/api/v1/paths/query", `{"include": ["items", "groups", "summary"], "filter": {"storage_ids": ["` + lake + `"]}, "group_by": ["team"]}`},
		{"queryPaths", http.MethodPost, "/api/v1/paths/query", `{"include": ["items", "summary"], "filter": {"storage_ids": ["` + lake + `"], "under_path": "auto/sub/"}}`},
		{"listTagKeys", http.MethodGet, "/api/v1/tag-keys", ""},
		{"listTagValues", http.MethodGet, "/api/v1/tag-keys/team/values", ""},
		{"listTagValues", http.MethodGet, "/api/v1/tag-keys/team/values?basis=effective", ""},
		{"listEntries", http.MethodGet, "/api/v1/storage/lake/entries", ""},
		{"listEntries", http.MethodGet, "/api/v1/storage/lake/entries?source=inventory&sort=registered", ""},
		{"listEntries", http.MethodGet, "/api/v1/storage/lake/entries?source=inventory&sort=registered&limit=1", ""},
		{"listEntries", http.MethodGet, "/api/v1/storage/lake/entries?source=inventory&sort=registered&direction=desc&limit=2", ""},
		{"listEntries", http.MethodGet, "/api/v1/storage/lake/entries?source=inventory&sort=tags", ""},
		{"listEntries", http.MethodGet, "/api/v1/storage/lake/entries?source=inventory&path=auto/", ""},
		{"getUsage", http.MethodGet, "/api/v1/storage/lake/usage?source=inventory", ""},
		{"getUsage", http.MethodGet, "/api/v1/storage/lake/usage?source=inventory&depth=2&include=registered_paths&include=tags", ""},
		{"getUsage", http.MethodGet, "/api/v1/storage/lake/usage?source=inventory&path=auto/sub/", ""},
		{"getPathPatterns", http.MethodGet, "/api/v1/storage/lake/path-patterns", ""},
		{"getPathPatterns", http.MethodGet, "/api/v1/storage/lake/path-patterns?path=auto/sub/", ""},
		{"listPaths", http.MethodGet, "/api/v1/storage/lake/paths?under_path=deep/", ""},
		{"listEntries", http.MethodGet, "/api/v1/storage/lake/entries?source=inventory&path=deep/&sort=registered", ""},
		{"getUsage", http.MethodGet, "/api/v1/storage/lake/usage?path=deep/&depth=2&include=registered_paths&include=tags", ""},
		{"getUsage", http.MethodGet, "/api/v1/storage/lake/usage?path=deep/&view=largest", ""},
		{"getPathPatterns", http.MethodGet, "/api/v1/storage/lake/path-patterns?path=deep/", ""},
		{"getPath", http.MethodGet, "/api/v1/storage/lake/path?path=deep/x/", ""},
		{"getStorage", http.MethodGet, "/api/v1/storage/lake", ""},
		{"getRecord", http.MethodGet, "/api/v1/record?view=status", ""},
		{"getRecord", http.MethodGet, "/api/v1/record?view=status&location=" + at, ""},
		{"getRecord", http.MethodGet, "/api/v1/record?view=status&location=" + location, ""},
		{"updatePath", http.MethodPatch, "/api/v1/storage/lake/path?path=auto/", `{"tags": {"team": null}}`},
		{"relinkPath", http.MethodPost, "/api/v1/storage/lake/path/relink?path=auto/", `{"to_path": "moved/"}`},
		{"applyPathBatch", http.MethodPost, "/api/v1/storage/lake/paths/batch", `{"dry_run": true, "items": [{"path": "auto/", "tags": {"team": "keep"}}]}`},
	}
}

// automaticWrites are requests that write: each is made once on either
// record, auto/ automatic or not registered, which then differ only by
// the times the request stamps.
func automaticWrites() []automaticCase {
	return []automaticCase{
		{"refreshPath", http.MethodPost, "/api/v1/storage/lake/path/refresh?path=auto/", "{}"},
		{"refreshPath", http.MethodPost, "/api/v1/storage/lake/path/refresh?path=deep/", "{}"},
		{"refreshPath", http.MethodPost, "/api/v1/storage/lake/path/refresh?path=deep/", `{"source": "inventory"}`},
		{"registerPath", http.MethodPost, "/api/v1/storage/lake/paths", `{"path": "auto/"}`},
	}
}

// omittedCount is the one trace an answer gives of the automatic
// registrations it hides: how many (omitted_automatic_count of queryPaths,
// hidden_automatic_count of listEntries), which tells a client that it may
// ask for them.
var omittedCount = regexp.MustCompile(`"(omitted|hidden)_automatic_count":[0-9]+`)

// stamped are the members of a write's answer that differ between two
// records alike: the times the record stamps, and its inventory's ID.
var stamped = regexp.MustCompile(`"(observed_from|observed_at|current_through|registered_at|updated_at|inventory_id)":"[^"]*"`)

// TestAnAutomaticRegistrationIsAFolderThatIsNotRegistered makes every
// operation that takes or answers a path of a Bucket, without
// include_automatic, on the Bucket lake with auto/ an automatic
// registration, and again with auto/ not registered at all: each answer
// is the same, to the byte, but for how many automatic registrations it
// left out (omittedCount). The stored usage and patterns of auto/ itself
// are what an automatic registration is for, and are left out. A write is
// made on two records alike, and its answers differ only by what each
// record stamps (stamped).
func TestAnAutomaticRegistrationIsAFolderThatIsNotRegistered(t *testing.T) {
	objects := map[string]testobjectstore.Object{"top.txt": {Size: 3}, "man/m1": {Size: 5}, "other/o1": {Size: 7}, "deep/y1": {Size: 13}}
	for _, key := range []string{"auto/a1", "auto/a2", "auto/sub/b1", "auto/sub/b2", "deep/x/1", "deep/x/2", "deep/x/3", "deep/x/4"} {
		objects[key] = testobjectstore.Object{Size: 11}
	}
	unregistered := `{"register_min_objects": 1000, "register_parents": false}`
	automatic := `{"register_min_objects": 4, "register_parents": false}`

	record := newBucketRecord(t, objects, "man/", "deep/")
	lake := record.ID.String()
	serve := rawServer(t, record)
	reads := automaticReads(lake)
	checkAutomaticCoverage(t, append(slices.Clone(reads), automaticWrites()...))

	record.build(t, unregistered)
	before := make([][]byte, len(reads))
	for index, request := range reads {
		before[index] = omittedCount.ReplaceAll(serve(request), nil)
	}
	if answer := record.build(t, automatic); swathtest.At(answer, "automatic.registered_count") != 2.0 {
		t.Fatalf("analyzeInventory registered %v, want auto/ and deep/x/", swathtest.At(answer, "automatic"))
	}
	if methods, _ := record.methods(t); methods["auto/"] != "object_count" || methods["deep/x/"] != "object_count" {
		t.Fatalf("registrations = %v", methods)
	}
	for index, request := range reads {
		if after := omittedCount.ReplaceAll(serve(request), nil); !bytes.Equal(before[index], after) {
			t.Errorf("%s %s %s:\n%s", request.operation, request.method, request.target, firstDifference(before[index], after))
		}
	}
	if methods, _ := record.methods(t); methods["auto/"] != "object_count" {
		t.Fatalf("a request changed the automatic registration: %v", methods)
	}

	other := newBucketRecordOn(t, record.Store, "man/", "deep/")
	other.build(t, unregistered)
	otherServe := rawServer(t, other)
	for _, request := range automaticWrites() {
		want := stamped.ReplaceAll(bytes.ReplaceAll(otherServe(request), []byte(other.ID.String()), []byte(lake)), nil)
		got := stamped.ReplaceAll(serve(request), nil)
		if !bytes.Equal(want, got) {
			t.Errorf("%s %s %s:\n%s", request.operation, request.method, request.target, firstDifference(want, got))
		}
	}
}

// rawServer serves record's API and answers each request's status and
// body as bytes.
func rawServer(t *testing.T, record bucketRecord) func(automaticCase) []byte {
	handler := responsecheck.Handler(t, NewAPIHandler(record.Lister.Backend))
	return func(request automaticCase) []byte {
		t.Helper()
		var body io.Reader = http.NoBody
		if request.body != "" {
			body = strings.NewReader(request.body)
		}
		served := httptest.NewRequest(request.method, request.target, body)
		if request.body != "" {
			served.Header.Set("Content-Type", "application/json")
		}
		if request.method == http.MethodPatch {
			served.Header.Set("Content-Type", "application/merge-patch+json")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, served)
		return fmt.Appendf(nil, "%d %s", response.Code, response.Body.Bytes())
	}
}

// checkAutomaticCoverage fails for an operation of the contract that no
// case calls and automaticElsewhere does not name.
func checkAutomaticCoverage(t *testing.T, cases []automaticCase) {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	called := map[string]bool{}
	for _, request := range cases {
		called[request.operation] = true
	}
	for _, item := range doc.Paths.Map() {
		for _, operation := range item.Operations() {
			id := operation.OperationID
			if !called[id] && automaticElsewhere[id] == "" {
				t.Errorf("%s has no case here and no reason in automaticElsewhere", id)
			}
			delete(called, id)
		}
	}
	for id := range called {
		t.Errorf("a case calls %s, which the contract does not have", id)
	}
}

// firstDifference shows where two answers part: the bytes before it they
// share, then the rest of each.
func firstDifference(unregistered, automatic []byte) string {
	at := 0
	for at < len(unregistered) && at < len(automatic) && unregistered[at] == automatic[at] {
		at++
	}
	start, end := max(at-200, 0), func(answer []byte) int { return min(at+300, len(answer)) }
	return fmt.Sprintf("...%s\nnot registered: %s\nautomatic:      %s", unregistered[start:at], unregistered[at:end(unregistered)], automatic[at:end(automatic)])
}

// TestAnAutomaticRegistrationDecidesNoPathWithoutItsSlash takes auto, a
// key prefix with no inventory in use to say what is at it, on a record
// where auto/ is an automatic registration and on one where it is not
// registered: a read and a refusal given auto answer the same on both,
// for auto as given, unless the read includes automatic registrations,
// which then answers auto/.
func TestAnAutomaticRegistrationDecidesNoPathWithoutItsSlash(t *testing.T) {
	objects := map[string]testobjectstore.Object{"top.txt": {Size: 3}, "auto/a1": {Size: 5}, "auto/a2": {Size: 7}}
	record := newBucketRecord(t, objects)
	record.build(t, `{"register_min_objects": 2, "register_parents": false}`)
	if methods, _ := record.methods(t); methods["auto/"] != "object_count" {
		t.Fatalf("registrations = %v", methods)
	}
	other := newBucketRecordOn(t, record.Store)
	other.build(t, `{"register_min_objects": 1000, "register_parents": false}`)

	serve, otherServe := rawServer(t, record), rawServer(t, other)
	clear := automaticCase{"updateStorage", http.MethodPatch, "/api/v1/storage/lake", `{"inventory_id": null}`}
	for _, cleared := range [][]byte{serve(clear), otherServe(clear)} {
		if !bytes.HasPrefix(cleared, []byte("200 ")) || !bytes.Contains(cleared, []byte(`"inventory_id":null`)) {
			t.Fatalf("updateStorage = %s", cleared)
		}
	}

	for _, request := range []automaticCase{
		{"getPath", http.MethodGet, "/api/v1/storage/lake/path?path=auto", ""},
		{"unregisterPath", http.MethodDelete, "/api/v1/storage/lake/path?path=auto", ""},
		{"relinkPath", http.MethodPost, "/api/v1/storage/lake/path/relink?path=auto", `{"to_path": "moved"}`},
	} {
		want := bytes.ReplaceAll(otherServe(request), []byte(other.ID.String()), []byte(record.ID.String()))
		if got := serve(request); !bytes.Equal(want, got) {
			t.Errorf("%s %s %s:\n%s", request.operation, request.method, request.target, firstDifference(want, got))
		}
	}

	included := serve(automaticCase{"getPath", http.MethodGet, "/api/v1/storage/lake/path?path=auto&include_automatic=true", ""})
	if !bytes.HasPrefix(included, []byte("200 ")) || !bytes.Contains(included, []byte(`"path":"auto/"`)) {
		t.Errorf("getPath auto with include_automatic = %s", included)
	}
}
