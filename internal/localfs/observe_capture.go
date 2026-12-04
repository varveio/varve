// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"fmt"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// ErrNotCaptured is why a refresh fed a FolderCapture no complete walk:
// the path is the root, was not reached, is a directory on another device,
// or holds an entry that is no directory where the listing has none
// either; or its walk did not finish.
var ErrNotCaptured = errors.New("localfs: the refresh captures no directory at the path")

// ErrWalkAgain is what a FolderCapture's Walk answers when what it handed
// to emit may not be the directory's whole content though no plain walk
// failed. The refresh keeps nothing it summed from that walk: the capture
// is spent, and the read is made again without it (BoundSource.ObserveMany).
var ErrWalkAgain = errors.New("localfs: the captured walk may have ended early; read again")

// FolderCapture hands one refresh's walk of a directory to the caller's
// Walk, which writes it into a listing of the Filesystem. The caller sets
// the exported fields, arms a bound source with it (BoundSource.Capture)
// and, once that source's next ObserveMany has returned, asks Err whether
// the refresh ran that walk whole. A capture serves one refresh.
//
// The directory captured is the one addressed, when the tree holds a
// directory there or nothing at all. When it holds an entry of another kind
// and the listing has a folder there (ListsFolder), it is the directory
// that holds the path, walked once more, since only that directory's
// listing states what replaced the folder.
type FolderCapture struct {
	// Walk runs the one walk of the directory at request.Prefix, a key
	// below the root ("a/b/"), in the live source the refresh reads, and
	// answers as a plain walk of it would, handing every batch to emit,
	// which is nil for a walk made for the capture alone. What it keeps of
	// the walk, and whether it could, is the caller's. When it cannot say
	// that emit was handed the whole directory, it answers ErrWalkAgain.
	Walk func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error)

	// ListsFolder says the listing holds a directory at the addressed path.
	ListsFolder bool

	// FolderOnly keeps the capture on an existing directory, never its holder.
	FolderOnly bool

	// VolumeID is the inventory root identity required of a known live root.
	VolumeID *storage.VolumeID

	live   *source.Source
	prefix string
	walked bool
	err    error
}

// Capture arms the bound source's next ObserveMany with capture, which may
// be nil for none. The refresh disarms it as it starts.
func (bound *BoundSource) Capture(capture *FolderCapture) {
	bound.capture = capture
}

// Prefix is the key of the directory the refresh captured, "a/b/", or ""
// when it captured none.
func (capture *FolderCapture) Prefix() string {
	if capture.live == nil {
		return ""
	}
	return capture.prefix
}

// Err is nil when the refresh ran its walk of the captured directory
// through Walk and finished it, and ErrNotCaptured otherwise.
func (capture *FolderCapture) Err() error {
	switch {
	case capture.err != nil:
		return capture.err
	case capture.live == nil || !capture.walked:
		return ErrNotCaptured
	}
	return nil
}

// begin prepares the capture once the refresh has looked up the addressed
// path, and returns the lister the refresh's walk reads through: one that
// hands the walk of the captured directory to Walk.
func (capture *FolderCapture) begin(lister swathsource.Lister, addressed refreshPlan) treeLister {
	prefix, err := capture.scope(addressed)
	if err != nil {
		capture.err = err
		return lister
	}

	live, ok := lister.(*source.Source)
	if !ok || capture.Walk == nil {
		capture.err = ErrNotCaptured
		return lister
	}
	capture.live = live
	capture.prefix = prefix
	return &capturingLister{Lister: lister, capture: capture}
}

// scope is the key of the directory to capture for the addressed path as
// its lookup found it.
func (capture *FolderCapture) scope(addressed refreshPlan) (string, error) {
	switch {
	case addressed.path == "" || !addressed.meaningful:
		return "", ErrNotCaptured
	case capture.FolderOnly && addressed.kind != observation.KindDirectory:
		return "", ErrNotCaptured
	case addressed.kind == observation.KindAbsent:
		return addressed.key, nil
	case addressed.kind == observation.KindDirectory && !addressed.otherDevice:
		return addressed.key, nil
	case addressed.kind == observation.KindDirectory || !capture.ListsFolder:
		return "", ErrNotCaptured
	}

	above := parentKey(addressed.key)
	if above == "" {
		return "", ErrNotCaptured
	}
	return above, nil
}

// finish completes the capture after the refresh's walk, which ended with
// walkErr: a captured directory the refresh did not walk, because nothing
// is at the path or the directory above it is the one captured, is walked
// now for the capture alone. A walk the refresh did not finish captures
// nothing.
func (capture *FolderCapture) finish(ctx context.Context, walkErr error) {
	if capture.live == nil || capture.err != nil {
		return
	}
	if walkErr != nil {
		capture.fail(fmt.Errorf("%w: its walk did not finish", ErrNotCaptured))
		return
	}
	if !capture.walked {
		_, _ = capture.walk(ctx, listing.WalkRequest{Prefix: []byte(capture.prefix)}, nil)
	}
}

// walk runs the one walk of the captured directory through Walk.
func (capture *FolderCapture) walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	capture.walked = true
	return capture.Walk(ctx, capture.live, request, emit)
}

// fail drops the capture: Err answers err.
func (capture *FolderCapture) fail(err error) {
	capture.err = err
}

// capturingLister is a live lister whose walk of the captured directory
// runs through the capture's Walk, which keeps each row beside the
// refresh's own reading of it. Every other question goes to the lister.
type capturingLister struct {
	swathsource.Lister
	capture *FolderCapture
}

// Walk hands the first walk of the captured directory to the capture.
func (lister *capturingLister) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	capture := lister.capture
	if capture.err != nil || capture.walked || string(request.Prefix) != capture.prefix {
		return lister.Lister.Walk(ctx, request, emit)
	}
	return capture.walk(ctx, request, emit)
}
