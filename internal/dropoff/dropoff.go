// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package dropoff manages temporary drop-off folders where clients stage
// listing files before committing an inventory. Upcoming changes wire this
// package into the Varve server.
//
// All state lives in one folder, so every process serving that folder honors
// the same handles and enforces the same limits using files and advisory locks.
// Writes are ordered so drop-offs survive process crashes and restarts via the
// operating system cache. Drop-offs are not fsynced for power-loss durability;
// after a power loss, a client reserves a new drop-off and sends files again,
// while any already-committed inventory remains durable in the record.
//
// The folder layout is:
//
//	lock                     held for each short decision about the folder.
//	receiving-N.lock         held while a file is received, in one of N turns.
//	receiving-N.target       which file that is, when it belongs to a drop-off.
//	receiving-N.part         its bytes; size is reserved before writing.
//	committing-N.lock        held while a listing is committed, in one of N turns.
//	committing-N.bytes       how many bytes the commit copy reserves.
//	STORAGE-ID/NAME/state    the kind, origin, byte bound, and expiry.
//	STORAGE-ID/NAME/ended    the same file once the drop-off is over.
//	STORAGE-ID/NAME/used     file count and byte total for Upload drop-offs.
//	STORAGE-ID/NAME/lock     held shared by uploads, exclusive by a commit.
//	STORAGE-ID/NAME/recording
//	                         created just before a commit writes the inventory.
//	STORAGE-ID/NAME/files/   the staged listing files.
//
// NAME is derived from the handle's digest so no path exposes a handle. A
// drop-off with a recording file that no commit holds is over: its commit
// stopped mid-record and may have written an inventory.
//
// A drop-off without a state file waits to be removed. Its bytes continue to
// count against limits until its files are deleted.
//
// No link is followed below the drop-offs folder. The host supplies the parent
// path, which may contain links, and all operations below it use held
// localfs.Folder descriptors.
package dropoff

import (
	"context"
	"errors"
	"log/slog"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
)

// Kind identifies how a listing's files reach a drop-off.
type Kind string

const (
	// Upload is a drop-off whose files the server receives via DropOffs.Put.
	Upload Kind = "upload"

	// ServerFolder is a drop-off whose files the client writes directly.
	ServerFolder Kind = "server_folder"
)

// Offer describes a drop-off kind a host offers and its combined byte limit.
type Offer struct {
	Kind     Kind
	MaxBytes int64
}

// UploadMaxBytes is the default combined byte limit offered for Upload
// drop-offs. A host may offer a different bound.
const UploadMaxBytes int64 = 1 << 30

// FolderName is the standard name of the drop-offs folder inside Varve's
// record home. Options.Folder does not default to it.
const FolderName = "drop-offs"

// CleanupInterval is how long a running server waits between periodic calls to
// DropOffs.Clean. The host drives the schedule; DropOffs holds no background
// timer.
const CleanupInterval = 10 * time.Minute

// limits bound drop-offs across every process serving the folder.
type limits struct {
	OpenOfStorage int           // open drop-offs per storage
	Open          int           // open drop-offs in total
	Files         int           // files in one Upload drop-off
	HeldBytes     int64         // bytes held across uploads and commit copies
	Receiving     int           // concurrent file receptions
	Committing    int           // concurrent commits
	Step          int           // chunk reservation step for uploads
	Life          time.Duration // reservation lifetime
	LockWait      time.Duration // maximum wait for the folder lock
}

// contractLimits are the default production limits for drop-offs and commits.
var contractLimits = limits{
	OpenOfStorage: 64,
	Open:          256,
	Files:         100_001,
	HeldBytes:     128 << 30,
	Receiving:     2,
	Committing:    2,
	Step:          16 << 20,
	Life:          24 * time.Hour,
	LockWait:      10 * time.Second,
}

// Options configure DropOffs. Offers, Now, Over, and either Folder or Home are
// required.
type Options struct {
	// Folder is the absolute path of the dedicated drop-offs folder. The first
	// reservation creates it inside an existing parent directory. When Home is
	// set, Folder's base name names the drop-offs folder inside Home (defaulting
	// to FolderName when Folder is empty), and Folder is used only to format
	// ServerFolder DropOff.PutAt paths; disk operations use Home without
	// reopening Folder's parent by path.
	Folder string

	// Home, when non-nil, is the already-open parent folder containing the
	// drop-offs folder. DropOffs uses Home for every disk operation (Reserve,
	// Put, Open, TakeTurn, CommitTurn, Clean, RemoveStorage, and background
	// cleanups) without reopening the parent directory by path. Any open
	// *localfs.Folder is accepted (unlike compose.Config.ListingHomeFolder,
	// DropOffs does not require HasRoot).
	//
	// The caller owns Home, must keep it open until after DropOffs.Close
	// returns, and is responsible for closing Home.
	Home *localfs.Folder

	// Offers lists the drop-off kinds a client may reserve, each at most once.
	Offers []Offer

	// Now returns the current time for handle expiration.
	Now func() time.Time

	// Over reports whether the record no longer needs an open drop-off for
	// storage: either a commit with commitKey completed its inventory, or the
	// storage no longer exists. OverByRecord adapts a record store.
	Over func(ctx context.Context, storage extid.StorageID, commitKey string) (bool, error)
}

// CommittedInventories is the record query that OverByRecord requires.
type CommittedInventories interface {
	// FindCommittedInventory returns the inventory recorded by commitKey for id
	// and whether one exists. It returns an error matching
	// storage.ErrStorageNotFound only when the storage is absent.
	FindCommittedInventory(ctx context.Context, id extid.StorageID, commitKey string) (storage.InventoryRecord, bool, error)
}

// OverByRecord builds Options.Over backed by record. A drop-off is over when
// record has a completed inventory for commitKey or returns
// storage.ErrStorageNotFound. One whose commit is on its way is not, as it can
// still fail and be made again. Any other error is returned and the drop-off is
// kept.
//
// record must be the current primary record for this drop-offs folder; a stale
// replica could report ErrStorageNotFound for a live storage and cause staged
// files to be removed before commit.
func OverByRecord(record CommittedInventories) func(ctx context.Context, id extid.StorageID, commitKey string) (bool, error) {
	return func(ctx context.Context, id extid.StorageID, commitKey string) (bool, error) {
		inventory, found, err := record.FindCommittedInventory(ctx, id, commitKey)
		if errors.Is(err, storage.ErrStorageNotFound) {
			return true, nil
		}
		return found && inventory.Status == storage.InventoryCompleted, err
	}
}

// DropOffs manages the drop-offs stored in one folder.
type DropOffs struct {
	options Options
	limits  limits
	logger  *slog.Logger

	// background cancels asynchronous cleanups on Close.
	background context.Context
	stop       context.CancelFunc
	cleanups   sync.WaitGroup

	mu       sync.Mutex // guards the three fields below
	cleaning bool       // an asynchronous cleanup is running
	wanted   bool       // another cleanup was requested while cleaning
	closed   bool
}

// New constructs DropOffs for options.Folder without touching disk. Call Close
// when finished serving drop-offs.
func New(options Options) *DropOffs {
	return newLimited(options, contractLimits)
}

func newLimited(options Options, is limits) *DropOffs {
	background, stop := context.WithCancel(context.Background())
	return &DropOffs{options: options, limits: is, logger: slog.New(slog.DiscardHandler), background: background, stop: stop}
}

// LoggingTo sets the logger used for background cleanup failures. Call it
// before serving requests.
func (drops *DropOffs) LoggingTo(logger *slog.Logger) {
	drops.logger = logger
}

// Offers returns a copy of the configured offers in their original order.
func (drops *DropOffs) Offers() []Offer {
	return slices.Clone(drops.options.Offers)
}

// Close cancels any running background cleanup and waits for it to finish.
func (drops *DropOffs) Close() {
	drops.mu.Lock()
	drops.closed = true
	drops.mu.Unlock()
	drops.stop()
	drops.cleanups.Wait()
}

// Reservation requests a new drop-off. For a listing, Origin is set and
// PlanTokenDigest is empty. For a refresh patch, PlanTokenDigest is the
// SHA-256 hex digest of the plan token, Origin is empty, Kind must be Upload,
// and ExpiresAt is the plan's expiry.
type Reservation struct {
	Storage         extid.StorageID
	Kind            Kind
	Origin          string
	PlanTokenDigest string
	ExpiresAt       time.Time

	// Check refuses a missing storage, unsupported origin, or invalid plan.
	// It runs again under the folder lock so a concurrently removed storage
	// keeps no drop-off.
	Check func(context.Context) error
}

// DropOff describes a newly reserved drop-off. PutAt is the directory where
// the client writes files for ServerFolder, and empty for Upload.
type DropOff struct {
	Handle    string
	PutAt     string
	MaxBytes  int64
	ExpiresAt time.Time
}

// Reserve creates a new drop-off after running validation checks in order.
// Refusals return an *apierr.Error. It also triggers a background cleanup that
// Close waits for.
func (drops *DropOffs) Reserve(ctx context.Context, wanted Reservation) (DropOff, error) {
	if err := wanted.Check(ctx); err != nil {
		return DropOff{}, err
	}
	if wanted.PlanTokenDigest != "" && wanted.Kind != Upload {
		return DropOff{}, refused("kind", "kind_not_offered", "this server offers upload drop-offs alone for refresh patches")
	}
	offered := slices.IndexFunc(drops.options.Offers, func(offer Offer) bool { return offer.Kind == wanted.Kind })
	if offered < 0 {
		return DropOff{}, refused("kind", "kind_not_offered", "this server does not offer that kind of drop-off")
	}
	defer drops.cleanBehind()

	top, err := drops.open(true)
	if err != nil {
		return DropOff{}, err
	}
	defer top.Close()
	unlock, err := drops.lock(ctx, top)
	if err != nil {
		return DropOff{}, err
	}
	defer unlock()

	if err := wanted.Check(ctx); err != nil {
		return DropOff{}, err
	}
	now := drops.options.Now()
	if err := drops.checkOpen(top, wanted.Storage, now); err != nil {
		return DropOff{}, err
	}
	expiresAt := now.UTC().Truncate(time.Microsecond).Add(drops.limits.Life)
	if !wanted.ExpiresAt.IsZero() {
		expiresAt = wanted.ExpiresAt.UTC().Truncate(time.Microsecond)
	}
	handle := newHandle()
	made := state{
		Kind:            wanted.Kind,
		Origin:          wanted.Origin,
		PlanTokenDigest: wanted.PlanTokenDigest,
		MaxBytes:        drops.options.Offers[offered].MaxBytes,
		ExpiresAt:       expiresAt,
		CommitKey:       storage.CommitKey(handle),
	}
	name := nameOf(handle)
	if err := makePlace(top, wanted.Storage.String(), name, made); err != nil {
		return DropOff{}, err
	}
	putAt := drops.putAt(made.Kind, path.Join(wanted.Storage.String(), name))
	return DropOff{Handle: handle, PutAt: putAt, MaxBytes: made.MaxBytes, ExpiresAt: made.ExpiresAt}, nil
}

func (drops *DropOffs) putAt(kind Kind, place string) string {
	switch kind {
	case ServerFolder:
		return filepath.Join(drops.options.Folder, filepath.FromSlash(path.Join(place, filesName)))
	default:
		return ""
	}
}

func (drops *DropOffs) checkOpen(top *localfs.Folder, storage extid.StorageID, now time.Time) error {
	open, ofStorage := 0, 0
	err := eachPlace(top, func(name string, place *localfs.Folder) error {
		state, there, err := readState(place, stateName)
		if err != nil || !there || state.expired(now) {
			return err
		}
		open++
		if path.Dir(name) == storage.String() {
			ofStorage++
		}
		return nil
	})
	switch {
	case err != nil:
		return err
	case ofStorage >= drops.limits.OpenOfStorage:
		return unavailable("the storage has as many open drop-offs as it may; commit one, or wait until one expires")
	case open >= drops.limits.Open:
		return unavailable("the server has as many open drop-offs as it may; commit one, or wait until one expires")
	}
	return nil
}

func refused(field, reason, message string) error {
	return apierr.New(apierr.CodeInvalidRequest, message, map[string]any{"field": field, "reason": reason})
}

func unavailable(message string) error {
	return apierr.New(apierr.CodeUnavailable, message, nil)
}

// notStored wraps a disk write failure as UNAVAILABLE. Unexpected non-folder,
// non-regular, or foreign-owned entries remain internal faults.
func notStored(err error) error {
	if err == nil || errors.Is(err, localfs.ErrNotFolder) || errors.Is(err, localfs.ErrNotRegularFile) || errors.Is(err, ErrNotOwned) {
		return err
	}
	return apierr.Wrap(apierr.CodeUnavailable, "the server's disk cannot keep it now", nil, apierr.RecordFailure(err))
}

// errHandle refuses an invalid, expired, or ended handle without revealing why.
var errHandle = refused("handle", "handle_not_valid", "the handle names no open drop-off of this storage; reserve another and send the files again")
