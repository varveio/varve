// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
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
		Locate:    localfs.CurrentMountLocator(),
		Markers:   localfs.MarkerDisk{Locate: localfs.OpenedMountLocator()},
		MountTops: localfs.CurrentMountTops(),
		BootDisk:  mounts.ThisBootDisk{},
		Hostname:  os.Hostname,
	}
}

// apiHandler is the v1 API over backend, logging nothing.
func apiHandler(backend server.Backend) http.Handler {
	return server.NewLoggedHandler(backend, slog.New(slog.DiscardHandler))
}

// composition is the storage service and refresher over one store, reading
// storages through the reads New builds, as a server's composition puts
// them together. Its lister runs each listing in this process
// (inProcessLister).
type composition struct {
	store     *sqlite.Store
	home      Home
	reads     Reads
	service   *storage.Service
	explore   *explore.Service
	resolver  *refreshObserverResolver
	refresher *storage.Refresher
	lister    *storage.InventoryLister
	dropOffs  *dropoff.DropOffs
}

// compose is composeOver of store, reading its storages through store, on
// this machine, with inventory browsing logged to logger, which may be nil.
func compose(store *sqlite.Store, home Home, version string, logger *slog.Logger) composition {
	return composeOver(store, store, thisMachine(), localfs.NewSource(version), home, version, Options{Logger: logger})
}

// composeOver builds the composition over store, the record of home, with
// the service reading its storages through repository and machine,
// exploration listing a Filesystem's folders live through children, and
// the reads built with options, whose record home is home's.
func composeOver(store *sqlite.Store, repository storage.Repository, machine storage.Machine, children storage.FilesystemChildrenSource, home Home, version string, options Options) composition {
	options.RecordHome = string(home)
	store.SetListingHome(string(home))
	reads := New(store, options)
	service := teststorage.New(repository, machine, storage.Readers{Figures: reads, ListingFiles: swathlist.ListingFiles{InventoriesDirectory: home.InventoriesDirectory()}}, nil, nil)
	service.SetPlacement(storage.Placement{OwnClient: true})
	explorer := teststorage.NewExplore(repository, explore.Readers{Children: children, Roots: machine.Markers, Buckets: reads, Usages: reads}, nil)
	resolver := reads.Resolver(version).(*refreshObserverResolver)
	refresher := storage.NewRefresher(store, resolver, service, nil)
	return composition{
		store:     store,
		home:      home,
		reads:     reads,
		service:   service,
		explore:   explorer,
		resolver:  resolver,
		refresher: refresher,
		lister:    newLister(store, service, refresher, home, reads.settings()),
		dropOffs: dropoff.New(dropoff.Options{
			Folder: filepath.Join(string(home), "drop-offs"),
			Offers: []dropoff.Offer{{Kind: dropoff.ServerFolder, MaxBytes: 64 << 30}},
			Now:    time.Now,
			Over: func(ctx context.Context, id extid.StorageID, commitKey string) (bool, error) {
				_, recorded, err := store.FindCommittedInventory(ctx, id, commitKey)
				return recorded, err
			},
		}),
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
// home after an inventory event, puts a completed listing in use through
// refresher, and reads listings with limits.
func newLister(store storage.InventoryListStore, service *storage.Service, refresher *storage.Refresher, home Home, limits *settings) *storage.InventoryLister {
	lister := storage.NewInventoryLister(store, service, swathlist.ListingFiles{InventoriesDirectory: home.InventoriesDirectory()}, inProcessLister{home: home, limits: limits}, ownHome(home), true)
	return lister.PuttingInUse(refresher, string(home))
}

// backend is the v1 server's backend over the composition, which imports
// inventories and lists storages in this process.
func (record composition) backend() server.Backend {
	importer := storage.NewInventoryImporter(record.store, record.reads.Importer(), record.refresher, nil, nil)
	files := swathlist.ListingFiles{InventoriesDirectory: record.home.InventoriesDirectory()}
	return server.Backend{
		Service:     record.service,
		Explore:     record.explore,
		Store:       record.store,
		Observer:    record.refresher,
		Refresher:   record.refresher,
		Home:        string(record.home),
		ListingHome: string(record.home),
		Mounts:      mounts.Read,
		Lister:      record.lister,
		// As service's does, it writes Varve's own rows when the
		// Filesystem that holds the home is added.
		FilesystemAdded: func(ctx context.Context, added extid.StorageID) {
			own := ownHome(record.home)
			place, ok, err := record.service.WriteResourceOwnFolders(ctx, own, nil)
			if err != nil || !ok || place.Filesystem != added {
				return
			}
			resources, _ := record.service.StorageIDs(ctx)
			for _, id := range resources {
				_, _, _ = record.service.WriteResourceOwnFolders(ctx, own, &id)
			}
			_, _ = record.service.WriteOwnFolders(ctx, own, added)
		},
		InventoryDeleter: storage.NewInventoryDeleter(record.store, record.lister, files, string(record.home)),
		DropOffs:         record.dropOffs,
		Receiver:         storage.NewInventoryReceiver(importer, record.store, record.reads.Inbox(string(record.home), "inventories"), files, string(record.home), string(record.home)),
	}
}

// close closes the drop-offs, the lister, the reads and then the store.
func (record composition) close() error {
	record.dropOffs.Close()
	return errors.Join(record.lister.Close(context.Background()), record.reads.Close(), record.store.Close())
}

// openComposition opens the record of home, creating it when it has none,
// and composes it.
func openComposition(ctx context.Context, home Home, version string) (composition, server.Backend, func() error, error) {
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		return composition{}, server.Backend{}, nil, err
	}
	record := compose(store, home, version, nil)
	return record, record.backend(), record.close, nil
}

// openBackend is openComposition's backend and its close.
func openBackend(ctx context.Context, home Home, version string) (server.Backend, func() error, error) {
	_, backend, closeRecord, err := openComposition(ctx, home, version)
	return backend, closeRecord, err
}

// setOpenLive makes both the listing source and the live reads open a
// Bucket's live lister with open.
func (reads Reads) setOpenLive(open func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error)) {
	reads.listingSource.openLive = open
	reads.liveReads.openLive = open
}
