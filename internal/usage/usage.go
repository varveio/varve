// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package usage computes the storage usage report of one path in one attached
// Swath run: where the bytes are, what the files are, what the record says about
// them, and which of them are worth inspecting. It reads the run through swath's
// Walk and stores nothing. A report of a Bucket inventory that asks for the
// summary alone, of a scope with enough objects for each target, is instead
// counted by swath's Summarize, a target for the scope, each child and each
// registered path, without reading each object (summarized.go).
//
// # Why this is plain Go and not DuckDB
//
// This package is hand-written so that Varve does not have to import DuckDB.
// Linked in, DuckDB adds about 75 to 90 MB and cgo to a release build that is
// CGO-free today, a second Parquet reader beside the swath reader module, and a
// separate route to remote runs, since its httpfs extension is not bundled and
// reads GCS only through HMAC keys that Varve does not use. Here a remote run
// needs nothing beyond the dataset that browsing already opened.
//
// The cost is real. DuckDB has a vectorized parallel engine full of optimizations
// that this code will not grow, and every panel here is hand-written. It gives exact
// results where this package approximates or caps: MedianSize and TopPercentBytes
// come from a histogram, and Types and the inspection lists stop tracking
// new groups at a limit and say so. What favors Go today is that one pass feeds
// every panel, while DuckDB as written runs one query per panel; see the note below
// for measurements. Expect to revisit this if panels keep growing, if free-form
// queries or joins across Buckets are wanted, or if a local copy of each run becomes
// acceptable.
//
// To keep that decision honest, each function that defines a number carries the
// DuckDB SQL that would replace it, in a comment that starts "DuckDB name:".
// TestDuckDBParity runs those comments through the duckdb command-line tool and
// compares the results with Compute, so the SQL is proven and cannot drift. The
// tool is a developer aid; it is not a dependency of Varve. The queries read this
// view, with $scope bound to the requested prefix:
//
//	CREATE VIEW objects AS
//	SELECT
//	  key,
//	  size,
//	  last_modified,
//	  storage_class,
//	  substr(key, length($scope) + 1) AS rest,
//	  regexp_extract(key, '[^/]*$') AS leaf,
//	  CASE
//	    WHEN epoch_us(last_modified) > $reference_us THEN -1
//	    ELSE ($reference_us - epoch_us(last_modified)) // 86400000000
//	  END AS age_days
//	FROM read_parquet('run/data/*.parquet')
//	WHERE starts_with(key, $scope);
//
// A filter is more WHERE clauses on that view.
//
// All reading lives in scan.go, behind Compute, so the scan can be replaced
// without touching callers.
package usage

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/storagepath"
)

// ErrInvalidRequest reports a request Compute cannot answer: no dataset, a
// malformed scope or a negative limit.
var ErrInvalidRequest = errors.New("usage: invalid request")

const (
	defaultTopChildren = 10

	// collapseLimit bounds how many single-child levels one read descends.
	collapseLimit = 16
)

// Ranking chooses the measure that orders children, registered paths and
// Heaviest.Files.
type Ranking int

const (
	// RankByBytes orders by Bytes: a Bucket's sizes, or a Filesystem's
	// file lengths under FilesystemMeasures.
	RankByBytes Ranking = iota

	// RankByObjects orders by object count.
	RankByObjects

	// RankByAllocation orders by the known part of Allocation, a
	// Filesystem's space on disk under FilesystemMeasures: an entry whose
	// blocks are unknown adds nothing to it.
	RankByAllocation
)

// Bytes is the figure ranking weighs measure's bytes by: the known part of
// its Allocation under RankByAllocation, and its Bytes otherwise, so
// Heaviest.Files and the share it keeps are of that figure.
func (ranking Ranking) Bytes(measure Measure) int64 {
	if ranking == RankByAllocation {
		return measure.Allocation.Bytes
	}

	return measure.Bytes
}

// Batch is one batch of objects in key order, borrowed from the scanner: its
// keys, storage classes and kinds are valid only until the callback returns.
// Kind is false for a Bucket's object; a Filesystem's entry has one, and only
// a file entry is counted as an object. Identity says whether a refresh's
// tally counts a Filesystem entry, and which file a hard-linked one is.
type Batch interface {
	Len() int
	Key(i int) []byte
	Size(i int) int64
	LastModified(i int) (micros int64, ok bool)
	StorageClass(i int) ([]byte, bool)
	Kind(i int) ([]byte, bool)
	Identity(i int) Identity
}

// Scanner hands fn every current object under prefix in batches, from up to
// workers goroutines at once, after checking each one. Walked is the
// scanner of a listing; tests substitute rows held in memory.
type Scanner interface {
	ScanBatches(ctx context.Context, prefix []byte, workers int, fn func(Batch) error) error
}

// Walker is the one listing question a usage report asks: swath's Walk, live
// or over an inventory. The report asks for concurrent emits
// (listing.WalkRequest.ConcurrentEmit); a wrapper whose own emit is not
// safe for concurrent use clears that before it walks.
type Walker interface {
	Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error)
}

// Walked scans what walker's Walk hands on. An object counts its size, and
// a Filesystem entry its space on disk (allocated bytes) by the rules of a
// refresh's tally (Identity). A local scope the listing lacks, or has as
// another kind, holds no objects.
func Walked(walker Walker) Scanner {
	return walkedObjects{walker: walker}
}

// WalkedPublicBucket scans a transient Bucket. A provider that reports a
// missing Bucket fails the read, even when the walk emitted no entries.
func WalkedPublicBucket(walker Walker) Scanner {
	return walkedObjects{walker: walker, requireBucket: true}
}

// WalkedFilesystem is Walked over a Filesystem listing kept to one
// filesystem, stopping where bounds stops a refresh's walk: a scope below
// such a place holds no objects.
func WalkedFilesystem(walker Walker, bounds *Bounds) Scanner {
	return walkedObjects{walker: walker, bounds: bounds}
}

// WalkedLengths scans a Filesystem inventory for a usage report with both sizes.
// Its ranking counts file lengths. Each place also counts its blocks.
// The listing must record each entry's identity where it records the
// entry at all, as one read with stat does: an entry of a known kind
// other than a directory without it refuses the read (ErrIdentityUnknown),
// as a listing that records no link counts would. An entry of kind
// unknown is left out (Result.UncountedEntries).
func WalkedLengths(walker Walker, bounds *Bounds) Scanner {
	return walkedObjects{walker: walker, bounds: bounds, lengths: true}
}

// WalkedLinksLengths is WalkedLengths over a listing that reads each
// entry's identity through a handle of its own, which can fail for one
// entry, as swath's links tier on Windows does: an entry without its
// identity is left out of every figure and counted in
// Result.UncountedEntries rather than refusing the read.
func WalkedLinksLengths(walker Walker, bounds *Bounds) Scanner {
	return walkedObjects{walker: walker, bounds: bounds, lengths: true, partialIdentity: true}
}

// WalkedLiveFilesystem counts a rooted live walk that already excludes
// descendants of nested mounts. It keeps verified boundary rows.
func WalkedLiveFilesystem(walker Walker, device *uint64) Scanner {
	return walkedObjects{walker: walker, bounds: NewBounds(nil, device), lengths: true, live: true}
}

// WalkedEntryTree scans a remote or imported EntryTree inventory (such as HDFS
// or an external listing). Every regular file counts by logical length without
// POSIX link-count identity or block allocation; non-file entries (directories,
// symlinks, hardlinks, other) contribute zero file bytes.
func WalkedEntryTree(walker Walker) Scanner {
	return walkedObjects{walker: walker, lengths: true, tree: true}
}

// ErrLengthUnknown reports a Filesystem listing that records no lengths at
// all, a listing of names alone.
var ErrLengthUnknown = errors.New("usage: file lengths are unknown")

// ErrFolderLimit is Compute's refusal of a read that would hold the
// figures of more folders than Request.FolderLimit.
var ErrFolderLimit = errors.New("usage: the read holds more folders than its limit")

// ErrIdentityUnknown reports a Filesystem listing that records lengths but
// not the link counts that tell a file with several names, as swath's stat
// tier on Windows does for every file (WalkedLengths).
var ErrIdentityUnknown = errors.New("usage: link counts are unknown")

// walkFailureKey carries the pool's first-cause recorder through scanner wrappers.
type walkFailureKey struct{}

// walkBuffer is what one call of a walk's emit uses: the storage class
// labels met (entryBatch.classes) and the entries Bounds keeps.
type walkBuffer struct {
	classes map[string][]byte
	kept    []listing.Entry
}

type walkedObjects struct {
	requireBucket   bool
	lengths         bool
	live            bool
	partialIdentity bool
	tree            bool
	walker          Walker
	bounds          *Bounds
}

func (objects walkedObjects) ScanBatches(ctx context.Context, prefix []byte, workers int, fn func(Batch) error) error {
	if objects.bounds != nil && !objects.live {
		reached, err := objects.bounds.Enter(ctx, prefix)
		if err != nil || !reached {
			return err
		}
	}

	// The walk reads the whole of prefix once, so it bypasses the byte cache
	// of a remote inventory rather than evicting the pages browsing
	// revisits. The reads that answer without a walk (summarized) keep it.
	ctx = objfile.WithCacheMode(ctx, objfile.CacheBypass)

	// A walker that supports it hands batches over from several goroutines
	// at once (ConcurrentEmit), so each call takes its own class cache and kept
	// entries; fn, the pool's delivery, copies each batch on the goroutine
	// that hands it over.
	buffers := sync.Pool{New: func() any { return &walkBuffer{classes: map[string][]byte{}} }}
	request := listing.WalkRequest{Prefix: prefix, Workers: workers, ConcurrentEmit: true}
	summary, err := objects.walker.Walk(ctx, request, func(walked listing.WalkBatch) error {
		buffer := buffers.Get().(*walkBuffer)
		defer buffers.Put(buffer)
		entries := walked.Entries
		if objects.bounds != nil {
			buffer.kept = objects.bounds.Keep(entries, buffer.kept[:0])
			entries = buffer.kept
		}
		batch := entryBatch{lengths: objects.lengths, entries: entries, classes: buffer.classes, bounds: objects.bounds, live: objects.live, partialIdentity: objects.partialIdentity, tree: objects.tree}
		if err := batch.check(); err != nil {
			// Record the failure before the walker can release any held counts.
			if fail, ok := ctx.Value(walkFailureKey{}).(context.CancelCauseFunc); ok {
				fail(err)
			}
			return err
		}
		return fn(batch)
	})
	if !objects.requireBucket && err != nil && summary.Entries == 0 && missingScope(err) {
		return nil
	}
	if err != nil || objects.bounds == nil || objects.live {
		return err
	}

	again, err := objects.bounds.Settle(ctx)
	if err == nil && again {
		return errRescan
	}
	return err
}

// missingScope reports the error of a walk whose local scope is not a
// directory of the listing, rather than one that could not read it.
func missingScope(err error) bool {
	return errors.Is(err, listing.ErrNotDirectory) || errors.Is(err, listing.ErrNotFound)
}

// entryKinds are the labels a usage report counts a Filesystem entry's kind by.
var entryKinds = [...][]byte{
	listing.KindFile:     []byte("file"),
	listing.KindDir:      []byte("dir"),
	listing.KindSymlink:  []byte("symlink"),
	listing.KindHardlink: []byte("hardlink"),
	listing.KindOther:    []byte("other"),
	listing.KindUnknown:  []byte("unknown"),
}

// entryBatch is a walk's batch as a Batch. classes holds one copy of each
// storage class met.
type entryBatch struct {
	lengths         bool
	live            bool
	partialIdentity bool
	tree            bool
	entries         []listing.Entry
	classes         map[string][]byte
	bounds          *Bounds
}

// check refuses an entry of no kind a usage report counts, and in an
// inventory read for lengths an entry of a known kind without its identity
// unless the listing can lose one entry's identity (WalkedLinksLengths) or
// is an EntryTree schema without POSIX link counts (WalkedEntryTree). A
// Filesystem entry the listing does not identify, or with no space on disk
// outside lengths, otherwise counts in no figure (Identity) but
// Result.UncountedEntries, as a refresh leaves it out and truncates; an
// object or a Filesystem file with no length counts in Measure.Unsized
// (Size). swath refuses a negative size.
func (batch entryBatch) check() error {
	for i := range batch.entries {
		entry := &batch.entries[i]
		switch {
		case batch.lengths && !batch.live && !batch.partialIdentity && !batch.tree && entry.Kind != listing.KindUnknown && !identifiedEntry(entry).Counted:
			return ErrIdentityUnknown
		case entry.Kind == listing.KindObject:
		case int(entry.Kind) >= len(entryKinds) || entryKinds[entry.Kind] == nil:
			return fmt.Errorf("%w: an entry of kind %s", ErrInvalidObject, entry.Kind)
		}
	}

	return nil
}

func (batch entryBatch) Len() int { return len(batch.entries) }

func (batch entryBatch) Key(i int) []byte { return batch.entries[i].Key }

func (batch entryBatch) Size(i int) int64 {
	entry := &batch.entries[i]
	switch {
	case entry.Kind == listing.KindObject || batch.lengths && entry.Kind == listing.KindFile:
		if entry.Size == nil {
			return unknownLength
		}
		return *entry.Size
	case batch.lengths || batch.bounds.Uncertain(*entry):
		return 0
	case entry.AllocatedBytes != nil:
		return *entry.AllocatedBytes
	}
	return 0
}

// LastModified is the entry's modification time; one outside the years 1 to
// 9999, which RFC 3339 cannot carry, is unknown.
func (batch entryBatch) LastModified(i int) (int64, bool) {
	modified := batch.entries[i].LastModified
	if modified == nil {
		return 0, false
	}
	if !datable(*modified) {
		return 0, false
	}
	return modified.UnixMicro(), true
}

// datable reports whether RFC 3339 can carry a time: its year is 1 to 9999.
func datable(at time.Time) bool {
	year := at.UTC().Year()
	return year >= 1 && year <= 9999
}

func (batch entryBatch) StorageClass(i int) ([]byte, bool) {
	class := batch.entries[i].StorageClass
	if class == nil {
		return nil, false
	}

	label, ok := batch.classes[*class]
	if !ok {
		// The walk's class is valid only during its batch; the cache
		// outlives it.
		label = []byte(*class)
		batch.classes[string(label)] = label
	}
	return label, true
}

func (batch entryBatch) Identity(i int) Identity {
	entry := &batch.entries[i]
	if batch.tree {
		if entry.Kind == listing.KindUnknown {
			return Identity{}
		}
		return Identity{Counted: true, allocation: Allocation{Missing: 1}}
	}
	if !batch.lengths {
		return identityOf(entry)
	}
	identity := identifiedEntry(entry)
	switch {
	case batch.bounds.NestedMount(*entry):
		// The verified boundary row is kept and is in no figure.
	case entry.AllocatedBytes == nil || batch.bounds.Uncertain(*entry):
		identity.allocation.Missing = 1
	default:
		identity.allocation = Allocation{Bytes: *entry.AllocatedBytes, Known: 1}
	}
	return identity
}

func (batch entryBatch) Kind(i int) ([]byte, bool) {
	kind := batch.entries[i].Kind
	if kind == listing.KindObject {
		return nil, false
	}
	return entryKinds[kind], true
}

func (batch entryBatch) folderIssue(i int) FolderIssue {
	entry := &batch.entries[i]
	if batch.bounds == nil || entry.Kind != listing.KindDir {
		return FolderReadable
	}
	switch {
	case entry.Device == nil || batch.bounds.root == nil:
		return FolderUnread
	case *entry.Device != *batch.bounds.root:
		return FolderNestedMount
	}

	return FolderReadable
}

// Run is the single input of a usage report: one attached Swath run, opened by the
// reader, with the manifest SHA-256 and publication time it was admitted with.
// The caller keeps Objects open until Compute returns.
type Run struct {
	Objects     Scanner
	ID          string
	PublishedAt time.Time

	// UnreadEntries is how many entries the listing could not read; they
	// and anything under them are in no count.
	UnreadEntries int64

	// ScopeUnreadEntries is how many of them bear on the scope a report
	// asked for, when the listing records the place of each; nil when it
	// does not, and then any of UnreadEntries may. Compute does not read
	// it.
	ScopeUnreadEntries *int64

	// Space is the space of the filesystem holding the listed root, as the
	// listing measured it, or nil when the listing did not record it. It is
	// reported beside the summary and never enters a count.
	Space *FilesystemSpace

	// BelowRoot says that a Filesystem's listing starts at a folder below
	// the root, which Objects supplies (UnrecordedDirectory): the root's
	// own entry is then of no listing, and no figure counts it.
	BelowRoot bool

	// RootAllocatedBytes is the whole Filesystem root directory's own
	// allocation measured by the listing, or nil when unknown.
	RootAllocatedBytes *int64

	// Summaries, when set, counts the Bucket inventory Objects scans by
	// key prefix. Compute then answers a request for the summary alone
	// from the counts of the scope, its children and its registered
	// paths, without a scan (summarized).
	Summaries Summarizer

	// SummaryTargetRows is the least rows under the scope that each
	// target of a summary must stand for, or the scope is scanned
	// instead (summarized); 0 summarizes whatever the rows.
	SummaryTargetRows int64

	// Levels, when set, pages the names of the Bucket inventory Objects
	// scans, by which Compute finds the single child folders
	// CollapseSingleChild descends (singleChildScope).
	Levels Pager
}

// Pager is one level of a listing in key order: swath's Page.
type Pager interface {
	Page(ctx context.Context, request listing.PageRequest) (listing.Page, error)
}

// FilesystemSpace is a filesystem's space as a listing measured it. Free can
// exceed Total where Total is within a user's quota.
type FilesystemSpace struct {
	TotalBytes     int64
	FreeBytes      int64
	AvailableBytes int64
	MeasuredAt     time.Time
}

// Registration is one registered path in the storage with its direct meaning.
// MountedRoot says the path is the root of another storage placed there
// (Mounted): no registration above it governs it or anything below it, and
// its description, as the run's own root's, describes nothing.
type Registration struct {
	Path        string
	Description string
	Tags        map[string]string
	MountedRoot bool
	// Automatic is a folder a build of stored totals registered for its
	// figures alone: its storage.PathRecord.RegistrationMethod is not
	// RegisteredManually. A usage report counts
	// by the registered paths it is given; the caller leaves these out
	// where a share of the manual registrations is asked for.
	Automatic bool
}

// TagFilter keeps objects whose effective value of Key is Value. An empty Value
// keeps objects that have no value.
type TagFilter struct {
	Key   string
	Value string
}

// Range keeps a figure or time in [GTE, LT), a nil bound open. A file with
// no value is kept by no range, both bounds open included.
type Range[T any] struct {
	GTE, LT *T
}

// Filter narrows the objects every panel counts, its fields combining with
// AND; a nil or empty field does not filter.
//
// Tags given for one key are alternatives to each other. FileSize, OnDisk
// and Size keep a file by its length, its space on disk, and the figure it
// is shown by: OnDisk's under FilesystemMeasures, FileSize's otherwise.
// Modified keeps a file by its modification time, which an undated file
// has none of; one dated after the run keeps its time. Types keeps a file whose
// extension, a label of Result.Types, is one of them, "" for none.
// Nothing keeps no file. Condition keeps the files it matches.
type Filter struct {
	Tags                   []TagFilter
	FileSize, OnDisk, Size *Range[int64]
	Modified               *Range[time.Time]
	Types                  []string
	Nothing                bool
	Condition              FileCondition
}

// FileCondition is a condition on a file that a Filter's other fields
// cannot express. TagKeys are the tags it reads, and ReadsFacts says it
// reads more of a file than its tags. One that does not is evaluated once
// for each registered path; one that does, for each file.
type FileCondition interface {
	TagKeys() []string
	ReadsFacts() bool
	MatchesFile(row FileRow) bool
}

// FileRow is what a FileCondition reads of one file: Tags, the effective
// values of its TagKeys at the file; its length, space on disk and the
// figure it is shown by; its modification time; and its extension, as
// Result.Types labels it, "" for none. A figure or time the file has none
// of is nil, and a tag it has no value of is absent.
type FileRow struct {
	Tags                   map[string]string
	FileSize, OnDisk, Size *int64
	Modified               *time.Time
	Ext                    string
}

// Request selects the path to summarize. Scope is empty for the whole run or a
// literal prefix ending in "/". TopChildren of zero means the default.
// ChildDepth values above one include nested folders beneath the listed children.
// Resolution sets the unit of Result.Timeline. ClassMinimums holds the least
// bytes a provider bills for one object of a storage class, which
// Result.Classes counts in Billable; a class it does not name bills its bytes.
//
// Registrations must hold every registered path in the storage, including
// paths above Scope, whose meaning is inherited into it. Components states
// that they are Filesystem paths, components with no trailing "/": "a/b"
// governs the entry at "a/b" and everything under the directory "a/b/".
//
// CollapseSingleChild descends through levels that hold one child and no direct
// objects, because such a level has nothing to compare. A filter never changes
// that choice: it is made on every object in scope, so narrowing a view cannot
// move it. Result.Scope reports the level actually summarized.
type Request struct {
	// FilesystemMeasures requests lengths and allocations from a Filesystem listing
	// and a partition by nearest registered path.
	FilesystemMeasures  bool
	Scope               string
	TopChildren         int
	ChildDepth          int
	Ranking             Ranking
	CollapseSingleChild bool
	Registrations       []Registration
	Components          bool
	Filter              Filter
	Resolution          Resolution
	Reference           time.Time // Listing finish for age and modification filters, when recorded.
	DescribeRoot        bool      // Include a description on the storage root in coverage.
	ClassMinimums       map[string]int64

	// Largest requests every folder under the scope, at every depth, in
	// Result.Children, each with its Entries, and Result.Heaviest; it
	// overrides ChildDepth. Memory grows with every folder in the scope.
	Largest bool

	// TotalsOnly asks for the scope's figures without its child folders,
	// as getUsage's depth 0 does: where nothing else asks for folders
	// (holdsFolders), the read holds none, its Result has no Children,
	// and a Bucket's child folder that holds one object alone, at its own
	// key (Folder.SoleObject), is counted in Direct and DirectClasses
	// instead (soleMarkers).
	TotalsOnly bool

	// FolderLimit bounds the folders a read holds the figures of at once:
	// the child folders, and below a ChildDepth above 1, or under Largest,
	// the folders under them; each worker of a scan holds its own of a
	// folder whose keys it reads. Past it Compute fails with
	// ErrFolderLimit, as soon as a batch takes it past. Zero bounds
	// nothing. A read that holds no folder (holdsFolders) is not bounded
	// by it.
	FolderLimit int

	// Parts selects the analysis panels to count. A panel not selected is
	// not counted, and its fields of Result are left zero.
	Parts Parts
}

// holdsFolders reports whether a read holds the figures of folders under
// the scope: all but one of the totals alone (TotalsOnly) that no deeper
// tree, largest view, inspection, hints or collapse to a single child
// asks for.
func (request Request) holdsFolders() bool {
	return !request.TotalsOnly || request.ChildDepth > 0 || request.Largest || request.CollapseSingleChild || request.Parts&(PartInspection|PartHints) != 0
}

// Parts is a set of analysis panels of Result. Every request gets the
// summary: Scoped, Total, Direct, the children and their classes,
// Classes, Registered, Unregistered and, under Request.Largest, Heaviest.
type Parts uint16

const (
	// PartSizes is Sizes.
	PartSizes Parts = 1 << iota
	// PartMedianSize is MedianSize.
	PartMedianSize
	// PartTopPercentBytes is TopPercentBytes.
	PartTopPercentBytes
	// PartAges is Ages.
	PartAges
	// PartTimeline is Timeline.
	PartTimeline
	// PartTypes is Types.
	PartTypes
	// PartTags is Tags.
	PartTags
	// PartHints is each child's Hint, chosen from the tag breakdowns
	// that PartTags reports.
	PartHints
	// PartDescribed is Described.
	PartDescribed
	// PartLargestFiles is Largest.
	PartLargestFiles
	// PartInspection is Inspection.
	PartInspection
	// PartKinds is Kinds.
	PartKinds

	// AllParts is every panel.
	AllParts = PartSizes | PartMedianSize | PartTopPercentBytes | PartAges | PartTimeline |
		PartTypes | PartTags | PartHints | PartDescribed | PartLargestFiles | PartInspection | PartKinds
)

// has reports whether parts holds every panel of part.
func (parts Parts) has(part Parts) bool {
	return parts&part == part
}

// Allocation accumulates known blocks and counts the entries whose blocks
// are known (Known) and unknown (Missing): Bytes is a sum of what is known,
// and none is known only where Known is 0.
type Allocation struct {
	Bytes   int64
	Known   int64
	Missing int64
}

// Measure counts objects and their bytes. WalkedLengths uses file lengths
// for Bytes and carries disk usage in Allocation, for the bands, rollups and
// timeline as for place-based measures. Unsized counts the objects of
// Objects whose length is unknown, which add nothing to Bytes.
type Measure struct {
	Allocation Allocation
	Objects    int64
	Bytes      int64
	Unsized    int64
}

// Recorded reports whether Bytes is a figure: false only where entries
// were counted and the blocks of none of them are known.
func (allocation Allocation) Recorded() bool {
	return allocation.Missing == 0 || allocation.Known > 0
}

// SizeKnown reports whether Bytes is a size: false only where objects were
// counted and the length of none of them is known.
func (measure Measure) SizeKnown() bool {
	return measure.Unsized == 0 || measure.Unsized < measure.Objects
}

// unknownLength is the size of an object whose length the listing does
// not record: Measure.add counts it in Unsized, and it is in no size band,
// statistic or ranking by size.
const unknownLength int64 = -1

// FolderMarker reports whether a Bucket object of key and size is a folder
// marker: a key that ends in "/" and holds 0 bytes, which tools that write
// to object stores leave to stand for a folder. Every figure counts it as
// the object it is. An object whose length is not recorded, or that holds
// bytes, is no marker; a Filesystem's file keys never end in "/".
func FolderMarker[K ~string | ~[]byte](key K, size int64) bool {
	return size == 0 && len(key) > 0 && key[len(key)-1] == '/'
}

func (measure *Measure) add(size int64) {
	measure.Objects++
	if size == unknownLength {
		measure.Unsized++
		return
	}
	measure.Bytes += size
}

// addSpace adds the space of an entry that is not an object: a
// Filesystem directory's, symlink's or other entry's own blocks.
func (measure *Measure) addSpace(size int64) {
	measure.Bytes += size
}

func (measure *Measure) merge(other Measure) {
	measure.Objects += other.Objects
	measure.Bytes += other.Bytes
	measure.Unsized += other.Unsized
	measure.Allocation.Bytes += other.Allocation.Bytes
	measure.Allocation.Known += other.Allocation.Known
	measure.Allocation.Missing += other.Allocation.Missing
}

func (measure *Measure) remove(other Measure) {
	measure.Objects -= other.Objects
	measure.Bytes -= other.Bytes
	measure.Unsized -= other.Unsized
	measure.Allocation.Bytes -= other.Allocation.Bytes
	measure.Allocation.Known -= other.Allocation.Known
	measure.Allocation.Missing -= other.Allocation.Missing
}

// Group is one labeled row of a breakdown.
type Group struct {
	Label string
	Measure
}

// ClassGroup is one storage class's objects. Billable is the bytes a provider
// bills for them: each object counted as at least the class's minimum in
// Request.ClassMinimums. AtMinimum counts the objects smaller than that
// minimum, billed at it; it is 0 for a class with none.
type ClassGroup struct {
	Group
	Billable  int64
	AtMinimum int64
}

// Folder is one folder's objects. Label is relative to the scope. Newest is nil
// when no object in the folder has a modification time or a counted one has
// none, as a refresh's aggregate time. Hint is the folder's value of the tag that
// best tells folders apart, for a folder whose name is an opaque ID. Classes
// splits a child's objects by storage class, as Result.Classes does the total's;
// it is empty for an inspection folder. Children holds the requested folders
// directly inside this one. Exact says a Bucket prefix is also an object, one
// whose key is the folder's own ("a/" beside "a/b"), which Measure counts once.
type Folder struct {
	Group
	Issue    FolderIssue
	Newest   *time.Time
	Hint     string
	Classes  []ClassGroup
	Exact    bool
	Children []Folder

	// ObservedAt is the finish of the oldest read that answers this folder.
	ObservedAt *time.Time

	// Entries is, under Request.Largest, how many entries are directly in
	// the folder: its folders, and the files and other entries whose
	// parent it is. It is 0 otherwise.
	Entries int64

	// NonFiles is, in a tally without a filter, the own blocks of the
	// Filesystem directories, symlinks and other entries in Measure, the
	// folder's own among them, as Result.NonFiles is of the total. It is
	// empty for a folder of stored figures.
	NonFiles Measure
}

// SoleObject reports whether a Bucket folder holds only the object whose
// key is its own, "a/" alone: that key is an object, not a key prefix.
func (folder Folder) SoleObject() bool {
	return folder.Exact && folder.Objects == 1
}

// BucketDirect is a Bucket's direct measure as getUsage gives it: a child
// folder that is a SoleObject counts as an object directly in the scope.
func BucketDirect(direct Measure, children []Folder) Measure {
	for _, folder := range children {
		if folder.SoleObject() {
			direct.Objects += folder.Objects
			direct.Bytes += folder.Bytes
			direct.Unsized += folder.Unsized
		}
	}
	return direct
}

// FolderIssue describes a recorded directory boundary.
type FolderIssue uint8

const (
	// FolderReadable means the listing supplies no issue for the directory.
	FolderReadable FolderIssue = iota
	// FolderUnread means a device was unavailable in a device-bounded listing.
	FolderUnread
	// FolderNestedMount means the listing stopped at a different device.
	FolderNestedMount
)

// Rollup is the leading groups of a breakdown too long to list. Other holds every
// other object, so Top and Other sum to the total. Capped reports that tracking
// stopped at a limit, in which case Top is the leaders among the groups seen.
type Rollup struct {
	Top      []Group
	Other    Measure
	Distinct int
	Capped   bool
}

// TagBreakdown is one disjoint partition of the objects by a tag key: Values,
// Other, and None sum to the total. Distinct counts values, not including None.
// OtherClasses and NoneClasses split Other and None by storage class.
type TagBreakdown struct {
	Key          string
	Values       []TagValue
	Other        Measure
	OtherClasses []ClassGroup
	None         Measure
	NoneClasses  []ClassGroup
	Distinct     int
}

// TagValue is the objects of one tag value, and their split by storage class.
type TagValue struct {
	Group
	Classes []ClassGroup
}

// RegisteredPath is one registered path's share of the objects. Own holds the
// objects it is the nearest registered path of, and Inclusive adds its registered
// children.
type RegisteredPath struct {
	Path        string
	Description string
	Own         Measure
	Inclusive   Measure
}

// File is one object. Modified is nil when the object has no modification
// time. Allocation is a Filesystem file's own space on disk, under
// Request.FilesystemMeasures.
type File struct {
	Key        string
	Size       int64
	Modified   *time.Time
	Allocation Allocation
}

// Inspection lists folders worth a look, each ranked by its own measure, with
// labels that are full paths. NoDescription counts only the objects with no
// description. Capped reports that tracking stopped at a limit. A list says
// nothing about reads.
type Inspection struct {
	NoRecentWrites []Folder
	ManySmallFiles []Folder
	NoDescription  []Folder
	Capped         bool
}

// Result is the usage report of one scope. Scoped is every object at the requested
// scope, before any collapse into a single child, and Total the objects in Scope
// that pass the filter, which every other field describes. Each such
// object is counted once in Direct or one child, once in each of Sizes, Ages, and
// Classes, once in Types, and once in each TagBreakdown.
//
// A Filesystem's figures follow a refresh's tally instead (Identity): a file
// with several hard links counts once in each figure, so once in Total, Sizes,
// Ages and the Timeline, and once in each folder, registered path, tag value
// and type that holds one of its names; and Scoped, and without a filter
// Total and every figure by place, add the own blocks of the directories,
// symlinks and other entries they hold. Scoped and each child are then what a
// refresh of that directory from the run publishes. DirectClasses,
// OtherClasses, each child's Classes, and each tag group's split those groups by
// storage class, so each can be priced as the total is. An object with no
// modification time, or one dated after the run, is absent from Timeline only.
// A file with no length is in Measure.Unsized and in no size band, ranking
// by size or statistic. Registered
// lists only the paths that own the most, so it need not sum to anything; Unregistered
// is what no registration in the requested scope owns. These ownership figures,
// Described, Tags and Kinds stay at the requested scope when the panels
// collapse, so that they hold the folders between it and Scope.
//
// Ages are relative to the request's listing time or the run's publication time,
// so the result does not change with the clock. MedianSize and TopPercentBytes, the bytes in the
// largest 1% of objects, are approximate; see histogram.
type Result struct {
	// UncertainBoundary reports a directory whose device the scan could not classify.
	UncertainBoundary bool

	// NestedMountCount counts verified mount boundaries in the requested scope.
	NestedMountCount int64

	// UncountedEntries counts the Filesystem entries in the requested scope
	// that no figure but Kinds counts (Identity), whatever the filter keeps:
	// of kind unknown, a file without its link count, or with several links
	// and no device and inode, and outside FilesystemMeasures an entry with
	// no space on disk. A refresh leaves such an entry out the same way and
	// truncates its coverage; above 0, every figure is a lower bound.
	UncountedEntries int64

	Scope string

	// RowObservedAt is the finish of the oldest read that answers the requested scope.
	RowObservedAt *time.Time

	// RequestedTree holds the requested path's tree when Scope has collapsed.
	RequestedTree *ScopeTree

	Scoped        Measure
	Total         Measure
	Direct        Measure
	DirectClasses []ClassGroup

	// Undivided says the figures are of the whole scope alone, from those
	// of a child folder in the profile above it (FromStoredChild): Direct
	// and Children are empty, as they are not known.
	Undivided bool

	// ScopedMarkers and TotalMarkers count the folder markers
	// (FolderMarker) among the objects of Scoped and of Total.
	ScopedMarkers int64
	TotalMarkers  int64

	// NonFiles is, without a filter, the own blocks of a Filesystem's
	// directories, symlinks and other entries in Total.
	NonFiles Measure

	Children      []Folder
	Other         Measure
	OtherClasses  []ClassGroup
	OtherChildren int

	Sizes    []Group
	Ages     []Group
	Timeline Timeline
	Classes  []ClassGroup

	Types Rollup
	Tags  []TagBreakdown

	Registered   []RegisteredPath
	Unregistered Measure
	Described    Measure

	Largest    []File
	Inspection Inspection

	MedianSize      int64
	TopPercentBytes int64

	// Heaviest is nil unless Request.Largest asked for it.
	Heaviest *Heaviest

	// Kinds counts a Filesystem's entries in scope by kind, every kind and
	// whatever the filter keeps, the scope directory's own entry excluded; a
	// Group's Objects is its entry count and Bytes is 0. It is empty for a
	// Bucket.
	Kinds []Group
}

// ScopeTree holds the direct measure, its pricing inputs, and the child tree of a scope,
// with its Heaviest under Request.Largest.
type ScopeTree struct {
	Direct        Measure
	DirectClasses []ClassGroup
	Children      []Folder
	Heaviest      *Heaviest
}

// Compute summarizes one scope of a run. The scan reads only the rows
// under the scope, in parallel, so a narrow path costs its share of the run. It
// returns no partial result: a read failure, an invalid row, or a canceled
// context fails the whole usage report. The run must already be eligible for
// browsing, which establishes that every row is a current object. Memory grows
// with the folders at the requested levels. Other panels track groups within
// the limits in this package.
//
// DuckDB replaces this function and the scan with the view in the
// package comment and one query per panel. Parallelism, projection, and
// cancellation become the engine's job.
func Compute(ctx context.Context, run Run, request Request) (Result, error) {
	if err := validate(ctx, run, request); err != nil {
		return Result{}, err
	}

	records := newRegistry(request.Registrations, request.Components, request.DescribeRoot)
	if summarizable(run, request) {
		result, ok, err := summarized(ctx, run, request, records)
		if err != nil || ok {
			return result, err
		}
	}
	scope, level := singleChildScope(ctx, run, request)
	plans := []*scanPlan{newScanPlan(run, request, records, request.Scope)}
	if level > 0 {
		plans = append(plans, newScanPlan(run, request, records, scope))
		plans[1].folders = plans[0].folders
	}
	counted, err := scan(ctx, run.Objects, plans...)
	if level > 0 && errors.Is(err, ErrFolderLimit) {
		// Apart, the scopes can each be within the limit.
		scope, level = request.Scope, 0
		counted, err = scan(ctx, run.Objects, newScanPlan(run, request, records, scope))
	}
	if err != nil {
		return Result{}, err
	}
	requested, merged := counted[0], counted[len(counted)-1]
	if request.FilesystemMeasures && request.Scope == "" && !run.BelowRoot {
		root := directoryBatch{allocated: run.RootAllocatedBytes}
		requested.add(object{entry: true, kind: entryKinds[listing.KindDir], identity: root.Identity(0)})
	}
	above := Result{
		Scoped:            requested.scoped,
		NestedMountCount:  requested.nestedMountCount,
		UncountedEntries:  requested.uncountedEntries,
		UncertainBoundary: requested.uncertainBoundary,
	}
	above.Described, above.Tags = requested.owned()
	if level > 0 {
		requested.addAbove(&above, request)
	}

	for ; request.CollapseSingleChild && level < collapseLimit; level++ {
		child, single := merged.shape.onlyChild()
		if !single {
			break
		}
		if level == 0 {
			merged.addAbove(&above, request)
		}
		scope += child
		if counted, err = scan(ctx, run.Objects, newScanPlan(run, request, records, scope)); err != nil {
			return Result{}, err
		}
		merged = counted[0]
	}

	result := merged.result(request, scope)
	result.Scoped = above.Scoped
	result.NestedMountCount = above.NestedMountCount
	result.UncountedEntries = above.UncountedEntries
	result.UncertainBoundary = above.UncertainBoundary
	if level > 0 {
		result.RequestedTree = above.RequestedTree
		result.Registered = above.Registered
		result.Unregistered = above.Unregistered
		result.Kinds = above.Kinds
	}
	result.Described = above.Described
	if request.Parts.has(PartTags) {
		result.Tags = above.Tags
	}
	if request.Parts.has(PartHints) {
		addHints(result.Children, above.Tags, records, result.Scope)
	}
	return result, nil
}

// addAbove adds to above the figures a report that looks from a folder below
// the requested scope keeps of that scope, which counts holds.
func (counts *tally) addAbove(above *Result, request Request) {
	above.RequestedTree = &ScopeTree{
		Direct:        counts.direct,
		DirectClasses: counts.classes.groups(counts.directClasses),
		Children:      counts.rankedChildren(request).listed,
	}
	if counts.heaviest != nil {
		countEntries(above.RequestedTree.Children)
		above.RequestedTree.Heaviest = counts.heaviest.result(len(counts.children.folders))
	}
	above.Registered = counts.plan.records.registeredPaths(counts.owners, request.Ranking, counts.overlaps, counts.partition, counts.plan.ownerInScope)
	above.Unregistered = counts.unregistered()
	above.Kinds = kindGroups(counts.kinds)
}

// singleChildScope follows a Bucket inventory's levels down from the
// request's scope, by their names, while each holds one child folder and
// nothing else, and returns the scope it reached and how many levels lie
// between, so that Compute counts both scopes in one scan. It answers for
// an unfiltered request alone. A level it does not prove, for an object, a
// second child, more to page or a failed read, ends it there: Compute
// decides that level from the objects it counts, and its scan reports what
// keeps the inventory from being read.
func singleChildScope(ctx context.Context, run Run, request Request) (string, int) {
	scope, level := request.Scope, 0
	if run.Levels == nil || !request.CollapseSingleChild || request.FilesystemMeasures || request.Components || !request.Filter.IsEmpty() {
		return scope, level
	}
	for ; level < collapseLimit; level++ {
		page, err := run.Levels.Page(ctx, listing.PageRequest{Prefix: []byte(scope), Limit: 1})
		if err != nil || page.Self != nil || page.Next != "" || len(page.Entries) != 1 || page.Entries[0].Kind != listing.KindPrefix {
			break
		}
		scope = string(page.Entries[0].Key)
	}
	return scope, level
}

func validate(ctx context.Context, run Run, request Request) error {
	if ctx == nil || run.Objects == nil {
		return fmt.Errorf("%w: missing context or objects", ErrInvalidRequest)
	}
	if !storagepath.IsKeyPrefix(request.Scope) {
		return fmt.Errorf("%w: scope must be empty or end in /", ErrInvalidRequest)
	}
	if request.TopChildren < 0 {
		return fmt.Errorf("%w: negative child limit", ErrInvalidRequest)
	}

	if request.ChildDepth < 0 {
		return fmt.Errorf("%w: negative child depth", ErrInvalidRequest)
	}

	return nil
}
