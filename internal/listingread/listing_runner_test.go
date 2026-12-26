// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// inProcessLister is the storage.ListingRunner of these tests' composition:
// it runs swath's listing of a Filesystem or Bucket in this process, into
// the inventory's folder in the home's inventories folder, where the
// lister's listings are kept, under the owner lock the lister's runner
// takes, and reads the listing as the lister reads its
// own (ReadFolderListing). The record keeps it as a managed inventory, as
// one Varve's lister made. It carries on from no checkpoint, so a later
// attempt lists anew, and it reports a listing that did not complete as
// failed, with swath's class as the reason: these tests read listings, and
// how the lister judges an attempt is service's to test.
type inProcessLister struct {
	home  Home
	reads listingread.Reads
}

func (lister inProcessLister) workspace(storageID extid.StorageID, id extid.Payload) (*swathlist.Workspace, swathlist.InventoryFiles, error) {
	workspace, err := swathlist.OpenWorkspace(string(lister.home), "inventories", storageID.String())
	if err != nil {
		return nil, swathlist.InventoryFiles{}, err
	}
	return workspace, workspace.Files(extid.NewInventoryID(id).String()), nil
}

// Hold creates the inventory's owner lock, as the lister's runner does, and
// its folder.
func (lister inProcessLister) Hold(storageID extid.StorageID, id extid.Payload) (storage.ListingProcess, error) {
	workspace, files, err := lister.workspace(storageID, id)
	if err != nil {
		return nil, err
	}
	ownership, err := workspace.CreateOwnership(files)
	if err != nil {
		return nil, errors.Join(err, workspace.Close())
	}
	if err := workspace.MakeFolder(files); err != nil {
		return nil, errors.Join(err, ownership.Abandon(), workspace.Close())
	}
	return &inProcessListing{workspace: workspace, files: files, ownership: ownership, reads: lister.reads}, nil
}

// Reopen takes the owner lock of the inventory's folder again.
func (lister inProcessLister) Reopen(storageID extid.StorageID, id extid.Payload) (storage.ListingProcess, error) {
	workspace, files, err := lister.workspace(storageID, id)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(files.Folder()); err != nil {
		return nil, errors.Join(fmt.Errorf("%w: %w", storage.ErrListingFilesMissing, err), workspace.Close())
	}
	ownership, err := workspace.AcquireOwnership(files)
	if err != nil {
		return nil, errors.Join(err, workspace.Close())
	}
	return &inProcessListing{workspace: workspace, files: files, ownership: ownership, reads: lister.reads}, nil
}

// Inspect opens the inventory's files; no process carries them once this
// one's Run has returned.
func (lister inProcessLister) Inspect(_ context.Context, storageID extid.StorageID, id extid.Payload) (storage.ListingInspection, error) {
	workspace, files, err := lister.workspace(storageID, id)
	if err != nil {
		return nil, err
	}
	return &inProcessListing{workspace: workspace, files: files, reads: lister.reads}, nil
}

// Progress reports none.
func (inProcessLister) Progress(extid.StorageID, extid.Payload) *storage.InventoryProgress {
	return nil
}

// InventoryResumeReason answers none.
func (inProcessLister) InventoryResumeReason(extid.StorageID, extid.Payload) storage.InventoryResumeReason {
	return ""
}

// InventorySupervised answers unknown.
func (inProcessLister) InventorySupervised(context.Context, extid.StorageID, extid.Payload) *bool {
	return nil
}

// InventoryStoredBytes measures none.
func (inProcessLister) InventoryStoredBytes(context.Context, extid.StorageID, extid.Payload, string) *int64 {
	return nil
}

// inProcessListing is one inventory's listing as inProcessLister runs it.
type inProcessListing struct {
	workspace *swathlist.Workspace
	files     swathlist.InventoryFiles
	// ownership is the owner lock, nil for an inspection.
	ownership *swathlist.Ownership
	reads     listingread.Reads
}

// Run lists target into the inventory's folder and writes the attempt's
// report beside it.
func (listing *inProcessListing) Run(ctx context.Context, target storage.ListingTarget, attempt int64) error {
	document := swathlist.FilesystemListing(target.Root)
	if bucket := target.Bucket; bucket != nil {
		var err error
		if document, err = swathlist.BucketListing(*bucket, "", target.Anonymous); err != nil {
			return fmt.Errorf("%w: %w", storage.ErrListerNotStarted, err)
		}
	}
	document.Output = listing.files.Folder()
	document.Report = listing.files.ReportPath(attempt)
	swathlist.RunListing(ctx, document, io.Discard, io.Discard)
	return nil
}

// Outcome is the attempt's report: none when swath wrote none, no failure
// when it completed, and otherwise failed for swath's class.
func (listing *inProcessListing) Outcome(attempt int64) *storage.ListingOutcome {
	report, err := listing.workspace.ReadReport(listing.files, attempt)
	switch {
	case err != nil || report == nil:
		return nil
	case report.Class == "ok":
		return &storage.ListingOutcome{}
	}
	return &storage.ListingOutcome{Failed: true, Reason: report.Class}
}

// ReachedEnd reads whether swath's manifest says it stopped at the end of
// its scope.
func (listing *inProcessListing) ReachedEnd() bool {
	manifest, err := listing.workspace.ReadManifest(listing.files, swathlist.ListedSource{})
	return err == nil && manifest != nil && manifest.ReachedEnd
}

// ReadListing reads the listing in the inventory's folder as the lister
// reads one it made.
func (listing *inProcessListing) ReadListing(ctx context.Context, binding storage.RefreshBinding, beginImport func()) (storage.ImportedListing, error) {
	open := func() (*os.Root, error) { return listing.workspace.OpenFolder(listing.files) }
	return listing.reads.ReadFolderListing(ctx, binding, open, beginImport, nil)
}

// Checkpointed reports none: every attempt lists anew.
func (*inProcessListing) Checkpointed() bool { return false }

// Carried reports that no process carries the listing.
func (*inProcessListing) Carried() (bool, error) { return false, nil }

// Release gives up the owner lock and closes the workspace.
func (listing *inProcessListing) Release() error {
	return errors.Join(listing.ownership.Release(), listing.workspace.Close())
}

// Close closes the workspace.
func (listing *inProcessListing) Close() error { return listing.workspace.Close() }

// Abandon removes the owner lock and the inventory's folder, and closes the
// workspace.
func (listing *inProcessListing) Abandon() error {
	return errors.Join(listing.ownership.Abandon(), listing.workspace.RemoveFolder(listing.files), listing.workspace.Close())
}
