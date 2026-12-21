// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// listingStopAllowance is how long a lister asked to stop (SIGTERM) has
// to exit before it is killed. It bounds how long an inventory stays
// canceling in a process that lives: the listing is then settled from
// what the lister left. A lister whose carrier has died exits once it has
// passed too (swathlist.FollowCarrier). A variable so that a test can
// shorten it.
var listingStopAllowance = 10 * time.Second

// listingSettleAllowance is how long closing the record waits, beyond
// listingStopAllowance, for its stopped listings to be reaped and settled
// (closeAfterListings). A variable so that a test can shorten it.
var listingSettleAllowance = 5 * time.Second

// stopWithin asks child to stop and waits for it to exit, killing it once
// allowance has passed.
func stopWithin(child *swathlist.InventoryChild, allowance time.Duration) error {
	stopErr := child.Stop()
	timer := time.NewTimer(allowance)
	defer timer.Stop()

	select {
	case <-child.Done():
		return stopErr
	case <-timer.C:
	}
	killErr := child.Kill()
	<-child.Done()
	return errors.Join(stopErr, killErr)
}

// Reopen opens the storage's folder of inventories rooted in the home, as
// Inspect does, and locks the inventory's lock files there again, for its
// next attempt. A folder of the inventory that is not there, or a
// symbolic link in place of a folder, is storage.ErrListingFilesMissing;
// a lock another process holds is storage.ErrListingHeld.
func (lister swathLister) Reopen(storageID extid.StorageID, id extid.Payload) (storage.ListingProcess, error) {
	workspace, err := lister.inspect(storageID)
	if err != nil {
		return nil, reopenError(err)
	}
	files := workspace.Files(extid.NewInventoryID(id).String())
	folder, err := workspace.OpenFolder(files)
	if err != nil {
		return nil, errors.Join(reopenError(err), workspace.Close())
	}
	if err := folder.Close(); err != nil {
		return nil, errors.Join(err, workspace.Close())
	}

	ownership, err := workspace.AcquireOwnership(files)
	if errors.Is(err, swathlist.ErrLockHeld) {
		err = fmt.Errorf("%w: %w", storage.ErrListingHeld, err)
	}
	if err != nil {
		return nil, errors.Join(err, workspace.Close())
	}

	// The one decision, taken while the folder is held and changing
	// nothing, of how the next attempt starts: it carries on from swath's
	// journal when the folder holds one, and otherwise lists anew once it
	// has been accepted (Run).
	carriesOn, err := workspace.HasJournal(files)
	if err != nil {
		return nil, errors.Join(err, ownership.Release(), workspace.Close())
	}
	return &listingProcess{workspaceEvidence: workspaceEvidence{workspace: workspace, files: files, limits: lister.limits}, ownership: ownership, carriesOn: carriesOn}, nil
}

func reopenError(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, swathlist.ErrNotRealFolder) {
		return fmt.Errorf("%w: %w", storage.ErrListingFilesMissing, err)
	}
	return err
}

// Checkpointed reports whether the next attempt carries on from swath's
// journal, as Reopen decided.
func (listing *listingProcess) Checkpointed() bool {
	return listing.carriesOn
}

// clearForAnew clears, for an accepted attempt after the first that lists
// anew, what an earlier attempt left unfinished in the inventory's folder,
// which a fresh run would refuse (swathlist.ClearUnfinishedRun).
func (listing *listingProcess) clearForAnew(attempt int64) error {
	if attempt == 1 || listing.carriesOn {
		return nil
	}
	return listing.workspace.ClearUnfinishedRun(listing.files)
}

// listingDocument is what the child lists for attempt of target: a
// resume of the run in the inventory's folder when the attempt is not the
// first and the folder holds a checkpoint, and otherwise a listing of the
// Filesystem's folder or of the Bucket.
func (listing *listingProcess) listingDocument(target storage.ListingTarget, attempt int64) (swathlist.Listing, error) {
	switch {
	case attempt > 1 && listing.carriesOn:
		return swathlist.ResumeListing(target.Anonymous), nil
	case target.Bucket == nil:
		return swathlist.FilesystemListing(target.Root), nil
	}

	bucket := target.Bucket
	switch bucket.Provider {
	case storage.BucketProviderAzure:
		return swathlist.AzureListing(bucket.StorageAccount, bucket.Name, target.Anonymous), nil
	case storage.BucketProviderS3, storage.BucketProviderGCS:
		profile := ""
		if bucket.AWSProfile != nil {
			profile = *bucket.AWSProfile
		}
		return swathlist.BucketListing(*bucket, os.Getenv("STORAGE_EMULATOR_HOST"), target.Anonymous, profile)
	}
	return swathlist.Listing{}, fmt.Errorf("varve has no lister for a Bucket of %q", bucket.Provider)
}
