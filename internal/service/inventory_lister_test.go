// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/testtemp"
)

// hangingListerVariable makes this test binary, started as an inventory's
// swath child, list nothing and wait until it is asked to stop: a listing
// that runs for as long as a test needs.
const hangingListerVariable = "VARVE_TEST_HANGING_LISTER"

// listingHelperVariable makes this test binary carry one listing of the
// Filesystem work of the home it names, and wait to be killed.
const listingHelperVariable = "VARVE_TEST_LISTING_HELPER"

// stopAllowanceVariable sets the listing helper's listingStopAllowance.
const stopAllowanceVariable = "VARVE_TEST_STOP_ALLOWANCE"

// progressListerVariable makes this test binary, started as an
// inventory's listing child, write a progress sample of 7 entries and 99
// bytes in its run folder, as swath does, and then hang as the hanging
// lister does.
const progressListerVariable = "VARVE_TEST_PROGRESS_LISTER"

// reportProgressAndHang writes the sample in the run folder of listing, in
// the folder the child entered (swathlist.PrepareChild), and waits until
// the child is asked to stop.
func reportProgressAndHang(ctx context.Context, listing swathlist.Listing) {
	workspace := filepath.Join(listing.Output, ".swath")
	sample := fmt.Sprintf(`{"attempt_id": "a", "state": "listing", "rows_fetched": 7, "object_bytes": 99, "as_of": %q}`, time.Now().UTC().Format(time.RFC3339Nano))
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(workspace, "progress.json"), []byte(sample), 0o600); err != nil {
		os.Exit(1)
	}
	hangUntilTerminated(ctx)
}

// stopReasonVariable makes this test binary, started as an inventory's
// listing child, list as the child does and then write into the manifest that
// the listing stopped for the variable's reason, and not at its end.
const stopReasonVariable = "VARVE_TEST_STOP_REASON"

// listAndStopAt runs listing as the child does, then rewrites the
// coverage's stop_reason in the manifest of its run folder.
func listAndStopAt(ctx context.Context, listing swathlist.Listing, reason string) int {
	code := swathlist.RunListing(ctx, listing, os.Stdout, os.Stderr)
	path := filepath.Join(listing.Output, "manifest.json")
	content, err := os.ReadFile(path)
	if err != nil {
		fmt.Println(err)
		return 1
	}

	var manifest map[string]any
	if err := json.Unmarshal(content, &manifest); err != nil {
		fmt.Println(err)
		return 1
	}
	coverage := manifest["extensions"].(map[string]any)["swath"].(map[string]any)["coverage"].(map[string]any)
	coverage["stop_reason"] = reason
	if content, err = json.Marshal(manifest); err == nil {
		err = os.WriteFile(path, content, 0o600)
	}
	if err != nil {
		fmt.Println(err)
		return 1
	}
	return code
}

// endLineVariable makes this test binary, started as an inventory's
// listing child, write the variable's value as its one line and exit with
// status 0, listing nothing; with endReportVariable, it first writes that
// variable's value as the attempt's report.
const (
	endLineVariable   = "VARVE_TEST_END_LINE"
	endReportVariable = "VARVE_TEST_END_REPORT"
)

// hangUntilTerminated waits until the child is asked to stop, which ends
// ctx (swathlist.PrepareChild: SIGTERM on Unix, the carrier's pipe closing
// on Windows), and exits as a process SIGTERM ended. With
// readyFileVariable set, it first writes that file, once it runs with the
// owner lock it inherited; and asked to stop, it exits only once the file
// releaseFileVariable names is there, or a minute has passed.
func hangUntilTerminated(ctx context.Context) {
	if ready := os.Getenv(readyFileVariable); ready != "" {
		if err := os.WriteFile(ready, nil, 0o600); err != nil {
			os.Exit(1)
		}
	}
	<-ctx.Done()

	if release := os.Getenv(releaseFileVariable); release != "" {
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(release); err == nil {
				break
			}
		}
	}
	os.Exit(128 + int(syscall.SIGTERM))
}

// waitForFile waits until the file at path is there.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is not there", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitUntilReleased is, with readyFileVariable set, a lister that writes
// that file once it runs with the owner lock it inherited, and lists only
// once the file releaseFileVariable names is there, or a minute has
// passed.
func waitUntilReleased() {
	ready := os.Getenv(readyFileVariable)
	if ready == "" {
		return
	}
	if err := os.WriteFile(ready, nil, 0o600); err != nil {
		os.Exit(1)
	}

	release := os.Getenv(releaseFileVariable)
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(release); err == nil {
			return
		}
	}
}

// readyFileVariable and releaseFileVariable name the files by which a
// lister says it runs, and is told it may list, or exit once stopped.
const (
	readyFileVariable   = "VARVE_TEST_LISTER_READY"
	releaseFileVariable = "VARVE_TEST_LISTER_RELEASE"
)

// listerRecord is a record opened by the production constructor, its
// handler, and the folder of its Filesystem work. store is the record's
// store, which backend reads, for writes the API does not make.
type listerRecord struct {
	backend     server.Backend
	store       *sqlite.Store
	closeRecord func() error
	serve       func(method, target, body string) (int, map[string]any)
	home        Home
	work        string
	// limits are the listingLimits of the record's composition, nil
	// for a server opened elsewhere.
	limits *listingLimits
}

// openListerRecord opens the record of home, adding the Filesystem work at
// the folder work when it is not recorded yet.
func openListerRecord(t *testing.T, home Home, work string) *listerRecord {
	t.Helper()
	composed, backend, closeRecord, err := openComposition(t.Context(), home, "test", newCursorSecret())
	if err != nil {
		t.Fatal(err)
	}
	record := &listerRecord{backend: backend, store: recordStore(t, backend), closeRecord: closeRecord, serve: wiredServer(t, backend), home: home, work: work, limits: composed.limits}
	t.Cleanup(func() { _ = closeRecord() })

	if status, _ := record.serve(http.MethodGet, "/api/v1/storage/work", ""); status == http.StatusOK {
		return record
	}
	if status, added := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "work", "kind": "filesystem", "settings": {"path": `+jsonFilesystemPath(work)+`}}`); status != http.StatusCreated {
		t.Fatalf("add work: %d %v", status, added)
	}
	return record
}

// newListerRecord is a new record whose home is the folder home inside
// the Filesystem work, which holds two files of 6 and 5000 bytes.
func newListerRecord(t *testing.T) *listerRecord {
	t.Helper()
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "data", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"data/a.txt": 6, "data/sub/b.bin": 5000} {
		if err := os.WriteFile(filepath.Join(work, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	return openListerRecord(t, Home(filepath.Join(work, "home")), work)
}

func (record *listerRecord) create(t *testing.T, body string) (int, map[string]any) {
	t.Helper()
	return record.serve(http.MethodPost, "/api/v1/storage/work/inventories", body)
}

func (record *listerRecord) inventory(t *testing.T, id string) map[string]any {
	t.Helper()
	status, inventory := record.serve(http.MethodGet, "/api/v1/inventories/"+id, "")
	if status != http.StatusOK {
		t.Fatalf("getInventory %s = %d %v", id, status, inventory)
	}
	return inventory
}

// waitFor reads the inventory until its status is one of statuses, for at
// most two minutes, as a loaded machine can take long to settle a listing,
// and a little less than the test has left, so that the failure names the
// inventory before go test's own timeout stops the run.
func (record *listerRecord) waitFor(t *testing.T, id string, statuses ...string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	if end, ok := t.Deadline(); ok {
		if early := end.Add(-5 * time.Second); early.Before(deadline) && time.Now().Before(early) {
			deadline = early
		}
	}
	for {
		inventory := record.inventory(t, id)
		for _, status := range statuses {
			if inventory["status"] == status {
				return inventory
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("inventory %s is %v, not one of %v", id, inventory["status"], statuses)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestCreateInventoryListsAFilesystemAndRegistersItsFolder lists a
// Filesystem with a path registered: the listing completes in use, the
// storage names it, the registered path has its observation from it, and
// its folder is registered with varve.in_use true.
func TestCreateInventoryListsAFilesystemAndRegistersItsFolder(t *testing.T) {
	record := newListerRecord(t)
	if status, answer := record.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path": "data", "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("createPath data = %d %v", status, answer)
	}

	status, answer := record.create(t, "")
	if status != http.StatusCreated || answer["created"] != true {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	started := answer["inventory"].(map[string]any)
	if started["status"] != "pending" || started["attempt_started_at"] != nil || started["finished_at"] != nil || started["ownership"] != "managed" || started["attempt"] != 1.0 {
		t.Fatalf("started = %v", started)
	}
	id := started["id"].(string)

	ended := record.waitFor(t, id, "completed", "failed", "interrupted", "canceled")
	if ended["status"] != "completed" || ended["in_use"] != true || ended["use_error"] != nil || ended["error"] != nil || ended["progress"] != nil {
		t.Fatalf("ended = %v", ended)
	}
	if ended["attempt_started_at"] == nil || ended["finished_at"] == nil {
		t.Fatalf("ended without its times: %v", ended)
	}
	result := ended["result"].(map[string]any)
	if result["file_count"].(float64) < 2 || result["size_bytes"].(float64) < 5006 || !strings.HasPrefix(result["manifest_digest"].(string), "sha256:") {
		t.Fatalf("result = %v", result)
	}
	if info, err := os.Stat(ended["location"].(string)); err != nil || !info.IsDir() {
		t.Fatalf("the inventory's folder %v: %v", ended["location"], err)
	}
	if status, work := record.serve(http.MethodGet, "/api/v1/storage/work", ""); status != http.StatusOK || work["inventory_id"] != id {
		t.Fatalf("getStorage = %d %v, want %s in use", status, work, id)
	}
	status, data := record.serve(http.MethodGet, "/api/v1/storage/work/path?path=data", "")
	observation, _ := data["observation"].(map[string]any)
	subtree, _ := observation["subtree"].(map[string]any)
	if status != http.StatusOK || observation["source"] != "inventory" || observation["inventory_id"] != id || subtree["file_count"] != 2.0 {
		t.Fatalf("getPath data = %d %v", status, data)
	}

	folder := "home/inventories/" + ended["storage_id"].(string) + "/" + id
	status, path := record.serve(http.MethodGet, "/api/v1/storage/work/path?path="+folder, "")
	if status != http.StatusOK {
		t.Fatalf("the inventory's folder is not registered: %d %v", status, path)
	}
	tags := path["tags"].(map[string]any)
	attributes := path["attributes"].(map[string]any)
	if tags["varve.inventory_status"] != "completed" || tags["varve.in_use"] != "true" || attributes["varve.inventory_id"] != id {
		t.Fatalf("the inventory's folder carries %v and %v", tags, attributes)
	}
}

// TestSettlementObservesTheFoldersItRegisters lists the Filesystem that
// holds the home, and the listing fails, so none is put in use: each
// folder the settlement registers has the first observation registerPath
// describes all the same, from a live read (updateStorage, Varve's
// folders for inventories). The observations follow the settlement's
// commit, so the record is closed, which waits for the settlement to
// return, and opened again before they are read.
func TestSettlementObservesTheFoldersItRegisters(t *testing.T) {
	t.Setenv(stopReasonVariable, "limit")
	record := newListerRecord(t)
	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := answer["inventory"].(map[string]any)["id"].(string)

	ended := record.waitFor(t, id, "completed", "failed", "interrupted", "canceled")
	if ended["status"] != "failed" {
		t.Fatalf("ended = %v", ended)
	}
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}
	record = openListerRecord(t, record.home, record.work)

	storageFolder := "home/inventories/" + ended["storage_id"].(string)
	for _, folder := range []string{"home/inventories", storageFolder, storageFolder + "/" + id} {
		status, path := record.serve(http.MethodGet, "/api/v1/storage/work/path?path="+folder, "")
		observation, _ := path["observation"].(map[string]any)
		if status != http.StatusOK || observation["source"] != "live" {
			t.Fatalf("getPath %s = %d %v, want a first observation", folder, status, path)
		}
	}
}

// TestCreateInventoryOfAListingShortOfItsEndFails lists a Filesystem
// whose manifest says the listing stopped before the end of its scope,
// with a finish time and of the whole storage, and a report that the run
// ended: the inventory fails as incomplete and holds no result.
func TestCreateInventoryOfAListingShortOfItsEndFails(t *testing.T) {
	t.Setenv(stopReasonVariable, "limit")
	record := newListerRecord(t)

	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := answer["inventory"].(map[string]any)["id"].(string)
	ended := record.waitFor(t, id, "completed", "failed", "interrupted", "canceled")
	failure, _ := ended["error"].(map[string]any)
	details, _ := failure["details"].(map[string]any)
	if ended["status"] != "failed" || ended["result"] != nil || failure["code"] != "LISTING_FAILED" || details["reason"] != "incomplete" {
		t.Fatalf("ended = %v", ended)
	}
}

// TestAMalformedEndInterruptsTheInventory ends a listing child with an
// end line that is not one listing message: a refusal with more after it
// on its line, a line that is both progress and that refusal, an end with
// no status, and, beside a report of a refusal, a fresh attempt's end that
// says it was a resume. The child said nothing of how its listing ended,
// so the inventory is interrupted, never failed as the malformed end or
// the report says.
func TestAMalformedEndInterruptsTheInventory(t *testing.T) {
	refusal := `{"status":3,"class":"fatal","cause":"access_denied","exit_code":1,"reasons":["source_denied"],"message":"denied"}`
	refusalReport := `{"outcome": {"class": "fatal", "cause": "access_denied", "resumable": false, "error": "denied"}}`
	for name, test := range map[string]struct {
		line   string
		report string
	}{
		"end then garbage":    {line: `{"end":` + refusal + `} garbage`},
		"progress and end":    {line: `{"progress":{"RowsFetched":3},"end":` + refusal + `}`},
		"empty end":           {line: `{"end":{}}`},
		"end by command line": {line: `{"end":{"by_command_line":true}}`, report: refusalReport},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(endLineVariable, test.line)
			t.Setenv(endReportVariable, test.report)
			record := newListerRecord(t)

			status, answer := record.create(t, "")
			if status != http.StatusCreated {
				t.Fatalf("createInventory = %d %v", status, answer)
			}
			id := answer["inventory"].(map[string]any)["id"].(string)
			ended := record.waitFor(t, id, "completed", "failed", "interrupted", "canceled")
			if ended["status"] != "interrupted" || ended["result"] != nil {
				t.Fatalf("ended = %v, want interrupted", ended)
			}
		})
	}
}

// renamingStore is the record's store with a rename of the listed
// storage and of its machine that commits just before each settlement
// begins.
type renamingStore struct {
	storage.InventoryListStore
	db *sql.DB
}

func (store renamingStore) SettleListing(ctx context.Context, settlement storage.ListingSettlement, home string, plan storage.ListingFolderPlan) (bool, storage.SettledFolders, error) {
	if _, err := store.db.ExecContext(ctx, `UPDATE storage_resources SET slug = 'renamed' WHERE storage_id = ?`, settlement.StorageID.Payload[:]); err != nil {
		return false, storage.SettledFolders{}, err
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE machines SET name = 'moved'`); err != nil {
		return false, storage.SettledFolders{}, err
	}
	return store.InventoryListStore.SettleListing(ctx, settlement, home, plan)
}

// TestSettlementTagsTheStorageFolderAsItIsNamedWhenItSettles renames the
// storage and its machine while a listing settles: its folder carries the
// new slugs, never the ones read before.
func TestSettlementTagsTheStorageFolderAsItIsNamedWhenItSettles(t *testing.T) {
	record := newListerRecord(t)
	db, err := sql.Open("sqlite", record.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	backend := record.backend
	backend.Lister = newInventoryLister(renamingStore{InventoryListStore: record.store, db: db}, backend.Service, backend.Refresher, record.home, record.home, nil)
	t.Cleanup(func() { _ = backend.Lister.Close(context.Background()) })
	record.serve = wiredServer(t, backend)

	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	inventory := answer["inventory"].(map[string]any)
	record.waitFor(t, inventory["id"].(string), "completed", "failed", "interrupted", "canceled")

	status, path := record.serve(http.MethodGet, "/api/v1/storage/renamed/path?path=home/inventories/"+inventory["storage_id"].(string), "")
	if status != http.StatusOK {
		t.Fatalf("the storage's folder: %d %v", status, path)
	}
	if tags := path["tags"].(map[string]any); tags["varve.storage_slug"] != "renamed" || tags["varve.machine_slug"] != "moved" {
		t.Fatalf("the storage's folder carries %v", tags)
	}
}

// TestCreateInventoryWritesNothingThroughALinkedInventoriesFolder puts a
// symbolic link to another folder in place of the home's inventories
// folder, and then of a storage's folder in it: createInventory refuses,
// and writes nothing where either link points.
func TestCreateInventoryWritesNothingThroughALinkedInventoriesFolder(t *testing.T) {
	for _, linked := range []string{"inventories", "storage"} {
		t.Run(linked, func(t *testing.T) {
			record := newListerRecord(t)
			elsewhere := t.TempDir()
			link := record.home.InventoriesDirectory()
			if linked == "storage" {
				_, work := record.serve(http.MethodGet, "/api/v1/storage/work", "")
				link = filepath.Join(link, work["id"].(string))
			}
			if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(link); err != nil {
				t.Fatal(err)
			}
			testtemp.DirectoryLink(t, elsewhere, link)

			status, answer := record.create(t, "")
			if status == http.StatusCreated || status == http.StatusOK {
				t.Fatalf("createInventory through a link = %d %v", status, answer)
			}
			if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 0 {
				t.Fatalf("the link's target holds %v (%v)", entries, err)
			}
		})
	}
}

// swappingRunner is swath's runner that, once the storage's folder is
// open and the inventory held, moves that folder away and puts a symbolic
// link to elsewhere in its place, before the child starts.
type swappingRunner struct {
	swathLister
	link      func(target, path string)
	elsewhere string
}

func (runner swappingRunner) Hold(storageID extid.StorageID, id extid.Payload) (storage.ListingProcess, error) {
	process, err := runner.swathLister.Hold(storageID, id)
	if err != nil {
		return nil, err
	}
	linked := false
	defer func() {
		if !linked {
			_ = process.Abandon()
		}
	}()
	folder := filepath.Join(runner.home.InventoriesDirectory(), storageID.String())
	if err := os.Rename(folder, folder+".moved"); err != nil {
		return nil, err
	}
	runner.link(runner.elsewhere, folder)
	linked = true
	return process, nil
}

// TestTheListingStaysInTheFolderItsInventoryWasHeldIn swaps the storage's
// folder for a symbolic link to an empty folder between the hold and the
// child's start. While the child runs, a second record opened does not
// follow the link: it cannot tell whether a process carries the listing,
// and settles it failed. The child writes nothing where the link points
// and lists into the folder it was held in, and its own settlement leaves
// the inventory failed.
func TestTheListingStaysInTheFolderItsInventoryWasHeldIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows runs the child in its folder by name")
	}
	signals := t.TempDir()
	ready := filepath.Join(signals, "ready")
	release := filepath.Join(signals, "release")
	t.Setenv(readyFileVariable, ready)
	t.Setenv(releaseFileVariable, release)
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })

	record := newListerRecord(t)
	elsewhere := t.TempDir()
	backend := record.backend
	own, valid := ownHome(record.home)
	runner := swappingRunner{
		swathLister: swathLister{home: record.home, bindings: record.store},
		elsewhere:   elsewhere,
		link:        func(target, path string) { testtemp.DirectoryLink(t, target, path) },
	}
	backend.Lister = storage.NewInventoryLister(record.store, backend.Service, listingFiles{home: listingRoot(record.home)}, runner, own, valid)
	t.Cleanup(func() { _ = backend.Lister.Close(context.Background()) })
	record.serve = wiredServer(t, backend)

	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	inventory := answer["inventory"].(map[string]any)
	id := inventory["id"].(string)
	waitForFile(t, ready)

	second := openListerRecord(t, record.home, record.work)
	second.settledFailedUnknown(t, id)
	if err := second.closeRecord(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(record.home.InventoriesDirectory(), inventory["storage_id"].(string)+".moved", id, "manifest.json")
	waitForFile(t, moved)
	if err := backend.Lister.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	record.settledFailedUnknown(t, id)
	if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 0 {
		t.Fatalf("the link's target holds %v (%v)", entries, err)
	}
}

// unloggableRunner is swath's runner with a folder where the first
// attempt's log goes, so the child cannot be started.
type unloggableRunner struct {
	swathLister
}

func (runner unloggableRunner) Hold(storageID extid.StorageID, id extid.Payload) (storage.ListingProcess, error) {
	process, err := runner.swathLister.Hold(storageID, id)
	if err != nil {
		return nil, err
	}
	files := swathlist.NewInventoryFiles(runner.home.InventoriesDirectory(), storageID.String(), extid.NewInventoryID(id).String())
	return process, os.Mkdir(files.LogPath(1), 0o700)
}

// TestCreateInventoryWhoseListerCannotStartFails starts a listing whose
// swath child cannot be started: the inventory fails with
// LISTING_FAILED, and is not interrupted.
func TestCreateInventoryWhoseListerCannotStartFails(t *testing.T) {
	record := newListerRecord(t)
	backend := record.backend
	own, valid := ownHome(record.home)
	runner := unloggableRunner{swathLister{home: record.home, bindings: record.store}}
	backend.Lister = storage.NewInventoryLister(record.store, backend.Service, listingFiles{home: listingRoot(record.home)}, runner, own, valid)
	t.Cleanup(func() { _ = backend.Lister.Close(context.Background()) })
	record.serve = wiredServer(t, backend)

	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	ended := record.waitFor(t, answer["inventory"].(map[string]any)["id"].(string), "completed", "failed", "interrupted", "canceled")
	failure, _ := ended["error"].(map[string]any)
	if ended["status"] != "failed" || failure["code"] != "LISTING_FAILED" || ended["resumable"] != false {
		t.Fatalf("ended = %v", ended)
	}
}

// TestARunningListingShowsItsProgress reads a running listing whose
// lister has written a progress sample: getInventory, listInventories and
// a createInventory that joins it show it.
func TestARunningListingShowsItsProgress(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hanging lister stops on SIGTERM, which Windows does not send")
	}
	t.Setenv(progressListerVariable, "1")
	record := newListerRecord(t)

	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := answer["inventory"].(map[string]any)["id"].(string)
	record.waitFor(t, id, "running")
	deadline := time.Now().Add(30 * time.Second)
	for record.inventory(t, id)["progress"] == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	items := record.inventoriesOf(t, "status=running")["items"].([]any)
	status, joined := record.create(t, "")
	if status != http.StatusOK || joined["created"] != false {
		t.Fatalf("a second createInventory = %d %v", status, joined)
	}
	shown := map[string]map[string]any{
		"getInventory":    record.inventory(t, id),
		"listInventories": items[0].(map[string]any),
		"createInventory": joined["inventory"].(map[string]any),
	}
	for name, inventory := range shown {
		progress, _ := inventory["progress"].(map[string]any)
		if progress["entry_count"] != 7.0 || progress["size_bytes"] != 99.0 || progress["updated_at"] == nil {
			t.Errorf("%s shows the progress %v", name, inventory["progress"])
		}
	}
	_ = record.backend.Lister.Close(context.Background())
}

func TestCreateInventoryJoinsTheListingOnItsWayAndCloseInterruptsIt(t *testing.T) {
	t.Setenv(hangingListerVariable, "1")
	record := newListerRecord(t)

	status, answer := record.create(t, "{}")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := answer["inventory"].(map[string]any)["id"].(string)
	running := record.waitFor(t, id, "running")
	if running["attempt_started_at"] == nil || running["finished_at"] != nil || running["result"] != nil {
		t.Fatalf("running = %v", running)
	}

	status, joined := record.create(t, "")
	if status != http.StatusOK || joined["created"] != false || joined["inventory"].(map[string]any)["id"] != id {
		t.Fatalf("a second createInventory = %d %v", status, joined)
	}
	if status, page := record.serve(http.MethodGet, "/api/v1/inventories?status=running", ""); status != http.StatusOK || page["total"] != 1.0 {
		t.Fatalf("listInventories of running = %d %v", status, page)
	}

	_ = record.backend.Lister.Close(context.Background())
	stopped := record.inventory(t, id)
	if stopped["status"] != "interrupted" || stopped["finished_at"] == nil || stopped["result"] != nil || stopped["error"] != nil || stopped["resumable"] != true {
		t.Fatalf("stopped = %v", stopped)
	}
}

func TestCreateInventoryRefusesWhatItDoesNotList(t *testing.T) {
	record := newListerRecord(t)

	for _, test := range []struct {
		name, body string
		status     int
		code       string
		field      string
	}{
		{"anonymous for a Filesystem", `{"anonymous": false}`, http.StatusBadRequest, "INVALID_REQUEST", "anonymous"},
		{"an empty prefix", `{"scope_prefix": ""}`, http.StatusBadRequest, "INVALID_REQUEST", "scope_prefix"},
		{"a null member", `{"anonymous": null}`, http.StatusBadRequest, "INVALID_REQUEST", ""},
		{"a null body", `null`, http.StatusBadRequest, "INVALID_REQUEST", ""},
		{"a prefix that is no path", `{"scope_prefix": "/data"}`, http.StatusBadRequest, "INVALID_REQUEST", "scope_prefix"},
		{"an unknown member", `{"extra": 1}`, http.StatusBadRequest, "INVALID_REQUEST", ""},
		{"the withdrawn prefix member", `{"scope_prefix": "data"}`, http.StatusBadRequest, "INVALID_REQUEST", "scope_prefix"},
	} {
		status, answer := record.create(t, test.body)
		failure, _ := answer["error"].(map[string]any)
		if status != test.status || failure == nil || failure["code"] != test.code {
			t.Errorf("%s: %d %v", test.name, status, answer)
			continue
		}
		if details, _ := failure["details"].(map[string]any); test.field != "" && details["field"] != test.field {
			t.Errorf("%s: details %v", test.name, details)
		}
	}

	if status, answer := record.serve(http.MethodPost, "/api/v1/storage/nothing/inventories", ""); status != http.StatusNotFound {
		t.Errorf("an unknown storage: %d %v", status, answer)
	}
	if page := record.inventoriesOf(t, ""); page["total"] != 0.0 {
		t.Errorf("a refusal recorded an inventory: %v", page)
	}
}

func TestCreateInventoryOnAnotherMachine(t *testing.T) {
	record := newListerRecord(t)
	_, work := record.serve(http.MethodGet, "/api/v1/storage/work", "")
	storageID, err := extid.ParseStorageID(work["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", record.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	moveToMachine(t, db, storageID.Payload, "elsewhere")

	status, answer := record.create(t, `{}`)
	failure, _ := answer["error"].(map[string]any)
	if status != http.StatusConflict || failure == nil || failure["code"] != "ON_OTHER_MACHINE" {
		t.Fatalf("a Filesystem of another machine = %d %v", status, answer)
	}
}

func (record *listerRecord) inventoriesOf(t *testing.T, query string) map[string]any {
	t.Helper()
	status, page := record.serve(http.MethodGet, "/api/v1/inventories?"+query, "")
	if status != http.StatusOK {
		t.Fatalf("listInventories %s = %d %v", query, status, page)
	}
	return page
}

// TestReadsSettleAListingNoProcessCarries records an inventory pending
// with no process carrying it, as one whose process ended before it began
// leaves it. Each read settles it before it filters or pages.
func TestReadsSettleAListingNoProcessCarries(t *testing.T) {
	for _, read := range []string{"listInventories", "getInventory"} {
		t.Run(read, func(t *testing.T) {
			record := newListerRecord(t)
			id := record.recordOrphan(t)

			if read == "listInventories" {
				if page := record.inventoriesOf(t, "status=pending"); page["total"] != 0.0 {
					t.Fatalf("listInventories of pending = %v", page)
				}
				page := record.inventoriesOf(t, "status=interrupted&storage=work")
				items := page["items"].([]any)
				if page["total"] != 1.0 || len(items) != 1 || items[0].(map[string]any)["id"] != id {
					t.Fatalf("listInventories of interrupted = %v", page)
				}
			}

			settled := record.inventory(t, id)
			if settled["status"] != "interrupted" || settled["finished_at"] == nil || settled["attempt_started_at"] != nil {
				t.Fatalf("settled = %v", settled)
			}
			if status, answer := record.create(t, ""); status != http.StatusCreated {
				t.Fatalf("createInventory after the settled one = %d %v", status, answer)
			}
		})
	}
}

// TestAReadSettlesOnlyWhatItNames records an inventory of work that no
// process carries. getInventory of an ID the record does not hold answers
// 404, and listInventories of another storage answers its page, and
// neither settles work's inventory.
func TestAReadSettlesOnlyWhatItNames(t *testing.T) {
	record := newListerRecord(t)
	orphan := record.recordOrphan(t)
	id, err := extid.ParseInventoryID(orphan)
	if err != nil {
		t.Fatal(err)
	}
	other := `{"slug": "other", "kind": "filesystem", "settings": {"path": ` + jsonFilesystemPath(t.TempDir()) + `}}`
	if status, answer := record.serve(http.MethodPost, "/api/v1/storage", other); status != http.StatusCreated {
		t.Fatalf("add other: %d %v", status, answer)
	}

	untouched := func(read string) {
		t.Helper()
		left, err := record.backend.Store.GetInventoryRecord(t.Context(), id.Payload)
		if err != nil || left.Status != storage.InventoryPending {
			t.Fatalf("work's inventory after %s = %v, %v; want pending", read, left.Status, err)
		}
	}

	missing := extid.NewInventoryID(extid.Payload{0xab, 1}).String()
	if status, answer := record.serve(http.MethodGet, "/api/v1/inventories/"+missing, ""); status != http.StatusNotFound {
		t.Fatalf("getInventory of a missing ID = %d %v", status, answer)
	}
	untouched("getInventory of a missing ID")
	if page := record.inventoriesOf(t, "storage=other"); page["total"] != 0.0 {
		t.Fatalf("listInventories of other = %v", page)
	}
	untouched("listInventories of other")
}

// recordOrphan records a pending inventory of work, with its folder and no
// lock: no process carries it.
func (record *listerRecord) recordOrphan(t *testing.T) string {
	t.Helper()
	storageID := record.workID(t)
	id, err := extid.NewPayload(time.Now(), strings.NewReader(strings.Repeat("x", 16)))
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(record.home.InventoriesDirectory(), storageID.String(), extid.NewInventoryID(id).String())
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}

	_, created, err := record.store.InsertPendingInventory(t.Context(), storage.PendingInventory{ID: id, StorageID: storageID, RequestedAt: time.Now()})
	if err != nil || !created {
		t.Fatalf("record the orphan: %v, %v", created, err)
	}
	return extid.NewInventoryID(id).String()
}

// workID is the storage ID of work.
func (record *listerRecord) workID(t *testing.T) extid.StorageID {
	t.Helper()
	_, work := record.serve(http.MethodGet, "/api/v1/storage/work", "")
	storageID, err := extid.ParseStorageID(work["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return storageID
}

// settledFailedUnknown reads the inventory id and fails t unless it is
// failed with the reason unknown.
func (record *listerRecord) settledFailedUnknown(t *testing.T, id string) {
	t.Helper()
	settled := record.inventory(t, id)
	failure, _ := settled["error"].(map[string]any)
	details, _ := failure["details"].(map[string]any)
	if settled["status"] != "failed" || failure["code"] != "LISTING_FAILED" || details["reason"] != "unknown" {
		t.Fatalf("settled = %v", settled)
	}
}

// TestAListingWhoseFolderIsReplacedIsSettledFailed records an inventory
// no process carries and puts a file, or a symbolic link to the folder
// moved aside, in place of its storage's folder of inventories. A read
// does not follow the replacement, and settles the inventory failed with
// the reason unknown rather than leave its storage being listed.
func TestAListingWhoseFolderIsReplacedIsSettledFailed(t *testing.T) {
	for _, replacement := range []string{"file", "symlink"} {
		t.Run(replacement, func(t *testing.T) {
			record := newListerRecord(t)
			id := record.recordOrphan(t)
			folder := filepath.Join(record.home.InventoriesDirectory(), record.workID(t).String())
			if err := os.Rename(folder, folder+".aside"); err != nil {
				t.Fatal(err)
			}
			if replacement == "symlink" {
				testtemp.DirectoryLink(t, folder+".aside", folder)
			} else if err := os.WriteFile(folder, nil, 0o600); err != nil {
				t.Fatal(err)
			}

			record.settledFailedUnknown(t, id)
		})
	}
}

// TestAListingWhoseFolderIsRenamedOnceRecordedIsSettledFailed pins a
// process that holds an inventory's files and records it, whose storage's
// folder is then renamed before another process first reads it. The
// listing goes on, held, in the renamed folder, so the reader cannot tell
// how it ends: it settles it failed with the reason unknown, never
// interrupted.
func TestAListingWhoseFolderIsRenamedOnceRecordedIsSettledFailed(t *testing.T) {
	record := newListerRecord(t)
	storageID := record.workID(t)
	id, err := extid.NewPayload(time.Now(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	held, err := swathLister{home: record.home, bindings: record.store}.Hold(storageID, id)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	if _, created, err := record.store.InsertPendingInventory(t.Context(), storage.PendingInventory{ID: id, StorageID: storageID, RequestedAt: time.Now()}); err != nil || !created {
		t.Fatalf("record the held inventory: %v, %v", created, err)
	}
	folder := filepath.Join(record.home.InventoriesDirectory(), storageID.String())
	if err := os.Rename(folder, folder+".renamed"); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}

	record.settledFailedUnknown(t, extid.NewInventoryID(id).String())

	renamed, err := swathlist.InspectWorkspace(string(record.home), inventoriesDirectoryName, storageID.String()+".renamed")
	if err != nil {
		t.Fatal(err)
	}
	defer renamed.Close()
	if carried, err := renamed.ProbeOwner(renamed.Files(extid.NewInventoryID(id).String())); err != nil || !carried {
		t.Fatalf("the hold in the renamed folder: %t, %v", carried, err)
	}
}

// carryListingUntilKilled is the listing helper: it opens home's record,
// starts a listing of work through the handler, and writes the
// inventory's ID once it reads running; then it waits to be killed.
func carryListingUntilKilled(home Home) int {
	ctx := context.Background()
	if allowance, err := time.ParseDuration(os.Getenv(stopAllowanceVariable)); err == nil {
		listingStopAllowance = allowance
	}
	backend, _, err := OpenBackend(ctx, home, "test")
	if err != nil {
		fmt.Println(err)
		return 1
	}
	store, ok := backend.Store.(*sqlite.Store)
	if !ok {
		fmt.Printf("the backend reads %T, not the record's SQLite store\n", backend.Store)
		return 1
	}
	handler := NewAPIHandler(backend)

	request := httptest.NewRequest(http.MethodPost, "/api/v1/storage/work/inventories", http.NoBody)
	if bucket := os.Getenv(listingHelperBucketVariable); bucket != "" {
		request = httptest.NewRequest(http.MethodPost, "/api/v1/storage/"+bucket+"/inventories", strings.NewReader(`{"anonymous": true}`))
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var answer struct {
		Inventory struct {
			ID string `json:"id"`
		} `json:"inventory"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil || response.Code != http.StatusCreated {
		fmt.Println(response.Code, response.Body.String())
		return 1
	}

	for {
		record, err := store.ActiveManagedInventories(ctx)
		if err == nil && len(record) == 1 && record[0].Status == storage.InventoryRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	fmt.Println(answer.Inventory.ID)
	select {}
}

// lateOrphanStore is the record's store with an inventory that a process
// recorded pending and died with just after a sweep had read the active
// ones: no sweep sees it.
type lateOrphanStore struct {
	storage.InventoryListStore
	orphan extid.Payload
}

func (store lateOrphanStore) ActiveManagedInventories(ctx context.Context) ([]storage.InventoryRecord, error) {
	records, err := store.InventoryListStore.ActiveManagedInventories(ctx)
	return slices.DeleteFunc(records, func(record storage.InventoryRecord) bool { return record.ID == store.orphan }), err
}

// TestAListingRecordedAfterTheSweepIsSettledBeforeItIsAnswered records a
// dead listing that no sweep sees. createInventory does not join it, and
// listInventories and getInventory do not answer it active.
func TestAListingRecordedAfterTheSweepIsSettledBeforeItIsAnswered(t *testing.T) {
	for _, read := range []string{"createInventory", "listInventories", "getInventory"} {
		t.Run(read, func(t *testing.T) {
			record := newListerRecord(t)
			orphan := record.recordOrphan(t)
			id, err := extid.ParseInventoryID(orphan)
			if err != nil {
				t.Fatal(err)
			}
			backend := record.backend
			backend.Lister = newInventoryLister(lateOrphanStore{InventoryListStore: record.store, orphan: id.Payload}, backend.Service, backend.Refresher, record.home, record.home, nil)
			t.Cleanup(func() { _ = backend.Lister.Close(context.Background()) })
			serve := wiredServer(t, backend)

			switch read {
			case "createInventory":
				status, answer := serve(http.MethodPost, "/api/v1/storage/work/inventories", "")
				if status != http.StatusCreated || answer["inventory"].(map[string]any)["id"] == orphan {
					t.Fatalf("createInventory joined the dead listing: %d %v", status, answer)
				}
			case "listInventories":
				status, page := serve(http.MethodGet, "/api/v1/inventories", "")
				items, _ := page["items"].([]any)
				if status != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["status"] != "interrupted" {
					t.Fatalf("listInventories = %d %v", status, page)
				}
			case "getInventory":
				status, inventory := serve(http.MethodGet, "/api/v1/inventories/"+orphan, "")
				if status != http.StatusOK || inventory["status"] != "interrupted" {
					t.Fatalf("getInventory = %d %v", status, inventory)
				}
			}
		})
	}
}

// orphaningStore is the record's store with a process that, after each
// settlement, records a new pending inventory of the storage settled and
// dies with it; no sweep sees one.
type orphaningStore struct {
	storage.InventoryListStore
}

func (orphaningStore) ActiveManagedInventories(context.Context) ([]storage.InventoryRecord, error) {
	return nil, nil
}

func (store orphaningStore) SettleListing(ctx context.Context, settlement storage.ListingSettlement, home string, plan storage.ListingFolderPlan) (bool, storage.SettledFolders, error) {
	settled, folders, err := store.InventoryListStore.SettleListing(ctx, settlement, home, plan)
	if err != nil {
		return settled, folders, err
	}
	id, err := extid.NewPayload(time.Now(), rand.Reader)
	if err != nil {
		return settled, folders, err
	}
	_, _, err = store.InsertPendingInventory(ctx, storage.PendingInventory{ID: id, StorageID: settlement.StorageID, RequestedAt: time.Now()})
	return settled, folders, err
}

// TestReadsThatKeepMeetingDeadListingsAreRetried has a dead listing
// recorded after every one a read settles: createInventory joins none and
// listInventories answers none active; each answers UNAVAILABLE once it
// has read and settled a few.
func TestReadsThatKeepMeetingDeadListingsAreRetried(t *testing.T) {
	for _, read := range []string{"createInventory", "listInventories"} {
		t.Run(read, func(t *testing.T) {
			record := newListerRecord(t)
			record.recordOrphan(t)
			backend := record.backend
			backend.Lister = newInventoryLister(orphaningStore{record.store}, backend.Service, backend.Refresher, record.home, record.home, nil)
			t.Cleanup(func() { _ = backend.Lister.Close(context.Background()) })
			serve := wiredServer(t, backend)

			target := "/api/v1/inventories"
			if read == "createInventory" {
				target = "/api/v1/storage/work/inventories"
			}
			method := map[string]string{"createInventory": http.MethodPost, "listInventories": http.MethodGet}[read]
			status, answer := serve(method, target, "")
			failure, _ := answer["error"].(map[string]any)
			if status != http.StatusServiceUnavailable || failure == nil || failure["code"] != "UNAVAILABLE" {
				t.Fatalf("%s = %d %v", read, status, answer)
			}
		})
	}
}

func TestInspectCanceledBindingRead(t *testing.T) {
	record := openV1Record(t)
	lister := swathLister{home: record.home, bindings: record.store}
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket}}
	if err := os.MkdirAll(filepath.Join(string(record.home), inventoriesDirectoryName, bucket.String()), 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	inspection, err := lister.Inspect(ctx, bucket, extid.Payload{})
	if inspection != nil {
		defer inspection.Close()
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Inspect error = %v, want %v", err, context.Canceled)
	}
}

// jsonFilesystemPath quotes a native path for a Filesystem request fixture.
func jsonFilesystemPath(path string) string {
	encoded, _ := json.Marshal(path)
	return string(encoded)
}

// TestStoppingAnUnfinishedResumeRecordsStopped stops a resumed listing
// while its provider request is in flight and checks its interruption reason.
func TestStoppingAnUnfinishedResumeRecordsStopped(t *testing.T) {
	skipWithoutSIGTERM(t)
	requested := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case requested <- struct{}{}:
			<-r.Context().Done()
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(provider.Close)
	waitForRequest := func() {
		select {
		case <-requested:
		case <-time.After(30 * time.Second):
			t.Fatal("timed out waiting for the listing's provider request")
		}
	}

	record := newListerRecord(t)
	record.addHeldBucket(t, &heldS3{url: provider.URL})
	status, answer := record.serve(http.MethodPost, "/api/v1/storage/slow/inventories", `{"anonymous": true}`)
	created, _ := answer["inventory"].(map[string]any)
	if status != http.StatusCreated || created["status"] != "pending" {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := created["id"].(string)
	waitForRequest()
	if err := record.backend.Lister.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if stopped := record.inventory(t, id); stopped["status"] != "interrupted" || stopped["resume_reason"] != "checkpoint_available" {
		t.Fatalf("first attempt = %v, want an interrupted run with a checkpoint", stopped)
	}

	next := openListerRecord(t, record.home, record.work)
	status, answer = next.attempt(t, id, "resume")
	inventoryFromChange(t, status, answer, true)
	waitForRequest()
	if err := next.backend.Lister.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	stopped := next.inventory(t, id)
	if stopped["attempt"] != 2.0 || stopped["status"] != "interrupted" || stopped["interruption_reason"] != "stopped" {
		t.Fatalf("second attempt = %v, want interrupted with reason stopped", stopped)
	}
}
