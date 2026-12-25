// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/varveio/swath/reader/listing"
	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// errBudgetReached stops a refresh's walk once its entry or time limit is
// spent, or once the tally would remember more hard-linked files than its
// limit.
var errBudgetReached = errors.New("localfs: observation budget reached")

// errFolderHolds stops the walk that asks whether a folder holds anything
// at its first entry below the folder, or at the folder's own entry when it
// is not the folder the refresh's walk met.
var errFolderHolds = errors.New("localfs: folder holds an entry")

// Source lists a Filesystem through the root it opens, one component at a
// time from "/" without following a symbolic link.
type Source struct {
	producerVersion string
	ops             fileOperations
}

// BoundSource refreshes one configured Filesystem without exposing its
// locator through the provider-neutral reconcile target.
type BoundSource struct {
	source  *Source
	locator string

	// capture is the capture the next ObserveMany feeds (Capture), or nil.
	capture *FolderCapture

	// root is the directory every read requires (RequireRoot), nil for any.
	root *storage.TopMarker
}

// ErrRootChanged is a read that opened another root than the directory
// the caller found there before (RequireRoot, CheckRoot).
var ErrRootChanged = errors.New("localfs: the root opened is not the directory found there before")

// RequireRoot makes every later read open the root only when it is top, the
// directory found at the locator before (CheckRoot). It is told by device and
// inode, and by volume when each volume can be identified. Any other is
// ErrRootChanged, and nothing is read.
func (bound *BoundSource) RequireRoot(top storage.TopMarker) {
	bound.root = &top
}

func (bound *BoundSource) checkRoot(ctx context.Context, root *os.File) error {
	if bound.root == nil {
		return nil
	}
	return CheckRoot(ctx, root, *bound.root)
}

// CheckRoot refuses root, a directory opened to be read, with
// ErrRootChanged when it is not top, the directory found at its path
// before. It is told by device and inode, and by volume when the volume of
// each can be identified.
func CheckRoot(ctx context.Context, root *os.File, top storage.TopMarker) error {
	info, err := statFile(int(root.Fd()))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRootChanged, err)
	}
	if info.Device != top.Device || info.Inode != top.Inode {
		return ErrRootChanged
	}
	var probe swathlocal.VolumeProbe
	volume, err := probe.ReadVolumeID(ctx, root)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRootChanged, err)
	}
	if storage.DifferentVolumeID(top.VolumeID, volume) {
		return ErrRootChanged
	}
	return nil
}

// NewSource constructs a local source with the supplied producer version.
func NewSource(producerVersion string) *Source {
	return newSource(producerVersion, nativeOperations{})
}

func newSource(producerVersion string, ops fileOperations) *Source {
	return &Source{producerVersion: producerVersion, ops: ops}
}

// Bind validates a Filesystem locator and returns its refresh observer.
func (source *Source) Bind(locator string) (*BoundSource, error) {
	if source == nil || source.ops == nil {
		return nil, errors.New("localfs: invalid source")
	}
	if _, _, err := parseFileURI(locator); err != nil {
		return nil, err
	}

	return &BoundSource{source: source, locator: locator}, nil
}

// ObserveMany refreshes the addressed path and every captured registered
// path under it through swath's local source over the Filesystem root: one
// lookup per path for its kind and exact facts, then one walk of the
// addressed directory whose entries each directory path sums by du's rules
// (package du): space on disk with directories' own blocks, the path's
// own included, and a file with several hard links once within each path.
// A symbolic link is never followed: its own blocks count in a directory's
// bytes, its name counts as a diagnostic, and it adds to neither the file
// count nor the modification time. The walk enters no other device. A path
// that contains an unread or unidentified entry is truncated. A verified
// boundary counts no blocks and causes no shortfall. The entry limit counts
// entries below the addressed path, excluding its own entry. When the
// entry or time limit stops the walk, a path below the addressed path that the walk
// had not handed on is not answered, whatever its lookup found; every
// directory path answered is truncated, its totals a lower bound, and
// counts as over budget the folders at or under it that the walk met and
// had not entered. A folder the walk met holding nothing left nothing out:
// it is no folder over budget, and its own path is read whole. A directory
// path's newest time is its newest file's own, to the nanosecond the
// filesystem keeps. No name outlives the refresh. The read keeps keys of
// device boundaries, and under a limit, keys of the folders it met.
func (bound *BoundSource) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	if bound == nil || bound.source == nil || bound.source.ops == nil {
		return nil, errors.New("localfs: invalid source")
	}
	if ctx == nil {
		return nil, errors.New("localfs: nil context")
	}
	if limits.MaxEntries < 0 || limits.MaxDuration < 0 {
		return nil, errors.New("localfs: limits must not be negative")
	}
	refresh, err := newRefreshPlans(target, paths)
	if err != nil {
		return nil, err
	}
	if limits.MaxEntries > 0 || limits.MaxDuration > 0 {
		refresh.folders = make(map[string]folderState)
	}
	capture := bound.disarm()

	started := time.Now()
	budgetCtx := ctx
	if limits.MaxDuration > 0 {
		var cancel context.CancelFunc
		budgetCtx, cancel = context.WithDeadlineCause(ctx, started.Add(limits.MaxDuration), errBudgetReached)
		defer cancel()
	}

	root, err := bound.openRoot(budgetCtx)
	if err != nil {
		if stopErr := refresh.stop(ctx, budgetCtx, err); stopErr != nil {
			return nil, stopErr
		}
		// The time limit came before the root opened: the read found
		// nothing, and no path gets an answer.
		return refresh.unanswered(started.UTC(), time.Now().UTC()), nil
	}
	defer root.Close()
	if err := bound.checkRoot(budgetCtx, root); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if budgetCtx.Err() != nil {
			return refresh.unanswered(started.UTC(), time.Now().UTC()), nil
		}
		return nil, err
	}

	if capture != nil && capture.VolumeID != nil {
		var probe swathlocal.VolumeProbe
		liveID, err := probe.ReadVolumeID(budgetCtx, root)
		if err != nil || storage.DifferentVolumeID(capture.VolumeID, liveID) {
			capture.fail(ErrNotCaptured)
			capture = nil
		}
	}

	lister, err := swathsource.Open(budgetCtx, swathsource.Request{Root: root})
	if err != nil {
		if stopErr := refresh.stop(ctx, budgetCtx, err); stopErr != nil {
			return nil, fmt.Errorf("localfs: open filesystem root: %w", stopErr)
		}
		return refresh.unanswered(started.UTC(), time.Now().UTC()), nil
	}
	defer func() { _ = lister.Close() }()

	facts, err := swathlocal.ReadRootFacts(ctx, root)
	if err != nil {
		return nil, err
	}
	allocated := facts.AllocatedBytes
	if allocated != nil && *allocated < 0 {
		// A negative allocation is no answer: the root's own blocks are
		// unknown, and the path reading it is truncated.
		allocated = nil
	}
	rootFacts := listedRoot{device: facts.Device, allocated: allocated}
	err = refresh.lookUp(budgetCtx, lister, rootFacts)
	if rootFacts.allocated == nil && refresh.plans[0].path == "" {
		refresh.plans[0].coverage.exclude(nil, false)
		refresh.plans[0].coverage.otherShortfall = true
	}
	if err == nil {
		refresh.cascadeAbsence()
		var walked treeLister = lister
		if capture != nil {
			walked = capture.begin(lister, refresh.plans)
		}
		err = refresh.sum(budgetCtx, walked, limits.MaxEntries)
		if capture != nil {
			capture.finish(budgetCtx, err)
		}
		if capture != nil && errors.Is(err, ErrWalkAgain) {
			// Nothing summed from the capture's walk is kept. The capture
			// is disarmed, so the read made again is a plain one.
			return bound.ObserveMany(ctx, target, paths, limits)
		}
	}
	if err := refresh.stop(ctx, budgetCtx, err); err != nil {
		return nil, err
	}

	results := refresh.results(started.UTC(), time.Now().UTC(), bound.source.producerVersion)
	capture.markLeftOut(refresh.plans, results)
	return results, nil
}

// disarm takes the capture this refresh feeds, so that no later one feeds
// it.
func (bound *BoundSource) disarm() *FolderCapture {
	capture := bound.capture
	bound.capture = nil
	return capture
}

// openRoot opens the Filesystem root, and stops waiting for it when ctx
// ends: a stalled mount does not hold the request past its time limit or
// its cancellation. A root opened after that is closed. A root that cannot
// be opened is storage.ErrFilesystemRootNotOpened.
func (bound *BoundSource) openRoot(ctx context.Context) (*os.File, error) {
	type opened struct {
		root *os.File
		err  error
	}
	done := make(chan opened, 1)
	go func() {
		root, err := bound.source.openFilesystemRoot(ctx, bound.locator)
		done <- opened{root: root, err: err}
	}()

	select {
	case result := <-done:
		if result.err != nil && ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %w", storage.ErrFilesystemRootNotOpened, result.err)
		}
		return result.root, result.err
	case <-ctx.Done():
		go func() {
			if result := <-done; result.root != nil {
				_ = result.root.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// unanswered is every plan without an answer: a read that ended before it
// found anything.
func (refresh *refreshPlans) unanswered(startedAt, observedAt time.Time) []observation.TargetResult {
	results := make([]observation.TargetResult, len(refresh.plans))
	for index, plan := range refresh.plans {
		results[index] = observation.TargetResult{Path: plan.path, Result: observation.Result{StartedAt: startedAt, ObservedAt: observedAt}}
	}
	return results
}

// stop settles the error that ended a refresh: the caller's cancellation,
// which fails the refresh even when no error ended it, a budget stop,
// which truncates every directory plan, or a failure. Only the budget's
// own error, or the context error its deadline caused, is a budget stop;
// a tally failure fails the refresh even after the deadline.
func (refresh *refreshPlans) stop(ctx, budgetCtx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err == nil:
	case errors.Is(err, errBudgetReached), errors.Is(context.Cause(budgetCtx), errBudgetReached) && contextEnded(err):
		refresh.budgetReached()
	default:
		return err
	}

	return nil
}

// contextEnded reports whether err is a context's own error.
func contextEnded(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// locatorPath is the absolute path a Filesystem locator names.
func locatorPath(locator string) (string, error) {
	path, trailing, err := parseFileURI(locator)
	if err != nil {
		return "", err
	}
	if trailing && len(path) > len(filepath.VolumeName(path))+1 {
		path = strings.TrimSuffix(path, string(filepath.Separator))
	}
	return path, nil
}

// classifyRootError explains a Filesystem root that did not open. Swath's
// opens report a symlink or reparse point they refused as listing.ErrLink,
// Varve's own opens as the native error isSymlink matches.
func classifyRootError(err error) error {
	if errors.Is(err, listing.ErrLink) || isSymlink(err) {
		return apierr.New(apierr.CodeInvalidPath, "registered filesystem is a symlink", nil)
	}
	if isNotDirectory(err) {
		return apierr.New(apierr.CodeInvalidPath, "registered filesystem root or a folder above it is not a folder", nil)
	}

	return fmt.Errorf("localfs: open filesystem root: %w", err)
}

var _ observation.MultiSource = (*BoundSource)(nil)
