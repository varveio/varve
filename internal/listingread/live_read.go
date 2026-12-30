// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/swath/reader/listing"
	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// liveReads reads what a Bucket or a Filesystem holds now, for usage
// reports and path patterns: a Bucket through its live lister, a
// Filesystem by walking it.
type liveReads struct {
	// openLive opens a Bucket's live lister, without credentials when
	// anonymous.
	openLive func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error)
	// recordHome is the record's home, inside which the temporary listing
	// of a Filesystem's path patterns, under os.TempDir, must not be
	// (temporaryInventoryBase); "" checks nothing.
	recordHome string
	// limits bound what a read holds; nil is the default.
	limits *settings
}

// newLiveReads builds the live reads of the record in recordHome.
func newLiveReads(recordHome string) *liveReads {
	return &liveReads{
		openLive: func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error) {
			return swathsource.Open(ctx, swathsource.Request{Bucket: &bucket, Anonymous: anonymous})
		},
		recordHome: recordHome,
	}
}

// LiveUsage totals a single live walk, whose listing budget can stop the
// walk while leaving the usage engine free to finish folding delivered rows.
func (source *liveReads) LiveUsage(ctx context.Context, root *os.File, id extid.StorageID, path string, input usage.Request, budget time.Duration) (usage.Result, explore.LiveRead, error) {
	rootFacts, err := swathlocal.ReadRootFacts(ctx, root)
	if err != nil {
		return usage.Result{}, explore.LiveRead{}, err
	}
	lister, err := swathsource.Open(ctx, swathsource.Request{Root: root})
	if err != nil {
		return usage.Result{}, explore.LiveRead{}, liveReadError(ctx, err)
	}
	defer lister.Close()

	facts, err := liveTarget(ctx, lister, rootFacts.Device, path)
	if err != nil {
		return usage.Result{}, facts, err
	}
	if facts.Kind == nil || *facts.Kind != explore.EntryKindDirectory || facts.Issue != nil {
		facts.Finished = storage.Instant(time.Now())
		return usage.Result{}, facts, nil
	}

	walk := &liveUsageWalk{Lister: lister, budget: budget, facts: &facts, scope: path, depth: input.ChildDepth}
	run := usage.Run{Objects: usage.WalkedLiveFilesystem(walk, rootFacts.Device), RootAllocatedBytes: rootFacts.AllocatedBytes}
	input.Reference = time.Now().UTC()
	result, err := usage.Compute(ctx, run, input)
	if err != nil {
		var limit usage.MultiNameLimitError
		if errors.As(err, &limit) {
			return usage.Result{}, facts, multiNameLimit(id, nil)
		}
		return usage.Result{}, facts, liveReadError(ctx, err)
	}

	facts.Finished = storage.Instant(time.Now())
	return result, facts, ctx.Err()
}

// liveUsageWalk is a live walk of scope, which records in facts what it
// could not read, with the place of each that can be a row of an answer of
// depth levels below scope (explore.LiveRead.UnreadPlaces).
type liveUsageWalk struct {
	swathsource.Lister
	budget time.Duration
	facts  *explore.LiveRead
	scope  string
	depth  int
}

// Walk ends on the listing budget while leaving earlier deliveries available.
// It counts progress and records unread places on each batch without a
// lock, so it asks its lister for one batch at a time, whatever the
// request says (listing.WalkRequest.ConcurrentEmit).
func (walk *liveUsageWalk) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	listCtx, cancel := listingContext(ctx, walk.budget)
	defer cancel()

	request.ConcurrentEmit = false

	progress := storage.LiveProgress{Phase: "listing"}
	summary, err := walk.Lister.Walk(listCtx, request, func(batch listing.WalkBatch) error {
		for _, entry := range batch.Entries {
			if entry.Kind == listing.KindFile {
				if entry.Size != nil {
					progress.Bytes += *entry.Size
				}
				walk.facts.Omitted = walk.facts.Omitted || !usage.Identified(entry)
			}
		}
		progress.Entries += int64(len(batch.Entries))
		storage.ReportLiveProgress(ctx, progress)
		for _, unread := range batch.Unread {
			if !errors.Is(unread.Reason, listing.ErrOtherDevice) {
				walk.facts.Unread++
				walk.recordPlace(unread)
			}
		}
		return emit(batch)
	})
	if ctx.Err() == nil && errors.Is(listCtx.Err(), context.DeadlineExceeded) && errors.Is(err, context.DeadlineExceeded) {
		walk.facts.Stopped = true
		return summary, nil
	}

	return summary, err
}

// recordPlace keeps the issue of an unread place that is a folder row of
// the answer: one at most depth levels below scope. The walk meets the
// others too, but no row names them, and keeping them all would grow with
// every unreadable entry of the walk. Swath's local walk keys a folder
// with a trailing "/"; a place without one is a file it could not stat,
// or an entry it could not type, which is no folder row.
func (walk *liveUsageWalk) recordPlace(place listing.Unread) {
	key, folder := strings.CutSuffix(string(place.Key), "/")
	if !folder {
		return
	}
	relative := key
	if walk.scope != "" {
		var under bool
		relative, under = strings.CutPrefix(key, walk.scope+"/")
		if !under {
			return
		}
	}
	if relative == "" || strings.Count(relative, "/") >= walk.depth {
		return
	}

	if walk.facts.UnreadPlaces == nil {
		walk.facts.UnreadPlaces = map[string]storage.EntryIssue{}
	}
	walk.facts.UnreadPlaces[key] = unreadIssue(place.Reason)
}

func listingContext(ctx context.Context, budget time.Duration) (context.Context, context.CancelFunc) {
	if budget > 0 {
		return context.WithTimeout(ctx, budget)
	}
	return context.WithCancel(ctx)
}

func liveTarget(ctx context.Context, lister swathsource.Lister, device *uint64, path string) (explore.LiveRead, error) {
	if path == "" {
		return explore.LiveRead{Kind: new(explore.EntryKindDirectory)}, nil
	}
	found, err := lister.Lookup(ctx, []byte(path))
	if err != nil {
		return explore.LiveRead{}, liveReadError(ctx, err)
	}

	switch found.State {
	case listing.LookupAbsent:
		return explore.LiveRead{}, nil
	case listing.LookupPresent:
		entry := found.Entry
		kind := explore.EntryKindOther
		switch entry.Kind {
		case listing.KindDir:
			kind = explore.EntryKindDirectory
		case listing.KindFile:
			kind = explore.EntryKindFile
		case listing.KindSymlink:
			kind = explore.EntryKindSymlink
		case listing.KindHardlink, listing.KindOther:
			kind = explore.EntryKindOther
		}
		facts := explore.LiveRead{Kind: &kind}
		if entry.Kind == listing.KindDir && device != nil && entry.Device != nil && *device != *entry.Device {
			facts.Issue = new(storage.EntryIssueNestedMount)
		}
		if entry.Kind == listing.KindFile {
			facts.Entry = &explore.EntryExact{SizeBytes: entry.Size, AllocatedBytes: entry.AllocatedBytes, ModifiedAt: storage.InstantPtr(entry.LastModified)}
		}
		return facts, nil
	default:
		return explore.LiveRead{}, liveReadError(ctx, found.Reason)
	}
}

func liveReadError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch {
	case errors.Is(err, listing.ErrOtherDevice):
		return storage.OnAnotherFilesystem()
	case errors.Is(err, listing.ErrNotFound), errors.Is(err, os.ErrNotExist):
		return apierr.New(apierr.CodeInvalidPath, "selected path is not a folder", nil)
	case errors.Is(err, listing.ErrNotDirectory), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ELOOP):
		return apierr.New(apierr.CodeInvalidPath, "selected path is not a folder", map[string]any{"reason": storage.ReasonNotAFolder})
	case errors.Is(err, listing.ErrAuth), errors.Is(err, os.ErrPermission):
		return apierr.New(apierr.CodeInvalidPath, "selected path is inaccessible", nil)
	default:
		return apierr.Wrap(apierr.CodeUnavailable, "could not read the live Filesystem", nil, err)
	}
}

// LivePatterns lists one held directory into a disposable Swath inventory,
// then reads the same filesystem pattern engine used for saved inventories.
func (source *liveReads) LivePatterns(ctx context.Context, root *os.File, disk storage.FilesystemRecord, id extid.StorageID, path string, budget time.Duration) (pathshape.Summary, explore.LiveRead, error) {
	var facts explore.LiveRead
	rootFacts, err := swathlocal.ReadRootFacts(ctx, root)
	if err != nil {
		return pathshape.Summary{}, facts, err
	}
	target, err := openLiveFolder(ctx, root, rootFacts.Device, path)
	if ctx.Err() == nil && errors.Is(err, os.ErrNotExist) {
		return pathshape.Summary{}, facts, apierr.New(apierr.CodeInvalidPath, localfs.ListingMissingPathMessage, nil)
	}
	if err != nil {
		return pathshape.Summary{}, facts, liveReadError(ctx, err)
	}
	if target != root {
		defer target.Close()
	}

	binding, err := filesystemInventorySource(disk.CurrentLocator, disk.OnRecordMachine)
	if err != nil {
		return pathshape.Summary{}, facts, liveReadError(ctx, err)
	}
	folder := filepath.Join(binding.root, filepath.FromSlash(path))
	summary, facts, err := source.temporaryPatterns(ctx, id, target, folder, budget)
	return summary, facts, err
}

func openLiveFolder(ctx context.Context, root *os.File, device *uint64, path string) (*os.File, error) {
	dir := root
	if path == "" {
		return dir, nil
	}

	var probe swathlocal.VolumeProbe
	var volume *storage.VolumeID
	if runtime.GOOS == "darwin" {
		var err error
		volume, err = probe.ReadVolumeID(ctx, root)
		if err != nil {
			return nil, err
		}
	}

	for name := range strings.SplitSeq(path, "/") {
		next, err := localfs.OpenMemberDirectory(ctx, dir, name)
		if dir != root {
			dir.Close()
		}
		if err != nil {
			return nil, err
		}

		facts, err := swathlocal.ReadRootFacts(ctx, next)
		if err != nil || facts.Device == nil || device == nil || *facts.Device != *device {
			next.Close()
			if err != nil {
				return nil, err
			}
			return nil, listing.ErrOtherDevice
		}
		if volume != nil {
			childVolume, err := probe.ReadVolumeID(ctx, next)
			if err != nil || storage.DifferentVolumeID(volume, childVolume) {
				next.Close()
				if err != nil {
					return nil, err
				}
				return nil, listing.ErrOtherDevice
			}
		}
		dir = next
	}

	return dir, nil
}
