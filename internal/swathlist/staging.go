// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
)

// stagingPrefix begins the name of the folder a listing is put into before an
// inventory has it. The Unix second it was made follows, in hexadecimal, then a
// hyphen and a random part. No inventory's name begins so.
const stagingPrefix = ".received-"

// stagingLockSuffix ends the name of the lock file beside such a folder. Who
// fills the folder holds the lock, so that no sweep takes it.
const stagingLockSuffix = ".lock"

// AbandonedStagingAge is how long a sweep leaves alone what a process that
// stopped left. See SweepAbandonedStaging and SweepUnrecordedInventories for
// what it is counted from.
const AbandonedStagingAge = time.Hour

func stagingName(now time.Time) (string, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return stagingPrefix + strconv.FormatInt(now.Unix(), 16) + "-" + hex.EncodeToString(random[:]), nil
}

// IsStagingEntry reports whether name, an entry in a storage's inventories
// folder, names a received-listing staging folder or its lock file.
func IsStagingEntry(name string) bool {
	_, ok := stagingTimestamp(name)
	return ok
}

func stagedBefore(name string, cutoff time.Time) bool {
	created, ok := stagingTimestamp(name)
	return ok && created.Before(cutoff)
}

func stagingTimestamp(name string) (time.Time, bool) {
	rest, staging := strings.CutPrefix(name, stagingPrefix)
	made, _, timed := strings.Cut(rest, "-")
	if !staging || !timed {
		return time.Time{}, false
	}
	seconds, err := strconv.ParseInt(made, 16, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(seconds, 0), true
}

// staging is a new folder in a storage's folder of inventories. Its lock is
// held until it is kept or discarded. It keeps open handles to home,
// inventories, and the storage folder so syncing never reopens home by path.
type staging struct {
	homeRoot      *os.Root
	invRoot       *os.Root
	storageRoot   *os.Root
	homeFolder    *localfs.Folder
	invFolder     *localfs.Folder
	storageFolder *localfs.Folder
	storagePath   string
	name          string

	// root is the folder itself, whatever becomes of its name.
	root       *os.Root
	heldFolder *localfs.Folder
	lock       *os.File
	done       bool
}

// newStaging makes a staging folder in the folder of storageID in home's folder
// inventories, and makes folders that are missing owner-only. The lock is held
// before the folder is there.
func newStaging(home, inventories, storageID string) (*staging, error) {
	homeRoot, err := os.OpenRoot(home)
	if err != nil {
		return nil, fmt.Errorf("open the record's home: %w", err)
	}
	return newStagingFromRoot(homeRoot, inventories, storageID)
}

// newStagingIn is newStaging relative to the already-open folder home without
// reopening home by path. It does not close home.
func newStagingIn(home *localfs.Folder, inventories, storageID string) (*staging, error) {
	homeRoot, err := home.OpenRoot()
	if err != nil {
		return nil, fmt.Errorf("open the record's home: %w", err)
	}
	return newStagingFromRoot(homeRoot, inventories, storageID)
}

func newStagingFromRoot(homeRoot *os.Root, inventories, storageID string) (*staging, error) {
	invRoot, err := openRealFolder(homeRoot, inventories, true)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open inventory directory: %w", err), homeRoot.Close())
	}
	storageRoot, err := openRealFolder(invRoot, storageID, true)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open inventory directory: %w", err), invRoot.Close(), homeRoot.Close())
	}
	staged := &staging{
		homeRoot:    homeRoot,
		invRoot:     invRoot,
		storageRoot: storageRoot,
		storagePath: filepath.Clean(storageRoot.Name()),
	}
	if staged.homeFolder, err = localfs.FolderOf(homeRoot); err != nil {
		return nil, errors.Join(err, staged.closeAncestors())
	}
	if staged.invFolder, err = localfs.FolderOf(invRoot); err != nil {
		return nil, errors.Join(err, staged.closeAncestors())
	}
	if staged.storageFolder, err = localfs.FolderOf(storageRoot); err != nil {
		return nil, errors.Join(err, staged.closeAncestors())
	}
	name, err := stagingName(time.Now())
	if err != nil {
		return nil, errors.Join(err, staged.closeAncestors())
	}
	staged.name = name
	folder := staged.storageFolder
	if staged.lock, err = folder.CreateFile(name + stagingLockSuffix); err != nil {
		return nil, errors.Join(err, staged.closeAncestors())
	}
	held, err := localfs.TryLock(staged.lock, true)
	if err == nil && !held {
		err = ErrLockHeld
	}
	if err == nil {
		err = folder.MakeFolder(name)
	}
	if err == nil {
		staged.root, err = openRealFolder(staged.storageRoot, name, false)
	}
	if err == nil {
		staged.heldFolder, err = localfs.FolderOf(staged.root)
	}
	if err != nil {
		return nil, errors.Join(err, staged.Discard())
	}
	return staged, nil
}

func (staged *staging) closeAncestors() error {
	var err error
	for _, folder := range []*localfs.Folder{staged.storageFolder, staged.invFolder, staged.homeFolder} {
		if folder != nil {
			err = errors.Join(err, folder.Close())
		}
	}
	return errors.Join(err, staged.storageRoot.Close(), staged.invRoot.Close(), staged.homeRoot.Close())
}

// Path is the absolute path of the folder, until a listing's Keep moves it.
func (staged *staging) Path() string {
	return filepath.Join(staged.storagePath, staged.name)
}

// Open opens the folder to read it. The caller closes it.
func (staged *staging) Open() (*os.Root, error) { return staged.root.OpenRoot(".") }

// Discard removes the folder and what it holds, following no link. After Keep,
// or a second time, it does nothing. Another folder that took its name stays,
// and is an error.
func (staged *staging) Discard() error {
	if staged.done {
		return nil
	}
	return errors.Join(staged.remove(), staged.end())
}

func (staged *staging) remove() error {
	if staged.heldFolder == nil {
		if staged.root == nil {
			return nil // It was not made.
		}
		return staged.storageFolder.RemoveAll(staged.name)
	}
	held := staged.heldFolder
	entries, err := held.Entries()
	for _, entry := range entries {
		err = errors.Join(err, held.RemoveAll(entry.Name()))
	}
	if err != nil {
		return err
	}
	if err := staged.storageFolder.RemoveFolder(staged.name, held); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (staged *staging) end() error {
	staged.done = true
	var err error
	if staged.heldFolder != nil {
		err = errors.Join(err, staged.heldFolder.Close())
	}
	if staged.root != nil {
		err = errors.Join(err, staged.root.Close())
	}
	if staged.lock != nil {
		err = errors.Join(err, staged.lock.Close())
	}
	return errors.Join(err, staged.storageFolder.RemoveAll(staged.name+stagingLockSuffix), staged.closeAncestors())
}

// SweepAllAbandonedStaging is SweepAbandonedStaging of every storage that has a
// folder in home's folder inventories, recorded or not.
func SweepAllAbandonedStaging(ctx context.Context, home, inventories string, now time.Time) error {
	top, err := localfs.OpenFolder(home)
	if err != nil {
		return err
	}
	defer top.Close()
	return SweepAllAbandonedStagingIn(ctx, top, inventories, now)
}

// SweepAllAbandonedStagingIn is SweepAbandonedStaging for a caller that holds
// home open. It opens nothing by path, and does not close home.
func SweepAllAbandonedStagingIn(ctx context.Context, home *localfs.Folder, inventories string, now time.Time) error {
	folder, err := home.Folder(inventories)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer folder.Close()
	entries, err := folder.Entries()
	for _, entry := range entries {
		if ctx.Err() != nil {
			return errors.Join(err, context.Cause(ctx))
		}
		if _, notStorage := extid.ParseStorageID(entry.Name()); notStorage == nil && entry.IsDir() {
			err = errors.Join(err, SweepAbandonedStagingIn(home, inventories, entry.Name(), now))
		}
	}
	return err
}

// SweepAbandonedStaging removes staging folders from the folder of storageID in
// home's folder inventories. It removes each that no process holds and that was
// last written over AbandonedStagingAge before now. Nothing is removed from a
// storage's folder that is missing or on another device than the one that holds
// it.
func SweepAbandonedStaging(home, inventories, storageID string, now time.Time) error {
	top, err := localfs.OpenFolder(home)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open the record's home: %w", err)
	}
	defer top.Close()
	return SweepAbandonedStagingIn(top, inventories, storageID, now)
}

// SweepAbandonedStagingIn is SweepAbandonedStaging of the storage whose ID is
// storage, for a caller that holds home open. It opens nothing by path, and does
// not close home.
func SweepAbandonedStagingIn(home *localfs.Folder, inventories, storage string, now time.Time) error {
	held, ok, err := openOwnedStorageFolder(home, inventories, storage)
	if err != nil || !ok {
		return err
	}
	defer held.Close()
	return sweepAbandonedStaging(held, now)
}

// openOwnedStorageFolder opens home/inventories/storage without following links
// and ensures both folders stay on the same device as their parent. If missing
// or on another device, ok is false and err is nil.
func openOwnedStorageFolder(home *localfs.Folder, inventories, storage string) (*localfs.Folder, bool, error) {
	inv, err := home.Folder(inventories)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("open inventory directory: %w", err)
	}
	defer inv.Close()
	if own, err := folderOnOwnDevice(home, inv); err != nil || !own {
		return nil, false, nil
	}
	folder, err := inv.Folder(storage)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("open inventory directory: %w", err)
	}
	if own, err := folderOnOwnDevice(inv, folder); err != nil || !own {
		_ = folder.Close()
		return nil, false, nil
	}
	return folder, true, nil
}

func folderOnOwnDevice(parent, folder *localfs.Folder) (bool, error) {
	outer, err := parent.Stat()
	if err != nil {
		return false, err
	}
	inner, err := folder.Stat()
	if err != nil {
		return false, err
	}
	outerDevice, outerKnown := fileDevice(outer)
	innerDevice, innerKnown := fileDevice(inner)
	return !outerKnown || !innerKnown || outerDevice == innerDevice, nil
}

func sweepAbandonedStaging(storage *localfs.Folder, now time.Time) error {
	entries, err := storage.Entries()
	cutoff := now.Add(-AbandonedStagingAge)
	swept := map[string]bool{}
	for _, entry := range entries {
		// A lock can be left without its folder.
		name := strings.TrimSuffix(entry.Name(), stagingLockSuffix)
		if swept[name] || !stagedBefore(name, cutoff) {
			continue
		}
		swept[name] = true
		err = errors.Join(err, sweepStaging(storage, name, cutoff))
	}
	return err
}

// sweepStaging removes the staging folder name of storage and its lock, unless
// a process holds it or it was written since cutoff. Its name is never given
// again, so no process takes the lock once it is found free.
func sweepStaging(storage *localfs.Folder, name string, cutoff time.Time) error {
	lock, err := storage.OpenPath(name + stagingLockSuffix)
	if err == nil {
		free, lockErr := localfs.TryLock(lock, true)
		if err := errors.Join(lockErr, lock.Close()); err != nil || !free {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, localfs.ErrNotRegularFile) {
		return err
	}
	written, err := lastWritten(storage, name)
	if err != nil || !written.Before(cutoff) {
		return err
	}
	return errors.Join(storage.RemoveAll(name), storage.RemoveAll(name+stagingLockSuffix))
}

// lastWritten is the latest time that the staging folder name, its lock or
// anything below it was changed, following no link.
func lastWritten(storage *localfs.Folder, name string) (time.Time, error) {
	var latest time.Time
	for _, top := range []string{name, name + stagingLockSuffix} {
		if err := walkLastWritten(storage, top, &latest); err != nil {
			return latest, err
		}
	}
	return latest, nil
}

func walkLastWritten(parent *localfs.Folder, name string, latest *time.Time) error {
	info, err := parent.Look(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.ModTime().After(*latest) {
		*latest = info.ModTime()
	}
	if !info.IsDir() {
		return nil
	}
	sub, err := parent.Folder(name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, localfs.ErrNotFolder) {
		return nil
	}
	if err != nil {
		return err
	}
	defer sub.Close()
	entries, err := sub.Entries()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := walkLastWritten(sub, entry.Name(), latest); err != nil {
			return err
		}
	}
	return nil
}

// SweepUnrecordedInventories removes the files of inventories that the record
// does not name, as recorded reports, from the folder that
// SweepAbandonedStaging sweeps. A send left them that stopped between
// CopiedListing.Keep and the record naming its listing. Each inventory's owner
// lock has to be made over AbandonedStagingAge before now.
//
// That age is enough only because a store settles each write within it of the
// listing being kept (storage.InventoryReceiveStore). A row not visible by then
// never will be.
func SweepUnrecordedInventories(ctx context.Context, home, inventories, storageID string, now time.Time, recorded func(inventoryID string) (bool, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	top, err := localfs.OpenFolder(home)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open the record's home: %w", err)
	}
	defer top.Close()
	return SweepUnrecordedInventoriesIn(ctx, top, inventories, storageID, now, recorded)
}

// SweepUnrecordedInventoriesIn is SweepUnrecordedInventories for a caller that
// holds home open. It opens nothing by path, and does not close home.
func SweepUnrecordedInventoriesIn(ctx context.Context, home *localfs.Folder, inventories, storageID string, now time.Time, recorded func(inventoryID string) (bool, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	storageFolder, ok, err := openOwnedStorageFolder(home, inventories, storageID)
	if err != nil || !ok {
		return err
	}
	defer storageFolder.Close()

	owned, err := ownedBefore(storageFolder, now.Add(-AbandonedStagingAge))
	for _, id := range owned {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return errors.Join(err, ctxErr)
		}
		known, recordErr := recorded(id)
		switch {
		case recordErr != nil:
			err = errors.Join(err, recordErr)
		case !known:
			err = errors.Join(err, removeUnrecordedCopy(storageFolder, id))
		}
	}
	return err
}

func ownedBefore(storageFolder *localfs.Folder, cutoff time.Time) ([]string, error) {
	entries, err := storageFolder.Entries()
	ownerSuffix := InventoryFiles{}.ownerName()
	var owned []string
	for _, entry := range entries {
		id, owner := strings.CutSuffix(entry.Name(), ownerSuffix)
		if !owner || id == "" {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
			owned = append(owned, id)
		}
	}
	return owned, err
}

func removeUnrecordedCopy(storageFolder *localfs.Folder, id string) error {
	ownerName := InventoryFiles{id: id}.ownerName()
	lock, err := storageFolder.OpenPath(ownerName)
	if err == nil {
		free, lockErr := localfs.TryLock(lock, true)
		if err := errors.Join(lockErr, lock.Close()); err != nil || !free {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, localfs.ErrNotRegularFile) {
		return err
	}
	return errors.Join(storageFolder.RemoveAll(id), storageFolder.RemoveAll(ownerName))
}

// Keep moves the listing's folder to the run folder of id, in the same
// storage's folder. RemoveCopiedInventory later removes it, and Discard then
// removes nothing. Once Keep has returned, the folder stays there when the
// process stops, so that a record can name it. Nothing is promised of its name
// after a loss of power (localfs.Folder.Sync).
//
// Another folder that has taken the staging folder's name is not kept. A
// failure is UNAVAILABLE, or a *storage.ListingRefusal, as CopyListing's are.
func (copied *CopiedListing) Keep(_ context.Context, id extid.Payload) error {
	return copied.keep(extid.NewInventoryID(id).String(), (*localfs.Folder).Sync)
}

func (copied *CopiedListing) keep(inventoryID string, syncFn func(*localfs.Folder) error) error {
	if copied.done {
		return errors.New("the copy was already kept or discarded")
	}
	// The owner lock guards the versions a refresh writes (LockVersions). It is
	// made before the folder is named, so that no refresh finds the one without
	// the other.
	owner := InventoryFiles{id: inventoryID}.ownerName()
	lock, err := copied.storageFolder.CreateFile(owner)
	if err != nil {
		return notCopied(fmt.Errorf("keep the copy: %w", err))
	}
	storage, held := copied.storageFolder, copied.heldFolder
	err = errors.Join(lock.Sync(), lock.Close())
	if err == nil {
		err = storage.RenameFolder(copied.name, held, inventoryID)
	}
	if err == nil {
		if err = copied.syncAbove(syncFn); err != nil {
			if undone := storage.RenameFolder(inventoryID, held, copied.name); undone != nil {
				// The owner file stays: the sweep finds the folder by it.
				return notCopied(fmt.Errorf("keep the copy: %w", errors.Join(err, undone)))
			}
		}
	}
	if err != nil {
		return errors.Join(notCopied(fmt.Errorf("keep the copy: %w", err)), copied.storageRoot.Remove(owner))
	}
	// The listing is kept whatever comes of the lock, which a sweep removes.
	_ = copied.end()
	return nil
}

// syncAbove syncs the already-held ancestor folders from the storage folder up
// to the home folder without reopening any path.
func (staged *staging) syncAbove(syncFn func(*localfs.Folder) error) error {
	for _, folder := range []*localfs.Folder{
		staged.storageFolder,
		staged.invFolder,
		staged.homeFolder,
	} {
		if err := syncFn(folder); err != nil {
			return err
		}
	}
	return nil
}
