// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/usage"
)

// v1 and v2 are the manifests of two inventories of the Bucket, inv1 and
// inv2, or of two versions of one.
var (
	v1, v2     = strings.Repeat("1", 64), strings.Repeat("2", 64)
	inv1, inv2 = extid.Payload{1, 2, 3}, extid.Payload{4, 5, 6}
)

// switchingInventory is the record with one inventory in use for one
// storage, which a test can put another inventory, or version, in place of
// while a request is answered.
type switchingInventory struct {
	*sqlite.Store
	id     extid.StorageID
	mu     sync.Mutex
	handle storage.InventoryHandleRecord
}

func (record *switchingInventory) GetInventoryHandle(ctx context.Context, id extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	if id != record.id {
		return record.Store.GetInventoryHandle(ctx, id)
	}
	record.mu.Lock()
	defer record.mu.Unlock()
	return record.handle, true, nil
}

// GetInventoryRecord gives the inventory in use the manifest its handle has:
// one transaction publishes a version to both.
func (record *switchingInventory) GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	inventory, err := record.Store.GetInventoryRecord(ctx, id)
	record.mu.Lock()
	defer record.mu.Unlock()
	if err == nil && inventory.Result != nil && id == *record.handle.InventoryID {
		inventory.Result.ManifestSHA256 = record.handle.ManifestSHA256
	}
	return inventory, err
}

func (record *switchingInventory) StoredFigures(ctx context.Context, id extid.StorageID, path string, every bool) (storage.StoredFigures, error) {
	figures, err := record.Store.StoredFigures(ctx, id, path, every)
	if err == nil && id == record.id {
		record.mu.Lock()
		figures.InventoryID, figures.ManifestSHA256 = record.handle.InventoryID, record.handle.ManifestSHA256
		record.mu.Unlock()
	}
	return figures, err
}

// use puts inventory in use at the version manifest, as putting it in use
// does: at a later time than any before.
func (record *switchingInventory) use(inventory extid.Payload, manifest string) {
	record.mu.Lock()
	defer record.mu.Unlock()
	record.handle.InventoryID = &inventory
	record.handle.ManifestSHA256 = manifest
	record.handle.AttachedAt = record.handle.AttachedAt.Add(time.Second)
}

// keysInventory says, for each inventory version by its manifest, what it
// has at a key (InventoryBucketFolder), and counts its lookups. after, when
// set, runs after each lookup has been answered, with its count.
type keysInventory struct {
	explore.InventoryReader
	keys    map[string]map[string]explore.KeyInInventory
	lookups atomic.Int32
	after   func(lookup int32)
	// hold, when set, is waited for before a lookup is answered, and each
	// lookup that waits for it is sent on entered first.
	hold    chan struct{}
	entered chan struct{}
}

func (inventory *keysInventory) ListBucketChildren(context.Context, storage.BucketRecord, explore.BucketChildrenRequest) (explore.BucketChildrenResult, error) {
	return explore.BucketChildrenResult{}, errors.New("not listed")
}

func (inventory *keysInventory) InventoryBucketFolder(_ context.Context, _ extid.StorageID, _ storage.BucketRecord, key string, handle storage.InventoryHandleRecord, folder bool) (explore.KeyInInventory, error) {
	if inventory.hold != nil {
		inventory.entered <- struct{}{}
		<-inventory.hold
	}
	lookup := inventory.lookups.Add(1)
	answer := inventory.keys[handle.ManifestSHA256][key]
	answer.Folder = answer.Folder && folder
	if inventory.after != nil {
		inventory.after(lookup)
	}
	return answer, nil
}

// readingInventory is memoryInventory that counts its usage reads, and runs
// during, when set, as it reads one. patterns, when set, reads a Bucket's
// patterns (BucketPatterns).
type readingInventory struct {
	memoryInventory
	reads   atomic.Int32
	during  func()
	layouts func(context.Context) error
}

func (inventory *readingInventory) BucketPatterns(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string, _ int64) (pathshape.Summary, error) {
	if inventory.layouts == nil {
		return pathshape.Summary{}, errors.New("no patterns")
	}
	if err := inventory.layouts(ctx); err != nil {
		return pathshape.Summary{}, err
	}
	return pathshape.Compute(ctx, func(visit func(string, int64) error) error { return visit("x", 1) })
}

func (inventory *readingInventory) BucketUsage(ctx context.Context, bucket storage.BucketRecord, request explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	inventory.reads.Add(1)
	if inventory.during != nil {
		inventory.during()
	}
	return inventory.memoryInventory.BucketUsage(ctx, bucket, request)
}

// keysBackend serves the Bucket "archive" with the inventory objects in
// use, inv1 at v1, its keys as keys says; inv2, at v2, is recorded too. It
// returns a writable client, the record it can switch, and what makes a
// read-only client over a store of its own beside the writer, as a
// read-only server reads the record, with the record it can switch.
func keysBackend(t *testing.T, usages *readingInventory, keys *keysInventory) (*apiv1.ClientWithResponses, *switchingInventory, func() (*apiv1.ClientWithResponses, *switchingInventory)) {
	t.Helper()
	store, database := openTestStore(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil), storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	finished := time.Date(2026, 11, 24, 3, 9, 41, 192735911, time.UTC)
	published := time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)
	for inventory, manifest := range map[extid.Payload]string{inv1: v1, inv2: v2} {
		_, _, err := store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
			ID: inventory, StorageID: bucket, Location: t.TempDir(), ImportedAt: published,
			Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(0)), ListingStartedAt: new(finished), ListingFinishedAt: finished, ManifestSHA256: manifest},
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	handle := storage.InventoryHandleRecord{InventoryID: &inv1, PublishedAt: published, AttachedAt: published, ManifestSHA256: v1, ListingFinishedAt: &finished}
	usages.publishedAt = published
	backend := func(store *sqlite.Store) (Backend, *switchingInventory) {
		repository := &switchingInventory{Store: store, id: bucket, handle: handle}
		service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
		explorer := teststorage.NewExplore(repository, explore.Readers{Buckets: keys, Usages: usages}, nil)
		return Backend{Service: service, Explore: explorer, Store: store}, repository
	}
	writable, record := backend(store)
	readOnly := func() (*apiv1.ClientWithResponses, *switchingInventory) {
		store, _, err := sqlite.OpenReadOnly(t.Context(), database)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		served, record := backend(store)
		served.ReadOnly = true
		served.RecordVersion = store.DataVersion
		return localClient(t, served), record
	}

	return localClient(t, writable), record, readOnly
}

func objects(sizes map[string]int64) *readingInventory {
	return &readingInventory{memoryInventory: memoryInventory{objects: sizes}}
}

// TestReadDecidesAgainWhenTheMeaningChanges checks what a read of the
// Bucket key a does when the inventory in use changes under it
// (api/v1/spec/api/wire-rules.md#a-bucket-path-without-its-final-slash).
// inv1 at v1 has keys under a/ and no object a; v2 has the object a.
func TestReadDecidesAgainWhenTheMeaningChanges(t *testing.T) {
	folderOnly := explore.KeyInInventory{Absent: true, Folder: true}

	t.Run("another version, with the object, put in use before the read", func(t *testing.T) {
		keys := &keysInventory{keys: map[string]map[string]explore.KeyInInventory{v1: {"a": folderOnly}, v2: {"a": {Object: true}}}}
		usages := objects(map[string]int64{"a": 4, "a/x": 3})
		client, record, _ := keysBackend(t, usages, keys)
		keys.after = func(lookup int32) {
			if lookup == 1 {
				record.use(inv1, v2)
			}
		}

		response, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: new("a")})
		if err != nil || response.JSON200 == nil || response.JSON200.Path != "a" || response.JSON200.Kind == nil || *response.JSON200.Kind != apiv1.EntryKindObject {
			t.Fatalf("getUsage of a = %v %s, want the object a of the version that answered", err, response.Body)
		}
	})

	t.Run("a version that leaves the meaning as it was", func(t *testing.T) {
		keys := &keysInventory{keys: map[string]map[string]explore.KeyInInventory{v1: {"a": folderOnly}, v2: {"a": folderOnly}}}
		usages := objects(map[string]int64{"a/x": 3})
		client, record, _ := keysBackend(t, usages, keys)
		usages.during = func() { record.use(inv1, v2) }

		response, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: new("a")})
		if err != nil || response.JSON200 == nil || response.JSON200.Path != "a/" {
			t.Fatalf("getUsage of a = %v %s, want a/", err, response.Body)
		}
		if lookups, reads := keys.lookups.Load(), usages.reads.Load(); lookups != 2 || reads != 1 {
			t.Errorf("lookups %d, usage reads %d; want 2 and 1: the path decided again, and not read again", lookups, reads)
		}
	})

	t.Run("another inventory in use during the read, and then the first again", func(t *testing.T) {
		keys := &keysInventory{keys: map[string]map[string]explore.KeyInInventory{v1: {"a": folderOnly}, v2: {"a": {Object: true}}}}
		usages := objects(map[string]int64{"a/x": 3})
		client, record, _ := keysBackend(t, usages, keys)
		// inv2 is put in use once a/ is decided, so that the first read of
		// a/ answers from it, and inv1 again during that read: the check
		// finds inv1 in use, but put in use later, and the read named inv2,
		// so a/ is decided and read again, from inv1.
		keys.after = func(lookup int32) {
			if lookup == 1 {
				record.use(inv2, v2)
			}
		}
		usages.during = func() {
			if usages.reads.Load() == 1 {
				record.use(inv1, v1)
			}
		}

		response, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: new("a")})
		if err != nil || response.JSON200 == nil {
			t.Fatalf("getUsage of a = %v %s", err, response.Body)
		}
		answered := (extid.ID{Type: extid.Inventory, Payload: *responseInventory(t, response.JSON200.InventoryID)}).String()
		if got := response.JSON200; got.Path != "a/" || answered != (extid.ID{Type: extid.Inventory, Payload: inv1}).String() {
			t.Errorf("getUsage of a = %s, want a/ answered from inv1", response.Body)
		}
		if reads := usages.reads.Load(); reads != 2 {
			t.Errorf("usage reads = %d, want 2", reads)
		}
	})

	t.Run("a meaning that keeps changing", func(t *testing.T) {
		keys := &keysInventory{keys: map[string]map[string]explore.KeyInInventory{v1: {"a": folderOnly}, v2: {"a": {Object: true}}}}
		usages := objects(map[string]int64{"a": 4, "a/x": 3})
		client, record, _ := keysBackend(t, usages, keys)
		keys.after = func(int32) {
			record.mu.Lock()
			next := v1
			if record.handle.ManifestSHA256 == v1 {
				next = v2
			}
			record.mu.Unlock()
			record.use(inv1, next)
		}

		_, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: new("a")})
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || failure.HTTPStatus() != http.StatusServiceUnavailable {
			t.Fatalf("getUsage of a = %v, want UNAVAILABLE", err)
		}
		if lookups := keys.lookups.Load(); lookups != 2*readAttempts {
			t.Errorf("lookups = %d, want %d: a decision and a check for each of %d reads", lookups, 2*readAttempts, readAttempts)
		}
	})
}

func responseInventory(t *testing.T, id *apiv1.InventoryID) *extid.Payload {
	t.Helper()
	if id == nil {
		t.Fatal("no inventory_id")
	}
	parsed, err := extid.Parse(string(*id))
	if err != nil {
		t.Fatal(err)
	}
	return &parsed.Payload
}

// TestReadKeepsTheKeyTheInventoryCannotSayIsAbsent: with b/ registered and
// an inventory whose listing left out the part of the Bucket where b
// would be, getUsage of b is of the key b, and the answer is not kept by a
// read-only server: the next request decides again. With the absence of c
// proven and c/ registered, getUsage of c is of c/, and is kept; c/ being
// registered, no page under it is read.
func TestReadKeepsTheKeyTheInventoryCannotSayIsAbsent(t *testing.T) {
	keys := &keysInventory{keys: map[string]map[string]explore.KeyInInventory{
		v1: {"b": {}, "c": {Absent: true}},
	}}
	client, _, readOnlyClient := keysBackend(t, objects(map[string]int64{"b/x": 1, "c/x": 2}), keys)
	for _, path := range []string{"b/", "c/"} {
		registered, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{Path: path, Refresh: new(false)})
		if err != nil || registered.JSON201 == nil {
			t.Fatalf("register %s = %v %v", path, registered, err)
		}
	}
	readOnly, _ := readOnlyClient()

	for _, c := range []struct {
		path, want string
		lookups    int32
	}{
		{"b", "b", 2},
		{"c", "c/", 1},
	} {
		keys.lookups.Store(0)
		for range 2 {
			response, err := readOnly.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: &c.path})
			if err != nil || response.JSON200 == nil || response.JSON200.Path != c.want {
				t.Fatalf("getUsage of %s = %v %s, want the usage of %s", c.path, err, response.Body, c.want)
			}
		}
		if got := keys.lookups.Load(); got != c.lookups {
			t.Errorf("getUsage of %s twice looked the key up %d times, want %d", c.path, got, c.lookups)
		}
	}
}

// TestGetPathTakesATurnOnlyForItsLookup: on a read-only server, getPath of
// a Bucket key that may name its key prefix takes a turn of the server's
// reads of inventories for its lookup, and waits for one; getPath of a
// registered key, and getPath with exact, read no inventory and take none,
// and exact names no folder_path.
func TestGetPathTakesATurnOnlyForItsLookup(t *testing.T) {
	previous := scanWait
	scanWait = 50 * time.Millisecond
	t.Cleanup(func() { scanWait = previous })

	folder := explore.KeyInInventory{Absent: true, Folder: true}
	keys := &keysInventory{keys: map[string]map[string]explore.KeyInInventory{v1: {"d": folder, "e": folder, "f": folder}}}
	client, _, readOnlyClient := keysBackend(t, objects(map[string]int64{"d/x": 1, "e/x": 1, "f/x": 1}), keys)
	if registered, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{Path: "k", Refresh: new(false)}); err != nil || registered.JSON201 == nil {
		t.Fatalf("register k = %v %v", registered, err)
	}
	readOnly, _ := readOnlyClient()

	// Lookups of d and e hold the server's turns. Requests that differ are
	// not answered together (the answer cache).
	keys.hold, keys.entered = make(chan struct{}), make(chan struct{}, 3)
	var held sync.WaitGroup
	for _, path := range []string{"d", "e"}[:readOnlyScans] {
		held.Go(func() {
			_, _ = readOnly.GetPathWithResponse(context.Background(), "archive", &apiv1.GetPathParams{Path: path})
		})
	}
	for range readOnlyScans {
		<-keys.entered
	}
	let := sync.OnceFunc(func() { close(keys.hold) })
	release := func() { let(); held.Wait() }
	t.Cleanup(release)
	// A lookup that took no turn would wait for the others; it is let go
	// in time to fail the test rather than hang it.
	time.AfterFunc(2*time.Second, let)

	bounded, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := readOnly.GetPathWithResponse(bounded, "archive", &apiv1.GetPathParams{Path: "f"})
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable {
		t.Errorf("getPath of f while the turns are taken = %v, want UNAVAILABLE after waiting", err)
	}
	if registered, err := readOnly.GetPathWithResponse(t.Context(), "archive", &apiv1.GetPathParams{Path: "k"}); err != nil || registered.JSON200 == nil {
		t.Errorf("getPath of the registered key k = %v, want it answered without a turn", err)
	}
	_, err = readOnly.GetPathWithResponse(t.Context(), "archive", &apiv1.GetPathParams{Path: "d", Exact: new(true)})
	if !errors.As(err, &failure) || failure.Code() != apierr.CodePathNotRegistered || failure.Details()["folder_path"] != nil {
		t.Errorf("getPath of d with exact = %v, want PATH_NOT_REGISTERED without folder_path, answered without a turn", err)
	}
}

// TestGetPathTakesATurnToDecideAgain: on a read-only server, getPath of a
// key decided by a lookup, then decided again as another version is put in
// use, takes a turn for that second lookup too. While two other lookups
// hold both turns, no third lookup reads the inventory: the request whose
// lookup finds no turn is the one that ends first, after its wait.
func TestGetPathTakesATurnToDecideAgain(t *testing.T) {
	previous := scanWait
	scanWait = 50 * time.Millisecond
	t.Cleanup(func() { scanWait = previous })

	folder := explore.KeyInInventory{Absent: true, Folder: true}
	both := map[string]explore.KeyInInventory{"a": folder, "d": folder, "e": folder}
	keys := &keysInventory{keys: map[string]map[string]explore.KeyInInventory{v1: both, v2: both}}
	_, _, readOnlyClient := keysBackend(t, objects(map[string]int64{"a/x": 1, "d/x": 1, "e/x": 1}), keys)
	readOnly, record := readOnlyClient()

	hold, entered := make(chan struct{}), make(chan struct{}, 3)
	let := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(let)
	ended := make(chan error, 3)
	ask := func(path string) {
		_, err := readOnly.GetPathWithResponse(context.Background(), "archive", &apiv1.GetPathParams{Path: path})
		ended <- err
	}
	var once sync.Once
	keys.after = func(int32) {
		// Once a is decided, while its turn is still held: another version
		// is put in use, every later lookup waits, and two other requests
		// ask for the turns.
		once.Do(func() {
			record.use(inv1, v2)
			keys.hold, keys.entered = hold, entered
			go ask("d")
			go ask("e")
		})
	}
	go ask("a")
	// A lookup that took no turn would hold every request; they are let go
	// in time to fail the test rather than hang it.
	time.AfterFunc(5*time.Second, let)

	<-ended
	if inside := len(entered); inside != readOnlyScans {
		t.Errorf("%d lookups read the inventory at once, want at most the %d turns", inside, readOnlyScans)
	}
	let()
	<-ended
	<-ended
}

// TestPatternsDecidedAgainKeepTheirTimeLimit summarizes the Bucket key a,
// decided as a/, with a read that takes most of the time limit, during
// which another inventory is put in use: a/ is decided and summarized
// again with what is left of the limit, not a limit of its own, and the
// summary is PATH_PATTERNS_TIME_LIMIT.
func TestPatternsDecidedAgainKeepTheirTimeLimit(t *testing.T) {
	previous := patternsLimit
	patternsLimit = time.Second
	t.Cleanup(func() { patternsLimit = previous })

	folder := explore.KeyInInventory{Absent: true, Folder: true}
	keys := &keysInventory{keys: map[string]map[string]explore.KeyInInventory{v1: {"a": folder}, v2: {"a": folder}}}
	usages := objects(map[string]int64{"a/x": 1})
	client, record, _ := keysBackend(t, usages, keys)
	var reads atomic.Int32
	usages.layouts = func(ctx context.Context) error {
		if reads.Add(1) == 1 {
			record.use(inv2, v2)
		}
		select {
		case <-time.After(600 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	_, err := client.GetPathPatternsWithResponse(t.Context(), "archive", &apiv1.GetPathPatternsParams{Path: new("a")})
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodePathPatternsTimeLimit {
		t.Errorf("patterns of a = %v after %d reads, want PATH_PATTERNS_TIME_LIMIT", err, reads.Load())
	}
	if reads.Load() != 2 {
		t.Errorf("%d reads, want a/ read again once", reads.Load())
	}
	if failure != nil && failure.Details()["path"] != "a/" {
		t.Errorf("details = %v, want path a/", failure.Details())
	}
}

// TestPatternsReadLimitNamesItsPath summarizes the Bucket key a, decided as
// a/, past the entry limit: the refusal names a/ in details.path, beside
// the details of the read.
func TestPatternsReadLimitNamesItsPath(t *testing.T) {
	folder := explore.KeyInInventory{Absent: true, Folder: true}
	keys := &keysInventory{keys: map[string]map[string]explore.KeyInInventory{v1: {"a": folder}}}
	usages := objects(map[string]int64{"a/x": 1})
	client, _, _ := keysBackend(t, usages, keys)
	usages.layouts = func(context.Context) error {
		return apierr.New(apierr.CodePathPatternsReadLimit, "too many entries", map[string]any{"entries_read": 2, "limit_entries": 1})
	}

	_, err := client.GetPathPatternsWithResponse(t.Context(), "archive", &apiv1.GetPathPatternsParams{Path: new("a")})
	failure := wantFailure(t, err, apierr.CodePathPatternsReadLimit, http.StatusUnprocessableEntity)
	wantFailureDetails(t, failure, map[string]any{"path": "a/", "entries_read": 2, "limit_entries": 1})
}
