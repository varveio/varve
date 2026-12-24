// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
)

// Clean removes the drop-offs that have expired or are over, by their state
// or though it says they are open (isOver), and what a process that stopped was
// receiving. It leaves alone one that an upload or
// a commit holds, however long, and reports each it could not remove.
func (drops *DropOffs) Clean(ctx context.Context) error {
	now := drops.options.Now()
	return drops.remove(ctx, false, func(name string, place *localfs.Folder) (bool, error) {
		state, there, err := readState(place, stateName)
		if err != nil || !there || state.expired(now) {
			return err == nil, err
		}
		storage, err := extid.ParseStorageID(path.Dir(name))
		if err != nil {
			return false, err
		}
		return drops.isOver(ctx, place, storage, state.CommitKey)
	})
}

// RemoveStorage removes the drop-offs of storage, which the record no
// longer has. The handle of one that an upload or a commit holds is no
// longer valid, and its files go once that has ended.
func (drops *DropOffs) RemoveStorage(ctx context.Context, storage extid.StorageID) error {
	return drops.remove(ctx, true, func(name string, _ *localfs.Folder) (bool, error) {
		return path.Dir(name) == storage.String(), nil
	})
}

// cleanBehind runs Clean without making its caller wait. One asked for
// while another runs follows it, since that one may have looked too early.
func (drops *DropOffs) cleanBehind() {
	drops.mu.Lock()
	defer drops.mu.Unlock()
	if drops.closed {
		return
	}
	drops.wanted = true
	if drops.cleaning {
		return
	}
	drops.cleaning = true
	drops.cleanups.Go(func() {
		for drops.nextCleanup() {
			if err := drops.Clean(drops.background); err != nil && drops.background.Err() == nil {
				drops.logger.Error("drop-offs that are over were not all removed", "error", err.Error())
			}
		}
	})
}

// nextCleanup reports whether a cleanup is wanted since the last one began,
// and takes it on. When none is, none runs any more.
func (drops *DropOffs) nextCleanup() bool {
	drops.mu.Lock()
	defer drops.mu.Unlock()
	drops.cleaning = drops.wanted && !drops.closed
	drops.wanted = false
	return drops.cleaning
}

// removedAtOnce is how many drop-offs a cleanup holds open together.
const removedAtOnce = 16

// removal removes drop-offs. Each is held open from the look at its state
// and its lock to the end of its removal, and is emptied through that. Another
// folder that took its name meanwhile keeps what is in it. It is left too when
// it is empty, unless it came between the last check and the removal
// (localfs.Folder.RemoveFolder). Only this account can do that in the folder,
// unless its owner opened it to others.
type removal struct {
	drops *DropOffs
	top   *localfs.Folder

	// chosen says which drop-offs to remove. One that an upload or a commit
	// holds is left as it is, or, with endHeld, only ended.
	chosen  func(name string, place *localfs.Folder) (bool, error)
	endHeld bool

	// seen are the drop-offs looked at: each is looked at once.
	seen map[string]bool
}

// ended is a drop-off that is over and that nothing holds but the removal.
type ended struct {
	name  string
	place *localfs.Folder
}

// remove removes each drop-off that is chosen. It is ended first, under the
// folder's lock, after which no request finds it, and its files go after
// that, so that no request waits for them. Their bytes count until they are
// gone.
func (drops *DropOffs) remove(ctx context.Context, endHeld bool, chosen func(name string, place *localfs.Folder) (bool, error)) error {
	top, err := drops.open(false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer top.Close()

	removing := removal{drops: drops, top: top, chosen: chosen, endHeld: endHeld, seen: map[string]bool{}}
	var errs []error
	for {
		over, err := removing.end(ctx)
		errs = append(errs, err)
		for _, one := range over {
			if ctx.Err() == nil {
				if err := removing.removePlace(one); err != nil {
					errs = append(errs, fmt.Errorf("remove the drop-off %s: %w", one.name, err))
				}
			}
			errs = append(errs, one.place.Close())
		}
		if ctx.Err() != nil {
			return errors.Join(append(errs, context.Cause(ctx))...)
		}
		if len(over) < removedAtOnce {
			return errors.Join(append(errs, drops.removeEmpty(ctx, top))...)
		}
	}
}

// end ends the drop-offs chosen, and returns the next removedAtOnce of them
// whose files are to be removed. The caller closes each. It also clears the
// turns that no process holds.
func (removing *removal) end(ctx context.Context) ([]ended, error) {
	unlock, err := removing.drops.lock(ctx, removing.top)
	if err != nil {
		return nil, err
	}
	defer unlock()

	var errs []error
	for _, name := range removing.drops.turnNames() {
		left, free, err := tryTurn(removing.top, name)
		if free {
			err = left.release()
		}
		errs = append(errs, err)
	}
	var over []ended
	err = eachPlace(removing.top, func(name string, place *localfs.Folder) error {
		if removing.seen[name] || len(over) == removedAtOnce {
			return nil
		}
		removing.seen[name] = true
		free, err := removing.endPlace(name, place)
		if err != nil {
			errs = append(errs, fmt.Errorf("end the drop-off %s: %w", name, err))
			return nil
		}
		if !free {
			return nil
		}
		over = append(over, ended{name: name, place: place})
		return errKept
	})
	return over, errors.Join(append(errs, err)...)
}

// endPlace ends place when it is chosen, and reports whether its files are
// to be removed.
func (removing *removal) endPlace(name string, place *localfs.Folder) (bool, error) {
	is, err := removing.chosen(name, place)
	if err != nil || !is {
		return false, err
	}
	free, err := isFree(place)
	if err != nil || !free && !removing.endHeld {
		return false, err
	}
	return free, endState(place)
}

// endState ends place, unless it has ended: no handle names it any more. It
// is called under the folder's lock. The rename is seen by every process at
// once, and is not synced: after a loss of power the drop-off can be open
// again, until it expires or isOver says that it is over.
func endState(place *localfs.Folder) error {
	if err := place.Rename(stateName, endedName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// isFree reports whether no upload and no commit holds place. One without a
// lock file, or with something else there, is free: nothing can hold it.
func isFree(place *localfs.Folder) (bool, error) {
	file, err := place.OpenFile(lockName)
	if err != nil {
		info, lookErr := place.Look(lockName)
		if errors.Is(lookErr, fs.ErrNotExist) || lookErr == nil && !info.Mode().IsRegular() {
			return true, nil
		}
		return false, err
	}
	free, err := localfs.TryLock(file, true)
	return free, errors.Join(err, file.Close())
}

// removePlace removes the drop-off held as one, which is over. Another
// removal of it can run beside this one, and then takes some of its names.
func (removing *removal) removePlace(one ended) error {
	storage, err := removing.top.Folder(path.Dir(one.name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer storage.Close()
	name := path.Base(one.name)
	for {
		emptied := emptyPlace(one.place)
		err := storage.RemoveFolder(name, one.place)
		switch {
		case err == nil, errors.Is(err, fs.ErrNotExist):
			return nil // A name that is gone, the other removal took.
		case errors.Is(err, localfs.ErrNotFolder):
			return errors.Join(emptied, err)
		case emptied == nil:
			return err
		case !errors.Is(emptied, fs.ErrNotExist):
			return emptied
		}
	}
}

// emptyPlace removes what is in place. What says how many bytes it has goes
// after its files, and its ended state last.
func emptyPlace(place *localfs.Folder) error {
	if err := place.RemoveAll(filesName); err != nil {
		return err
	}
	entries, err := place.Entries()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == endedName {
			continue
		}
		if err := place.RemoveAll(entry.Name()); err != nil {
			return err
		}
	}
	return removeIfThere(place, endedName)
}

// removeEmpty removes the storages' folders that hold nothing.
func (drops *DropOffs) removeEmpty(ctx context.Context, top *localfs.Folder) error {
	unlock, err := drops.lock(ctx, top)
	if err != nil {
		return err
	}
	defer unlock()
	names, err := storages(top)
	errs := []error{err}
	for _, name := range names {
		storage, err := top.Folder(name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		entries, err := storage.Entries()
		if err == nil && len(entries) == 0 {
			err = top.RemoveFolder(name, storage)
		}
		errs = append(errs, err, storage.Close())
	}
	return errors.Join(errs...)
}
