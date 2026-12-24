// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package dropoff keeps drop-offs, the temporary places where clients put
// the files of one listing, in one folder. A commit then records the listing
// there as an inventory of its storage.
//
// Nothing imports the package yet, and no command or operation makes a
// drop-off. It is for a server that takes a listing made on another machine.
// The HTTP contract does not describe drop-offs yet, so the limits, the order
// of the checks and the refusals are stated here.
//
// The folder is all the state there is. Every process that serves the same
// folder honors the same handles, and counts the same limits by reading
// it and by file locks. Nothing is lost when a process ends. After a loss
// of power nothing is promised: the end of a drop-off is not synced, and Windows
// syncs no folder (localfs.Folder.Sync). The folder holds:
//
//	lock                     held for each short decision about the folder
//	receiving-N.lock         held while a file is received, in one of N turns
//	receiving-N.target       which file that is, when it is a drop-off's
//	receiving-N.part         its bytes; its size is reserved before they come
//	committing-N.lock        held while a listing is committed, in one of N turns
//	committing-N.bytes       how many bytes the copy of it takes
//	STORAGE-ID/NAME/state    the kind, origin, bound and end of a drop-off
//	STORAGE-ID/NAME/ended    the same file, once the drop-off is over
//	STORAGE-ID/NAME/used     how many files it has, and their bytes
//	STORAGE-ID/NAME/lock     held shared by each upload to it, alone by its commit
//	STORAGE-ID/NAME/recording
//	                         made just before its commit writes the inventory
//	STORAGE-ID/NAME/files/   the listing's files
//
// NAME is taken from the handle's digest, so that no path tells a handle.
// A drop-off with a recording that no commit holds is over: its commit was cut
// off, and may have recorded its listing. So it stays over whatever becomes of
// that inventory.
//
// A drop-off without a state waits to be removed. Its bytes count until its
// files are gone.
//
// No link is followed below the folder that holds this one, whose path the host
// gives and may have links in it. Each folder is opened by its name in the one
// that is open, and what is read and written goes through the folder that is
// held (localfs.Folder). A rename or a removal goes by a name, which a process
// of the same account can give to something else meanwhile. The folder is
// private to that account, so this is not defended against.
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

// Kind is how the files of a listing reach a drop-off. The set is open: a
// server offers the kinds it can serve (Options.Offers).
type Kind string

const (
	// Upload is the kind whose files the server receives (DropOffs.Put).
	Upload Kind = "upload"

	// ServerFolder is the kind whose files the client writes itself, into
	// a folder of the drop-off.
	ServerFolder Kind = "server_folder"
)

// Offer is a kind of drop-off a server offers, and the most bytes all the
// files of one hold together.
type Offer struct {
	Kind     Kind
	MaxBytes int64
}

// UploadMaxBytes is the MaxBytes for the Upload offer of a server that has no
// reason to choose another: 1 GiB.
const UploadMaxBytes int64 = 1 << 30

// FolderName is the name of the drop-offs' folder in the home of Varve's
// record, beside its other folders. Options.Folder is the path of that
// folder, and has no default.
const FolderName = "drop-offs"

// CleanupInterval is how long a running server waits between two calls of
// DropOffs.Clean, the first of which it makes when it starts. DropOffs keep
// no such clock: the server makes the calls. A longer wait leaves the files of
// drop-offs that are over on the disk, where their bytes count against what
// the folder may hold.
const CleanupInterval = 10 * time.Minute

// limits bound drop-offs, each across every process that serves the folder.
type limits struct {
	openOfStorage int           // open drop-offs of one storage
	open          int           // open drop-offs in all
	files         int           // files in one Upload drop-off
	heldBytes     int64         // bytes received that the folder holds, and of commits' copies
	receiving     int           // files being received at once
	committing    int           // commits running at once
	step          int           // most bytes received between two looks at the bounds
	life          time.Duration // from a reservation to its end
	lockWait      time.Duration // the most a request waits for the folder's lock
}

// contractLimits are the limits that New gives, which clients are to be told
// of. No client needs step or lockWait: a decision takes far less.
var contractLimits = limits{
	openOfStorage: 64,
	open:          256,
	files:         100_001,
	heldBytes:     128 << 30,
	receiving:     2,
	committing:    2,
	step:          1 << 20,
	life:          24 * time.Hour,
	lockWait:      10 * time.Second,
}

// Options compose DropOffs. All are required.
type Options struct {
	// Folder is the absolute path of the folder that holds the drop-offs,
	// theirs alone. The first reservation makes it, in a folder that exists.
	Folder string

	// Offers are the kinds a client may reserve, each once.
	Offers []Offer

	// Now is the clock a handle ends by.
	Now func() time.Time

	// Over reports whether the record has no more use for an open drop-off of
	// storage: a commit that commitKey names (storage.CommitKey) recorded its
	// listing, or the storage is gone. A process that stopped before it ended
	// the drop-off left it so, or a write of the store's that came late. An upload or a commit then finds none, and a
	// cleanup removes it. OverByRecord builds it over a store.
	Over func(ctx context.Context, storage extid.StorageID, commitKey string) (bool, error)
}

// CommittedInventories is the part of a record that OverByRecord asks.
type CommittedInventories interface {
	// FindCommittedInventory is the inventory of the storage that the commit
	// commitKey recorded, and whether there is one. Its error matches
	// storage.ErrStorageNotFound only when the record does not have the
	// storage.
	FindCommittedInventory(ctx context.Context, id extid.StorageID, commitKey string) (storage.InventoryRecord, bool, error)
}

// OverByRecord is Options.Over for drop-offs whose listings are committed to
// record. A drop-off is over when record has the inventory that its commit
// recorded. It is over too when record answers storage.ErrStorageNotFound: no
// commit can record a listing for a storage that is gone, and a removal that
// was cut off before DropOffs.RemoveStorage leaves such drop-offs open. Any
// other error is returned, and the drop-off stays as it is.
//
// A wrong true loses what a client sent. The handle names no drop-off any
// more, and the files, which may be in no inventory yet, are removed once no
// upload or commit holds them. The client has to reserve another drop-off and
// send them again. The copies that inventories have are not touched. So
// record must be the one that the folder's drop-offs were reserved for, and
// must answer from its current state. The record of another folder's
// drop-offs, or a replica that is behind and does not have a new storage yet, answers
// ErrStorageNotFound for a storage that is there.
func OverByRecord(record CommittedInventories) func(ctx context.Context, id extid.StorageID, commitKey string) (bool, error) {
	return func(ctx context.Context, id extid.StorageID, commitKey string) (bool, error) {
		_, recorded, err := record.FindCommittedInventory(ctx, id, commitKey)
		if errors.Is(err, storage.ErrStorageNotFound) {
			return true, nil
		}
		return recorded, err
	}
}

// DropOffs are the drop-offs of one folder.
type DropOffs struct {
	options Options
	limits  limits
	logger  *slog.Logger

	// background ends, by stop, the cleanups that no caller waits for.
	background context.Context
	stop       context.CancelFunc
	cleanups   sync.WaitGroup

	mu       sync.Mutex // guards the three below
	cleaning bool       // a cleanup that no caller waits for runs
	wanted   bool       // one was asked for since that began
	closed   bool
}

// New returns the drop-offs in options.Folder. It reads and makes nothing.
// The caller calls Close once it serves them no more.
func New(options Options) *DropOffs {
	return newLimited(options, contractLimits)
}

func newLimited(options Options, limits limits) *DropOffs {
	background, stop := context.WithCancel(context.Background())
	return &DropOffs{options: options, limits: limits, logger: slog.New(slog.DiscardHandler), background: background, stop: stop}
}

// LoggingTo makes a cleanup that no caller waits for log to logger what it
// could not remove; until then it is silent. It is called before drops
// serves anything.
func (drops *DropOffs) LoggingTo(logger *slog.Logger) {
	drops.logger = logger
}

// Offers are the kinds offered, in the order of Options.Offers.
func (drops *DropOffs) Offers() []Offer {
	return slices.Clone(drops.options.Offers)
}

// Close stops the cleanup a request started, if one still runs, and
// returns once it has returned. What it left is removed by a later one.
func (drops *DropOffs) Close() {
	drops.mu.Lock()
	drops.closed = true
	drops.mu.Unlock()
	drops.stop()
	drops.cleanups.Wait()
}

// Reservation asks for a drop-off.
type Reservation struct {
	Storage extid.StorageID
	Kind    Kind
	Origin  string

	// Check refuses a storage that is not there or takes no listing of
	// Origin. It is called again while nothing else can change the folder,
	// so that a storage removed meanwhile keeps no drop-off.
	Check func(context.Context) error
}

// DropOff is a drop-off just reserved. PutAt is where the client puts the
// files itself, and empty for a kind whose files the server receives.
type DropOff struct {
	Handle    string
	PutAt     string
	MaxBytes  int64
	ExpiresAt time.Time
}

// Reserve makes a drop-off, checking in this order: the
// storage and its origin, the kind, and the limits of open drop-offs. A
// refusal is an *apierr.Error. What has expired is removed behind it.
func (drops *DropOffs) Reserve(ctx context.Context, wanted Reservation) (DropOff, error) {
	if err := wanted.Check(ctx); err != nil {
		return DropOff{}, err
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
	handle := newHandle()
	made := state{
		Kind:      wanted.Kind,
		Origin:    wanted.Origin,
		MaxBytes:  drops.options.Offers[offered].MaxBytes,
		ExpiresAt: now.UTC().Truncate(time.Microsecond).Add(drops.limits.life),
		CommitKey: storage.CommitKey(handle),
	}
	name := nameOf(handle)
	if err := makePlace(top, wanted.Storage.String(), name, made); err != nil {
		return DropOff{}, err
	}
	putAt := drops.putAt(made.Kind, path.Join(wanted.Storage.String(), name))
	return DropOff{Handle: handle, PutAt: putAt, MaxBytes: made.MaxBytes, ExpiresAt: made.ExpiresAt}, nil
}

// putAt is where the client of a drop-off of kind at place puts its files.
func (drops *DropOffs) putAt(kind Kind, place string) string {
	switch kind {
	case ServerFolder:
		return filepath.Join(drops.options.Folder, filepath.FromSlash(path.Join(place, filesName)))
	default:
		return ""
	}
}

// checkOpen refuses one more drop-off of storage when it, or the folder,
// has as many open as it may.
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
	case ofStorage >= drops.limits.openOfStorage:
		return unavailable("the storage has as many open drop-offs as it may; commit one, or wait until one expires")
	case open >= drops.limits.open:
		return unavailable("the server has as many open drop-offs as it may; commit one, or wait until one expires")
	}
	return nil
}

// refused is INVALID_REQUEST for the member or parameter field.
func refused(field, reason, message string) error {
	return apierr.New(apierr.CodeInvalidRequest, message, map[string]any{"field": field, "reason": reason})
}

func unavailable(message string) error {
	return apierr.New(apierr.CodeUnavailable, message, nil)
}

// notStored is the answer to err, the disk's refusal to keep something. A
// full disk is UNAVAILABLE, and no portable error tells it
// from the disk's other refusals. The server logs the cause. A name that
// something else holds is a fault of the server, and stays as it is.
func notStored(err error) error {
	if errors.Is(err, localfs.ErrNotFolder) || errors.Is(err, localfs.ErrNotRegularFile) {
		return err
	}
	return apierr.Wrap(apierr.CodeUnavailable, "the server's disk cannot keep it now", nil, apierr.RecordFailure(err))
}

// errHandle refuses a handle, without saying which of the cases holds.
var errHandle = refused("handle", "handle_not_valid", "the handle names no open drop-off of this storage; reserve another and send the files again")
