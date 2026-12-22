// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// OpenStampedServer opens a long-running server reporting build, the
// executable's settled build (server.BuildStamp).
func OpenStampedServer(ctx context.Context, home Home, build server.BuildStamp, logger *slog.Logger) (*Server, error) {
	selected, err := OpenServer(ctx, home, build.Version, logger)
	if err != nil {
		return nil, err
	}
	selected.backend.Build = build
	return selected, nil
}

// OpenBackend opens the record of home, creating it when it has none, and
// composes the v1 server's backend over it. The caller calls the function
// returned once, on every path out; it closes the record.
func OpenBackend(ctx context.Context, home Home, version string) (server.Backend, func() error, error) {
	_, backend, closeRecord, err := openComposition(ctx, home, version, newCursorSecret())
	return backend, closeRecord, err
}

// openComposition opens the record of home as OpenBackend does, with
// cursorSecret, and returns the composition the backend serves beside it.
func openComposition(ctx context.Context, home Home, version string, cursorSecret []byte) (composition, server.Backend, func() error, error) {
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		return composition{}, server.Backend{}, nil, err
	}

	record := compose(store, home, version, cursorSecret, nil)
	backend := record.backend()
	return record, backend, closeAfterListings(backend, record.close), nil
}

// OpenReadBackend is OpenBackend for a caller that only reads: it creates
// nothing in home. A home with no database is served by the real service
// over an empty record of its own, in a private temporary folder that the
// function returned removes; the backend still reports home as the
// record's home. A read that meets an inventory no process carries any
// more opens the existing record for writing to settle it and observe the
// folders the settlement registers (settlingStore).
func OpenReadBackend(ctx context.Context, home Home, version string) (server.Backend, func() error, error) {
	store, exists, err := sqlite.OpenRead(ctx, home.DatabasePath())
	if err != nil {
		return server.Backend{}, nil, err
	}
	if exists {
		record := compose(store, home, version, newCursorSecret(), nil)
		settling := newSettlingStore(store, home.DatabasePath())
		backend := record.backend()
		refresher := storage.NewRefresher(settling, record.resolver, record.service, nil)
		backend.Lister = newInventoryLister(settling, record.service, refresher, home, Home(backend.ListingHome), record.limits)
		closeRecord := func() error {
			return errors.Join(settling.closeWritable(), record.close())
		}
		return backend, closeAfterListings(backend, closeRecord), nil
	}

	return openEmptyBackend(ctx, home, version)
}

// openEmptyBackend composes the backend of home over a new empty record in
// a private temporary folder, removed with the record when it is closed.
func openEmptyBackend(ctx context.Context, home Home, version string) (server.Backend, func() error, error) {
	folder, err := os.MkdirTemp("", "varve-empty-")
	if err != nil {
		return server.Backend{}, nil, emptyRecordFolderError{err}
	}
	removeFolder := func() error { return os.RemoveAll(folder) }

	backend, closeRecord, err := OpenBackend(ctx, Home(filepath.Join(folder, "home")), version)
	if err != nil {
		return server.Backend{}, nil, errors.Join(err, removeFolder())
	}
	backend.Home = string(home)

	return backend, func() error {
		return errors.Join(closeRecord(), removeFolder())
	}, nil
}

// emptyRecordFolderError is a failure to create the private temporary
// folder of an empty record. The folder is made under TMPDIR, not in the
// record's home, so another home cannot fix it.
type emptyRecordFolderError struct {
	err error
}

func (e emptyRecordFolderError) Error() string {
	return "create an empty record under TMPDIR: " + e.err.Error()
}

func (e emptyRecordFolderError) Unwrap() error {
	return e.err
}

// TemporaryFolder reports that the failure is in the temporary folder, not
// in the record's home, to a caller that does not import this package.
func (emptyRecordFolderError) TemporaryFolder() bool {
	return true
}

// composition is the domain over one opened store of one home, as every
// server and in-process client of this package has it.
type composition struct {
	store          *sqlite.Store
	home           Home
	listingFiles   listingFiles
	bucketChildren *listingSource
	liveReads      *liveReads
	limits         *listingLimits
	service        *storage.Service
	explore        *explore.Service
	resolver       *refreshObserverResolver
	refresher      *storage.Refresher
}

// compose builds the domain over store, the record of home: this
// machine's name, mounts, markers and boot disk, the provider's lookup of
// a new Bucket's location, cursorSecret for both services, the Bucket
// children and the removal of what the lister wrote, and the refresher
// whose resolver reads a Filesystem, a Bucket and an inventory, which
// moves swath's CURRENT in a managed listing to each version it publishes
// (currentKeeping). The lister's files, their remover and the server's
// and the store's later reads of a managed listing all start from the one
// home resolved here (listingRoot). Exploration lists a Filesystem's
// folders live through the local children source of version.
// Inventory browsing logs to logger, which may be nil.
func compose(store *sqlite.Store, home Home, version string, cursorSecret []byte, logger *slog.Logger) composition {
	return composeOver(store, store, thisMachine(), localfs.NewSource(version), home, version, cursorSecret, logger)
}

// newCursorSecret is a cursor secret of this process, drawn once for a
// composition: the cursors its services issue hold while the process
// serves the record.
func newCursorSecret() []byte {
	secret := make([]byte, storage.MinCursorSecret)
	rand.Read(secret)
	return secret
}

// composeOver is compose with the service and the refresher reading
// their storage through repository, which reads store, and machine, and
// exploration listing a Filesystem's folders live through children, nil
// for none. The storage and explore services are both given
// cursorSecret, so that the server takes the cursors of each.
func composeOver(store *sqlite.Store, repository serviceRecord, machine storage.Machine, children storage.FilesystemChildrenSource, home Home, version string, cursorSecret []byte, logger *slog.Logger) composition {
	files := listingFiles{home: listingRoot(home)}
	store.SetListingHome(string(files.home))
	reads := newListingReads(store, string(home))
	bucketChildren := reads.listingSource
	bucketChildren.inventories.setLogger(logger)
	service, err := storage.New(repository, machine, storage.Readers{
		Figures:      reads,
		ListingFiles: files,
		Locations:    storage.ProviderLocations,
	}, cursorSecret, nil, nil)
	if err != nil {
		panic(err) // a composition of this package states all New requires
	}
	explorer, err := explore.New(repository, explore.Readers{
		Children: children,
		Roots:    machine.Markers,
		Buckets:  reads,
		Usages:   reads,
	}, cursorSecret, nil)
	if err != nil {
		panic(err) // a composition of this package gives a whole cursor secret
	}

	resolver := newRefreshObserverResolver(version, bucketChildren.inventories, resolverOptions{limits: reads.limits()})
	refresher := storage.NewRefresher(currentKeeping{repository}, resolver, service, nil)

	return composition{
		store:          store,
		home:           home,
		listingFiles:   files,
		bucketChildren: bucketChildren,
		liveReads:      reads.liveReads,
		limits:         reads.limits(),
		service:        service,
		explore:        explorer,
		resolver:       resolver,
		refresher:      refresher,
	}
}

// serviceRecord is the record as a composition's service and refresher
// read it.
type serviceRecord interface {
	storage.Repository
	storage.RefreshRepository
}

// reads is what the composition's service reads storages through.
func (record composition) reads() listingReads {
	return listingReads{listingSource: record.bucketChildren, liveReads: record.liveReads}
}

// listingReads is what a service reads storages through
// (storage.Readers.Figures, and explore.Readers.Buckets and Usages):
// inventories and a Bucket's children through the listing source, and
// what a storage holds now through the live reads.
type listingReads struct {
	*listingSource
	*liveReads
}

// newListingReads builds the listing source over handles and the live
// reads of the record in recordHome, which share one listingLimits.
func newListingReads(handles storage.InventoryRepository, recordHome string) listingReads {
	reads := listingReads{listingSource: newListingSource(handles), liveReads: newLiveReads(recordHome)}
	limits := &listingLimits{}
	reads.listingSource.limits, reads.liveReads.limits = limits, limits
	if reads.listingSource.inventories != nil {
		reads.listingSource.inventories.limits = limits
	}
	return reads
}

// limits are the listingLimits the reads share.
func (reads listingReads) limits() *listingLimits {
	return reads.listingSource.limits
}

// setOpenLive makes both open a Bucket's live lister with open.
func (reads listingReads) setOpenLive(open func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error)) {
	reads.listingSource.openLive = open
	reads.liveReads.openLive = open
}

// backend is the v1 server's backend over the composition: its store,
// service and refresher, which also takes a path's first observation;
// its home, as the record's home; this machine's mount table, read only
// when asked for; Varve's own folders, registered when a Filesystem added
// holds the home; and the removal of what the lister wrote for an
// inventory deleted or a storage removed, by the composition's one
// remover.
func (record composition) backend() server.Backend {
	home := record.home
	root := record.listingFiles.home
	lister := newInventoryLister(record.store, record.service, record.refresher, home, root, record.limits)

	return server.Backend{
		Service:     record.service,
		Explore:     record.explore,
		Store:       record.store,
		Observer:    record.refresher,
		Refresher:   record.refresher,
		Home:        string(home),
		ListingHome: string(root),
		Mounts:      mounts.Read,

		FilesystemAdded:  newOwnFolders(home, record.service, nil).FilesystemAdded,
		Inventories:      storage.NewInventoryImporter(record.store, importListings{limits: record.limits}, record.refresher, home.InventoriesDirectory(), nil, nil),
		Lister:           lister,
		InventoryDeleter: storage.NewInventoryDeleter(record.store, lister, record.listingFiles, string(home)),
	}
}

// closeAfterListings closes the backend within one deadline,
// listingStopAllowance and listingSettleAllowance from its call: first the
// lister, which stops and settles every listing it carries, then the
// record (closeRecord). It returns by the deadline. A listing not settled
// by then is reported in the error and settled by the next reader once
// its lister has exited; a record still closing then is reported, and its
// close goes on.
func closeAfterListings(backend server.Backend, closeRecord func() error) func() error {
	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), listingStopAllowance+listingSettleAllowance)
		defer cancel()

		listingsErr := backend.Lister.Close(ctx)
		recordErr := closeWithin(ctx, func() error {
			if listingsErr != nil {
				// The caller's deadline expired. Keep the record available
				// until the remaining workers finish settlement.
				_ = backend.Lister.Close(context.Background())
			}
			return closeRecord()
		})
		return errors.Join(listingsErr, recordErr)
	}
}

// closeWithin is what closeRecord reports, or, once ctx ends first, an
// error saying that the record is still closing.
func closeWithin(ctx context.Context, closeRecord func() error) error {
	closed := make(chan error, 1)
	go func() { closed <- closeRecord() }()

	select {
	case err := <-closed:
		return err
	case <-ctx.Done():
	}

	select {
	case err := <-closed:
		return err
	default:
		return fmt.Errorf("close the record: still closing: %w", context.Cause(ctx))
	}
}

// close closes the Bucket children and then the store.
func (record composition) close() error {
	return errors.Join(record.bucketChildren.Close(), record.store.Close())
}
