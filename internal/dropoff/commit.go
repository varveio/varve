// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff

import (
	"context"
	"errors"
	"io/fs"
	"os"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
)

var _ storage.DropOffs = (*DropOffs)(nil)

// errCommitting refuses a commit while as many run as may.
var errCommitting = unavailable("the server is committing other listings; send the commit again later")

// commit is a drop-off held for its commit. It holds one of the
// limits.committing turns, and the drop-off's lock for itself.
type commit struct {
	drops *DropOffs
	top   *localfs.Folder
	place *localfs.Folder
	state state
	turn  turn
	held  *os.File
}

// Open holds a drop-off for its commit, as storage.DropOffs says.
func (drops *DropOffs) Open(ctx context.Context, opening storage.DropOffOpening) (storage.DropOff, error) {
	top, err := drops.open(false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errHandle
	}
	if err != nil {
		return nil, err
	}
	opened := &commit{drops: drops, top: top}
	if err := opened.begin(ctx, opening); err != nil {
		opened.release()
		return nil, err
	}
	return opened, nil
}

func (opened *commit) begin(ctx context.Context, opening storage.DropOffOpening) error {
	drops := opened.drops
	unlock, err := drops.lock(ctx, opened.top)
	if err != nil {
		return err
	}
	defer unlock()

	opened.place, opened.state, err = drops.findOpen(ctx, opened.top, opening.Storage, opening.Handle)
	if err != nil {
		return err
	}
	if err := opening.Check(ctx, opened.Origin()); err != nil {
		return err
	}
	if opened.turn, err = drops.takeCommitTurn(opened.top); err != nil {
		return err
	}
	if opened.held, err = openLock(opened.place, lockName); err != nil {
		return err
	}
	free, err := localfs.TryLock(opened.held, true)
	if err == nil && !free {
		err = unavailable("the drop-off is being committed, or a file is being sent to it; send the commit again later")
	}
	return err
}

func (opened *commit) Origin() storage.InventoryOrigin {
	return storage.InventoryOrigin(opened.state.Origin)
}

func (opened *commit) MaxBytes() int64 { return opened.state.MaxBytes }

func (opened *commit) OpenFile(name string) (*os.File, error) {
	return opened.place.OpenPath(filesName + "/" + name)
}

func (opened *commit) Reserve(ctx context.Context, size int64) error {
	drops, top := opened.drops, opened.top
	unlock, err := drops.lock(ctx, top)
	if err != nil {
		return err
	}
	defer unlock()
	others, err := drops.holds(top, opened.turn.name)
	if err != nil {
		return err
	}
	if others+size > drops.limits.heldBytes {
		return unavailable("the server holds as many bytes of drop-offs as it may; send the commit again later")
	}
	return opened.turn.copies(size)
}

func (opened *commit) Recording(ctx context.Context) error {
	unlock, err := opened.drops.lock(ctx, opened.top)
	if err != nil {
		return err
	}
	defer unlock()
	if err := errors.Join(create(opened.place, recordingName, nil), opened.place.Sync()); err != nil {
		return notStored(errors.Join(err, removeIfThere(opened.place, recordingName)))
	}
	return nil
}

func (opened *commit) NotRecorded(ctx context.Context) error {
	unlock, err := opened.drops.lock(ctx, opened.top)
	if err != nil {
		return err
	}
	defer unlock()
	return errors.Join(opened.place.Remove(recordingName), opened.place.Sync())
}

func (opened *commit) End(ctx context.Context) error {
	unlock, err := opened.drops.lock(ctx, opened.top)
	if err != nil {
		return err
	}
	defer unlock()
	return endState(opened.place)
}

// Close also removes what has ended while the commit held it.
func (opened *commit) Close() {
	opened.release()
	opened.drops.cleanBehind()
}

func (opened *commit) release() {
	if opened.held != nil {
		_ = release(opened.held)
	}
	if opened.turn.held != nil {
		// What it cannot remove, the next holder of the turn does.
		_ = opened.turn.release()
	}
	for _, folder := range []*localfs.Folder{opened.place, opened.top} {
		if folder != nil {
			_ = folder.Close()
		}
	}
}
