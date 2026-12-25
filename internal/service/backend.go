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
	"time"

	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/listingrun"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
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
// composes the v1 server's backend over it, for a command that is its own
// server (ownClient). The caller calls the function returned once, on every
// path out; it closes the record.
func OpenBackend(ctx context.Context, home Home, version string) (server.Backend, func() error, error) {
	record, backend, closeRecord, err := openComposition(ctx, home, version, newCursorSecret())
	if err == nil {
		record.service.SetPlacement(ownClient)
	}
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
		record.service.SetPlacement(ownClient)
		settling := newSettlingStore(store, home.DatabasePath())
		backend := record.backend()
		refresher := storage.NewRefresher(settling, record.resolver, record.service, nil)
		backend.Lister = newInventoryLister(settling, record.service, refresher, home, record.listingHome, record.runner)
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
	store       *sqlite.Store
	home        Home
	listingHome Home
	runner      listingrun.Runner
	reads       listingread.Reads
	service     *storage.Service
	explore     *explore.Service
	resolver    storage.RefreshResolver
	refresher   *storage.Refresher
	dropOffs    *dropoff.DropOffs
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
	return composeOver(store, store, thisMachine(), localfs.NewSource(version), home, version, cursorSecret, listingread.Options{Logger: logger})
}

// dropOffOffers are the kinds of drop-off that varve serve, varve ui and a
// command with no server offer
// (api/v1/spec/api/schemas/Server.md#drop_offs).
var dropOffOffers = []dropoff.Offer{
	{Kind: dropoff.Upload, MaxBytes: dropoff.UploadMaxBytes},
	{Kind: dropoff.ServerFolder, MaxBytes: 64 << 30},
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
// their storage through repository, which reads store, and machine,
// exploration listing a Filesystem's folders live through children, nil
// for none, and the listing reads built with options, whose record home is
// home's. The storage and explore services are both given cursorSecret, so
// that the server takes the cursors of each. Drop-offs are kept under the
// home the lister writes to (listingRoot).
func composeOver(store *sqlite.Store, repository serviceRecord, machine storage.Machine, children storage.FilesystemChildrenSource, home Home, version string, cursorSecret []byte, options listingread.Options) composition {
	root := listingRoot(home)
	store.SetListingHome(string(root))
	options.RecordHome = string(home)
	var service *storage.Service // Set below, before anything is read.
	options.CheckRemote = func(ctx context.Context, location string) error { return service.CheckListingRead(ctx, location) }
	reads := listingread.New(store, options)
	runner := newListingRunner(root, store, reads)
	var err error
	service, err = storage.New(repository, machine, storage.Readers{
		Figures:      reads,
		ListingFiles: runner.Files(),
		Locations:    storage.ProviderLocations,
	}, cursorSecret, nil, nil)
	if err != nil {
		panic(err) // a composition of this package states all New requires
	}
	explorer, err := explore.New(repository, explore.Readers{
		Children:  children,
		Roots:     machine.Markers,
		Buckets:   reads,
		Usages:    reads,
		Placement: service.Placement,
	}, cursorSecret, nil)
	if err != nil {
		panic(err) // a composition of this package states all New requires
	}

	resolver := reads.Resolver(version)
	refresher := storage.NewRefresher(currentKeeping{repository}, resolver, service, nil)

	return composition{
		store:       store,
		home:        home,
		listingHome: root,
		runner:      runner,
		reads:       reads,
		service:     service,
		explore:     explorer,
		resolver:    resolver,
		refresher:   refresher,
		dropOffs: dropoff.New(dropoff.Options{
			Folder: filepath.Join(string(root), dropoff.FolderName),
			Offers: dropOffOffers,
			Now:    time.Now,
			Over:   dropoff.OverByRecord(store),
		}),
	}
}

// serviceRecord is the record as a composition's service and refresher
// read it.
type serviceRecord interface {
	storage.Repository
	storage.RefreshRepository
}

// backend is the v1 server's backend over the composition. Its refresher
// also takes a path's first observation, and its mount table is read only
// when asked for. Varve's own folders are registered when a Filesystem
// added holds the home. A received listing is kept below the lister's root.
// One remover removes what Varve wrote for an inventory deleted or a
// storage removed.
func (record composition) backend() server.Backend {
	home := record.home
	root := record.listingHome
	lister := newInventoryLister(record.store, record.service, record.refresher, home, root, record.runner)
	importer := storage.NewInventoryImporter(record.store, record.reads.Importer(), record.refresher, nil, nil)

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
		Receiver:         storage.NewInventoryReceiver(importer, record.store, record.reads.Inbox(string(root), inventoriesDirectoryName), record.runner.Files(), string(root), string(home)),
		DropOffs:         record.dropOffs,
		Lister:           lister,
		InventoryDeleter: storage.NewInventoryDeleter(record.store, lister, record.runner.Files(), string(home)),
	}
}

// newInventoryLister composes the lister of the record of home. runner
// writes its files from root, that home as it was resolved when the backend
// was composed (listingRoot). refresher puts each listing of a whole
// storage that completes in use, reading it from its folder under root,
// below which the read follows no link. The root of each listing of a
// Filesystem it starts is checked first (rootCheck).
func newInventoryLister(store storage.InventoryListStore, support storage.ListingSupport, refresher *storage.Refresher, home, root Home, runner listingrun.Runner) *storage.InventoryLister {
	own, valid := ownHome(home)
	lister := storage.NewInventoryLister(store, support, runner.Files(), runner, own, valid)

	// A root check produces no observation, so its source has no producer
	// version.
	roots := rootCheck{roots: localfs.NewSource("")}
	return lister.PuttingInUse(refresher, string(root)).CheckingSource(roots)
}

// newListingRunner is the runner of the record's listings, written from
// root, with bindings and reads: this executable started again as the
// listing child, in this process's whole environment, which swathlist
// filters (swathlist.Command), within listingStopAllowance.
func newListingRunner(root Home, bindings listingrun.Bindings, reads listingread.Reads) listingrun.Runner {
	runner, err := listingrun.New(listingrun.Options{
		Home:          string(root),
		Bindings:      bindings,
		Reads:         reads,
		Program:       thisExecutable,
		Arguments:     []string{swathlist.ChildArgument},
		Environment:   os.Environ,
		StopAllowance: listingStopAllowance,
	})
	if err != nil {
		panic(err) // listingStopAllowance is positive
	}
	return runner
}

// thisExecutable is this executable's path, which varve starts again as
// a listing child (cmd/varve, swathlist.RunChild). It is resolved for each
// attempt (listingrun.Options.Program), and an error fails that attempt
// alone.
func thisExecutable() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate this executable: %w", err)
	}
	return executable, nil
}

// listingStopAllowance is how long a lister asked to stop (SIGTERM) has
// to exit before it is killed (listingrun.Options.StopAllowance). It
// bounds how long an inventory stays canceling in a process that lives:
// the listing is then settled from what the lister left. A lister whose
// carrier has died exits once it has passed too (swathlist.FollowCarrier).
// A variable so that a test can shorten it.
var listingStopAllowance = 10 * time.Second

// listingSettleAllowance is how long closing the record waits, beyond
// listingStopAllowance, for its stopped listings to be reaped and settled
// (closeAfterListings). A variable so that a test can shorten it.
var listingSettleAllowance = 5 * time.Second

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

// close ends the drop-offs' cleanup and closes the reads and then the store.
func (record composition) close() error {
	record.dropOffs.Close()
	return errors.Join(record.reads.Close(), record.store.Close())
}
