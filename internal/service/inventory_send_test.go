// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
)

// sendFixture is a record served over HTTP that has a Filesystem of the
// machine sandbox, whose disk is the folder disk on this machine: the
// server reads none of it, as it reads no disk of another machine.
type sendFixture struct {
	record wiredRecord
	client *apiv1.ClientWithResponses
	disk   string
	id     string
}

func newSendFixture(t *testing.T) sendFixture {
	t.Helper()
	return newSendFixtureOver(t, newWiredRecord(t))
}

// newSendFixtureOver is newSendFixture over record.
func newSendFixtureOver(t *testing.T, record wiredRecord) sendFixture {
	t.Helper()
	api := httptest.NewServer(record.Handler)
	t.Cleanup(api.Close)
	client, err := apiclient.Remote(api.URL+"/api/v1", api.Client())
	if err != nil {
		t.Fatal(err)
	}

	disk := t.TempDir()
	writeFile(t, filepath.Join(disk, "a", "f"), "hello")
	writeFile(t, filepath.Join(disk, "b"), "abc")

	if status, answer := record.Call(t, http.MethodPost, "/api/v1/machines", `{"slug": "sandbox"}`); status != http.StatusCreated {
		t.Fatalf("addMachine = %d %v", status, answer)
	}
	machine, err := client.GetMachineWithResponse(t.Context(), "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	status, added := record.Call(t, http.MethodPost, "/api/v1/storage", `{"slug": "scratch", "filesystem": {"path": `+swathtest.JSONFilesystemPath(disk)+`, "machine_id": "`+string(machine.JSON200.ID)+`"}}`)
	if status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, added)
	}
	if status, answer := record.Call(t, http.MethodPost, "/api/v1/storage/scratch/paths", `{"path": "a"}`); status != http.StatusCreated {
		t.Fatalf("registerPath = %d %v", status, answer)
	}

	return sendFixture{record: record, client: client, disk: disk, id: added["storage"].(map[string]any)["id"].(string)}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// lastWritten makes at the time that path and what it holds were changed.
func lastWritten(t *testing.T, path string, at time.Time) {
	t.Helper()
	err := filepath.WalkDir(path, func(name string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(name, at, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// list lists the disk, as varve inventory create does on its machine,
// into a new folder.
func (fixture sendFixture) list(t *testing.T) string {
	t.Helper()
	output := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: fixture.disk, Output: output, OneFileSystem: true, Metadata: swathtest.FilesystemListingTier(), Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
	return output
}

// send sends the listing in folder by a drop-off, as varve inventory create
// does, and returns the inventory that its commit records.
func (fixture sendFixture) send(t *testing.T, folder string, use bool) map[string]any {
	t.Helper()
	at := commitFixture{sendFixture: fixture}.drop(t, "scratch", "upload", "client", folder)
	return committed(t, fixture.record.Handler, at, map[string]any{"use": use}, true)
}

// folders is the names in the storage's folder of inventories, but the
// owner locks, each of which must be beside its inventory's folder.
func (fixture sendFixture) folders(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	owners := map[string]bool{}
	for _, entry := range entries {
		if owned, ok := strings.CutSuffix(entry.Name(), ".owner"); ok {
			owners[owned] = true
			continue
		}
		names = append(names, entry.Name())
	}
	// Each inventory kept has its owner lock beside it, and nothing else
	// has one (swathlist.CopiedListing.Keep).
	for _, name := range names {
		if !owners[name] {
			t.Fatalf("storage folder holds %s without its owner lock", name)
		}
		delete(owners, name)
	}
	if len(owners) != 0 {
		t.Fatalf("storage folder holds the owner locks of %v and not their folders", owners)
	}
	return names
}

// TestAListingOfAnotherMachineIsRead sends a listing of a Filesystem of
// another machine and puts it in use, which observes the path registered. The
// client's refresh from it, entries and usage then read it.
func TestAListingOfAnotherMachineIsRead(t *testing.T) {
	ctx := t.Context()
	fixture := newSendFixture(t)
	inventory := fixture.send(t, fixture.list(t), true)
	id := inventory["id"].(string)
	if want := filepath.Join(string(fixture.record.home), "inventories", fixture.id, id); inventory["location"] != want || inventory["in_use"] != true {
		t.Fatalf("inventory = %v, want it in use, at %s", inventory, want)
	}
	if got, want := fixture.folders(t), []string{id}; !slices.Equal(got, want) {
		t.Fatalf("storage folder holds %q, want %q", got, want)
	}

	path, err := fixture.client.GetPathWithResponse(ctx, "scratch", &apiv1.GetPathParams{Path: "a"})
	if err != nil {
		t.Fatal(err)
	}
	observation := path.JSON200.Observation
	if observation == nil || observation.Coverage != apiv1.CoverageFull || observation.Subtree == nil || observation.Subtree.FileCount != 1 {
		t.Fatalf("observation of a = %+v, want 1 file read in full", observation)
	}

	source := apiv1.SourceInventory
	refreshed, err := fixture.client.RefreshPathWithResponse(ctx, "scratch", &apiv1.RefreshPathParams{Path: "a"}, apiv1.RefreshRequest{Source: &source})
	if err != nil || refreshed.JSON200 == nil {
		t.Fatalf("refreshPath = %v", err)
	}
	entries, err := fixture.client.ListEntriesWithResponse(ctx, "scratch", &apiv1.ListEntriesParams{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries.JSON200.Items {
		names = append(names, entry.DisplayName)
	}
	if want := []string{"a", "b"}; !slices.Equal(names, want) || entries.JSON200.Listing.Coverage != apiv1.CoverageFull {
		t.Fatalf("entries = %q, coverage %s, want %q in full", names, entries.JSON200.Listing.Coverage, want)
	}
	usage, err := fixture.client.GetUsageWithResponse(ctx, "scratch", &apiv1.GetUsageParams{})
	if err != nil {
		t.Fatal(err)
	}
	if usage.JSON200.Coverage != apiv1.CoverageFull || usage.JSON200.Subtree.FileCount == nil || *usage.JSON200.Subtree.FileCount != 2 {
		t.Fatalf("usage = coverage %s, subtree %+v, want 2 files in full", usage.JSON200.Coverage, usage.JSON200.Subtree)
	}
}

// TestRetentionOfListingsSent sends three listings of a disk that keeps
// changing: with the storage's retention two, the third one put in use
// deletes the first, its row and its folder, and keeps the one it
// replaced. With use=false a fourth is recorded and nothing else changes.
// deleteInventory and removeStorage then remove the files of the received
// inventories they delete, and removeStorage the folder a send that
// crashed left.
func TestRetentionOfListingsSent(t *testing.T) {
	ctx := t.Context()
	fixture := newSendFixture(t)

	var ids []string
	for i := range 3 {
		writeFile(t, filepath.Join(fixture.disk, "c", strings.Repeat("x", i+1)), "more")
		sent := fixture.send(t, fixture.list(t), true)
		if sent["in_use"] != true {
			t.Fatalf("listing %d = %v, want it in use", i, sent)
		}
		ids = append(ids, sent["id"].(string))
		deleted := []any{}
		if i == 2 {
			deleted = []any{ids[0]}
		}
		if got, known := sent["deleted_inventory_ids"].([]any); !known || !slices.Equal(got, deleted) {
			t.Errorf("listing %d deleted %v, want %v", i, got, deleted)
		}
	}
	if got, want := sortedFolders(fixture.folders(t)), sortedFolders(ids[1:]); !slices.Equal(got, want) {
		t.Fatalf("storage folder holds %q, want %q", got, want)
	}
	if _, err := fixture.client.GetInventoryWithResponse(ctx, ids[0]); !swathtest.HasCode(err, apierr.CodeInventoryNotFound) {
		t.Fatalf("getInventory of the first = %v, want INVENTORY_NOT_FOUND", err)
	}

	writeFile(t, filepath.Join(fixture.disk, "d"), "kept")
	sent := fixture.send(t, fixture.list(t), false)
	if sent["in_use"] != false {
		t.Fatalf("a listing sent with use=false = %v", sent)
	}
	kept := sent["id"].(string)
	if got, want := sortedFolders(fixture.folders(t)), sortedFolders(append(slices.Clone(ids[1:]), kept)); !slices.Equal(got, want) {
		t.Fatalf("storage folder after use=false holds %q, want %q", got, want)
	}

	if deleted, err := fixture.client.DeleteInventoryWithResponse(ctx, kept); err != nil || deleted.JSON200 == nil {
		t.Fatalf("deleteInventory = %v", err)
	}
	if got, want := sortedFolders(fixture.folders(t)), sortedFolders(ids[1:]); !slices.Equal(got, want) {
		t.Fatalf("storage folder after deleteInventory holds %q, want %q", got, want)
	}

	// A send that crashed left its folder, which removeStorage sweeps.
	staged := filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id, ".received-1-00")
	writeFile(t, filepath.Join(staged, "data", "part-00000.parquet"), "x")
	lastWritten(t, staged, time.Now().Add(-2*swathlist.AbandonedStagingAge))
	force := true
	if removed, err := fixture.client.RemoveStorageWithResponse(ctx, "scratch", &apiv1.RemoveStorageParams{Force: &force}); err != nil || removed.JSON200 == nil {
		t.Fatalf("removeStorage = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id)); !os.IsNotExist(err) {
		t.Fatalf("the storage's folder of inventories is still there: %v", err)
	}
}

func sortedFolders(names []string) []string {
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	return sorted
}

// uncertainStore is the record of a store whose write of a received
// inventory fails, as when the store's connection is lost while it
// commits: insert decides what came of the write, committing it with
// commit or not, and returns the error the write fails with; commit fails
// when it records no new inventory. A store whose lookupFails is set cannot
// read an inventory by its ID.
type uncertainStore struct {
	*sqlite.Store
	insert      func(ctx context.Context, row storage.ExternalInventory, commit func() error) error
	lookupFails *atomic.Bool
}

func (store uncertainStore) UsableInventory(ctx context.Context, id extid.Payload) (storage.UsableInventory, error) {
	if store.lookupFails != nil && store.lookupFails.Load() {
		return storage.UsableInventory{}, errors.New("the record could not be read")
	}
	return store.Store.UsableInventory(ctx, id)
}

func (store uncertainStore) InsertReceivedInventory(ctx context.Context, row storage.ExternalInventory) (storage.InventoryRecord, bool, error) {
	commit := func() error {
		// It can come once the call it was made in has ended.
		_, created, err := store.Store.InsertReceivedInventory(context.WithoutCancel(ctx), row)
		if err == nil && !created {
			err = fmt.Errorf("the write of %s found the listing recorded", extid.NewInventoryID(row.ID))
		}
		return err
	}
	return storage.InventoryRecord{}, false, store.insert(ctx, row, commit)
}

// errLostAcknowledgement is the failure of a write whose commit was not
// acknowledged.
var errLostAcknowledgement = errors.New("the connection was lost before the commit was acknowledged")

// keptListing writes what a send of listing that stopped after it kept
// the listing, and before the record named it, leaves in the storage's
// folder: the inventory's folder and its owner lock, made at made. It
// returns the inventory's ID.
func (fixture sendFixture) keptListing(t *testing.T, listing string, made time.Time) string {
	t.Helper()
	payload, err := extid.NewPayload(made, crand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := extid.NewInventoryID(payload).String()
	folder := filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id)
	if err := os.CopyFS(filepath.Join(folder, id), os.DirFS(listing)); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(folder, id+".owner")
	writeFile(t, owner, "")
	if err := os.Chtimes(owner, made, made); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestACommitSweepsWhatAStoppedOneKept has what a commit left that stopped
// between the publication of its copy and the record's write, once over an
// hour ago and once just now. A copy also stopped over an hour ago. The
// next commit removes the two old ones. It keeps the other, which may be under
// way. removeStorage removes the storage's folder once that one is old too.
func TestACommitSweepsWhatAStoppedOneKept(t *testing.T) {
	fixture := newSendFixture(t)
	listing := fixture.list(t)
	used := fixture.send(t, listing, true)["id"].(string)
	fixture.keptListing(t, listing, time.Now().Add(-2*swathlist.AbandonedStagingAge))
	young := fixture.keptListing(t, listing, time.Now())
	stale := ".received-" + strconv.FormatInt(time.Now().Add(-2*swathlist.AbandonedStagingAge).Unix(), 16) + "-00"
	staged := filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id, stale)
	writeFile(t, filepath.Join(staged, "manifest.json"), "{}")
	lastWritten(t, staged, time.Now().Add(-2*swathlist.AbandonedStagingAge))

	again := fixture.send(t, listing, true)["id"].(string)
	if got, want := sortedFolders(fixture.folders(t)), sortedFolders([]string{used, again, young}); !slices.Equal(got, want) {
		t.Fatalf("storage folder holds %q, want %q", got, want)
	}

	old := time.Now().Add(-2 * swathlist.AbandonedStagingAge)
	if err := os.Chtimes(filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id, young+".owner"), old, old); err != nil {
		t.Fatal(err)
	}
	force := true
	if removed, err := fixture.client.RemoveStorageWithResponse(t.Context(), "scratch", &apiv1.RemoveStorageParams{Force: &force}); err != nil || removed.JSON200 == nil {
		t.Fatalf("removeStorage = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id)); !os.IsNotExist(err) {
		t.Fatalf("the storage's folder of inventories is still there: %v", err)
	}
}

// failingHost is an admission (listingread.Options.Admit) that admits
// each read but the failAt-th since it was made, which it fails while its
// caller waits, as a malfunctioning admission does, and counts the reads it
// was asked to admit.
type failingHost struct {
	mu     sync.Mutex
	failAt int
	asked  int
}

func (host *failingHost) AdmitRead(ctx context.Context) (context.Context, func(), error) {
	host.mu.Lock()
	defer host.mu.Unlock()
	host.asked++
	if host.asked == host.failAt {
		return nil, nil, errors.New("the host lost its admission table")
	}
	return ctx, func() {}, nil
}

func (*failingHost) AdmitWrite(context.Context) error { return nil }

// TestAHostsFailureIsNotTheListings commits a listing on a server whose host
// (listingread.Options.Admit) fails to admit one of the reads of the listing,
// each in turn. A read before the inventory is recorded fails the commit as
// the server's, and the same commit is then taken. A later one leaves the
// inventory recorded, whose use did not finish, and updateStorage uses it.
func TestAHostsFailureIsNotTheListings(t *testing.T) {
	counting := &failingHost{}
	fixture := newSendFixtureOver(t, newWiredRecordReading(t, listingread.Options{Admit: counting}))
	fixture.send(t, fixture.list(t), true)
	reads := counting.asked
	// The manifest and the whole copy are read before the record's write.
	const before = 2
	if reads < before+3 {
		t.Fatalf("a commit asked %d admissions, want at least two for its checks and those of its publication time, space and use", reads)
	}

	for failAt := 1; failAt <= reads; failAt++ {
		t.Run(fmt.Sprintf("read %d of %d", failAt, reads), func(t *testing.T) {
			host := &failingHost{failAt: failAt}
			fixture := commitFixture{sendFixture: newSendFixtureOver(t, newWiredRecordReading(t, listingread.Options{Admit: host}))}
			at := fixture.drop(t, "scratch", "upload", "client", fixture.list(t))
			if failAt <= before {
				status, answer := commit(t.Context(), t, fixture.record.Handler, at, nil)
				if failure, _ := answer["error"].(map[string]any); status != http.StatusInternalServerError || failure["code"] != "INTERNAL" {
					t.Fatalf("a commit with the host failing = %d %v, want 500 INTERNAL", status, answer)
				}
				if ids, left := fixture.inventories(t, "scratch"), fixture.left(t, fixture.id); len(ids)+len(left) != 0 {
					t.Fatalf("there are the inventories %q and the files %q, want none", ids, left)
				}
				if inventory := committed(t, fixture.record.Handler, at, nil, true); inventory["in_use"] != true {
					t.Fatalf("the same commit again = %v, want it in use", inventory)
				}
				return
			}
			inventory := committed(t, fixture.record.Handler, at, nil, true)
			if inventory["in_use"] != false || useErrorOf(inventory) != "use_not_finished" {
				t.Fatalf("the inventory once the host failed = %v, want use_not_finished", inventory)
			}
			used := mustCall(t, fixture.record.Handler, http.MethodPatch, "/api/v1/storage/scratch", `{"inventory_id": "`+inventory["id"].(string)+`"}`, http.StatusOK)
			if used["inventory_id"] != inventory["id"] {
				t.Errorf("updateStorage = %v, want the inventory in use", used)
			}
		})
	}
}
