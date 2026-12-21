// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"syscall"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathrun"
	"github.com/varveio/varve/internal/swathsource"
)

// swathLister runs the swath lister built into this executable for an
// inventory, in a child process, with its files in the inventories folder
// of the record home: the inventory's folder, and beside it the owner lock
// the child inherits, so that the lock is held exactly while this process
// or its child lives (swathlist.Ownership).
type swathLister struct {
	home     Home
	bindings listingBindings
	// limits bound the read of a listing that ended; nil is the default.
	limits *listingLimits
}

// listingBindings reads the binding a storage's inventory is read with,
// from which Inspect learns the target of a listing no process carries.
type listingBindings interface {
	InventoryAttachmentBinding(ctx context.Context, id extid.StorageID) (storage.RefreshBinding, error)
}

// newInventoryLister composes the lister of the record over store and
// service, for the record's home home, with its files written from root,
// that home as it was resolved when the backend was composed
// (listingRoot); refresher puts each listing of a whole storage that
// completes in use, reading it from its folder under root, below which
// the read follows no link. The root of each listing of a Filesystem it
// starts is checked first (rootCheck).
func newInventoryLister(store storage.InventoryListStore, service *storage.Service, refresher *storage.Refresher, home, root Home, limits *listingLimits) *storage.InventoryLister {
	own, valid := ownHome(home)
	lister := storage.NewInventoryLister(store, service, swathLister{home: root, bindings: store, limits: limits}, own, valid)

	// A root check produces no observation, so its source has no producer
	// version.
	roots := rootCheck{roots: localfs.NewSource("")}
	return lister.PuttingInUse(refresher, string(root)).CheckingSource(roots)
}

// Hold opens the storage's folder of inventories rooted in the home, then
// creates and locks the inventory's lock files and its folder there. What
// it writes stays in that folder as it was opened, even when a symbolic
// link is put in place of one of its folders.
func (lister swathLister) Hold(storageID extid.StorageID, id extid.Payload) (storage.ListingProcess, error) {
	workspace, err := swathlist.OpenWorkspace(string(lister.home), inventoriesDirectoryName, storageID.String())
	if err != nil {
		return nil, err
	}
	files := workspace.Files(extid.NewInventoryID(id).String())
	ownership, err := workspace.CreateOwnership(files)
	if err != nil {
		return nil, errors.Join(err, workspace.Close())
	}
	if err := workspace.MakeFolder(files); err != nil {
		return nil, errors.Join(err, ownership.Abandon(), workspace.Close())
	}

	return &listingProcess{workspaceEvidence: workspaceEvidence{workspace: workspace, files: files, limits: lister.limits}, ownership: ownership}, nil
}

// Inspect opens the storage's folder of inventories rooted in the home, as
// Hold does, and creates nothing. A folder that is missing, a symbolic
// link, or anything but a folder is an error (swathlist.InspectWorkspace):
// Hold made it before the inventory was recorded, so a reader cannot tell
// from what is in its place whether its listing goes on. The evidence knows
// whether the storage is an Azure container from its stored binding, as a
// listing Run started does from its target.
func (lister swathLister) Inspect(ctx context.Context, storageID extid.StorageID, id extid.Payload) (storage.ListingInspection, error) {
	workspace, err := lister.inspect(storageID)
	if err != nil {
		return nil, err
	}

	azure, err := lister.azureContainer(ctx, storageID)
	if err != nil {
		return nil, errors.Join(err, workspace.Close())
	}
	return folderInspection{workspaceEvidence{workspace: workspace, files: workspace.Files(extid.NewInventoryID(id).String()), azure: azure, limits: lister.limits}}, nil
}

// azureContainer reports whether the stored binding of storageID is an
// Azure container's. It asks the storage nothing, so it reads a Bucket
// with a setting this binary does not know as its inventory reads do, and
// one of a provider it does not know as not an Azure container.
func (lister swathLister) azureContainer(ctx context.Context, storageID extid.StorageID) (bool, error) {
	if storageID.Type != extid.Bucket {
		return false, nil
	}
	binding, err := lister.bindings.InventoryAttachmentBinding(ctx, storageID)
	if storage.IsProviderNotListable(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	bucket, ok := binding.Bucket()
	return ok && bucket.Provider == storage.BucketProviderAzure, nil
}

func (lister swathLister) inspect(storageID extid.StorageID) (*swathlist.Workspace, error) {
	return swathlist.InspectWorkspace(string(lister.home), inventoriesDirectoryName, storageID.String())
}

// Progress reads swath's progress sample in the inventory's folder: the
// entries it has listed and the sum of their lengths. A sample that is
// missing or does not parse, or a folder that is not a real one, is none.
func (lister swathLister) Progress(storageID extid.StorageID, id extid.Payload) *storage.InventoryProgress {
	workspace, err := lister.inspect(storageID)
	if err != nil {
		return nil
	}
	defer workspace.Close()

	sample, err := workspace.ReadProgress(workspace.Files(extid.NewInventoryID(id).String()))
	if err != nil || sample == nil {
		return nil
	}
	return &storage.InventoryProgress{EntryCount: sample.RowsFetched, SizeBytes: sample.ObjectBytes, UpdatedAt: sample.AsOf}
}

// workspaceEvidence is what swath left of an inventory, read through its
// storage's folder as it was opened.
type workspaceEvidence struct {
	workspace *swathlist.Workspace
	files     swathlist.InventoryFiles

	// azure is true of a listing of an Azure container, whose namespace
	// refusal alone is not_listable: set by Run from its target, and by
	// Inspect from the storage's stored binding.
	azure bool

	// limits bound the read of the listing; nil is the default.
	limits *listingLimits
}

// Outcome reads the report swath wrote for attempt, for a listing no
// process carries any more. A report that is missing or unreadable is no
// outcome.
func (evidence workspaceEvidence) Outcome(attempt int64) *storage.ListingOutcome {
	report, err := evidence.workspace.ReadReport(evidence.files, attempt)
	if err != nil || report == nil {
		return nil
	}
	return evidence.outcomeOf(*report)
}

// outcomeOf is the outcome of swath's outcome class, cause and message. A
// provider's refusal and a not_listable namespace fail the inventory even
// when swath could resume its run, as an old checkpoint lets it: another
// attempt meets them again.
func (evidence workspaceEvidence) outcomeOf(report swathrun.Outcome) *storage.ListingOutcome {
	if report.Class == "ok" {
		return &storage.ListingOutcome{}
	}
	reason, stopped := listingFailedReason(report.Class, report.Cause, report.Message, evidence.azure)
	final := providerRefused(report.Class, report.Cause) || reason == "not_listable"
	if report.OutputOwned {
		return &storage.ListingOutcome{Interrupted: true, Reason: string(storage.InterruptionFolderInUse)}
	}
	if stopped {
		return &storage.ListingOutcome{Interrupted: true, Reason: string(storage.InterruptionStopped)}
	}
	if report.Resumable && !final {
		return &storage.ListingOutcome{Interrupted: true, Reason: reason}
	}

	outcome := &storage.ListingOutcome{Failed: true, Reason: reason}
	if reason == "region_redirect" {
		outcome.Region = redirectRegion(report.Message)
	}
	return outcome
}

// endOutcome is the outcome of how this process's child said the listing
// ended: a listing that completed is no failure; one that was canceled, or
// that found its output in use by another run, is interrupted; swath's
// stable reasons, matched with errors.Is, then decide a refusal, and its
// class, cause and message what is left (outcomeOf).
func (evidence workspaceEvidence) endOutcome(end swathlist.ListingEnd) *storage.ListingOutcome {
	result := end.Result
	switch {
	case result.Status == swath.ListCompleted:
		return &storage.ListingOutcome{}
	case errors.Is(end.Err, swath.ErrOutputInUse):
		return &storage.ListingOutcome{Interrupted: true, Reason: string(storage.InterruptionFolderInUse)}
	case result.Status == swath.ListCanceled:
		return &storage.ListingOutcome{Interrupted: true, Reason: string(storage.InterruptionStopped)}
	case errors.Is(end.Err, swath.ErrSourceDenied):
		return &storage.ListingOutcome{Failed: true, Reason: "access_denied"}
	case errors.Is(end.Err, swath.ErrSourceNotFound):
		return &storage.ListingOutcome{Failed: true, Reason: "not_found"}
	case errors.Is(end.Err, swath.ErrUsage):
		return &storage.ListingOutcome{Failed: true, Reason: "configuration"}
	}

	message := ""
	if end.Err != nil {
		message = end.Err.Error()
	}
	return evidence.outcomeOf(swathrun.Outcome{Class: result.Class, Cause: result.Cause, Resumable: result.Resumable, Message: message})
}

// ReachedEnd reads whether the manifest in the inventory's folder says
// swath stopped at the end of its scope. A manifest that is missing or
// unreadable says nothing of it.
func (evidence workspaceEvidence) ReachedEnd() bool {
	manifest, err := evidence.workspace.ReadManifest(evidence.files, swathlist.ListedSource{})
	return err == nil && manifest != nil && manifest.ReachedEnd
}

// ReadListing reads the listing in the inventory's folder as
// importListings reads a folder's, through the folder as it is opened in
// the workspace, but as a listing Varve made itself (readOpenedListing).
func (evidence workspaceEvidence) ReadListing(ctx context.Context, binding storage.RefreshBinding) (storage.ImportedListing, error) {
	return evidence.readListing(ctx, binding, nil, nil)
}

func (evidence workspaceEvidence) readListing(ctx context.Context, binding storage.RefreshBinding, beginImport func(), volumeID *storage.VolumeID) (storage.ImportedListing, error) {
	source, err := bindingInventorySource(binding)
	if err != nil {
		return storage.ImportedListing{}, err
	}
	root, err := evidence.workspace.OpenFolder(evidence.files)
	if err != nil {
		return storage.ImportedListing{}, unopenedListing(ctx, err)
	}

	listing, release, err := openFolderListing(ctx, newImportFolder(root))
	if err != nil {
		return storage.ImportedListing{}, unopenedListing(ctx, err)
	}
	defer release()
	if beginImport != nil {
		beginImport()
	}
	return readOpenedListing(ctx, listing, source, root.Name(), true, volumeID, evidence.limits.linkedFileLimit())
}

// unopenedListing is the error of err, met opening the listing in an
// inventory's folder. A failure of the system to open a file there, too
// many open files, a permission denied or an I/O error, says nothing of
// the listing and is returned as it is, so that its settlement waits for
// a read that can open it. A folder or file that is absent, a link that
// loops or names too long a path, or a file where a folder should be is
// a listing no read will open, and is notAListing's.
func unopenedListing(ctx context.Context, err error) error {
	var errno syscall.Errno
	if !errors.As(err, &errno) || errors.Is(err, fs.ErrNotExist) || errno == syscall.ELOOP || errno == syscall.ENOTDIR || errno == syscall.ENAMETOOLONG {
		return notAListing(ctx)
	}
	return err
}

// folderInspection is an inventory's files as Inspect opened them.
type folderInspection struct {
	workspaceEvidence
}

// Carried reports whether the inventory's owner lock is held, by this
// process or a child it started. The lock goes with the last process that
// holds it, so it is never held for a listing that has ended. A missing
// lock file is a listing nothing carries.
func (inspection folderInspection) Carried() (bool, error) {
	held, err := inspection.workspace.ProbeOwner(inspection.files)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return held, err
}

// Close closes the storage's folder.
func (inspection folderInspection) Close() error {
	return inspection.workspace.Close()
}

// providerRefused reports whether swath's outcome is the provider's
// refusal, which the contract fails (createInventory: what a Bucket's
// provider refuses shows as an inventory that is failed) even when swath
// could resume its run, as another attempt would meet it again.
func providerRefused(class, cause string) bool {
	return class == "fatal" && (cause == "auth" || cause == "access_denied" || cause == "not_found" || cause == "region_redirect")
}

// listingFailedReason is LISTING_FAILED's reason for swath's outcome class,
// cause and message, of a listing of an Azure container when azure, and
// true for a class that is a run that was stopped.
func listingFailedReason(class, cause, message string, azure bool) (string, bool) {
	switch class {
	case "terminated", "interrupted":
		return "", true
	case "incomplete":
		return "incomplete", false
	case "refused":
		if azure && cause == "unsupported" && azureNotFlat.MatchString(message) {
			return "not_listable", false
		}
		return "configuration", false
	case "usage":
		return "configuration", false
	case "disk_full":
		return "disk", false
	case "deadline":
		return "timeout", false
	case "stuck":
		if cause == "unreachable" {
			return "network", false
		}
	case "fatal":
		switch cause {
		case "auth", "access_denied":
			return "access_denied", false
		case "not_found":
			return "not_found", false
		case "region_redirect":
			return cause, false
		case "unsafe_layout", "part_limit":
			return "configuration", false
		}
	}
	return "unknown", false
}

// listingProcess is one inventory's listing as this process holds it, in
// its storage's folder of inventories, through which its evidence is read;
// carriesOn when its attempt carries on from swath's journal (Reopen);
// ended, once Run's child has said how its listing ended.
type listingProcess struct {
	workspaceEvidence
	ownership *swathlist.Ownership
	carriesOn bool
	ended     *endedAttempt
}

var _ storage.ListingImportReader = (*listingProcess)(nil)

// ReadListingWithImportStage calls beginImport once the published listing
// has been opened and is about to be read for settlement.
func (listing *listingProcess) ReadListingWithImportStage(ctx context.Context, binding storage.RefreshBinding, beginImport func()) (storage.ImportedListing, error) {
	var volumeID *storage.VolumeID
	if listing.ended != nil {
		volumeID = listing.ended.end.VolumeID
	}
	return listing.workspaceEvidence.readListing(ctx, binding, beginImport, volumeID)
}

// endedAttempt is how the child of attempt said its listing ended, or
// notListable when Run started none for storage the lister does not read,
// or unresolved, the host that did not resolve, when Run started none for
// a Bucket whose host does not exist.
type endedAttempt struct {
	attempt     int64
	end         swathlist.ListingEnd
	notListable bool
	unresolved  string
}

// Run starts the child that lists target into the inventory's folder, or
// resumes the run there (listingDocument), and waits for it to exit. An
// attempt that lists anew after the first clears what an earlier one left
// first (clearForAnew), and is not started when it cannot. Ending ctx
// sends it SIGTERM, and a lister still running listingStopAllowance later
// is killed. A child that ended without saying how its listing ended is
// an error matching swathlist.ErrListingLost. No child is started for an
// S3 directory bucket (directoryBucket): the attempt ends not_listable
// before the provider is asked anything. Nor is one started for a Bucket
// whose host does not resolve (swathsource.CheckHost): the attempt ends
// host_not_found.
func (listing *listingProcess) Run(ctx context.Context, target storage.ListingTarget, attempt int64) error {
	if bucket := target.Bucket; bucket != nil && storage.IsDirectoryBucket(bucket.Provider, bucket.Name) {
		listing.ended = &endedAttempt{attempt: attempt, notListable: true}
		return nil
	}
	if host := unresolvedHost(ctx, target.Bucket); host != "" {
		listing.ended = &endedAttempt{attempt: attempt, unresolved: host}
		return nil
	}
	listing.azure = target.Bucket != nil && target.Bucket.Provider == storage.BucketProviderAzure
	if err := listing.clearForAnew(attempt); err != nil {
		return fmt.Errorf("%w: %w", storage.ErrListerNotStarted, err)
	}
	document, err := listing.listingDocument(target, attempt)
	if err != nil {
		return fmt.Errorf("%w: %w", storage.ErrListerNotStarted, err)
	}
	child, err := listing.workspace.StartInventory(listing.files, attempt, document, listing.ownership, listingStopAllowance)
	if err != nil {
		return fmt.Errorf("%w: %w", storage.ErrListerNotStarted, err)
	}

	var stopErr error
	select {
	case <-child.Done():
	case <-ctx.Done():
		stopErr = stopWithin(child, listingStopAllowance)
	}

	end, err := child.End()
	if err != nil {
		return errors.Join(stopErr, err)
	}
	listing.ended = &endedAttempt{attempt: attempt, end: end}
	return stopErr
}

// Outcome is how this process's child said attempt's listing ended
// (endOutcome). A resume's is its report's, as the child ran it through
// swath's command line (swathlist.ListingEnd.ByCommandLine). An attempt
// whose child said nothing, as one that died or was killed, has none: the
// report is read only for a listing no process carries. An attempt Run
// started no child for, of an S3 directory bucket, failed not_listable.
func (listing *listingProcess) Outcome(attempt int64) *storage.ListingOutcome {
	ended := listing.ended
	switch {
	case ended == nil || ended.attempt != attempt:
		return nil
	case ended.notListable:
		return &storage.ListingOutcome{Failed: true, Reason: "not_listable"}
	case ended.unresolved != "":
		return &storage.ListingOutcome{Failed: true, Reason: "host_not_found", Host: ended.unresolved}
	case ended.end.ByCommandLine:
		if ended.end.Result.Status == swath.ListCanceled {
			return &storage.ListingOutcome{Interrupted: true, Reason: string(storage.InterruptionStopped)}
		}
		return listing.workspaceEvidence.Outcome(attempt)
	}
	return listing.endOutcome(ended.end)
}

// unresolvedHost is the host of bucket that the resolver says does not
// exist (swathsource.CheckHost), or "" for a Filesystem, a nil bucket, and
// a host that resolves or could not be asked about.
func unresolvedHost(ctx context.Context, bucket *storage.BucketRefreshBinding) string {
	if bucket == nil {
		return ""
	}

	err := swathsource.CheckHost(ctx, storage.BucketRecord{
		Provider:     bucket.Provider,
		Namespace:    bucket.StorageAccount,
		Name:         bucket.Name,
		Region:       bucket.Region,
		EndpointURL:  bucket.EndpointURL,
		UsePathStyle: bucket.UsePathStyle,
	})
	var unreachable *storage.BucketUnreachableError
	if errors.As(err, &unreachable) {
		return unreachable.Host
	}

	return ""
}

// Release closes this process's lock files and its storage's folder.
func (listing *listingProcess) Release() error {
	return errors.Join(listing.ownership.Release(), listing.workspace.Close())
}

// Abandon removes the lock files and the empty folder of an inventory that
// was never recorded.
func (listing *listingProcess) Abandon() error {
	return errors.Join(listing.ownership.Abandon(), listing.workspace.RemoveFolder(listing.files), listing.workspace.Close())
}
