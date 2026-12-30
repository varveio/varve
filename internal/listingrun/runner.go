// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathrun"
	"github.com/varveio/varve/internal/swathsource"
)

// Runner runs the swath lister for an inventory, in a child process, with
// its files in the inventories folder of its home: the inventory's folder,
// and beside it the owner lock the child inherits, so that the lock is
// held exactly while this process or its child lives
// (swathlist.Ownership). It is the storage.ListingRunner of a
// storage.InventoryLister, and also reads an inventory's supervision,
// resume reason, detailed progress and stored size for it. Build one with
// New.
type Runner struct {
	home       string
	homeFolder *localfs.Folder
	bindings   Bindings
	// reads read a listing that ended, with their bounds; zero is the
	// default.
	reads listingread.Reads

	start childStart
}

// childStart is how a runner starts and stops a listing child, as its
// Options say.
type childStart struct {
	program       func() (string, error)
	arguments     []string
	environment   func() []string
	stopAllowance time.Duration

	ownProcessGroup bool
}

// command is the child's command for one attempt, in the environment
// environment returns now.
func (start childStart) command() swathlist.Command {
	var environment []string
	if start.environment != nil {
		environment = start.environment()
	}
	return swathlist.Command{Args: start.arguments, Env: environment, OwnProcessGroup: start.ownProcessGroup}
}

// resolve is command with the path program resolves now, for the attempt
// about to start. With no program the path stays empty, which
// swathlist refuses to start.
func (start childStart) resolve(command swathlist.Command) (swathlist.Command, error) {
	if start.program == nil {
		return command, nil
	}
	path, err := start.program()
	if err != nil {
		return swathlist.Command{}, err
	}
	command.Path = path
	return command, nil
}

// Bindings reads the binding a storage's inventory is read with, from
// which Inspect learns the target of a listing no process carries. The
// record's store implements it.
type Bindings interface {
	InventoryAttachmentBinding(ctx context.Context, id extid.StorageID) (storage.RefreshBinding, error)
}

// Options are what a Runner takes of its host. None has a default: a
// Runner takes no home, program or environment from the process that
// builds it.
type Options struct {
	// Home is the folder the listings are written under, each in
	// inventories/<storage ID>/<inventory ID> below it. Below Home the
	// runner follows no symbolic link, so a composer resolves any in Home's
	// own path first. It is also the home a storage.InventoryLister puts a
	// listing in use from (storage.InventoryLister.PuttingInUse) and the
	// server's Backend.ListingHome.
	Home string

	// HomeFolder, when non-nil, is the already-open folder for Home (opened
	// via localfs.OpenFolder, localfs.OpenUnlinkedFolder, or
	// localfs.FolderOf). Runner uses HomeFolder for workspace opens,
	// inspections, and listing file removals without reopening Home by path.
	// The caller owns HomeFolder, must keep it open while the Runner and its
	// Files remover are in use, and is responsible for closing it.
	HomeFolder *localfs.Folder

	// Bindings reads a storage's stored binding (Inspect).
	Bindings Bindings

	// Reads read a listing that ended, as listingread reads one Varve made
	// itself.
	Reads listingread.Reads

	// Program and Arguments, which New copies, start the listing child:
	// a program that calls swathlist.RunChild when started with these
	// arguments, as the varve command does for swathlist.ChildArgument.
	// Program gives the program's path, once for each attempt, just before
	// that attempt starts its child: a host that resolves its own
	// executable resolves it again each time, as a server whose binary was
	// renamed or replaced needs, and one with a fixed path returns that
	// path. An error it returns fails that attempt alone, wrapped in
	// storage.ErrListerNotStarted; the next attempt asks again. With no
	// Program, no attempt starts (storage.ErrListerNotStarted).
	Program   func() (string, error)
	Arguments []string

	// Environment returns the child's whole environment, once for each
	// attempt that starts one: nothing of this process's is added. A nil
	// Environment gives the child an empty one. swathlist then takes
	// swath's diagnostics and Varve's token out of it and adds what makes
	// swath take an S3 endpoint only from the listing (swathlist.Command).
	// Its STORAGE_EMULATOR_HOST, when set, also names the GCS emulator a
	// listing of GCS is sent to. It is also read, before the child, to
	// check a Bucket's host (swathsource.CheckListingHost), so it can be
	// called for an attempt that then starts no child.
	Environment func() []string

	// StopAllowance is how long a lister asked to stop (SIGTERM) has to
	// exit before it is killed, and how long one whose parent has died
	// lists on (swathlist.FollowCarrier). It must be positive: every child
	// follows its parent, and on Windows a child is asked to stop through
	// what it follows.
	StopAllowance time.Duration

	// OwnProcessGroup starts each child, on Linux, in a process group of
	// its own, so that what it started, such as a credential command that
	// would otherwise outlive it, is asked to stop with it and ends once
	// it has exited, unless it left the group; when this process dies
	// first, what the child started is not ended. Nor is it when this
	// process cannot observe the child's exit before it is reaped, which
	// is not expected on Linux: then the group is neither signaled nor
	// killed, only the child is signaled, and the listing's Run
	// (storage.ListingProcess.Run) returns the failure, joined to anything
	// else it returns, while the attempt's outcome stays as the child said
	// it. The cost is the terminal: the child leaves the terminal's
	// foreground group, so a command it starts that prompts on the
	// terminal, such as a credential helper asking for a password, is
	// stopped (SIGTTIN) instead of asking. A host with no terminal, such
	// as a server, sets it; off, the default, a child shares this
	// process's group and only the child is signaled. Other systems ignore
	// it (swathlist.Command.OwnProcessGroup).
	OwnProcessGroup bool
}

// New is the runner of options, or an error naming what options lack: a
// positive StopAllowance, or a HomeFolder that supports localfs.Folder.OpenRoot.
func New(options Options) (Runner, error) {
	if options.StopAllowance <= 0 {
		return Runner{}, fmt.Errorf("listingrun: Options.StopAllowance is %v; a runner needs a positive allowance", options.StopAllowance)
	}
	if options.HomeFolder != nil && !options.HomeFolder.HasRoot() {
		return Runner{}, fmt.Errorf("listingrun: Options.HomeFolder: %w (open with localfs.OpenFolder, localfs.OpenUnlinkedFolder, or localfs.FolderOf)", localfs.ErrNoRoot)
	}
	return Runner{
		home:       options.Home,
		homeFolder: options.HomeFolder,
		bindings:   options.Bindings,
		reads:      options.Reads,
		start: childStart{
			program:         options.Program,
			arguments:       slices.Clone(options.Arguments),
			environment:     options.Environment,
			stopAllowance:   options.StopAllowance,
			ownProcessGroup: options.OwnProcessGroup,
		},
	}, nil
}

// Files removes what the runner wrote in its home, by the runner's own
// names and without following a link: the storage.ListingFilesRemover of
// a composition (swathlist.ListingFiles).
func (runner Runner) Files() swathlist.ListingFiles {
	return swathlist.ListingFiles{
		InventoriesDirectory: filepath.Join(runner.home, inventoriesFolder),
		Home:                 runner.homeFolder,
		InventoriesDir:       inventoriesFolder,
	}
}

// inventoriesFolder is the folder of the home that holds each storage's
// folder of inventories.
const inventoriesFolder = "inventories"

// Hold opens the storage's folder of inventories rooted in the home, then
// creates and locks the inventory's lock files and its folder there. What
// it writes stays in that folder as it was opened, even when a symbolic
// link is put in place of one of its folders.
func (runner Runner) Hold(storageID extid.StorageID, id extid.Payload) (storage.ListingProcess, error) {
	var (
		workspace *swathlist.Workspace
		err       error
	)
	if runner.homeFolder != nil {
		workspace, err = swathlist.OpenWorkspaceIn(runner.homeFolder, inventoriesFolder, storageID.String())
	} else {
		workspace, err = swathlist.OpenWorkspace(runner.home, inventoriesFolder, storageID.String())
	}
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

	return &listingProcess{workspaceEvidence: workspaceEvidence{workspace: workspace, files: files, reads: runner.reads}, ownership: ownership, start: runner.start}, nil
}

// Inspect opens the storage's folder of inventories rooted in the home, as
// Hold does, and creates nothing. A folder that is missing, a symbolic
// link, or anything but a folder is an error (swathlist.InspectWorkspace):
// Hold made it before the inventory was recorded, so a reader cannot tell
// from what is in its place whether its listing goes on. The evidence knows
// whether the storage is an Azure container from its stored binding, as a
// listing Run started does from its target.
func (runner Runner) Inspect(ctx context.Context, storageID extid.StorageID, id extid.Payload) (storage.ListingInspection, error) {
	workspace, err := runner.inspect(storageID)
	if err != nil {
		return nil, err
	}

	azure, err := runner.azureContainer(ctx, storageID)
	if err != nil {
		return nil, errors.Join(err, workspace.Close())
	}
	return folderInspection{workspaceEvidence{workspace: workspace, files: workspace.Files(extid.NewInventoryID(id).String()), azure: azure, reads: runner.reads}}, nil
}

// azureContainer reports whether the stored binding of storageID is an
// Azure container's. It asks the storage nothing, so it reads a Bucket
// with a setting this binary does not know as its inventory reads do, and
// one of a provider it does not know as not an Azure container.
func (runner Runner) azureContainer(ctx context.Context, storageID extid.StorageID) (bool, error) {
	if storageID.Type != extid.Bucket {
		return false, nil
	}
	binding, err := runner.bindings.InventoryAttachmentBinding(ctx, storageID)
	if storage.IsProviderNotListable(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	bucket, ok := binding.Bucket()
	return ok && bucket.Provider == storage.BucketProviderAzure, nil
}

func (runner Runner) inspect(storageID extid.StorageID) (*swathlist.Workspace, error) {
	if runner.homeFolder != nil {
		return swathlist.InspectWorkspaceIn(runner.homeFolder, inventoriesFolder, storageID.String())
	}
	return swathlist.InspectWorkspace(runner.home, inventoriesFolder, storageID.String())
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

	// reads read the listing, with their bounds; zero is the default.
	reads listingread.Reads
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
		outcome.Region = listingread.RedirectRegion(report.Message)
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
// unreadable says nothing of it. The read is outside
// listingread.Options.Admit and its reader limits: the workspace reads at
// most its own 64 MiB of the manifest (swathlist.Workspace.ReadManifest).
func (evidence workspaceEvidence) ReachedEnd() bool {
	manifest, err := evidence.workspace.ReadManifest(evidence.files, swathlist.ListedSource{})
	return err == nil && manifest != nil && manifest.ReachedEnd
}

// ReadListing reads the listing in the inventory's folder, through the
// folder as it is opened in the workspace, as a listing Varve made itself
// (listingread.Reads.ReadFolderListing). Inspected folders do not record an
// in-flight importing marker, so beginImport is ignored here; listingProcess
// overrides ReadListing to forward beginImport while the worker owns cleanup.
func (evidence workspaceEvidence) ReadListing(ctx context.Context, binding storage.RefreshBinding, _ func()) (storage.ImportedListing, error) {
	return evidence.readListing(ctx, binding, nil, nil)
}

func (evidence workspaceEvidence) readListing(ctx context.Context, binding storage.RefreshBinding, beginImport func(), volumeID *storage.VolumeID) (storage.ImportedListing, error) {
	open := func() (*os.Root, error) { return evidence.workspace.OpenFolder(evidence.files) }
	return evidence.reads.ReadFolderListing(ctx, binding, open, beginImport, volumeID)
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
		if azure && cause == "unsupported" && listingread.AzureNamespaceUnknown(message) {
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
		case "":
			if swathlist.ConnectFailed(message) {
				return "network", false
			}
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

	// start is how the runner starts its child (Options).
	start childStart
}

var (
	_ storage.ListingInspection = folderInspection{}
	_ storage.ListingProcess    = (*listingProcess)(nil)
)

// ReadListing reads the published listing and calls beginImport once it
// has been opened and is about to be read for settlement.
func (listing *listingProcess) ReadListing(ctx context.Context, binding storage.RefreshBinding, beginImport func()) (storage.ImportedListing, error) {
	var volumeID *storage.VolumeID
	if listing.ended != nil {
		volumeID = listing.ended.end.VolumeID
	}
	return listing.workspaceEvidence.readListing(ctx, binding, beginImport, volumeID)
}

// endedAttempt is how the child of attempt said its listing ended, or
// notListable when Run started none for storage the lister does not read,
// or unresolved, the host that did not resolve, when Run started none for
// a Bucket whose host does not exist, or setting, the environment variable
// that the listing needs, when Run started none without it.
type endedAttempt struct {
	attempt     int64
	end         swathlist.ListingEnd
	notListable bool
	unresolved  string
	setting     string
}

// Run starts the child that lists target into the inventory's folder, or
// resumes the run there (listingDocument), and waits for it to exit. An
// attempt that lists anew after the first clears what an earlier one left
// first (clearForAnew), and is not started when it cannot. Ending ctx
// sends it SIGTERM, and a lister still running Options.StopAllowance later
// is killed. A child that ended without saying how its listing ended is
// an error matching swathlist.ErrListingLost. No child is started for an
// S3 directory bucket (directoryBucket): the attempt ends not_listable
// before the provider is asked anything. Nor is one started for a Bucket
// whose host, as the child's environment would reach it, does not resolve
// (unresolvedHost): the attempt ends host_not_found. Nor is one started
// without a setting it needs (swathlist.SettingError): the attempt ends
// configuration, naming the setting. The host of host_not_found is the
// Bucket's as the record and the child's environment name it now, for a
// resume as for a fresh listing, though a resume lists at the endpoint
// its run recorded, which can differ: a GCS emulator named otherwise
// since, or a region corrected since. A resume whose current host does
// not resolve then ends host_not_found without being resumed, and one
// whose current host resolves goes on, swath classing what the recorded
// endpoint meets. With Options.OwnProcessGroup, a failure to observe the
// child's exit (swathlist.InventoryChild.ObservationErr) is joined to what
// Run returns and changes nothing of the attempt's outcome (Outcome).
func (listing *listingProcess) Run(ctx context.Context, target storage.ListingTarget, attempt int64) error {
	command := listing.start.command()
	if target.Report == nil {
		if bucket := target.Bucket; bucket != nil && storage.IsDirectoryBucket(bucket.Provider, bucket.Name) {
			listing.ended = &endedAttempt{attempt: attempt, notListable: true}
			return nil
		}
		if host := unresolvedHost(ctx, target.Bucket, command.Env); host != "" {
			listing.ended = &endedAttempt{attempt: attempt, unresolved: host}
			return nil
		}
		listing.azure = target.Bucket != nil && target.Bucket.Provider == storage.BucketProviderAzure
	} else {
		listing.azure = false
	}
	if err := listing.clearForAnew(attempt); err != nil {
		return fmt.Errorf("%w: %w", storage.ErrListerNotStarted, err)
	}
	document, err := listing.listingDocument(target, attempt, command.Env)
	if setting, ok := errors.AsType[*swathlist.SettingError](err); ok {
		listing.ended = &endedAttempt{attempt: attempt, setting: setting.Variable}
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %w", storage.ErrListerNotStarted, err)
	}
	command, err = listing.start.resolve(command)
	if err != nil {
		return fmt.Errorf("%w: %w", storage.ErrListerNotStarted, err)
	}
	child, err := listing.workspace.StartInventory(listing.files, attempt, document, command, listing.ownership, listing.start.stopAllowance)
	if err != nil {
		return fmt.Errorf("%w: %w", storage.ErrListerNotStarted, err)
	}

	var stopErr error
	select {
	case <-child.Done():
	case <-ctx.Done():
		stopErr = stopWithin(child, listing.start.stopAllowance)
	}

	end, err := child.End()
	observeErr := child.ObservationErr()
	if err != nil {
		return errors.Join(stopErr, err, observeErr)
	}
	listing.ended = &endedAttempt{attempt: attempt, end: end}
	return errors.Join(stopErr, observeErr)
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
	case ended.setting != "":
		return &storage.ListingOutcome{Failed: true, Reason: "configuration", Setting: ended.setting}
	case ended.end.ByCommandLine:
		if ended.end.Result.Status == swath.ListCanceled {
			return &storage.ListingOutcome{Interrupted: true, Reason: string(storage.InterruptionStopped)}
		}
		return listing.workspaceEvidence.Outcome(attempt)
	}
	return listing.endOutcome(ended.end)
}

// unresolvedHost is the host of bucket that the resolver says does not
// exist, or "" for a Filesystem, a nil bucket, and a host that resolves or
// could not be asked about. It asks where a child started in environment
// sends its listing (swathsource.CheckListingHost): the GCS emulator and
// the proxies are environment's, whatever this process's are. The names
// swathlist takes out of a child's environment (swath's own variables and
// Varve's token) are none of those, so environment as Options.Environment
// gives it is the child's for this check.
func unresolvedHost(ctx context.Context, bucket *storage.BucketRefreshBinding, environment []string) string {
	if bucket == nil {
		return ""
	}

	getenv := func(name string) string { return lookupVariable(environment, name) }
	// The child finds the profile in its own environment's AWS configuration,
	// which can be another than this process's, so the check reads none.
	record := bucket.Record()
	record.Options = maps.Clone(record.Options)
	delete(record.Options, storage.OptionProfile)
	err := swathsource.CheckListingHost(ctx, record, getenv)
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
