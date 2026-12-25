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

// InventoryOrigin identifies who produced an inventory's listing and whether
// it was generated for Varve.
type InventoryOrigin string

// The origins of an inventory's listing.
const (
	OriginServer   InventoryOrigin = "server"
	OriginClient   InventoryOrigin = "client"
	OriginImported InventoryOrigin = "imported"
)

// DropOffs manages temporary drop-off locations where clients stage listings
// before committing them.
type DropOffs interface {
	// Open holds a drop-off for its commit. It validates the handle, runs
	// opening.Check, and acquires the commit turn and drop-off lock.
	// Refusals return an *apierr.Error and hold no resources.
	Open(ctx context.Context, opening DropOffOpening) (DropOff, error)

	// CommitTurn acquires a commit slot for a listing outside any drop-off
	// until the caller invokes release. It returns UNAVAILABLE when all
	// commit slots are busy.
	CommitTurn(ctx context.Context) (release func(), err error)
}

// DropOffOpening names the drop-off to open. Check receives the drop-off's
// origin and may refuse commits for that origin.
type DropOffOpening struct {
	Storage extid.StorageID
	Handle  string
	Check   func(ctx context.Context, origin InventoryOrigin) error
}

// DropOff is a drop-off held exclusively for its commit. Until Close is
// called, no upload, cleanup, or other commit can claim it, even after its
// handle expires or its storage is removed.
type DropOff interface {
	// Origin returns the origin the drop-off was reserved with.
	Origin() InventoryOrigin

	// MaxBytes returns the maximum combined byte size of the drop-off's files.
	MaxBytes() int64

	// OpenFile opens the regular file at name relative to the drop-off's files
	// folder. A symlink or non-regular file matches localfs.ErrNotRegularFile;
	// a missing path matches fs.ErrNotExist.
	OpenFile(name string) (*os.File, error)

	// Reserve reserves size bytes for the commit's copy, replacing any prior
	// reservation by this commit. Exceeding the server's held-bytes limit
	// returns UNAVAILABLE. Close releases the reservation.
	Reserve(ctx context.Context, size int64) error

	// Recording marks on disk that the inventory is about to be recorded. If
	// the commit stops before End or NotRecorded, the handle is treated as
	// finished. A failure leaves no mark.
	Recording(ctx context.Context) error

	// NotRecorded removes the recording mark when nothing was recorded.
	NotRecorded(ctx context.Context) error

	// End marks the drop-off finished once its listing is recorded. Its handle
	// is no longer valid, and Close triggers cleanup of its files.
	End(ctx context.Context) error

	// Close releases the drop-off.
	Close()
}

// CommitKey returns the lowercase hex SHA-256 digest of handle used to look up
// a committed inventory in the record.
func CommitKey(handle string) string {
	sum := sha256.Sum256([]byte(handle))
	return hex.EncodeToString(sum[:])
}
