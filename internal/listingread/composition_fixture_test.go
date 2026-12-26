// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/compose"
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/listingrun"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

// Home is a record's home in these tests: the folder of its database and
// of the inventories imported into it.
type Home string

// DatabasePath is the record database, db/varve.db in the home.
func (home Home) DatabasePath() string {
	return filepath.Join(string(home), "db", "varve.db")
}

// InventoriesDirectory is the folder of the home's inventories.
func (home Home) InventoriesDirectory() string {
	return filepath.Join(string(home), "inventories")
}

// thisMachine is this machine as a composition gives it to the storage
// service: its disks, mounts, markers, boot disk and name.
func thisMachine() storage.Machine {
	return storage.Machine{
		Files:     localfs.Inspector{},
		Locate:    swathtest.EveryFolderIsAMount,
		Markers:   localfs.MarkerDisk{Locate: localfs.PathMountLocator(swathtest.EveryFolderIsAMount)},
		MountTops: mounts.VisibleTops,
		BootDisk:  mounts.ThisBootDisk{},
		Hostname:  os.Hostname,
	}
}

// apiHandler is the v1 API over backend, logging nothing.
func apiHandler(backend server.Backend) http.Handler {
	return swathtest.APIHandler(backend)
}

// wiredServer serves backend through the handler the command line builds and
// answers each request's status and decoded body.
func wiredServer(t *testing.T, backend server.Backend) func(method, target, body string) (int, map[string]any) {
	return swathtest.WiredServer(t, swathtest.APIHandler(backend))
}

// openTestBackend opens a composed record backend at home for swathtest
// harnesses.
func openTestBackend(ctx context.Context, home string) (server.Backend, func() error, error) {
	return openBackend(ctx, Home(home), "test")
}

// composition is the domain wired by compose.Build over one SQLite store, with
// an in-process listing runner (inProcessLister).
type composition struct {
	*compose.Composition
	store *sqlite.Store
	home  Home
}

// composeRecord is composeOver of store, reading its storages through store, on
// this machine, with inventory browsing logged to logger, which may be nil.
func composeRecord(store *sqlite.Store, home Home, version string, logger *slog.Logger) composition {
	return composeOver(store, store, thisMachine(), localfs.NewSource(version), home, version, listingread.Options{Logger: logger})
}

// composeOver builds the production composition via compose.Build over store,
// the record of home, with the service reading its storages through repository
// and machine, exploration listing a Filesystem's folders live through children,
// and the reads built with options, whose record home is home's.
func composeOver(store *sqlite.Store, repository compose.Record, machine storage.Machine, children storage.FilesystemChildrenSource, home Home, version string, options listingread.Options) composition {
	store.SetListingHome(string(home))
	placement := storage.Placement{OwnClient: true}
	var listerRef *inProcessLister
	built, err := compose.Build(compose.Config{
		Store:          store,
		ServiceStore:   repository,
		ExploreStore:   repository,
		RefreshStore:   repository,
		Machine:        machine,
		Locations:      storage.NoLocationLookup,
		Children:       children,
		Placement:      &placement,
		RecordHome:     string(home),
		ListingHome:    string(home),
		InventoriesDir: "inventories",
		Version:        version,
		CursorSecret:   teststorage.CursorSecret(),
		ListingReads:   options,
		Runner:         &listingrun.Options{StopAllowance: time.Second},
		WrapRunner: func(_ listingrun.Runner) storage.ListingRunner {
			lister := &inProcessLister{home: home}
			listerRef = lister
			return lister
		},
		OwnHome:      ownHome(home),
		OwnHomeValid: true,
		DropOffOffers: []dropoff.Offer{
			{Kind: dropoff.Upload, MaxBytes: dropoff.UploadMaxBytes},
			{Kind: dropoff.ServerFolder, MaxBytes: 64 << 30},
		},
		Mounts: mounts.Read,
		FilesystemAdded: func(svc *storage.Service) func(context.Context, extid.StorageID) {
			return func(ctx context.Context, added extid.StorageID) {
				own := ownHome(home)
				place, ok, err := svc.WriteResourceOwnFolders(ctx, own, nil)
				if err != nil || !ok || place.Filesystem != added {
					return
				}
				resources, _ := svc.StorageIDs(ctx)
				for _, id := range resources {
					_, _, _ = svc.WriteResourceOwnFolders(ctx, own, &id)
				}
				_, _ = svc.WriteOwnFolders(ctx, own, added)
			}
		},
	})
	if err != nil {
		panic(err)
	}
	listerRef.reads = built.Reads
	return composition{
		Composition: built,
		store:       store,
		home:        home,
	}
}

// ownHome is home as service writes Varve's own rows from it.
func ownHome(home Home) storage.OwnHome {
	directory := filepath.Clean(string(home))
	return storage.OwnHome{Directory: directory, Folder: func(ctx context.Context, relative string) bool {
		return localfs.SearchableFolder(ctx, directory, relative)
	}}
}

// newLister is the lister of store over service, which runs each listing in
// this process (inProcessLister) into home, writes Varve's own rows from
// home after an inventory event, and puts a completed listing in use through
// refresher.
func newLister(store storage.InventoryListStore, service *storage.Service, refresher *storage.Refresher, home Home, reads listingread.Reads) *storage.InventoryLister {
	lister := storage.NewInventoryLister(store, service, swathlist.ListingFiles{InventoriesDirectory: home.InventoriesDirectory()}, &inProcessLister{home: home, reads: reads}, ownHome(home), true)
	return lister.PuttingInUse(refresher, string(home))
}

// backend is the v1 server's backend over the composition.
func (record composition) backend() server.Backend {
	return record.Backend()
}

// close stops running listings, ends drop-offs, closes reads, and closes store.
func (record composition) close() error {
	var listerErr error
	if record.Lister != nil {
		listerErr = record.Lister.Close(context.Background())
	}
	return errors.Join(listerErr, record.Composition.Close(), record.store.Close())
}

// openComposition opens the record of home, creating it when it has none,
// and composes it via compose.Build.
func openComposition(ctx context.Context, home Home, version string) (composition, server.Backend, func() error, error) {
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		return composition{}, server.Backend{}, nil, err
	}
	record := composeRecord(store, home, version, nil)
	return record, record.backend(), record.close, nil
}

// openBackend is openComposition's backend and its close.
func openBackend(ctx context.Context, home Home, version string) (server.Backend, func() error, error) {
	_, backend, closeRecord, err := openComposition(ctx, home, version)
	return backend, closeRecord, err
}

// v1Record is a record served through the handler the command line
// builds, with the v1 client over it, the backend behind it, the record's
// store for writes the API does not make, and its home.
type v1Record struct {
	*swathtest.Record
	backend server.Backend
	store   *sqlite.Store
	home    Home
	// limits are the settings of the record's composition, zero for a backend
	// opened elsewhere.
	limits listingread.TestLimits
}

// openV1Record opens a new record in a temporary home.
func openV1Record(t *testing.T) *v1Record {
	t.Helper()
	return openV1RecordAt(t, Home(t.TempDir()))
}

// openV1RecordAt opens the record of home, creating it when it has none.
// The record closes when the test ends.
func openV1RecordAt(t *testing.T, home Home) *v1Record {
	t.Helper()
	composed, backend, closeRecord, err := openComposition(context.Background(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	record := v1Over(t, backend, home)
	record.limits = listingread.LimitsForTest(composed.Reads)
	return record
}

// v1Over is the v1 record over a backend the caller opened and closes.
func v1Over(t *testing.T, backend server.Backend, home Home) *v1Record {
	t.Helper()
	return &v1Record{Record: &swathtest.Record{Client: swathtest.V1Client(t, backend)}, backend: backend, store: swathtest.RecordStore(t, backend), home: home}
}

func stringPointer(value string) *string { return &value }

func boolPointer(value bool) *bool { return &value }

func anyManifest(storage.ImportedListing) error { return nil }

func folderAt(path string) func() (*os.Root, error) {
	return func() (*os.Root, error) { return os.OpenRoot(path) }
}

type walkLister struct {
	swathsource.Lister
	batches []listing.WalkBatch
	walkErr error
	lookup  listing.LookupResult
}

func (lister *walkLister) Walk(ctx context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	if err := ctx.Err(); err != nil {
		return listing.WalkSummary{}, err
	}
	for _, batch := range lister.batches {
		if err := emit(batch); err != nil {
			return listing.WalkSummary{}, err
		}
	}
	return listing.WalkSummary{}, lister.walkErr
}

func (lister *walkLister) Page(ctx context.Context, _ listing.PageRequest) (listing.Page, error) {
	if err := ctx.Err(); err != nil {
		return listing.Page{}, err
	}
	return listing.Page{}, nil
}

func (lister *walkLister) Lookup(context.Context, []byte) (listing.LookupResult, error) {
	return lister.lookup, nil
}

func (lister *walkLister) Close() error { return nil }
