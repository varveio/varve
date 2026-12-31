// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
)

// commitHoldName is the name of the lock file that shows which process carries
// the commit of the inventory id, recorded at at. It is a staging lock's, so
// that what a process that stopped leaves of it goes with abandoned staging,
// also when its storage is removed.
func commitHoldName(id extid.Payload, at time.Time) string {
	return stagingPrefix + strconv.FormatInt(at.Unix(), 16) + "-" + extid.NewInventoryID(id).String() + stagingLockSuffix
}

// HoldCommit locks the file commitHoldName in the storage's folder of
// inventories, and makes folders that are missing owner-only
// (storage.CommitHolds). release removes the file.
func (inbox listingInbox) HoldCommit(_ context.Context, storageID extid.StorageID, id extid.Payload, at time.Time) (release func() error, err error) {
	folder, err := inbox.commitFolder(storageID)
	if err != nil {
		return nil, notHeld(err)
	}
	name := commitHoldName(id, at)
	lock, err := folder.CreateFile(name)
	if err != nil {
		return nil, notHeld(errors.Join(err, folder.Close()))
	}
	release = func() error {
		return errors.Join(lock.Close(), folder.RemoveAll(name), folder.Close())
	}
	held, err := localfs.TryLock(lock, true)
	if err == nil && !held {
		err = ErrLockHeld
	}
	if err != nil {
		return nil, notHeld(errors.Join(err, release()))
	}
	return release, nil
}

// notHeld is the answer to err, which kept the server from writing in its own
// folder: no fault of the listing, whatever stands there.
func notHeld(err error) error {
	return apierr.Wrap(apierr.CodeUnavailable, "the server cannot write to its folder of inventories now", nil, apierr.RecordFailure(fmt.Errorf("hold a commit: %w", err)))
}

func (inbox listingInbox) commitFolder(storageID extid.StorageID) (*localfs.Folder, error) {
	var home *os.Root
	var err error
	if inbox.home != nil {
		home, err = inbox.home.OpenRoot()
	} else {
		home, err = os.OpenRoot(inbox.root)
	}
	if err != nil {
		return nil, err
	}
	defer home.Close()
	inventories, err := openRealFolder(home, inbox.inventoriesFolder, true)
	if err != nil {
		return nil, err
	}
	defer inventories.Close()
	own, err := openRealFolder(inventories, storageID.String(), true)
	if err != nil {
		return nil, err
	}
	defer own.Close()
	return localfs.FolderOf(own)
}

// CommitHeld reports whether a process holds what HoldCommit made. A file that
// is not there is held by none.
func (inbox listingInbox) CommitHeld(_ context.Context, storageID extid.StorageID, id extid.Payload, at time.Time) (bool, error) {
	home := inbox.home
	if home == nil {
		opened, err := localfs.OpenFolder(inbox.root)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		defer opened.Close()
		home = opened
	}
	folder, found, err := openOwnedStorageFolder(home, inbox.inventoriesFolder, storageID.String())
	if err != nil || !found {
		return false, err
	}
	defer folder.Close()
	lock, err := folder.OpenPath(commitHoldName(id, at))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A shared lock, so that two readers that look at once do not take each other
	// for the process that carries it.
	free, err := localfs.TryLock(lock, false)
	return !free, errors.Join(err, lock.Close())
}
