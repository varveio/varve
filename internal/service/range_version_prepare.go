// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
)

// This file is the one place the refresh flow calls swath's refresh
// package, which walks a folder of a Filesystem or a key prefix of a
// Bucket once, writes the walk into a managed inventory's folder as a new
// version, and names that version. Swath alone names the files it writes
// there, and removes them when the inventory is removed
// (swathlist.RemoveInventoryFiles).

// errWalkAgain ends a walk of a Bucket's prefix whose version swath
// refused after it had handed on batches: the walk may not have read the
// prefix to its end, so the observer walks the prefix again plainly
// (bucketObserver.walk).
var errWalkAgain = errors.New("local: the walk written into a version ended early; walk again")

// rangePrepare is one refresh's version of a managed inventory: the walk
// of the folder or prefix that swath writes into the inventory's folder as
// a version built on base, and what came of it.
type rangePrepare struct {
	// location is the inventory's folder, and base the digest of the
	// version the refresh was armed against.
	location string
	base     string
	volumeID *storage.VolumeID
	required bool

	// unlock lets go of the inventory's owner lock, which the capture holds
	// shared while swath may write into the inventory's folder.
	unlock func()

	// result is the version swath wrote, valid when prepared is true; err
	// is why it wrote none, nil while it has not been asked.
	result   refresh.Result
	prepared bool
	err      error
}

// walk runs the one walk of the Filesystem's folder at request.Prefix in
// live (prepareWalk), and answers as a plain walk of the folder would. A
// walk swath refused after it handed on a batch is the folder's whole
// content only when swath's summary says the walk finished
// (listing.WalkSummary.Complete), as it does when the version's files
// could not be installed after it. Swath hands batches on while it lists
// and writes, so any other refusal, such as a part it could not write or
// an entry it could not read, may have ended the walk early:
// localfs.ErrWalkAgain, for the observer to read the folder again plainly.
func (prepare *rangePrepare) walk(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	summary, refused, err := prepare.prepareWalk(ctx, live, request, emit)
	switch {
	case prepare.required && errors.Is(err, listing.ErrNotFound) && prepare.prepared:
		return summary, storage.ErrPathRecordNotFound
	case !refused:
		return summary, err
	case summary.Complete:
		return summary, nil
	case prepare.required && errors.Is(err, refresh.ErrIncompleteWalk):
		if summary.Unread > 0 {
			// The observer already has the skipped entries and can
			// limit the shortfall to the paths they affect.
			return summary, nil
		}
		return summary, listing.ErrUnavailable
	case prepare.required:
		return summary, storage.ErrPathRecordNotFound
	default:
		return summary, localfs.ErrWalkAgain
	}
}

// walkObjects runs the one walk of the Bucket's prefix at request.Prefix
// in live (prepareWalk), and answers as a plain walk of the prefix would:
// with no error for a prefix no key begins with. A walk swath refused
// after it handed on a batch is errWalkAgain.
func (prepare *rangePrepare) walkObjects(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	summary, refused, err := prepare.prepareWalk(ctx, live, request, emit)
	switch {
	case prepare.prepared:
		return summary, nil
	case !refused:
		return summary, err
	case !prepare.required:
		return summary, errors.Join(errWalkAgain, prepare.err)
	case !errors.Is(err, refresh.ErrIncompleteWalk):
		return summary, storage.ErrPathRecordNotFound
	}

	// Swath wraps a failure of the provider alongside ErrIncompleteWalk.
	// Return its cause for the usual live read classification. A walk
	// that only failed its completeness proof keeps its partial counts.
	if wrapped, ok := err.(interface{ Unwrap() []error }); ok {
		causes := wrapped.Unwrap()
		if len(causes) == 2 && causes[0] == refresh.ErrIncompleteWalk {
			return summary, causes[1]
		}
	}
	return summary, errWalkAgain
}

// prepareWalk runs the one walk of the range at request.Prefix in live
// through refresh.Prepare, handing every batch on to emit, which is nil
// for a walk made for the version alone, and answers as a plain walk of
// the range would: listing.ErrNotFound for a range the walk proved absent.
// A version swath refused (refresh.ErrIncompleteWalk,
// ErrIncompatibleDataset or a failure to write) is the version's failure
// alone, kept as err, and lets go of the inventory's owner lock before
// anything else is walked: the walk is run again plainly when swath
// refused before it handed on a batch, and otherwise refused reports that
// swath refused a walk that was not run again, for the caller to say
// whether what was handed on is kept.
func (prepare *rangePrepare) prepareWalk(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (summary listing.WalkSummary, refused bool, err error) {
	handed := false
	var emitErr error
	result, err := refresh.Prepare(ctx, refresh.Request{
		Source:             live,
		DatasetDir:         prepare.location,
		BaseManifestSHA256: prepare.base,
		Prefix:             request.Prefix,
		Workers:            request.Workers,
		SortBuffer:         0, // swath's default; rows past it spill to disk
		Emit: func(batch listing.WalkBatch) error {
			handed = true
			if emit != nil {
				emitErr = emit(batch)
			}
			return emitErr
		},
	})
	if err == nil {
		prepare.result, prepare.prepared = result, true
		if result.Absent {
			return result.Summary, false, listing.ErrNotFound
		}
		return result.Summary, false, nil
	}

	// Swath writes nothing more for this refresh: a removal of the
	// inventory need not wait for a plain walk, which a Bucket's may make
	// for as long as its pages keep failing.
	prepare.err = err
	prepare.unlock()
	switch {
	case emitErr != nil || ctx.Err() != nil:
		return result.Summary, false, err
	case !handed && emit != nil && !prepare.required:
		summary, err := live.Walk(ctx, request, emit)
		return summary, false, err
	}
	return result.Summary, true, err
}

// version is the version swath wrote, or why it wrote none.
func (prepare *rangePrepare) version() (refresh.Result, error) {
	switch {
	case prepare.prepared:
		return prepare.result, nil
	case prepare.err != nil:
		return refresh.Result{}, prepare.err
	}
	return refresh.Result{}, errReadNotWhole
}
