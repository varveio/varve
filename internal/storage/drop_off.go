// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"

	"github.com/varveio/varve/internal/extid"
)

// InventoryOrigin says who made the listing at a drop-off, and whether for
// the inventory that a commit records of it. No inventory of the record keeps
// it yet.
type InventoryOrigin string

// The three origins: the server listed the storage, a client listed it to
// make the inventory, or the listing existed already.
const (
	OriginServer   InventoryOrigin = "server"
	OriginClient   InventoryOrigin = "client"
	OriginImported InventoryOrigin = "imported"
)

// DropOffs are the places where clients put the listings that a commit
// records. Package dropoff keeps them.
type DropOffs interface {
	// Open holds a drop-off for its commit. It checks the handle, which names
	// none once the record has its inventory (CommitKey), then opening.Check, then whether the commit can run now. That is UNAVAILABLE
	// while as many run as may, while another commits the drop-off or while a
	// file is uploaded to it. A refusal is an *apierr.Error, and holds nothing.
	Open(ctx context.Context, opening DropOffOpening) (DropOff, error)

	// CommitTurn takes one of the turns in which commits run, for the commit
	// of a listing at no drop-off. The caller calls release once it has ended.
	// It is UNAVAILABLE while as many run as may.
	CommitTurn(ctx context.Context) (release func(), err error)
}

// DropOffOpening names the drop-off to open. Check, given the origin it was
// reserved with, refuses a commit of that origin.
type DropOffOpening struct {
	Storage extid.StorageID
	Handle  string
	Check   func(ctx context.Context, origin InventoryOrigin) error
}

// DropOff is a drop-off held for its commit. Until Close no upload, cleanup
// or other commit takes it, not even once its handle has expired or its
// storage is removed. A client can still write into one whose files it puts
// there itself.
type DropOff interface {
	// Origin is the origin the drop-off was reserved with.
	Origin() InventoryOrigin

	// MaxBytes is the most bytes its files may hold together.
	MaxBytes() int64

	// OpenFile opens the file that the client put at name, its path in the
	// listing. A link or a special file, or a link on the way, is an error
	// matching localfs.ErrNotRegularFile, and a name that no file has one
	// matching fs.ErrNotExist.
	OpenFile(name string) (*os.File, error)

	// Reserve counts size bytes for the copy the commit makes, in place of
	// what it reserved before, among those the server holds for all
	// drop-offs. Past their limit it is UNAVAILABLE. Close gives them back.
	Reserve(ctx context.Context, size int64) error

	// Recording marks that the drop-off's inventory is about to be recorded. The
	// mark is on the disk once it has returned. When the commit then stops short
	// of End and NotRecorded, the handle names no drop-off any more, whether or
	// not the record has the inventory. A failure leaves no mark.
	Recording(ctx context.Context) error

	// NotRecorded takes the mark back: nothing was recorded, and the handle
	// names the drop-off as before.
	NotRecorded(ctx context.Context) error

	// End ends the drop-off, whose listing is recorded: its handle names it
	// no more, and Close has its files removed.
	End(ctx context.Context) error

	// Close gives the drop-off back.
	Close()
}

// CommitKey is what the record keeps of the handle that recorded an
// inventory, and finds the inventory by.
func CommitKey(handle string) string {
	sum := sha256.Sum256([]byte(handle))
	return hex.EncodeToString(sum[:])
}
