// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// refreshHarness is a Filesystem over a temporary folder, served by the v1
// handler of the production backend over a real record.
type refreshHarness struct {
	v1   *apiv1.ClientWithResponses
	id   extid.StorageID
	root string
	home Home
}

func newRefreshHarness(t *testing.T) refreshHarness {
	t.Helper()
	opened := openV1Record(t)
	id, root := opened.inventoryFilesystemID(t)
	return refreshHarness{v1: opened.client, id: id, root: root, home: opened.home}
}

// write makes the files of a tree under the root, each of its size.
func (harness refreshHarness) write(t *testing.T, files map[string]int) {
	t.Helper()
	for name, size := range files {
		path := filepath.Join(harness.root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// register registers each path with no first observation.
func (harness refreshHarness) register(t *testing.T, paths ...string) {
	t.Helper()
	off := false
	for _, path := range paths {
		response, err := harness.v1.RegisterPathWithResponse(t.Context(), harness.id.String(), apiv1.CreatePathRequest{Path: path, Refresh: &off})
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode() != http.StatusCreated {
			t.Fatalf("register %q = %d %s", path, response.StatusCode(), response.Body)
		}
	}
}

// refresh posts body to refreshPath of path and answers the status and the
// decoded body.
func (harness refreshHarness) refresh(t *testing.T, ctx context.Context, storage, path, body string) (int, map[string]any) {
	t.Helper()
	response, err := harness.v1.RefreshPathWithBodyWithResponse(ctx, storage, &apiv1.RefreshPathParams{Path: path}, "application/json", strings.NewReader(body))
	var failure *apierr.Error
	if errors.As(err, &failure) {
		details := map[string]any{}
		for key, value := range failure.Details() {
			details[key] = value
		}
		// The client gives the error's details as Go values; the wire's
		// numbers are decoded as JSON decodes them.
		wire, err := json.Marshal(map[string]any{"error": map[string]any{"code": string(failure.Code()), "details": details}})
		if err != nil {
			t.Fatal(err)
		}
		return failure.HTTPStatus(), decoded(t, wire)
	}
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode(), decoded(t, response.Body)
}

// path is getPath's body for path.
func (harness refreshHarness) path(t *testing.T, path string) map[string]any {
	t.Helper()
	response, err := harness.v1.GetPathWithResponse(t.Context(), harness.id.String(), &apiv1.GetPathParams{Path: path})
	if err != nil || response.StatusCode() != http.StatusOK {
		t.Fatalf("get %q = %v %s", path, err, response.Body)
	}
	return decoded(t, response.Body)
}

func decoded(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return value
}

// at is the member a dotted name reaches in value, nil when there is none.
func at(value any, name string) any {
	for _, member := range strings.Split(name, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[member]
	}
	return value
}

// TestRefreshPathReadsLiveThePathAndThoseUnderIt refreshes a registered
// folder of a real tree through the production handler. One read serves the
// folder and the two registered paths under it and gives them all its end
// as their time: a folder of two files, and a path the tree does not have,
// absent. A symbolic link that leads out of the storage is counted and
// never followed. Nothing a person wrote moves, and no name the walk met
// becomes a registered path. A second read, after the folder under it is
// removed, calls that folder absent.
func TestRefreshPathReadsLiveThePathAndThoseUnderIt(t *testing.T) {
	harness := newRefreshHarness(t)
	harness.write(t, map[string]int{"data/a.txt": 6, "data/sub/b.bin": 5000, "data/sub/c.txt": 5})
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "big.bin"), make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, outside, filepath.Join(harness.root, "data", "link"))
	harness.register(t, "data", "data/gone", "data/sub")
	before := harness.path(t, "data")

	status, body := harness.refresh(t, t.Context(), harness.id.String(), "data", `{}`)
	if status != http.StatusOK {
		t.Fatalf("refresh = %d %v", status, body)
	}
	observedAt := at(body, "observed_at")
	if at(body, "source") != "live" || at(body, "inventory_id") != nil || at(body, "updated_count") != 3.0 || at(body, "unchanged_count") != 0.0 || len(at(body, "unchanged").([]any)) != 0 {
		t.Fatalf("answer = %v", body)
	}
	if at(body, "registration.observation.observed_at") != observedAt || at(body, "registration.observation.subtree.file_count") != 3.0 || at(body, "registration.observation.subtree.size_bytes") != 5011.0 || at(body, "registration.observation.coverage") != "full" || at(body, "registration.observation.exclusions.symlink") != 1.0 {
		t.Fatalf("data = %v, want three files of 5011 bytes, the link counted and not followed, observed at the answer's time", at(body, "registration"))
	}
	for _, member := range []string{"description", "registered_at", "updated_at"} {
		if at(body, "registration."+member) != at(before, member) {
			t.Fatalf("%s moved: %v, was %v", member, at(body, "registration."+member), at(before, member))
		}
	}

	sub := harness.path(t, "data/sub")
	if at(sub, "observation.observed_at") != observedAt || at(sub, "observation.source") != "live" || at(sub, "observation.subtree.file_count") != 2.0 || at(sub, "observation.subtree.size_bytes") != 5005.0 {
		t.Fatalf("data/sub = %v", sub)
	}
	gone := harness.path(t, "data/gone")
	if at(gone, "observation.kind") != "absent" || at(gone, "observation.coverage") != "full" {
		t.Fatalf("data/gone = %v, want absent", gone)
	}

	store, err := sqlite.Open(t.Context(), harness.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if rows, err := store.RegisteredPathsUnder(t.Context(), harness.id, ""); err != nil || len(rows) != 4 {
		t.Fatalf("registered paths = %+v %v, want the root and the three registered", rows, err)
	}

	if err := os.RemoveAll(filepath.Join(harness.root, "data", "sub")); err != nil {
		t.Fatal(err)
	}
	status, body = harness.refresh(t, t.Context(), harness.id.String(), "data", `{}`)
	if status != http.StatusOK || at(body, "updated_count") != 3.0 || at(body, "registration.observation.subtree.file_count") != 1.0 {
		t.Fatalf("second refresh = %d %v", status, body)
	}
	if sub := harness.path(t, "data/sub"); at(sub, "observation.kind") != "absent" {
		t.Fatalf("removed data/sub = %v, want absent", sub)
	}
}

// TestRefreshPathStoppedByALimit stops a read of a folder of twelve
// entries at two. Without require_full it publishes the folder as
// truncated, a lower bound; with it, it publishes nothing and answers
// INCOMPLETE_COVERAGE, counting the folder.
func TestRefreshPathStoppedByALimit(t *testing.T) {
	harness := newRefreshHarness(t)
	files := map[string]int{}
	for _, folder := range []string{"d1", "d2", "d3"} {
		for _, file := range []string{"f1", "f2", "f3"} {
			files["big/"+folder+"/"+file] = 2
		}
	}
	harness.write(t, files)
	harness.register(t, "big")

	status, body := harness.refresh(t, t.Context(), harness.id.String(), "big", `{"max_entry_count": 2, "require_full": true}`)
	if status != http.StatusUnprocessableEntity || at(body, "error.code") != "INCOMPLETE_COVERAGE" || at(body, "error.details.truncated_count") != 1.0 || at(body, "error.details.not_reached_count") != 0.0 || at(body, "error.details.path") != "big" {
		t.Fatalf("require_full = %d %v", status, body)
	}
	if big := harness.path(t, "big"); at(big, "observation") != nil {
		t.Fatalf("a refused read published %v", at(big, "observation"))
	}

	status, body = harness.refresh(t, t.Context(), harness.id.String(), "big", `{"max_entry_count": 2}`)
	if status != http.StatusOK || at(body, "registration.observation.coverage") != "truncated" || at(body, "updated_count") != 1.0 {
		t.Fatalf("stopped read = %d %v", status, body)
	}
}

// TestRefreshPathNamesTheCompleteReadingAPartialOneReplaced refreshes a
// folder through the production handler: in full, then stopped by a limit,
// then stopped again, then in full. Only the second answer names the
// earlier reading, by the time the first answer gave; every other answer
// leaves the member out.
func TestRefreshPathNamesTheCompleteReadingAPartialOneReplaced(t *testing.T) {
	harness := newRefreshHarness(t)
	harness.write(t, map[string]int{"big/d1/f1": 2, "big/d1/f2": 2, "big/d2/f1": 2, "big/d2/f2": 2})
	harness.register(t, "big")

	steps := []struct {
		body     string
		coverage string
		replaced bool
	}{
		{`{}`, "full", false},
		{`{"max_entry_count": 2}`, "truncated", true},
		{`{"max_entry_count": 2}`, "truncated", false},
		{`{}`, "full", false},
	}
	var first any
	for index, step := range steps {
		status, body := harness.refresh(t, t.Context(), harness.id.String(), "big", step.body)
		if status != http.StatusOK || at(body, "registration.observation.coverage") != step.coverage {
			t.Fatalf("refresh %d = %d %v", index+1, status, body)
		}
		if index == 0 {
			first = at(body, "observed_at")
		}

		replaced, carried := body["replaced_full_observed_at"]
		if !step.replaced && carried {
			t.Fatalf("refresh %d: replaced_full_observed_at = %v, want it left out", index+1, replaced)
		}
		if step.replaced && replaced != first {
			t.Fatalf("refresh %d: replaced_full_observed_at = %v, want %v", index+1, replaced, first)
		}
	}
}

// cancelingResolver binds the production readers, and cancels the
// request once a read has its results and before it publishes.
type cancelingResolver struct {
	*refreshObserverResolver
	cancel context.CancelFunc
}

func (resolver cancelingResolver) Resolve(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	source, err := resolver.refreshObserverResolver.Resolve(ctx, id, binding)
	return canceledReading{source: source, cancel: resolver.cancel}, err
}

type canceledReading struct {
	source observation.MultiSource
	cancel context.CancelFunc
}

func (reading canceledReading) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	results, err := reading.source.ObserveMany(ctx, target, paths, limits)
	reading.cancel()
	return results, err
}

// TestRefreshPathCanceledPublishesNothing cancels a refresh after its
// read and before it publishes: it fails, and the path keeps having no
// observation.
func TestRefreshPathCanceledPublishesNothing(t *testing.T) {
	harness := newRefreshHarness(t)
	harness.write(t, map[string]int{"data/a.txt": 6})
	harness.register(t, "data")

	store, err := sqlite.Open(t.Context(), harness.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	record := compose(store, Home(t.TempDir()), "test", newCursorSecret(), nil)
	ctx, cancel := context.WithCancel(t.Context())
	refresher := storage.NewRefresher(store, cancelingResolver{refreshObserverResolver: record.resolver, cancel: cancel}, record.service, nil)

	if _, err := refresher.RefreshPath(ctx, harness.id, "data", storage.PathRefreshRequest{}); err == nil {
		t.Fatal("a canceled refresh succeeded")
	}
	if data := harness.path(t, "data"); at(data, "observation") != nil {
		t.Fatalf("a canceled refresh published %v", at(data, "observation"))
	}
}

// TestRefreshPathRefusals answers each refusal the checks give before any
// read, in the contract's order: the body, the storage, the path, the
// members the source or the root refuses, and the source's own checks.
func TestRefreshPathRefusals(t *testing.T) {
	harness := newRefreshHarness(t)
	harness.write(t, map[string]int{"data/a.txt": 6})
	harness.register(t, "data")
	fs := harness.id.String()

	for _, refusal := range []struct {
		name, storage, path, body string
		status                    int
		code, field               string
	}{
		{"unknown member", fs, "data", `{"what": 1}`, http.StatusBadRequest, "INVALID_REQUEST", ""},
		{"null member", fs, "data", `{"source": null}`, http.StatusBadRequest, "INVALID_REQUEST", ""},
		{"no entries", fs, "data", `{"max_entry_count": 0}`, http.StatusBadRequest, "INVALID_REQUEST", "max_entry_count"},
		{"not an inventory", fs, "data", `{"expected_inventory_id": "fs_d6jc2s8fctc5g3p2m7g0"}`, http.StatusBadRequest, "INVALID_REQUEST", "expected_inventory_id"},
		{"null body", fs, "data", `null`, http.StatusBadRequest, "INVALID_REQUEST", ""},
		{"no storage", "nowhere", "data", `{}`, http.StatusNotFound, "STORAGE_NOT_FOUND", ""},
		{"no storage with an ID, a bad path", "fs_d6jc2s8fctc5g3p2m7g0", "/data/", `{}`, http.StatusNotFound, "STORAGE_NOT_FOUND", ""},
		{"not registered", fs, "data/a.txt", `{}`, http.StatusNotFound, "PATH_NOT_REGISTERED", ""},
		{"root from the inventory", fs, "", `{"source": "inventory"}`, http.StatusBadRequest, "INVALID_REQUEST", "source"},
		{"root with a limit", fs, "", `{"max_entry_count": 5}`, http.StatusBadRequest, "INVALID_REQUEST", "max_entry_count"},
		{"anonymous Filesystem", fs, "data", `{"anonymous": false}`, http.StatusBadRequest, "INVALID_REQUEST", "anonymous"},
		{"limit from the inventory", fs, "data", `{"source": "inventory", "max_duration_seconds": 5}`, http.StatusBadRequest, "INVALID_REQUEST", "max_duration_seconds"},
		{"expected inventory, live", fs, "data", `{"expected_inventory_id": "inv_d6jc2s8fctc5g3p2m7g0"}`, http.StatusBadRequest, "INVALID_REQUEST", "expected_inventory_id"},
		{"no inventory", fs, "data", `{"source": "inventory"}`, http.StatusConflict, "INVENTORY_REQUIRED", ""},
		{"a named inventory that is none", fs, "data", `{"inventory_id": "inv_d6jc2s8fctc5g3p2m7g0"}`, http.StatusNotFound, "INVENTORY_NOT_FOUND", ""},
	} {
		status, body := harness.refresh(t, t.Context(), refusal.storage, refusal.path, refusal.body)
		if status != refusal.status || at(body, "error.code") != refusal.code {
			t.Errorf("%s = %d %v, want %d %s", refusal.name, status, body, refusal.status, refusal.code)
			continue
		}
		if refusal.field != "" && at(body, "error.details.field") != refusal.field {
			t.Errorf("%s field = %v, want %s", refusal.name, at(body, "error.details.field"), refusal.field)
		}
	}

	_, body := harness.refresh(t, t.Context(), fs, "data", `{"source": "inventory"}`)
	if at(body, "error.details.reason") != "no_inventory" {
		t.Fatalf("no inventory = %v, want the reason no_inventory", body)
	}
	_, body = harness.refresh(t, t.Context(), fs, "data/a.txt", `{}`)
	if at(body, "error.details.nearest_registered_path") != "data" {
		t.Fatalf("not registered = %v, want data nearest", body)
	}

	response, err := harness.v1.UpdateStorageWithBodyWithResponse(t.Context(), fs, nil, "application/merge-patch+json", strings.NewReader(`{"slug": "work", "live_listing": false}`))
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != http.StatusOK {
		t.Fatalf("live listing off = %d %s", response.StatusCode(), response.Body)
	}
	status, body := harness.refresh(t, t.Context(), fs, "data", `{"source": "live"}`)
	if status != http.StatusConflict || at(body, "error.code") != "INVENTORY_REQUIRED" || at(body, "error.details.reason") != "live_listing_off" {
		t.Fatalf("live with live listing off = %d %v", status, body)
	}
	status, body = harness.refresh(t, t.Context(), fs, "data", `{}`)
	if status != http.StatusConflict || at(body, "error.details.reason") != "no_inventory" {
		t.Fatalf("chosen with live listing off = %d %v, want the inventory chosen and none in use", status, body)
	}

	status, body = harness.refresh(t, t.Context(), fs, "", `{"source": "live"}`)
	if status != http.StatusAccepted || at(body, "created") != true || at(body, "inventory.storage_id") != fs || at(body, "inventory.status") != "pending" {
		t.Fatalf("root lists anew = %d %v, want a listing started", status, body)
	}
	harness.waitSettled(t, at(body, "inventory.id").(string))
}

// waitSettled reads the inventory until its listing has ended.
func (harness refreshHarness) waitSettled(t *testing.T, id string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		response, err := harness.v1.GetInventoryWithResponse(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if response.JSON200 == nil {
			t.Fatalf("getInventory %s = %d %s", id, response.StatusCode(), response.Body)
		}
		switch response.JSON200.Status {
		case apiv1.InventoryStatusCompleted, apiv1.InventoryStatusFailed, apiv1.InventoryStatusCanceled, apiv1.InventoryStatusInterrupted:
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("inventory %s is still %s", id, response.JSON200.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRefreshPathReplacesAnObservationTheWireCannotCarry gives a path an
// observation from an inventory that names no inventory, as an older
// refresh could write, and refreshes it live: the read replaces it,
// rather than the check that the path is registered failing on it.
func TestRefreshPathReplacesAnObservationTheWireCannotCarry(t *testing.T) {
	harness := newRefreshHarness(t)
	harness.write(t, map[string]int{"data/a.txt": 6})
	harness.register(t, "data")
	if status, body := harness.refresh(t, t.Context(), harness.id.String(), "data", `{}`); status != http.StatusOK {
		t.Fatalf("first refresh = %d %v", status, body)
	}

	db, err := sql.Open("sqlite", harness.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), `UPDATE paths SET observation_source = 'inventory', observation_inventory_id = NULL, observation_run = ?, observed_at = '2000' || substr(observed_at, 5) WHERE path = 'data'`, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}

	status, body := harness.refresh(t, t.Context(), harness.id.String(), "data", `{}`)
	if status != http.StatusOK || at(body, "registration.observation.source") != "live" || at(body, "updated_count") != 1.0 {
		t.Fatalf("refresh over an observation the wire cannot carry = %d %v", status, body)
	}
}

// TestRefreshPathOfTheRootRefusesBeforeAnyListing refreshes the root of a
// Filesystem of another machine: it gets the refusal createInventory gives
// before it would list, not NOT_IMPLEMENTED.
func TestRefreshPathOfTheRootRefusesBeforeAnyListing(t *testing.T) {
	harness := newRefreshHarness(t)
	db, err := sql.Open("sqlite", harness.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO machines (machine_id, name, created_at, updated_at) VALUES (?, 'elsewhere', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, make([]byte, 12)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE storage_resources SET machine_pk = (SELECT machine_pk FROM machines WHERE name = 'elsewhere') WHERE storage_id = ?`, harness.id.Payload[:]); err != nil {
		t.Fatal(err)
	}
	status, body := harness.refresh(t, t.Context(), harness.id.String(), "", `{}`)
	if status != http.StatusConflict || at(body, "error.code") != "ON_OTHER_MACHINE" || at(body, "error.details.storage_id") != harness.id.String() {
		t.Fatalf("root of a Filesystem of another machine = %d %v", status, body)
	}
}

// hookedResolver binds the production readers, and runs before ahead of
// the first read and after once the first read has its results, before
// anything is published.
type hookedResolver struct {
	*refreshObserverResolver
	before, after func()
}

func (resolver hookedResolver) Resolve(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	source, err := resolver.refreshObserverResolver.Resolve(ctx, id, binding)
	return &hookedReading{source: source, before: resolver.before, after: resolver.after}, err
}

type hookedReading struct {
	source        observation.MultiSource
	before, after func()
	reads         int
}

func (reading *hookedReading) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	reading.reads++
	if reading.reads == 1 && reading.before != nil {
		reading.before()
	}
	results, err := reading.source.ObserveMany(ctx, target, paths, limits)
	if reading.reads == 1 && reading.after != nil {
		reading.after()
	}
	return results, err
}

// hookedRefresher is the production refresher over the harness's record,
// its reads hooked.
func (harness refreshHarness) hookedRefresher(t *testing.T, before, after func()) *storage.Refresher {
	t.Helper()
	store, err := sqlite.Open(t.Context(), harness.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	record := compose(store, Home(t.TempDir()), "test", newCursorSecret(), nil)
	return storage.NewRefresher(store, hookedResolver{refreshObserverResolver: record.resolver, before: before, after: after}, record.service, nil)
}

// TestRefreshPathReadsAPathRegisteredWhileItReads registers a file under
// the path named after the read captured its paths and before it walked:
// the read is made again with it, and the file gets what the walk found
// there, not registered_later.
func TestRefreshPathReadsAPathRegisteredWhileItReads(t *testing.T) {
	harness := newRefreshHarness(t)
	harness.write(t, map[string]int{"data/a.txt": 6, "data/file.txt": 3})
	harness.register(t, "data")
	refresher := harness.hookedRefresher(t, func() { harness.register(t, "data/file.txt") }, nil)

	result, err := refresher.RefreshPath(t.Context(), harness.id, "data", storage.PathRefreshRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if result.UpdatedCount != 2 || result.UnchangedCount != 0 {
		t.Fatalf("result = %+v, want both paths read", result)
	}
	if file := harness.path(t, "data/file.txt"); at(file, "observation.kind") != "file" || at(file, "observation.entry.size_bytes") != 3.0 {
		t.Fatalf("data/file.txt = %v, want the file the walk found", at(file, "observation"))
	}
}

// TestRefreshPathEndsWhenItsWalkEnded lets a second refresh of the path
// walk and publish after the first walked and before it published: the
// first ended when its walk did, earlier, so it is superseded and the
// later read's observation stays.
func TestRefreshPathEndsWhenItsWalkEnded(t *testing.T) {
	harness := newRefreshHarness(t)
	harness.write(t, map[string]int{"data/a.txt": 6})
	harness.register(t, "data")
	var later any
	refresher := harness.hookedRefresher(t, nil, func() {
		time.Sleep(time.Millisecond)
		status, body := harness.refresh(t, t.Context(), harness.id.String(), "data", `{}`)
		if status != http.StatusOK {
			t.Fatalf("later refresh = %d %v", status, body)
		}
		later = at(body, "observed_at")
	})

	result, err := refresher.RefreshPath(t.Context(), harness.id, "data", storage.PathRefreshRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if result.UpdatedCount != 0 || len(result.Unchanged) != 1 || result.Unchanged[0].Reason != storage.UnchangedSuperseded {
		t.Fatalf("result = %+v, want data superseded by the later read", result)
	}
	if observed := at(harness.path(t, "data"), "observation.observed_at"); observed != later {
		t.Fatalf("data observed at %v, want the later read's %v", observed, later)
	}
}

// TestRefreshPathWritesEveryObservationOrNone fails the write of the second
// path a read publishes: the first path's write is undone with it.
func TestRefreshPathWritesEveryObservationOrNone(t *testing.T) {
	harness := newRefreshHarness(t)
	harness.write(t, map[string]int{"data/b/a.txt": 6})
	harness.register(t, "data", "data/b")

	db, err := sql.Open("sqlite", harness.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER fail_second_write BEFORE UPDATE OF observed_at ON paths WHEN NEW.path = 'data/b' BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}

	if status, body := harness.refresh(t, t.Context(), harness.id.String(), "data", `{}`); status == http.StatusOK {
		t.Fatalf("a refresh whose second write failed = %d %v", status, body)
	}
	if data := harness.path(t, "data"); at(data, "observation") != nil {
		t.Fatalf("data kept %v from a refresh that failed", at(data, "observation"))
	}
}
