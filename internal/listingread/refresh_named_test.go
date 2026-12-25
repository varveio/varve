// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package listingread_test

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
	"github.com/varveio/varve/internal/swathtest"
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
	record.listed = record.lister.Inventory(t, record.scoped)
	record.location = record.scope(t, "data")
	return record
}

func (record namedRecord) serve(method, target, body string) (int, map[string]any) {
	return record.lister.serve(method, target, body)
}

// list makes a listing of the whole storage with the built-in swath and
// answers its ID; it completes in use.
func (record namedRecord) list(t *testing.T) string {
	t.Helper()
	status, answer := record.lister.Create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := swathtest.At(answer, "inventory.id").(string)
	if ended := record.lister.WaitFor(t, id, "completed", "failed", "interrupted", "canceled"); ended["status"] != "completed" {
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
	location := swathtest.At(record.listed, "location").(string)
	swathtest.EditManifest(t, location, func(manifest map[string]any) {
		swathtest.Extension(manifest)["scope"] = map[string]any{"kind": "prefix", "prefix": prefix + "/"}
	})
	content, err := os.ReadFile(filepath.Join(location, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	record.exec(t, `UPDATE inventories SET scope_prefix = ?, manifest_sha256 = ?, allocated_bytes = ?, coverage = 'full' WHERE id = ?`, prefix, hex.EncodeToString(sum[:]), swathtest.NamedAllocated, record.scoped)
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

// heldResolver is the production resolver, whose observer of a listing
// named holds its read until release is closed, having said so on held.
type heldResolver struct {
	storage.RefreshResolver
	held    chan struct{}
	release chan struct{}
}

func (resolver heldResolver) ResolveNamedListing(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding, handle storage.InventoryHandleRecord) (observation.MultiSource, error) {
	observer, err := resolver.RefreshResolver.ResolveNamedListing(ctx, id, binding, handle)
	if err != nil {
		return nil, err
	}
	return heldObserver{MultiSource: observer, resolver: resolver}, nil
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
				if source := swathtest.At(record.path(t, "data/sub"), "observation.source"); source != "live" {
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
				if observed := swathtest.At(record.path(t, "data"), "observation.inventory_id"); observed != record.scoped {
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
			composed := composeRecord(store, Home(t.TempDir()), "test", nil)
			t.Cleanup(func() { _ = composed.close() })
			resolver := heldResolver{RefreshResolver: composed.Resolver, held: make(chan struct{}, 1), release: make(chan struct{})}
			refresher := storage.NewRefresher(store, resolver, composed.Service, nil)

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
