// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
)

// Clean removes expired or finished drop-offs and abandoned upload turns. It
// leaves drop-offs held by an active upload or commit untouched and reports
// each failure.
func (drops *DropOffs) Clean(ctx context.Context) error {
	return drops.inHome(func(home *localfs.Folder) error { return drops.CleanIn(ctx, home) })
}

// CleanIn runs Clean using an already-open parent folder home that contains
// the drop-offs folder. It does not close home.
func (drops *DropOffs) CleanIn(ctx context.Context, home *localfs.Folder) error {
	now := drops.options.Now()
	return drops.clean(ctx, home, func(removing *removal) ([]ended, error) {
		return removing.endClean(ctx, now)
	})
}

// RemoveStorage removes all drop-offs belonging to storage. Any drop-off held
// by an active upload or commit is ended immediately and deleted by a later
// cleanup.
func (drops *DropOffs) RemoveStorage(ctx context.Context, storage extid.StorageID) error {
	return drops.inHome(func(home *localfs.Folder) error {
		return drops.clean(ctx, home, func(removing *removal) ([]ended, error) {
			return removing.endStorage(ctx, storage.String())
		})
	})
}

// inHome runs use with the held parent folder when Options.Home is set, or
// opens the parent directory of Options.Folder and closes it afterwards. If
// the parent directory does not exist, there is nothing to clean.
func (drops *DropOffs) inHome(use func(home *localfs.Folder) error) error {
	if drops.options.Home != nil {
		return use(drops.options.Home)
	}
	home, err := localfs.OpenFolder(filepath.Dir(drops.options.Folder))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer home.Close()
	return use(home)
}

// cleanBehind schedules a background Clean without blocking the caller. A
// request arriving while one runs schedules one follow-up pass.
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

func (drops *DropOffs) nextCleanup() bool {
	drops.mu.Lock()
	defer drops.mu.Unlock()
	drops.cleaning = drops.wanted && !drops.closed
	drops.wanted = false
	return drops.cleaning
}

const removedAtOnce = 16

// removal tracks drop-off cleanup across bounded batches of open descriptors.
type removal struct {
	drops *DropOffs
	top   *localfs.Folder

	// seen records drop-offs already evaluated in this cleanup pass.
	seen map[string]bool

	// confirmed holds drop-offs confirmed over by Options.Over waiting to be
	// ended in a batch.
	confirmed []string
}

// ended is a finished drop-off held open solely for file deletion.
type ended struct {
	name  string
	place *localfs.Folder
}

// overCandidate is an open drop-off that must be checked via Options.Over
// outside the folder lock.
type overCandidate struct {
	name      string
	storage   extid.StorageID
	commitKey string
}

// clean ends drop-offs selected by nextBatch under the folder lock, then
// deletes their files outside the lock in batches of removedAtOnce.
func (drops *DropOffs) clean(ctx context.Context, home *localfs.Folder, nextBatch func(*removal) ([]ended, error)) error {
	top, err := drops.openIn(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer top.Close()

	removing := removal{drops: drops, top: top, seen: map[string]bool{}}
	var errs []error
	for {
		over, err := nextBatch(&removing)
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
		if len(over) < removedAtOnce && len(removing.confirmed) == 0 {
			return errors.Join(append(errs, drops.removeEmpty(ctx, top))...)
		}
	}
}

func (removing *removal) clearTurns() []error {
	var errs []error
	for _, name := range removing.drops.turnNames() {
		left, free, err := tryTurn(removing.top, name)
		if free {
			err = left.release()
		}
		errs = append(errs, err)
	}
	return errs
}

// endClean snapshots candidates under the folder lock, queries Options.Over
// without holding the lock, and re-acquires the lock only to end confirmed-over
// drop-offs.
func (removing *removal) endClean(ctx context.Context, now time.Time) ([]ended, error) {
	var errs []error
	var over []ended
	var candidates []overCandidate

	// Phase 1: clear turns, end locally-over drop-offs, and snapshot open
	// candidates under the folder lock.
	err := func() error {
		unlock, err := removing.drops.lock(ctx, removing.top)
		if err != nil {
			return err
		}
		defer unlock()

		errs = append(errs, removing.clearTurns()...)
		over, errs = removing.drainConfirmed(over, errs)

		return eachPlace(removing.top, func(name string, place *localfs.Folder) error {
			if removing.seen[name] {
				return nil
			}
			state, there, err := readState(place, stateName)
			if err != nil {
				removing.seen[name] = true
				errs = append(errs, fmt.Errorf("end the drop-off %s: %w", name, err))
				return nil
			}
			if !there || state.expired(now) {
				if len(over) == removedAtOnce {
					return nil
				}
				removing.seen[name] = true
				free, err := endIfFree(place)
				if err != nil {
					errs = append(errs, fmt.Errorf("end the drop-off %s: %w", name, err))
					return nil
				}
				if !free {
					return nil
				}
				over = append(over, ended{name: name, place: place})
				return errKept
			}
			_, recErr := place.Look(recordingName)
			if recErr == nil {
				free, err := isFree(place)
				if err != nil {
					removing.seen[name] = true
					errs = append(errs, fmt.Errorf("end the drop-off %s: %w", name, err))
					return nil
				}
				if !free {
					// A commit is actively holding the drop-off.
					removing.seen[name] = true
					return nil
				}
				if len(over) == removedAtOnce {
					return nil
				}
				removing.seen[name] = true
				if err := endState(place); err != nil {
					errs = append(errs, fmt.Errorf("end the drop-off %s: %w", name, err))
					return nil
				}
				over = append(over, ended{name: name, place: place})
				return errKept
			}
			if !errors.Is(recErr, fs.ErrNotExist) {
				removing.seen[name] = true
				errs = append(errs, fmt.Errorf("end the drop-off %s: %w", name, recErr))
				return nil
			}

			removing.seen[name] = true
			storageID, err := extid.ParseStorageID(path.Dir(name))
			if err != nil {
				errs = append(errs, fmt.Errorf("end the drop-off %s: %w", name, err))
				return nil
			}
			candidates = append(candidates, overCandidate{name: name, storage: storageID, commitKey: state.CommitKey})
			return nil
		})
	}()
	errs = append(errs, err)

	// Phase 2: query Options.Over outside the folder lock.
	for _, c := range candidates {
		if ctx.Err() != nil {
			break
		}
		isOver, err := removing.drops.options.Over(ctx, c.storage, c.commitKey)
		if err != nil {
			errs = append(errs, fmt.Errorf("end the drop-off %s: %w", c.name, err))
			continue
		}
		if isOver {
			removing.confirmed = append(removing.confirmed, c.name)
		}
	}

	// Phase 3: re-acquire the lock briefly to end confirmed-over drop-offs.
	if len(over) < removedAtOnce && len(removing.confirmed) > 0 && ctx.Err() == nil {
		unlock, err := removing.drops.lock(ctx, removing.top)
		if err != nil {
			errs = append(errs, err)
		} else {
			over, errs = removing.drainConfirmed(over, errs)
			unlock()
		}
	}

	return over, errors.Join(errs...)
}

// drainConfirmed ends queued confirmed-over drop-offs under the folder lock up
// to removedAtOnce.
func (removing *removal) drainConfirmed(over []ended, errs []error) ([]ended, []error) {
	for len(over) < removedAtOnce && len(removing.confirmed) > 0 {
		name := removing.confirmed[0]
		removing.confirmed = removing.confirmed[1:]
		place, err := openPlace(removing.top, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("end the drop-off %s: %w", name, err))
			continue
		}
		free, err := endIfFree(place)
		if err != nil {
			errs = append(errs, fmt.Errorf("end the drop-off %s: %w", name, err), place.Close())
			continue
		}
		if !free {
			errs = append(errs, place.Close())
			continue
		}
		over = append(over, ended{name: name, place: place})
	}
	return over, errs
}

func endIfFree(place *localfs.Folder) (bool, error) {
	free, err := isFree(place)
	if err != nil || !free {
		return false, err
	}
	return true, endState(place)
}

// endStorage ends all drop-offs of storageID under the folder lock and returns
// up to removedAtOnce free drop-offs for file deletion.
func (removing *removal) endStorage(ctx context.Context, storageID string) ([]ended, error) {
	unlock, err := removing.drops.lock(ctx, removing.top)
	if err != nil {
		return nil, err
	}
	defer unlock()

	errs := removing.clearTurns()
	var over []ended
	err = eachPlace(removing.top, func(name string, place *localfs.Folder) error {
		if removing.seen[name] || len(over) == removedAtOnce {
			return nil
		}
		removing.seen[name] = true
		if path.Dir(name) != storageID {
			return nil
		}
		free, err := isFree(place)
		if err != nil {
			errs = append(errs, fmt.Errorf("end the drop-off %s: %w", name, err))
			return nil
		}
		if err := endState(place); err != nil {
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

// endState renames state to ended so no handle matches place anymore.
func endState(place *localfs.Folder) error {
	if err := place.Rename(stateName, endedName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// isFree reports whether no upload or commit holds place. A missing or
// non-regular lock file cannot be held and is treated as free.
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

// removePlace empties and deletes an ended drop-off. Concurrent removals may
// unlink entries in parallel.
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
			return nil // Another removal already finished it.
		case errors.Is(err, localfs.ErrNotFolder):
			return errors.Join(emptied, err)
		case emptied == nil:
			return err
		case !errors.Is(emptied, fs.ErrNotExist):
			return emptied
		}
	}
}

// emptyPlace deletes files inside place, removing staged files before usage
// metadata and removing ended last.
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
