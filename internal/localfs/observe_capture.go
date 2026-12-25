// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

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
// and the listing has a folder there (BaseListsFolder), it is the directory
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

	// BaseListsFolder says the listing holds a directory at the addressed path.
	BaseListsFolder bool

	// FolderOnly keeps the capture on an existing directory, never its holder.
	FolderOnly bool

	// VolumeID is the inventory root identity required of a known live root.
	VolumeID *storage.VolumeID

	// Strict hands no walk to Walk when the lookups already found a
	// registered path in the captured directory that the walk cannot
	// reach, such as one below a nested mount: a strict refresh refuses
	// such a read, so the walk is a plain one and nothing is written for
	// it (ErrUnreachedPath).
	Strict bool

	// LeftOut are the keys of folders, "a/b/", that Walk leaves out by
	// design: the listing's own output folders, which swath's walk skips.
	// A captured path at or under one that the walk did not hand on is not
	// reached, and that is no shortfall (markLeftOut).
	LeftOut []string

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
func (capture *FolderCapture) begin(lister swathsource.Lister, plans []refreshPlan) treeLister {
	prefix, err := capture.scope(plans[0])
	if err != nil {
		capture.err = err
		return lister
	}
	if capture.Strict && unreachedUnder(plans, prefix, capture.LeftOut) {
		capture.err = ErrUnreachedPath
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

// markLeftOut marks each result of plans, but the addressed path's, that
// lies at or under a folder of LeftOut and that the capture's walk did
// not hand on, as not reached by design: its lookup found it, but what
// the walk read holds nothing of it, so it keeps what it had.
func (capture *FolderCapture) markLeftOut(plans []refreshPlan, results []observation.TargetResult) {
	if capture == nil || !capture.walked || capture.err != nil || len(capture.LeftOut) == 0 {
		return
	}
	for index := 1; index < len(plans); index++ {
		plan := plans[index]
		if plan.walked || !slices.ContainsFunc(capture.LeftOut, func(folder string) bool { return strings.HasPrefix(plan.key, folder) }) {
			continue
		}
		results[index].Meaningful, results[index].Blocked, results[index].Unwalked = false, true, false
		results[index].LeftOutByDesign = true
	}
}

// ErrUnreachedPath is a strict capture's refusal to walk a directory in
// which the lookups found a registered path the walk cannot reach
// (FolderCapture.Strict). It wraps ErrNotCaptured.
var ErrUnreachedPath = fmt.Errorf("%w: a registered path in it cannot be reached", ErrNotCaptured)

// unreachedUnder reports whether a plan below prefix, a directory key, is
// one its lookup could not reach or resolve, a denied one included
// (refreshPlan.blocked, refreshPlan.unresolved), or lies below a directory
// on another device, where no walk goes. A plan in a folder of leftOut,
// which the walk leaves out by design (FolderCapture.LeftOut), is none:
// it is not reached whatever its lookup found (markLeftOut).
func unreachedUnder(plans []refreshPlan, prefix string, leftOut []string) bool {
	for _, plan := range plans[1:] {
		if !strings.HasPrefix(plan.key, prefix) || plan.key == prefix ||
			slices.ContainsFunc(leftOut, func(folder string) bool { return strings.HasPrefix(plan.key, folder) }) {
			continue
		}
		if plan.blocked || plan.unresolved {
			return true
		}
		for _, above := range plans {
			if above.otherDevice && above.kind == observation.KindDirectory && above.path != plan.path && containsPath(above.path, plan.path) {
				return true
			}
		}
	}
	return false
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
	case addressed.kind == observation.KindDirectory || !capture.BaseListsFolder:
		return "", ErrNotCaptured
	}

	above := parentKey(addressed.key)
	if above == "" {
		return "", ErrNotCaptured
	}
	return above, nil
}

// FolderScopes are the keys of the directories a capture of path may walk: its
// own, "a/b/", and the directory that holds it. The holder is one only when the
// listing has a folder there, folderOnly is false, and it is not the root. A
// read made where the server is not is held to one of them.
func FolderScopes(path string, baseListsFolder, folderOnly bool) []string {
	key := directoryKey(path)
	scopes := []string{key}
	if above := parentKey(key); baseListsFolder && !folderOnly && above != "" {
		scopes = append(scopes, above)
	}
	return scopes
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
