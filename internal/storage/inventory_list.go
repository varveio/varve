// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// InventoryListStore is the record an InventoryLister reads and writes.
type InventoryListStore interface {
	// ListFilesystems returns all Filesystems in repository order, for
	// machine-wide refresh.
	ListFilesystems(ctx context.Context) ([]FilesystemRecord, error)

	// GetFilesystemByID reads a Filesystem by ID, or ErrFilesystemNotFound.
	GetFilesystemByID(ctx context.Context, id extid.Payload) (FilesystemRecord, error)

	// GetBucketByID reads a Bucket by ID, or ErrBucketNotFound.
	GetBucketByID(ctx context.Context, id extid.Payload) (BucketRecord, error)

	// InventoryListingBinding is what the lister reads for the storage; a
	// Filesystem of another machine is *OtherMachineError.
	InventoryListingBinding(ctx context.Context, id extid.StorageID) (RefreshBinding, error)

	// InventoryAttachmentBinding is what a listing the lister made
	// describes, read from its folder without asking the storage.
	InventoryAttachmentBinding(ctx context.Context, id extid.StorageID) (RefreshBinding, error)

	// ActiveInventory is the storage's inventory that is pending, running
	// or canceling, and false when it has none.
	ActiveInventory(ctx context.Context, id extid.StorageID) (InventoryRecord, bool, error)

	// ActiveInventories are every inventory that is active.
	ActiveInventories(ctx context.Context) ([]InventoryRecord, error)

	// InsertPendingInventory records a new managed inventory, pending at
	// its first attempt. When the storage has an active one already, it
	// records nothing and returns that one with false.
	InsertPendingInventory(ctx context.Context, row PendingInventory) (InventoryRecord, bool, error)

	// MarkInventoryStarting advances the pending attempt to the starting stage.
	// It returns false if the attempt has already moved on.
	MarkInventoryStarting(ctx context.Context, id extid.Payload, attempt int64) (bool, error)

	// StartInventoryAttempt makes a pending inventory running at its
	// attempt, from at; false when it is not pending at that attempt.
	StartInventoryAttempt(ctx context.Context, id extid.Payload, attempt int64, at time.Time) (bool, error)

	// SettleListing writes how an active managed inventory ended, in one
	// transaction with Varve's own folders that plan returns for the place
	// of the home and the storage as that transaction reads it, with the
	// settlement's use or its refusal, and with retention when the
	// listing was put in use; false when the inventory was not active, or
	// a cancel was asked for that the settlement did not see
	// (CancelSeen), and nothing was written. It returns what that
	// transaction leaves to do after it commits (SettledFolders).
	//
	// It first refuses, writing nothing, what ListingSettlement.Check refuses.
	// plan may run more than once on transaction retry and must be safe to
	// rerun.
	SettleListing(ctx context.Context, settlement ListingSettlement, home string, plan ListingFolderPlan) (bool, SettledFolders, error)

	// GetInventoryRecord reads the inventory id, ErrInventoryNotFound when
	// the record has none.
	GetInventoryRecord(ctx context.Context, id extid.Payload) (InventoryRecord, error)

	// RequestListingCancel makes a pending or running inventory
	// canceling, asked to stop at at, and returns it as that write left
	// it, with true; false when it was neither.
	RequestListingCancel(ctx context.Context, id extid.Payload, at time.Time) (InventoryRecord, bool, error)

	// ListingAttemptState reads what the process that carries attempt of
	// the inventory id reads of it while it runs.
	ListingAttemptState(ctx context.Context, id extid.Payload, attempt int64) (ListingAttemptState, error)

	// ResumeListing makes an interrupted managed inventory pending at its
	// next attempt and returns it with true. When its storage has another
	// active inventory, it returns that one with false; when the
	// inventory is no longer interrupted at that attempt, false alone.
	ResumeListing(ctx context.Context, resume ListingResume) (InventoryRecord, bool, error)

	CommitSettler
}

// PendingInventory is a managed inventory as createInventory records it.
type PendingInventory struct {
	ID               extid.Payload
	StorageID        extid.StorageID
	RequestedAt      time.Time
	Anonymous        bool
	ReportFormat     string
	ReportRequestKey string
}

// ListingSettlement is how one attempt of a managed inventory ended: the
// status it ended in and what that status holds, Result for completed and
// ListingError for failed, each nil otherwise.
type ListingSettlement struct {
	ID        extid.Payload
	StorageID extid.StorageID
	Attempt   int64

	// CancelSeen is whether a cancel had been asked for when Status was
	// decided; a settlement that did not see one asked for since is not
	// written.
	CancelSeen bool

	InterruptionReason InterruptionReason
	Status             InventoryStatus
	FinishedAt         time.Time
	StorageMatch       InventoryStorageMatch
	Result             *InventoryResult
	ListingError       *InventoryError

	// Use puts a completed listing of the whole storage in use in the
	// settling transaction, read from the listing before that transaction
	// began (createInventory, One transaction settles it, step 2).
	// UseRefusal is, in its place, why putting it in use was refused
	// before then, which that transaction records as its use_error. Both
	// are nil for every other ending.
	Use        *InventoryUse
	UseRefusal *InventoryError

	// By is who settles it: retention is applied for SettledByWrite
	// alone, so a read deletes no inventory.
	By SettledBy
}

// ListingOutcome is what the lister reported of an attempt that stopped:
// Failed when no other attempt can carry it on, with the contract's
// LISTING_FAILED reason; Interrupted when it was stopped before its end
// and another attempt can carry it on; neither when it ran to its end.
type ListingOutcome struct {
	Failed bool
	Reason string

	// Host is, for the reason host_not_found, the Bucket's host that does
	// not resolve; "" otherwise.
	Host string

	// Region is the S3 region reported for a region_redirect, when known.
	Region string

	// Setting is, for the reason configuration, the environment variable
	// of the listing host that is unset or cannot be read, when one is why.
	Setting string

	Interrupted bool
}

// ListingSettingMessage says that a listing needs the environment variable
// setting, which is unset or cannot be read.
func ListingSettingMessage(setting string) string {
	return setting + " is not set or does not give the listing what it needs, so set it for the Varve server (or for the command when no server is used)"
}

// RegionRedirectMessage describes the S3 redirect using its reported region when known.
func RegionRedirectMessage(region string) string {
	if region != "" {
		return "the bucket is in another region (" + region + ")"
	}
	return "the bucket is in another region"
}

// ListingRunner runs the lister Varve ships for one inventory, whose files
// are in its folder under the inventories folder of the record.
type ListingRunner interface {
	// Hold takes what shows that this process carries the inventory's
	// listing, making the inventory's folder; another process sees it
	// until the listing it starts has ended.
	Hold(storageID extid.StorageID, id extid.Payload) (ListingProcess, error)

	// Inspect opens the inventory's files as they are now, for a reader
	// that would settle an inventory no process carries. A folder of them
	// that is missing, or is not the one Hold made, as a symbolic link put
	// in its place, is an error that is an *fs.PathError: a replacement is
	// never followed.
	Inspect(ctx context.Context, storageID extid.StorageID, id extid.Payload) (ListingInspection, error)

	// Reopen takes again what Hold took, for another attempt of an
	// inventory whose folder is there. A folder that is gone is an error
	// matching ErrListingFilesMissing.
	Reopen(storageID extid.StorageID, id extid.Payload) (ListingProcess, error)

	// Progress reads the latest report the lister wrote of how far the
	// listing in the inventory's folder has got, including retained counts
	// and phase, nil when there is none.
	Progress(storageID extid.StorageID, id extid.Payload) *InventoryProgress

	// InventorySupervised reports whether the workspace's supervisor lock
	// is held, or nil when supervision cannot be determined.
	InventorySupervised(ctx context.Context, storageID extid.StorageID, id extid.Payload) *bool

	// InventoryResumeReason reports how a new attempt would start for an
	// interrupted inventory from its workspace, or empty when unknown.
	InventoryResumeReason(storageID extid.StorageID, id extid.Payload) InventoryResumeReason

	// InventoryStoredBytes measures a managed inventory's stored manifests
	// and distinct listing files, or nil when unknown.
	InventoryStoredBytes(ctx context.Context, storageID extid.StorageID, id extid.Payload, digest string) *int64
}

// ListingEvidence is what the lister left of an inventory's attempt, read
// through its files as they were opened, never through a path looked up
// again.
type ListingEvidence interface {
	// Outcome reads what the lister reported of attempt, nil when it
	// reported nothing.
	Outcome(attempt int64) *ListingOutcome

	// ReachedEnd reports whether the listing in the inventory's folder
	// says the lister stopped at the end of its scope, and not before.
	ReachedEnd() bool

	// ReadListing reads the listing in the inventory's folder as
	// commitInventory reads a listing, so both tally it alike. When
	// beginImport is non-nil, the reader calls it once the published
	// listing has been opened and is about to be read for settlement.
	ReadListing(ctx context.Context, binding RefreshBinding, beginImport func()) (ImportedListing, error)
}

// ListingInspection is an inventory's files as Inspect opened them.
type ListingInspection interface {
	ListingEvidence

	// Carried reports whether any process carries the inventory's
	// listing. It is never true for a process that has ended.
	Carried() (bool, error)

	// Close closes what Inspect opened.
	Close() error
}

// ListingProcess is one inventory's listing as this process carries it,
// whose evidence is read through the folder it was held in.
type ListingProcess interface {
	ListingEvidence

	// Run lists target into the inventory's folder for attempt, carrying
	// on from the checkpoint when attempt is not the first and the folder
	// holds one (Checkpointed), and returns when the lister has exited.
	// Ending ctx asks the lister to stop; one that has not stopped within
	// the runner's stop allowance is ended, and Run waits for it. A lister
	// that could not be started is an error matching ErrListerNotStarted.
	Run(ctx context.Context, target ListingTarget, attempt int64) error

	// Checkpointed reports whether the inventory's folder holds a
	// checkpoint that another attempt carries on from.
	Checkpointed() bool

	// Release gives up what Hold took, once the listing has settled.
	Release() error

	// Abandon releases and removes what Hold made, for an inventory that
	// was never recorded.
	Abandon() error
}

// listingFailed is the code of an inventory that ended failed.
const listingFailed = "LISTING_FAILED"

// ErrListerNotStarted is a lister that ListingProcess.Run could not start:
// its attempt has failed, and no other attempt would start it either.
var ErrListerNotStarted = errors.New("the lister could not be started")

// InventoryLister lists a storage as a new managed inventory
// (createInventory), carries the listing while this process runs, and
// settles every active inventory no process carries any more. Close stops
// what it carries, within the time its caller gives.
type InventoryLister struct {
	store        InventoryListStore
	support      ListingSupport
	listingFiles ListingFilesRemover
	runner       ListingRunner
	home         OwnHome
	homeValid    bool
	now          func() time.Time
	random       io.Reader

	// use reads a completed listing to put it in use; its zero value
	// puts none in use (PuttingInUse).
	use listingUse

	// source checks the root of a new listing of a Filesystem; nil checks
	// nothing (CheckingSource).
	source ListingSource

	// toolAvailable probes whether an external CLI tool (such as duckdb) is
	// available on the server host; nil treats required tools as unavailable.
	toolAvailable func(string) bool

	// logger records why what a retention deleted was not all removed;
	// nil records nothing (LoggingTo).
	logger *slog.Logger

	// poll is how often a carried attempt reads whether another process
	// asked it to stop.
	poll time.Duration

	carried carriedListings

	// commits shows which process carries a commit; nil settles none
	// (SettlingCommits).
	commits CommitHolds

	// analyzer makes the analyses that this process carries; nil makes none
	// (Analyzing).
	analyzer *Service
	analyses inventoryAnalyses

	// deletions are what the retention of this lister's settlements deleted.
	deletions *InventoryDeletions
}

// NewInventoryLister returns the lister of the record store, whose home,
// when homeValid, is where Varve's own folders are registered. It requires
// support, which checks a storage before its listing starts. A nil
// listingFiles leaves the listing files a settlement drops where they are.
func NewInventoryLister(store InventoryListStore, support ListingSupport, listingFiles ListingFilesRemover, runner ListingRunner, home OwnHome, homeValid bool) *InventoryLister {
	lifetime, stop := context.WithCancel(context.Background())
	return &InventoryLister{
		store:        store,
		support:      support,
		listingFiles: listingFiles,
		runner:       runner,
		home:         home,
		homeValid:    homeValid,
		now:          time.Now,
		random:       rand.Reader,
		poll:         cancelPoll,
		deletions:    newInventoryDeletions(),
		analyses:     inventoryAnalyses{last: map[extid.StorageID]*AnalysisState{}},
		carried:      carriedListings{running: map[carriedWork]*carriedListing{}, lifetime: lifetime, stop: stop},
	}
}

// listingUse is what putting a completed listing in use reads it with:
// the refresher, and the home whose inventories folder holds the listing.
type listingUse struct {
	refresher *Refresher
	home      string
}

// LoggingTo makes lister log to logger why the files of an inventory its
// retention deleted were not all removed, and why the files of an active
// inventory could not be read, and returns it. A lister logs nothing until
// it is given a logger.
func (lister *InventoryLister) LoggingTo(logger *slog.Logger) *InventoryLister {
	lister.logger = logger
	return lister
}

// PuttingInUse makes lister put each listing of the whole storage that
// completes in use, reading it with refresher from its folder under home,
// and returns it.
func (lister *InventoryLister) PuttingInUse(refresher *Refresher, home string) *InventoryLister {
	lister.use = listingUse{refresher: refresher, home: home}
	return lister
}

// ListingSource checks, before each attempt of a listing of a Filesystem
// is started, that what it would read is the Filesystem: the root at the
// file: locator the attempt's target was read from, opened as a refresh
// opens it, following no symbolic link. Its error is the refusal.
type ListingSource interface {
	CheckFilesystemSource(ctx context.Context, locator string) error
}

// CheckingSource makes lister check the root of each attempt of a listing
// of a Filesystem it starts with source, after the checks of
// createInventory or resumeInventory and before it records the attempt,
// and returns it.
func (lister *InventoryLister) CheckingSource(source ListingSource) *InventoryLister {
	lister.source = source
	return lister
}

// CheckingTools configures the probe used to check whether a required external
// CLI tool (such as duckdb) is available before starting a server-side report
// conversion.
func (lister *InventoryLister) CheckingTools(probe func(string) bool) *InventoryLister {
	lister.toolAvailable = probe
	return lister
}

// WithClock overrides the clock used for timestamps and report freshness
// checks; a nil clock keeps time.Now.
func (lister *InventoryLister) WithClock(now func() time.Time) *InventoryLister {
	if now != nil {
		lister.now = now
	}
	return lister
}

// errListingsKeepEnding is a create whose every insert lost to a listing of
// the storage that had ended before it could be joined.
var errListingsKeepEnding = apierr.New(apierr.CodeUnavailable, "listings of this storage keep ending as they are recorded; ask again", nil)

// errStopping refuses a listing that would start once Close has begun.
var errStopping = apierr.New(apierr.CodeUnavailable, "the server is stopping and starts no listing", nil)

// errCarried refuses to carry a listing this process carries already.
var errCarried = errors.New("this process carries the listing already")

// InventoryAuthMode is the auth mode a record stores for a listing made
// without credentials when anonymous, and with them otherwise.
func InventoryAuthMode(anonymous bool) string {
	if anonymous {
		return "anonymous"
	}
	return "signed"
}
