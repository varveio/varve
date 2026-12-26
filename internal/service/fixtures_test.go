// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

// checkInventory prepares the handle of the whole-storage listing at
// location, of the storage binding names, without putting an inventory in
// use: a commit reads it (listingread.Reads), and the refresher's
// resolver dates it and reads a Filesystem listing's disk space, as they do
// when an inventory is put in use. A listing the import refuses, or one of
// another storage or of part of one, is an error.
func checkInventory(ctx context.Context, binding storage.RefreshBinding, location string) (storage.InventoryHandleRecord, error) {
	reads := listingread.New(nil, listingread.Options{})
	defer func() { _ = reads.Close() }()
	listing, err := readListing(ctx, reads, binding, location)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	if !listing.OfStorage || !listing.Whole {
		return storage.InventoryHandleRecord{}, fmt.Errorf("the listing at %s is not of the whole storage", location)
	}

	handle := storage.InventoryHandleRecord{Location: location, ManifestSHA256: listing.ManifestSHA256, Snapshot: listing.Snapshot}
	publication := reads.Resolver("test").(storage.ListingPublication)
	if handle.PublishedAt, err = publication.ListingPublishedAt(ctx, handle); err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	handle.Space, err = publication.ListingSpace(ctx, handle)
	return handle, err
}

// readListing reads the listing at location, a folder or an address in an
// object store, as a commit of it does.
func readListing(ctx context.Context, reads listingread.Reads, binding storage.RefreshBinding, location string) (storage.ImportedListing, error) {
	if listingread.RemoteLocation(location) {
		return reads.Importer().ReadListing(ctx, location, binding, anyManifest)
	}
	return reads.ReadReceived(ctx, func() (*os.Root, error) { return os.OpenRoot(location) }, binding, anyManifest)
}

// attachBucketHandle records the dataset at location as an external
// inventory and puts it in use on id, returning the stored handle.
func attachBucketHandle(ctx context.Context, databasePath string, id extid.StorageID, location string) (storage.InventoryHandleRecord, error) {
	return swathtest.AttachBucketHandle(ctx, databasePath, id, location, checkInventory)
}

// testOptions returns service options that treat every folder as the top of its
// own mount, so temporary test directories can be added as Filesystems.
func testOptions() Options {
	return Options{MountLocator: swathtest.EveryFolderIsAMount}
}

// testMachine is this machine with swathtest.EveryFolderIsAMount.
func testMachine() storage.Machine {
	return machineWith(swathtest.EveryFolderIsAMount)
}

// openV1Backend opens a record at home with teststorage's cursor secret and
// ownClient placement for swathtest harnesses.
func openV1Backend(ctx context.Context, home string) (server.Backend, func() error, error) {
	_, backend, closeRecord, err := openCompositionWith(ctx, Home(home), "test", teststorage.CursorSecret(), testOptions())
	if err != nil {
		return server.Backend{}, nil, err
	}
	backend.Service.SetPlacement(ownClient)
	return backend, closeRecord, nil
}

// openListerBackend opens a record at home with a fresh cursor secret for
// swathtest lister harnesses.
func openListerBackend(ctx context.Context, home string) (server.Backend, func() error, error) {
	return openListerBackendWith(testOptions())(ctx, home)
}

// openListerBackendWith opens a record at home with immutable options
// configured at construction time.
func openListerBackendWith(options Options) swathtest.OpenBackend {
	return func(ctx context.Context, home string) (server.Backend, func() error, error) {
		_, backend, closeRecord, err := openCompositionWith(ctx, Home(home), "test", newCursorSecret(), options)
		return backend, closeRecord, err
	}
}

// openListerBackendWithLimits opens a record at home with immutable read
// limits configured at construction time.
func openListerBackendWithLimits(limits ReadLimits) swathtest.OpenBackend {
	options := testOptions()
	options.Limits = limits
	return openListerBackendWith(options)
}

// scanLimits sets both ScanFileLimit and Usage.Rows to limit while keeping
// Usage.Folders at explore.UsageFolderLimit.
func scanLimits(limit int64) ReadLimits {
	return ReadLimits{
		ScanFileLimit: new(limit),
		Usage:         &explore.UsageLimits{Rows: limit, Folders: explore.UsageFolderLimit},
	}
}

// serveWithLimits opens a fresh backend over home with immutable limits and
// returns a handler helper for serving requests against it.
func serveWithLimits(t *testing.T, home Home, limits ReadLimits) func(method, target, body string) (int, map[string]any) {
	t.Helper()
	options := testOptions()
	options.Limits = limits
	_, backend, closeRecord, err := openCompositionWith(t.Context(), home, "test", newCursorSecret(), options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	return wiredServer(t, backend)
}

// v1Record is a record served through the handler the command line
// builds (NewAPIHandler over OpenBackend), with the v1 client over it, the
// backend behind it, the record's store, for writes the API does not make,
// and its home.
type v1Record struct {
	*swathtest.Record
	backend server.Backend
	store   *sqlite.Store
	home    Home
}

// openV1Record opens a new record in a temporary home.
func openV1Record(t *testing.T) *v1Record {
	t.Helper()
	return openV1RecordAt(t, Home(t.TempDir()))
}

// openV1RecordWith opens a new record in a temporary home with options.
func openV1RecordWith(t *testing.T, options Options) *v1Record {
	t.Helper()
	return openV1RecordAtWith(t, Home(t.TempDir()), options)
}

// openV1RecordWithLimits opens a new record in a temporary home with
// immutable read limits.
func openV1RecordWithLimits(t *testing.T, limits ReadLimits) *v1Record {
	t.Helper()
	return openV1RecordAtWithLimits(t, Home(t.TempDir()), limits)
}

// openV1RecordAt opens the record of home, creating it when it has none,
// with teststorage's cursor secret, so that a test may serve its Service
// beside an Explore of teststorage's. The record closes when the test ends.
func openV1RecordAt(t *testing.T, home Home) *v1Record {
	t.Helper()
	return openV1RecordAtWithLimits(t, home, ReadLimits{})
}

func openV1RecordAtWithLimits(t *testing.T, home Home, limits ReadLimits) *v1Record {
	t.Helper()
	options := testOptions()
	options.Limits = limits
	return openV1RecordAtWith(t, home, options)
}

func openV1RecordAtWith(t *testing.T, home Home, options Options) *v1Record {
	t.Helper()
	_, backend, closeRecord, err := openCompositionWith(context.Background(), home, "test", teststorage.CursorSecret(), options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	backend.Service.SetPlacement(ownClient)
	return v1Over(t, backend, home)
}

// v1Over is the v1 record over a backend the caller opened and closes.
func v1Over(t *testing.T, backend server.Backend, home Home) *v1Record {
	t.Helper()
	return &v1Record{Record: &swathtest.Record{Client: swathtest.V1Client(t, backend)}, backend: backend, store: swathtest.RecordStore(t, backend), home: home}
}

// decodeError is the failure that data, the body of an answer with status,
// reports, and the zero one when it reports none.
func decodeError(t *testing.T, status int, data []byte) apiv1.ErrorBody {
	t.Helper()
	var envelope apiv1.Error
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatalf("answer %d %s is no error: %v", status, data, err)
	}
	return envelope.Error
}

// gcsTestBucket adds "fixture-gcs", the Cloud Storage bucket swathtest.GCSObjects
// lists, with live listing as live says. The v1 API imports its listing
// where it imports no S3 listing (listsStorage); with live listing off,
// registering a path the inventory lacks reads nothing live.
func (record *v1Record) gcsTestBucket(t *testing.T, live bool) apiv1.Storage {
	t.Helper()
	created, err := record.AddStorage(context.Background(), apiv1.CreateStorageRequest{
		URI:         new("gs://fixture-gcs"),
		LiveListing: new(live),
	})
	if err != nil {
		t.Fatal(err)
	}
	return created.Storage
}

// anyManifest is a check that takes every manifest, for a test of what the
// parts and their rows show.
func anyManifest(storage.ImportedListing) error { return nil }

// addTestBucket adds bucket through the v1 add, as createStorage does, and
// returns its ID.
func addTestBucket(t *testing.T, service *storage.Service, bucket storage.NewBucket) extid.StorageID {
	t.Helper()
	resource, _, err := service.AddBucket(t.Context(), bucket)
	if err != nil {
		t.Fatal(err)
	}

	return resource.ID()
}

// openInventoryTestRecord opens a new record in a temporary home and
// returns it with that home.
func openInventoryTestRecord(t *testing.T) (*v1Record, Home) {
	t.Helper()
	record := openV1Record(t)
	return record, record.home
}

// sameEstimate reports whether two estimates have one amount, as the wire
// writes it, and the same counters.
func sameEstimate(got, want objprice.Estimate) bool {
	if (got.MonthlyUSD == nil) != (want.MonthlyUSD == nil) {
		return false
	}
	if got.MonthlyUSD != nil && objprice.FormatUSD(got.MonthlyUSD) != objprice.FormatUSD(want.MonthlyUSD) {
		return false
	}

	return got.BillableBytes == want.BillableBytes && got.UnpricedObjects == want.UnpricedObjects && got.UnpricedBytes == want.UnpricedBytes
}

// moveToMachine makes the machine named name, added when the
// record has none, the parent of the Filesystem with the ID payload id, as an
// importer records a Filesystem on another machine.
func moveToMachine(t *testing.T, db *sql.DB, id extid.Payload, name string) {
	t.Helper()
	stamp := "2026-11-03T12:00:00.000000000Z"
	if _, err := db.Exec(`INSERT INTO machines (
  machine_id,
  name,
  created_at,
  updated_at
)
SELECT
  randomblob(12),
  ?,
  ?,
  ?
WHERE NOT EXISTS (SELECT 1 FROM machines WHERE name = ?)`, name, stamp, stamp, name); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE storage_resources
SET machine_pk = (SELECT machine_pk FROM machines WHERE name = ?)
WHERE resource_kind = 'filesystem' AND storage_id = ?`, name, id[:]); err != nil {
		t.Fatal(err)
	}
}

// renameHeldFixture uses a rooted rename, which on Windows can replace
// a file whose readers share delete access.
func renameHeldFixture(from, to string) error {
	for dir := filepath.Dir(from); ; dir = filepath.Dir(dir) {
		target, err := filepath.Rel(dir, to)
		if err == nil && filepath.IsLocal(target) {
			source, err := filepath.Rel(dir, from)
			if err != nil {
				return err
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				return err
			}
			defer root.Close()
			return root.Rename(source, target)
		}
		if filepath.Dir(dir) == dir {
			return fmt.Errorf("no common parent for %q and %q", from, to)
		}
	}
}
