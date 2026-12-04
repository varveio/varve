// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// namedRecord is a record whose Filesystem work holds data/a.txt (6
// bytes) and data/sub/b.bin (5000 bytes), with data, data/sub and
// data/old registered before its listings began, and other and data2
// beside data. scoped is a completed listing of the one prefix data,
// seeded as the lister leaves one: its files in the record's home, a
// manifest whose scope is the prefix, and a row with that scope_prefix,
// that manifest's digest and figures of its own. It is not in use; with
// whole, a listing of the whole storage made before it is.
type namedRecord struct {
	lister   *listerRecord
	id       extid.StorageID
	listed   map[string]any
	scoped   string
	whole    string
	location string
}

// namedAllocated is the space on disk the seeded listing's result
// records, which no read of the disk gives.
const namedAllocated = 123456

func newNamedRecord(t *testing.T, whole bool) namedRecord {
	t.Helper()
	work := t.TempDir()
	record := namedRecord{lister: openListerRecord(t, Home(t.TempDir()), work)}
	_, described := record.serve(http.MethodGet, "/api/v1/storage/work", "")
	id, err := extid.ParseStorageID(described["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	record.id = id
	for name, size := range map[string]int{"data/a.txt": 6, "data/sub/b.bin": 5000} {
		path := filepath.Join(work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"data", "data/sub", "data/old", "other", "data2"} {
		if status, answer := record.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path": "`+path+`", "refresh": false}`); status != http.StatusCreated {
			t.Fatalf("register %s = %d %v", path, status, answer)
		}
	}

	if whole {
		record.whole = record.list(t)
	}
	record.scoped = record.list(t)
	selection := `{"inventory_id": null}`
	if whole {
		selection = `{"inventory_id": "` + record.whole + `"}`
	}
	if status, body := record.serve(http.MethodPatch, "/api/v1/storage/work", selection); status != http.StatusOK {
		t.Fatalf("selection = %d %v", status, body)
	}
	record.listed = record.lister.inventory(t, record.scoped)
	record.location = record.scope(t, "data")
	return record
}

// bucket adds a Bucket that is listed from no provider, and answers its
// ID.
func (record namedRecord) bucket(t *testing.T) string {
	t.Helper()
	status, added := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "archive", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}, "live_listing": false}`)
	if status != http.StatusCreated {
		t.Fatalf("add a Bucket = %d %v", status, added)
	}
	return at(added, "storage.id").(string)
}

func (record namedRecord) serve(method, target, body string) (int, map[string]any) {
	return record.lister.serve(method, target, body)
}

// list makes a listing of the whole storage with the built-in swath and
// answers its ID; it completes in use.
func (record namedRecord) list(t *testing.T) string {
	t.Helper()
	status, answer := record.lister.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := at(answer, "inventory.id").(string)
	if ended := record.lister.waitFor(t, id, "completed", "failed", "interrupted", "cancelled"); ended["status"] != "completed" {
		t.Fatalf("listing = %v", ended)
	}
	return id
}

// scope makes the newest listing one of the prefix: its manifest names
// the prefix, and its row the prefix, the digest of that manifest, a
// space on disk of namedAllocated, and a listing that left nothing out,
// which the manifest says. It answers the listing's folder.
func (record namedRecord) scope(t *testing.T, prefix string) string {
	t.Helper()
	location := at(record.listed, "location").(string)
	editManifest(t, location, func(manifest map[string]any) {
		swathExtension(manifest)["scope"] = map[string]any{"kind": "prefix", "prefix": prefix + "/"}
	})
	content, err := os.ReadFile(filepath.Join(location, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	record.exec(t, `UPDATE inventories SET scope_prefix = ?, manifest_sha256 = ?, allocated_bytes = ?, coverage = 'full' WHERE id = ?`, prefix, hex.EncodeToString(sum[:]), namedAllocated, record.scoped)
	return location
}

// exec runs one statement on the record, the last argument being an
// inventory's ID.
func (record namedRecord) exec(t *testing.T, statement string, arguments ...any) {
	t.Helper()
	inventory, err := extid.ParseInventoryID(arguments[len(arguments)-1].(string))
	if err != nil {
		t.Fatal(err)
	}
	arguments[len(arguments)-1] = inventory.Payload[:]
	db, err := sql.Open("sqlite", record.lister.home.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(statement, arguments...); err != nil {
		t.Fatal(err)
	}
}

// refresh refreshes path of work from the listing named, with more
// members.
func (record namedRecord) refresh(path, inventory, more string) (int, map[string]any) {
	return record.refreshOf("work", path, `{"inventory_id": "`+inventory+`"`+more+`}`)
}

func (record namedRecord) refreshOf(storage, path, body string) (int, map[string]any) {
	return record.serve(http.MethodPost, "/api/v1/storage/"+storage+"/path/refresh?path="+url.QueryEscape(path), body)
}

func (record namedRecord) path(t *testing.T, path string) map[string]any {
	t.Helper()
	status, answer := record.serve(http.MethodGet, "/api/v1/storage/work/path?path="+url.QueryEscape(path), "")
	if status != http.StatusOK {
		t.Fatalf("getPath %s = %d %v", path, status, answer)
	}
	return answer
}

// selection is the inventory work has in use, nil for none.
func (record namedRecord) selection(t *testing.T) any {
	t.Helper()
	status, work := record.serve(http.MethodGet, "/api/v1/storage/work", "")
	if status != http.StatusOK {
		t.Fatalf("getStorage = %d %v", status, work)
	}
	return work["inventory_id"]
}

// snapshot is the path as the record holds it, for a comparison.
func (record namedRecord) snapshot(t *testing.T, path string) string {
	t.Helper()
	encoded, err := json.Marshal(record.path(t, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// TestRefreshFromAListingOfOnePrefix refreshes registered paths from a
// listing of one prefix named, through the production handler. The paths
// at and under the prefix get what it found, with its ID and the end of
// its listing; data/old, registered before it began, is absent; the
// folder at the prefix holds the figures of its result. A path beside
// the prefix or above it is refused as outside_prefix and nothing is
// published; the storage's selection is neither read nor changed.
func TestRefreshFromAListingOfOnePrefix(t *testing.T) {
	record := newNamedRecord(t, false)
	inventory := record.listed

	status, body := record.refresh("data", record.scoped, "")
	finished := at(inventory, "result.listing_finished_at")
	if status != http.StatusOK || at(body, "source") != "inventory" || at(body, "inventory_id") != record.scoped || at(body, "updated_count") != 3.0 || at(body, "unchanged_count") != 0.0 || at(body, "observed_at") != finished {
		t.Fatalf("refresh data = %d %v", status, body)
	}
	data := at(body, "registration.observation")
	if at(data, "kind") != "directory" || at(data, "coverage") != "full" || at(data, "inventory_id") != record.scoped || at(data, "subtree.file_count") != 2.0 || at(data, "subtree.size_bytes") != 5006.0 || at(data, "subtree.allocated_bytes") != float64(namedAllocated) {
		t.Fatalf("data observation = %v, want the result %v", data, at(inventory, "result"))
	}
	if sub := at(record.path(t, "data/sub"), "observation"); at(sub, "subtree.file_count") != 1.0 || at(sub, "subtree.size_bytes") != 5000.0 || at(sub, "observed_at") != finished {
		t.Fatalf("data/sub observation = %v", sub)
	}
	if old := at(record.path(t, "data/old"), "observation"); at(old, "kind") != "absent" || at(old, "inventory_id") != record.scoped {
		t.Fatalf("data/old observation = %v, want absent", old)
	}

	for _, path := range []string{"other", "data2"} {
		before := record.snapshot(t, path)
		status, body := record.refresh(path, record.scoped, "")
		if status != http.StatusConflict || at(body, "error.code") != "INVENTORY_NOT_USABLE" || at(body, "error.details.reason") != "outside_prefix" || at(body, "error.details.scope_prefix") != "data" || at(body, "error.details.path") != path || at(body, "error.details.inventory_id") != record.scoped {
			t.Fatalf("refresh %s = %d %v, want outside_prefix", path, status, body)
		}
		if after := record.snapshot(t, path); after != before {
			t.Fatalf("%s after a refusal = %s, was %s", path, after, before)
		}
	}

	if selection := record.selection(t); selection != nil {
		t.Fatalf("inventory in use = %v, want none", selection)
	}
}

// TestRefreshFromAFilteredImportNamed imports a copy of the newest
// listing, as one of the whole Filesystem that its maker filtered, not in
// use, and refreshes data from it by its ID: it publishes, truncated, and
// data/old, which the listing does not hold, keeps what it had rather
// than being made absent by it.
func TestRefreshFromAFilteredImportNamed(t *testing.T) {
	record := newNamedRecord(t, false)
	filtered := copySwathTestDataset(t, record.location)
	editManifest(t, filtered, func(manifest map[string]any) {
		extension := swathExtension(manifest)
		extension["scope"] = map[string]any{"kind": "whole", "prefix": ""}
		coverage := extension["coverage"].(map[string]any)
		coverage["filters"] = append(coverage["filters"].([]any), map[string]any{"filter": "min_size", "value": "1"})
	})
	status, imported := record.serve(http.MethodPost, "/api/v1/storage/work/inventories/import", `{"location": "`+filtered+`", "use": false}`)
	if status != http.StatusCreated || at(imported, "inventory.result.coverage") != "truncated" {
		t.Fatalf("import the filtered listing = %d %v", status, imported)
	}
	inventory := at(imported, "inventory.id").(string)
	old := record.snapshot(t, "data/old")

	status, body := record.refresh("data", inventory, "")
	if status != http.StatusOK || at(body, "inventory_id") != inventory || at(body, "updated_count") != 2.0 {
		t.Fatalf("refresh data from the filtered import = %d %v", status, body)
	}
	if data := at(body, "registration.observation"); at(data, "kind") != "directory" || at(data, "coverage") != "truncated" || at(data, "inventory_id") != inventory {
		t.Fatalf("data observation = %v, want a truncated directory", data)
	}
	if sub := at(record.path(t, "data/sub"), "observation"); at(sub, "coverage") != "truncated" || at(sub, "inventory_id") != inventory {
		t.Fatalf("data/sub observation = %v, want it truncated", sub)
	}
	if after := record.snapshot(t, "data/old"); after != old {
		t.Fatalf("data/old = %s, was %s: the listing did not reach it", after, old)
	}
	if selection := record.selection(t); selection != nil {
		t.Fatalf("inventory in use = %v, want none", selection)
	}
}

// TestRefreshNamingAListingRefusesInTheContractsOrder checks the order
// of the refusals of a request that names its listing: the path before
// the listing, the four mistakes in their order before any other member,
// and the listing's own checks; an unreadable listing publishes nothing.
func TestRefreshNamingAListingRefusesInTheContractsOrder(t *testing.T) {
	record := newNamedRecord(t, false)
	missing := "inv_00000000000000000000"

	for _, refusal := range []struct {
		path, inventory, more string
		status                int
		code, field           string
	}{
		{"", record.scoped, `, "max_entry_count": 1`, http.StatusBadRequest, "INVALID_REQUEST", "inventory_id"},
		{"", record.scoped, `, "source": "inventory"`, http.StatusBadRequest, "INVALID_REQUEST", "source"},
		{"nothing", missing, `, "source": "live"`, http.StatusNotFound, "PATH_NOT_REGISTERED", ""},
		{"data", record.scoped, `, "source": "live"`, http.StatusBadRequest, "INVALID_REQUEST", "inventory_id"},
		{"data", missing, `, "source": "live", "expected_inventory_id": "` + missing + `"`, http.StatusBadRequest, "INVALID_REQUEST", "inventory_id"},
		{"data", missing, `, "expected_inventory_id": "` + missing + `", "anonymous": true`, http.StatusBadRequest, "INVALID_REQUEST", "expected_inventory_id"},
		{"data", missing, `, "max_entry_count": 1`, http.StatusBadRequest, "INVALID_REQUEST", "max_entry_count"},
		{"data", missing, `, "anonymous": false`, http.StatusBadRequest, "INVALID_REQUEST", "anonymous"},
		{"data", "bad", "", http.StatusBadRequest, "INVALID_REQUEST", "inventory_id"},
		{"nothing", "bad", "", http.StatusBadRequest, "INVALID_REQUEST", "inventory_id"},
		{"data", missing, "", http.StatusNotFound, "INVENTORY_NOT_FOUND", ""},
		{"other", record.scoped, `, "require_full": true`, http.StatusConflict, "INVENTORY_NOT_USABLE", ""},
	} {
		status, body := record.refresh(refusal.path, refusal.inventory, refusal.more)
		if status != refusal.status || at(body, "error.code") != refusal.code || refusal.field != "" && at(body, "error.details.field") != refusal.field {
			t.Errorf("refresh %q %s%s = %d %v, want %s %s", refusal.path, refusal.inventory, refusal.more, status, body, refusal.code, refusal.field)
		}
	}

	status, body := record.refreshOf("nowhere", "data", `{"inventory_id": "bad"}`)
	if status != http.StatusBadRequest || at(body, "error.code") != "INVALID_REQUEST" || at(body, "error.details.field") != "inventory_id" {
		t.Fatalf("a malformed inventory_id on a storage that does not exist = %d %v", status, body)
	}

	bucket := record.bucket(t)
	if status, answer := record.serve(http.MethodPost, "/api/v1/storage/"+bucket+"/paths", `{"path": "atlas/", "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("register a Bucket's path = %d %v", status, answer)
	}
	status, body = record.refreshOf(bucket, "atlas/", `{"inventory_id": "`+record.scoped+`", "source": "live"}`)
	if status != http.StatusBadRequest || at(body, "error.details.field") != "inventory_id" {
		t.Fatalf("a Bucket's path naming a listing = %d %v", status, body)
	}

	// A manifest replaced at the listing's place is not the listing
	// recorded: unreadable, and nothing is published.
	before := record.snapshot(t, "data")
	reencodeManifest(t, record.location)
	status, body = record.refresh("data", record.scoped, "")
	if status != http.StatusConflict || at(body, "error.details.reason") != "unreadable" {
		t.Fatalf("refresh from a replaced manifest = %d %v", status, body)
	}
	if after := record.snapshot(t, "data"); after != before {
		t.Fatalf("data after the refusal = %s, was %s", after, before)
	}

	// A listing whose row is not completed is refused as so.
	record.exec(t, `UPDATE inventories SET status = 'failed', listing_error = '{"code":"LISTING_FAILED","details":{"reason":"unknown"}}' WHERE id = ?`, record.scoped)
	status, body = record.refresh("data", record.scoped, "")
	if status != http.StatusConflict || at(body, "error.details.reason") != "not_completed" {
		t.Fatalf("refresh from a failed listing = %d %v", status, body)
	}
}

// heldResolver is the production resolver, whose observer of a listing
// named holds its read until release is closed, having said so on held.
type heldResolver struct {
	storage.RefreshObserverResolver
	named   storage.NamedListingResolver
	held    chan struct{}
	release chan struct{}
}

func (resolver heldResolver) ResolveNamedListing(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding, handle storage.InventoryHandleRecord) (observation.MultiSource, error) {
	observer, err := resolver.named.ResolveNamedListing(ctx, id, binding, handle)
	if err != nil {
		return nil, err
	}
	return heldObserver{MultiSource: observer, resolver: resolver}, nil
}

type heldObserver struct {
	observation.MultiSource
	resolver heldResolver
}

func (observer heldObserver) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	results, err := observer.MultiSource.ObserveMany(ctx, target, paths, limits)
	select {
	case observer.resolver.held <- struct{}{}:
	default:
	}
	<-observer.resolver.release
	return results, err
}

func (observer heldObserver) Close() error {
	closer, ok := observer.MultiSource.(interface{ Close() error })
	if !ok {
		return nil
	}
	return closer.Close()
}

// TestANamedRefreshPublishesOnlyBehindItsFence holds a refresh from a
// listing named after its read, changes the record, and lets it publish.
// A listing deleted or replaced in the meantime publishes nothing; a newer
// observation is kept; the inventory in use cleared in the meantime
// changes nothing the refresh does, and stays cleared after it publishes.
func TestANamedRefreshPublishesOnlyBehindItsFence(t *testing.T) {
	for _, change := range []struct {
		name  string
		whole bool
		apply func(t *testing.T, ctx context.Context, record namedRecord, store *sqlite.Store)
		check func(t *testing.T, record namedRecord, result storage.PathRefreshResult, err error, before map[string]string)
	}{
		{
			name: "deleted",
			apply: func(t *testing.T, _ context.Context, record namedRecord, _ *sqlite.Store) {
				record.exec(t, `DELETE FROM inventories WHERE id = ?`, record.scoped)
			},
			check: func(t *testing.T, record namedRecord, _ storage.PathRefreshResult, err error, before map[string]string) {
				if !errors.Is(err, storage.ErrInventoryNotFound) {
					var refusal *apierr.Error
					errors.As(err, &refusal)
					t.Fatalf("refresh = %v %v, want the inventory not found", err, refusal.Details())
				}
				record.unchanged(t, before)
			},
		},
		{
			name: "replaced",
			apply: func(t *testing.T, _ context.Context, record namedRecord, _ *sqlite.Store) {
				record.exec(t, `UPDATE inventories SET manifest_sha256 = ? WHERE id = ?`, strings.Repeat("b", 64), record.scoped)
			},
			check: func(t *testing.T, record namedRecord, _ storage.PathRefreshResult, err error, before map[string]string) {
				var refusal *apierr.Error
				if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || refusal.Details()["reason"] != "unreadable" {
					t.Fatalf("refresh = %v, want the listing unreadable", err)
				}
				record.unchanged(t, before)
			},
		},
		{
			name: "newer observation",
			apply: func(t *testing.T, ctx context.Context, record namedRecord, store *sqlite.Store) {
				later := time.Now().UTC().Add(time.Hour)
				read := storage.PathRead{StorageID: record.id, Path: "data/sub", Source: storage.ObservationSourceLive, BeganAt: later, EndedAt: later, Captured: map[string]bool{"data/sub": true}, Found: map[string]storage.ObservationRecord{"data/sub": {Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{SizeBytes: new(int64), AllocatedBytes: new(int64)}}}}
				if _, err := store.PublishPathRefresh(ctx, record.id, read); err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T, record namedRecord, result storage.PathRefreshResult, err error, _ map[string]string) {
				if err != nil || result.UpdatedCount != 2 || len(result.Unchanged) != 1 || result.Unchanged[0] != (storage.UnchangedPath{Path: "data/sub", Reason: storage.UnchangedSuperseded}) {
					t.Fatalf("refresh = %+v, %v; want data/sub superseded", result, err)
				}
				if source := at(record.path(t, "data/sub"), "observation.source"); source != "live" {
					t.Fatalf("data/sub observed from %v, want the newer live read kept", source)
				}
			},
		},
		{
			name:  "selection",
			whole: true,
			apply: func(t *testing.T, ctx context.Context, record namedRecord, _ *sqlite.Store) {
				if status, body := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": null}`); status != http.StatusOK {
					t.Fatalf("clear = %d %v", status, body)
				}
			},
			check: func(t *testing.T, record namedRecord, result storage.PathRefreshResult, err error, _ map[string]string) {
				if err != nil || result.UpdatedCount != 3 {
					t.Fatalf("refresh = %+v, %v", result, err)
				}
				if observed := at(record.path(t, "data"), "observation.inventory_id"); observed != record.scoped {
					t.Fatalf("data observed from %v, want %s", observed, record.scoped)
				}
				if selection := record.selection(t); selection != nil {
					t.Fatalf("inventory in use = %v, want none, as the selection was cleared during the read", selection)
				}
			},
		},
	} {
		t.Run(change.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			record := newNamedRecord(t, change.whole)
			store, err := sqlite.Open(ctx, record.lister.home.DatabasePath())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			composed := compose(store, Home(t.TempDir()), "test", nil)
			resolver := heldResolver{RefreshObserverResolver: composed.resolver, named: composed.resolver, held: make(chan struct{}, 1), release: make(chan struct{})}
			refresher := storage.NewRefresher(store, resolver, composed.service, nil)

			id, err := extid.ParseInventoryID(record.scoped)
			if err != nil {
				t.Fatal(err)
			}
			usable, err := store.UsableInventory(ctx, id.Payload)
			if err != nil {
				t.Fatal(err)
			}
			before := map[string]string{}
			for _, path := range []string{"data", "data/sub", "data/old"} {
				before[path] = record.snapshot(t, path)
			}

			type outcome struct {
				result storage.PathRefreshResult
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := refresher.RefreshNamed(ctx, record.id, "data", storage.NamedListing{Inventory: usable, Location: record.location}, false)
				done <- outcome{result, err}
			}()
			select {
			case <-resolver.held:
			case got := <-done:
				t.Fatalf("the refresh ended before its read was held: %+v", got)
			}
			change.apply(t, ctx, record, store)
			close(resolver.release)
			got := <-done
			change.check(t, record, got.result, got.err, before)
		})
	}
}

// unchanged fails when a path differs from before.
func (record namedRecord) unchanged(t *testing.T, before map[string]string) {
	t.Helper()
	for path, was := range before {
		if now := record.snapshot(t, path); now != was {
			t.Errorf("%s = %s, was %s", path, now, was)
		}
	}
}

// TestANamedListingIsSettledBeforeItIsChecked names a listing whose row
// says it is still running, though no process carries it and its folder
// holds no attempt: the refresh settles it first, as interrupted, and is
// refused as not_completed by what settlement made it.
func TestANamedListingIsSettledBeforeItIsChecked(t *testing.T) {
	record := newNamedRecord(t, false)
	record.exec(t, `UPDATE inventories SET status = 'running' WHERE id = ?`, record.scoped)

	status, body := record.refresh("data", record.scoped, "")
	if status != http.StatusConflict || at(body, "error.details.reason") != "not_completed" {
		t.Fatalf("refresh from a listing whose process is gone = %d %v", status, body)
	}
	if settled := record.status(t); settled != "interrupted" {
		t.Fatalf("the listing is %s after the refresh, want it settled as interrupted", settled)
	}
}

// status is the status the scoped listing's row holds.
func (record namedRecord) status(t *testing.T) string {
	t.Helper()
	inventory, err := extid.ParseInventoryID(record.scoped)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", record.lister.home.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var status string
	if err := db.QueryRow(`SELECT status FROM inventories WHERE id = ?`, inventory.Payload[:]).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

// TestAnInventoryPutInUseIsSettledBeforeItIsChecked puts in use a listing
// of the whole storage whose row says it is still running, though no
// process carries it and its folder holds no attempt: the update settles
// it first, as interrupted, and is refused as not_completed by what
// settlement made it.
func TestAnInventoryPutInUseIsSettledBeforeItIsChecked(t *testing.T) {
	record := newNamedRecord(t, false)
	// The completed row is visible before the worker releases ownership.
	if err := record.lister.backend.Lister.Close(t.Context()); err != nil {
		t.Fatalf("wait for the fixture lister to release ownership: %v", err)
	}
	record.exec(t, `UPDATE inventories SET status = 'running', scope_prefix = NULL WHERE id = ?`, record.scoped)

	status, body := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+record.scoped+`"}`)
	if status != http.StatusConflict || at(body, "error.details.reason") != "not_completed" {
		t.Fatalf("put in use a listing whose process is gone = %d %v", status, body)
	}
	if settled := record.status(t); settled != "interrupted" {
		t.Fatalf("the listing is %s after the update, want it settled as interrupted", settled)
	}
}
