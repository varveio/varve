// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package compose

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/listingrun"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
)

// Config describes how Build wires Varve's domain services over a store.
// Host-specific dependencies (store, machine, homes, runner options, clock,
// cursor secret, and decorators) are passed in; Build constructs the shared
// service graph once.
type Config struct {
	// Store is the record store. Required.
	Store Store

	// ServiceStore, when non-nil, overrides Store for storage.Service.
	ServiceStore storage.Repository

	// ExploreStore, when non-nil, overrides Store (and LiveListingOff) for
	// explore.Service.
	ExploreStore explore.Store

	// RefreshStore, when non-nil, overrides Store (and LiveListingOff) for
	// storage.Refresher and Observer.
	RefreshStore storage.RefreshRepository

	// LiveListingOff, when non-nil, wraps Store in LiveListingOff for
	// explore.Service, storage.Refresher, and Observer (unless overridden by
	// ExploreStore or RefreshStore). storage.Service and server.Backend.Store
	// keep the underlying store so metadata updates and storage reads see the
	// stored LiveListing value.
	LiveListingOff *LiveListingPolicy

	// WrapRefreshStore, when non-nil, wraps the RefreshRepository passed to
	// storage.NewRefresher and Observer (for example, to update swath's
	// CURRENT pointer after publishing a version).
	WrapRefreshStore func(storage.RefreshRepository) storage.RefreshRepository

	// Machine is what storage.Service and explore.Service read of the host
	// machine. Machine.Hostname is required (os.Hostname or
	// storage.NoHostname).
	Machine storage.Machine

	// Locations looks up a new Bucket's location (storage.ProviderLocations
	// or storage.NoLocationLookup). Required.
	Locations storage.BucketLocationReader

	// Children lists a local Filesystem's folders live for explore.Service;
	// nil disables live local Filesystem folder listing.
	Children storage.FilesystemChildrenSource

	// Placement, when non-nil, sets the initial placement on storage.Service
	// before explore.Service is constructed.
	Placement *storage.Placement

	// ScanFileLimit, when non-nil, sets the maximum number of files at or
	// under a Bucket path that a summary reads on request, a registration
	// reads of a holder path, or putting an inventory in use measures
	// directly (storage.Limits.ScanFileLimit).
	ScanFileLimit *int64

	// RecordHome is the record's home on the server's machine, reported by
	// getRecord and passed to receiver and deleter. Leave empty when NoHome
	// is true.
	RecordHome string

	// NoHome reports home_path as null and hides host paths in inventory
	// locations (server.Backend.NoHome).
	NoHome bool

	// ListingHome is the resolved root directory under which managed and
	// received listings and drop-offs are kept. When ListingHomeFolder is set,
	// ListingHome is still used for metadata, path formatting (such as
	// server.Backend.ListingHome, inventory location records, and ServerFolder
	// DropOff.PutAt paths), and mapping recorded inventory locations back to
	// relative paths below ListingHomeFolder.
	ListingHome string

	// ListingHomeFolder, when non-nil, is the already-open folder handle for
	// ListingHome. It must hold a backing root handle (opened via
	// localfs.OpenFolder, localfs.OpenUnlinkedFolder, or localfs.FolderOf —
	// for example, localfs.OpenChildRoot followed by localfs.FolderOf for a
	// child directory); passing a child opened with (*localfs.Folder).Folder
	// fails Build with localfs.ErrNoRoot.
	//
	// When set, Build anchors DropOffs, Inbox, Runner (workspaces and
	// InventoryStoredBytes), ListingFiles removals, and Reads (recorded
	// managed/received dataset reads and version locks under ListingHome) to
	// ListingHomeFolder so they do not reopen ListingHome by string path.
	// ListingHome must match the resolved string the store records managed and
	// received inventory locations under; otherwise managed reads fail closed
	// as missing datasets rather than falling back to string paths.
	//
	// Operations that still resolve paths by string when invoked:
	//   - Swath's range-version writers (refresh.Prepare and refresh.ApplyPatch),
	//     whose upstream API writes to DatasetDir by string path (so if the
	//     parent directory is swapped, version locks stay on ListingHomeFolder
	//     while those writes follow the string path).
	//   - ServerFolder DropOff.PutAt paths handed to clients.
	//   - External unmanaged local imported listings outside ListingHome.
	//
	// The caller owns ListingHomeFolder, must keep it open until after
	// Lister.Close (if any) and Composition.Close return, and is responsible
	// for closing it.
	ListingHomeFolder *localfs.Folder

	// InventoriesDir is the subdirectory under ListingHome for inventories.
	// Defaults to DefaultInventoriesDir when empty.
	InventoriesDir string

	// Version is the producer/server version passed to Reads.Resolver.
	Version string

	// CursorSecret authenticates cursors across storage.Service and
	// explore.Service (at least storage.MinCursorSecret bytes). Required.
	CursorSecret []byte

	// Now is the clock for services and drop-offs; nil uses time.Now.
	Now func() time.Time

	// Random is the entropy source for storage.Service and the importer;
	// nil uses crypto/rand.Reader.
	Random io.Reader

	// ListingReads configures listingread.New. RecordHome defaults to
	// Config.RecordHome when empty. CheckRemote defaults to
	// service.CheckListingRead when nil and !LocalOnly.
	ListingReads listingread.Options

	// ObserverRefuseLive, when non-nil, builds Composition.Observer as a
	// separate refresher whose resolver refuses live reads with this error
	// while still observing from the inventory in use. When nil, Observer is
	// Refresher.
	ObserverRefuseLive error

	// Runner, when non-nil, constructs a listingrun.Runner and enables
	// Lister, Importer, Inbox, Receiver, and InventoryDeleter. Home,
	// Bindings, and Reads default to Config.ListingHome, Config.Store, and
	// the composed listingread.Reads.
	Runner *listingrun.Options

	// WrapRunner, when non-nil, wraps the constructed listingrun.Runner
	// before passing it to storage.NewInventoryLister.
	WrapRunner func(listingrun.Runner) storage.ListingRunner

	// ListStore, when non-nil, overrides Store for storage.NewInventoryLister.
	ListStore storage.InventoryListStore

	// OwnHome and OwnHomeValid configure Varve's own-folder registration on
	// the lister.
	OwnHome      storage.OwnHome
	OwnHomeValid bool

	// ListingSource, when non-nil, checks a Filesystem source before a
	// listing starts (InventoryLister.CheckingSource).
	ListingSource storage.ListingSource

	// ListerLogger, when non-nil, sets the lister's logger
	// (InventoryLister.LoggingTo).
	ListerLogger *slog.Logger

	// ReceiveStore, when non-nil, overrides Store for
	// storage.NewInventoryReceiver.
	ReceiveStore storage.InventoryReceiveStore

	// DropOffOffers, when non-empty, constructs DropOffs under ListingHome
	// backed by dropoff.OverByRecord(Store).
	DropOffOffers []dropoff.Offer

	// DropOffLogger, when non-nil, sets the drop-offs' logger
	// (DropOffs.LoggingTo).
	DropOffLogger *slog.Logger

	// Name is the server name reported by getRecord (server.Backend.Name).
	Name string

	// Features overrides the features reported by getRecord
	// (server.Backend.Features).
	Features []string

	// Mounts reads the host mount table (server.Backend.Mounts).
	Mounts func(context.Context) ([]mounts.Entry, error)

	// FilesystemAdded, when non-nil, is called with the composed
	// *storage.Service to build server.Backend.FilesystemAdded.
	FilesystemAdded func(*storage.Service) func(context.Context, extid.StorageID)

	// ToolAvailable probes whether an external CLI tool (such as duckdb) is
	// installed on the server host for report conversions and listReportFormats.
	ToolAvailable func(name string) bool
}

// Composition holds the composed Varve domain services over one store.
// Call Close when finished reading listings and drop-offs; callers that run
// listings stop Lister.Close(ctx) before Close, and close Store themselves.
type Composition struct {
	Store            Store
	RecordHome       string
	NoHome           bool
	ListingHome      string
	Name             string
	Features         []string
	Mounts           func(context.Context) ([]mounts.Entry, error)
	FilesystemAdded  func(context.Context, extid.StorageID)
	ToolAvailable    func(name string) bool
	Reads            listingread.Reads
	Runner           listingrun.Runner
	Service          *storage.Service
	Explore          *explore.Service
	Resolver         storage.RefreshResolver
	Refresher        *storage.Refresher
	Observer         *storage.Refresher
	Lister           *storage.InventoryLister
	Importer         *storage.InventoryImporter
	Inbox            storage.ListingInbox
	Receiver         *storage.InventoryReceiver
	DropOffs         *dropoff.DropOffs
	InventoryDeleter *storage.InventoryDeleter
}

// Build composes Varve's domain services over cfg.Store. On error, Build
// closes any resources it opened before returning.
func Build(cfg Config) (*Composition, error) {
	if cfg.Store == nil {
		return nil, errors.New("compose: Store is required")
	}
	if cfg.ListingHomeFolder != nil && !cfg.ListingHomeFolder.HasRoot() {
		return nil, fmt.Errorf("compose: Config.ListingHomeFolder: %w (open with localfs.OpenFolder, localfs.OpenUnlinkedFolder, or localfs.FolderOf)", localfs.ErrNoRoot)
	}
	if cfg.ListingReads.ListingHomeFolder != nil && !cfg.ListingReads.ListingHomeFolder.HasRoot() {
		return nil, fmt.Errorf("compose: Config.ListingReads.ListingHomeFolder: %w (open with localfs.OpenFolder, localfs.OpenUnlinkedFolder, or localfs.FolderOf)", localfs.ErrNoRoot)
	}

	readOpts := cfg.ListingReads
	if readOpts.CursorSecret != nil && len(readOpts.CursorSecret) < storage.MinCursorSecret {
		return nil, fmt.Errorf("compose: listingread cursor secret has %d bytes, fewer than %d", len(readOpts.CursorSecret), storage.MinCursorSecret)
	}
	if readOpts.RecordHome == "" {
		readOpts.RecordHome = cfg.RecordHome
	}
	if readOpts.ListingHome == "" {
		readOpts.ListingHome = cfg.ListingHome
	}
	if readOpts.ListingHomeFolder == nil {
		readOpts.ListingHomeFolder = cfg.ListingHomeFolder
	}

	var svc *storage.Service // Set below, before anything is read.
	if readOpts.CheckRemote == nil && !readOpts.LocalOnly {
		readOpts.CheckRemote = func(ctx context.Context, location string) error {
			return svc.CheckListingRead(ctx, location)
		}
	}

	reads := listingread.New(cfg.Store, readOpts)
	closeOnErr := func(err error) (*Composition, error) {
		return nil, errors.Join(err, reads.Close())
	}

	var (
		runner       listingrun.Runner
		listingFiles storage.ListingFilesRemover
	)
	if cfg.Runner != nil {
		runOpts := *cfg.Runner
		if runOpts.Home == "" {
			runOpts.Home = cfg.ListingHome
		}
		if runOpts.HomeFolder == nil {
			runOpts.HomeFolder = cfg.ListingHomeFolder
		}
		if runOpts.Bindings == nil {
			runOpts.Bindings = cfg.Store
		}
		runOpts.Reads = reads
		var err error
		runner, err = listingrun.New(runOpts)
		if err != nil {
			return closeOnErr(fmt.Errorf("compose listing runner: %w", err))
		}
		listingFiles = runner.Files()
	}

	serviceStore := cfg.ServiceStore
	if serviceStore == nil {
		serviceStore = cfg.Store
	}
	var err error
	svc, err = storage.NewWithLimits(serviceStore, cfg.Machine, storage.Readers{
		Figures:      reads,
		ListingFiles: listingFiles,
		Locations:    cfg.Locations,
	}, storage.Limits{ScanFileLimit: cfg.ScanFileLimit}, cfg.CursorSecret, cfg.Now, cfg.Random)
	if err != nil {
		return closeOnErr(fmt.Errorf("compose storage service: %w", err))
	}
	if cfg.Placement != nil {
		svc.SetPlacement(*cfg.Placement)
	}

	var liveOff *LiveListingOff
	if cfg.LiveListingOff != nil {
		var placement func() storage.Placement
		if cfg.LiveListingOff.KeepClientBuckets {
			placement = svc.Placement
		}
		wrapped := LiveListingOff{
			Record:      cfg.Store,
			Filesystems: cfg.LiveListingOff.Filesystems,
			Buckets:     cfg.LiveListingOff.Buckets,
			Placement:   placement,
		}
		liveOff = &wrapped
	}

	exploreStore := cfg.ExploreStore
	if exploreStore == nil {
		if liveOff != nil {
			exploreStore = *liveOff
		} else {
			exploreStore = serviceStore
		}
	}
	explorer, err := explore.New(exploreStore, explore.Readers{
		Children:      cfg.Children,
		Roots:         cfg.Machine.Markers,
		Buckets:       reads,
		Usages:        reads,
		Placement:     svc.Placement,
		ScanFileLimit: cfg.ScanFileLimit,
	}, cfg.CursorSecret, cfg.Now)
	if err != nil {
		return closeOnErr(fmt.Errorf("compose explore service: %w", err))
	}

	refreshStore := cfg.RefreshStore
	if refreshStore == nil {
		if liveOff != nil {
			refreshStore = *liveOff
		} else {
			refreshStore = cfg.Store
		}
	}
	if cfg.WrapRefreshStore != nil {
		refreshStore = cfg.WrapRefreshStore(refreshStore)
	}

	resolver := reads.Resolver(cfg.Version)
	refresher := storage.NewRefresher(refreshStore, resolver, svc, cfg.Now)
	observer := refresher
	if cfg.ObserverRefuseLive != nil {
		observer = storage.NewRefresher(refreshStore, RefuseLiveResolver(resolver, cfg.ObserverRefuseLive), svc, cfg.Now)
	}

	comp := &Composition{
		Store:         cfg.Store,
		RecordHome:    cfg.RecordHome,
		NoHome:        cfg.NoHome,
		ListingHome:   cfg.ListingHome,
		Name:          cfg.Name,
		Features:      slices.Clone(cfg.Features),
		Mounts:        cfg.Mounts,
		ToolAvailable: cfg.ToolAvailable,
		Reads:         reads,
		Runner:        runner,
		Service:       svc,
		Explore:       explorer,
		Resolver:      resolver,
		Refresher:     refresher,
		Observer:      observer,
	}
	if cfg.FilesystemAdded != nil {
		comp.FilesystemAdded = cfg.FilesystemAdded(svc)
	}

	if cfg.Runner != nil {
		listStore := cfg.ListStore
		if listStore == nil {
			listStore = cfg.Store
		}
		listingRunner := storage.ListingRunner(runner)
		if cfg.WrapRunner != nil {
			listingRunner = cfg.WrapRunner(runner)
		}
		lister := storage.NewInventoryLister(listStore, svc, runner.Files(), listingRunner, cfg.OwnHome, cfg.OwnHomeValid).
			PuttingInUse(refresher, cfg.ListingHome).
			Analyzing(svc).
			WithClock(cfg.Now)
		if cfg.ListingSource != nil {
			lister = lister.CheckingSource(cfg.ListingSource)
		}
		if cfg.ListerLogger != nil {
			lister = lister.LoggingTo(cfg.ListerLogger)
		}
		if cfg.ToolAvailable != nil {
			lister = lister.CheckingTools(cfg.ToolAvailable)
		}

		importer := storage.NewInventoryImporter(cfg.Store, reads.Importer(), refresher, cfg.Now, cfg.Random)
		invDir := cfg.InventoriesDir
		if invDir == "" {
			invDir = DefaultInventoriesDir
		}
		var inbox storage.ListingInbox
		if cfg.ListingHomeFolder != nil {
			inbox = reads.InboxIn(cfg.ListingHomeFolder, invDir)
		} else {
			inbox = reads.Inbox(cfg.ListingHome, invDir)
		}
		lister = lister.SettlingCommits(inbox)
		receiveStore := cfg.ReceiveStore
		if receiveStore == nil {
			receiveStore = cfg.Store
		}
		receiver := storage.NewInventoryReceiver(importer, receiveStore, inbox, runner.Files(), lister, cfg.ListingHome, cfg.RecordHome)
		deleter := storage.NewInventoryDeleter(cfg.Store, lister, runner.Files(), cfg.RecordHome)

		comp.Lister = lister
		comp.Importer = importer
		comp.Inbox = inbox
		comp.Receiver = receiver
		comp.InventoryDeleter = deleter
	}

	if len(cfg.DropOffOffers) > 0 {
		now := cfg.Now
		if now == nil {
			now = time.Now
		}
		drops := dropoff.New(dropoff.Options{
			Folder: filepath.Join(cfg.ListingHome, dropoff.FolderName),
			Home:   cfg.ListingHomeFolder,
			Offers: slices.Clone(cfg.DropOffOffers),
			Now:    now,
			Over:   dropoff.OverByRecord(cfg.Store),
		})
		if cfg.DropOffLogger != nil {
			drops.LoggingTo(cfg.DropOffLogger)
		}
		comp.DropOffs = drops
	}

	return comp, nil
}

// Backend returns the v1 server.Backend wired to this composition.
func (c *Composition) Backend() server.Backend {
	backend := server.Backend{
		Service:         c.Service,
		Explore:         c.Explore,
		Store:           c.Store,
		Observer:        c.Observer,
		Refresher:       c.Refresher,
		Home:            c.RecordHome,
		NoHome:          c.NoHome,
		Name:            c.Name,
		Features:        slices.Clone(c.Features),
		ListingHome:     c.ListingHome,
		Mounts:          c.Mounts,
		FilesystemAdded: c.FilesystemAdded,
		ToolAvailable:   c.ToolAvailable,
	}
	if c.Receiver != nil {
		backend.Receiver = c.Receiver
	}
	if c.DropOffs != nil {
		backend.DropOffs = c.DropOffs
	}
	if c.Lister != nil {
		backend.Lister = c.Lister
	}
	if c.InventoryDeleter != nil {
		backend.InventoryDeleter = c.InventoryDeleter
	}
	return backend
}

// ReadOnlyBackend returns a read-only server.Backend over this composition,
// leaving all writers, listers, drop-offs, and refreshers unset so the HTTP
// handler refuses every write and live storage read.
func (c *Composition) ReadOnlyBackend(build server.BuildStamp, recordVersion func(context.Context) (int64, error)) server.Backend {
	return server.Backend{
		Build:         build,
		ReadOnly:      true,
		Service:       c.Service,
		Explore:       c.Explore,
		Store:         c.Store,
		RecordVersion: recordVersion,
		Home:          c.RecordHome,
		NoHome:        c.NoHome,
		Name:          c.Name,
		Features:      slices.Clone(c.Features),
		ListingHome:   c.ListingHome,
		ToolAvailable: c.ToolAvailable,
	}
}

// Close ends drop-off cleanup and closes the composition's listing reads.
// It does not stop running listings (callers stop Lister.Close(ctx) first
// with their own deadline) and does not close Store or Config.ListingHomeFolder,
// whose lifetimes belong to the host.
func (c *Composition) Close() error {
	if c == nil {
		return nil
	}
	if c.DropOffs != nil {
		c.DropOffs.Close()
	}
	return c.Reads.Close()
}
