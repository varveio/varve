// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
)

// This file is the one place the refresh flow calls swath's refresh
// package, which walks a folder of a Filesystem or a key prefix of a
// Bucket once, writes the walk into a managed or received inventory's folder as
// a new version, and names that version. Swath alone names the files it writes
// there, and swathlist.RemoveInventoryFiles removes them.

// errWalkAgain ends a walk of a Bucket's prefix whose version swath
// refused after it had handed on batches: the walk may not have read the
// prefix to its end, so the observer walks the prefix again plainly
// (bucketObserver.walk).
var errWalkAgain = errors.New("local: the walk written into a version ended early; walk again")

// rangePrepare is one refresh's version of the inventory in use: the walk
// of the folder or prefix that swath writes into the inventory's folder as
// a version built on base, and what came of it.
type rangePrepare struct {
	// ownOutput are the listing's own output folders, which swath's walk
	// leaves out by design (ownOutputFolders).
	ownOutput []string

	// location is the inventory's folder, and base the digest of the
	// version the refresh was armed against.
	location string
	base     string
	// manifest is the manifest of that version.
	manifest []byte
	volumeID *storage.VolumeID
	required bool

	// limits are the reads' settings. They are nil outside a capture.
	limits *settings

	// allowUnread asks swath to write a walk that went on past places it
	// could not read, and located each, as a partial range that records
	// them (refresh.Request.AllowUnread; storage.CaptureFolderWithGaps).
	allowUnread bool

	// allowOtherDevice asks swath to write a walk whose only places are
	// nested mounts, which it records as places, and to refuse any other
	// place before it writes anything (refresh.Request.AllowOtherDevice):
	// the strict capture of a Filesystem's folder that is not registered
	// (storage.CaptureFolder), as require_full asks.
	allowOtherDevice bool

	// unlock lets go of the inventory's owner lock, which the capture holds
	// shared while swath may write into the inventory's folder.
	unlock func()

	// patch, when set, writes the walk as a client refresh patch into
	// patch.dir rather than installing a new version directly.
	patch *patchOut

	// result is the version swath wrote, valid when prepared is true; err
	// is why it wrote none, nil while it has not been asked.
	result   refresh.Result
	prepared bool
	err      error

	// plain is whether the walk was a plain one after swath refused the
	// read before handing anything on, which leaves nothing out by
	// design. completeButLeftOut is whether swath's refused read read
	// every entry but the listing's own output folders it leaves out
	// (refresh.Result.CompleteButLeftOut).
	plain              bool
	completeButLeftOut bool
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
	case summary.Complete || prepare.completeButLeftOut:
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

type multiUnwrap interface {
	Unwrap() []error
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
	if wrapped, ok := err.(multiUnwrap); ok {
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
	result, err := prepare.write(ctx, refresh.Request{
		Source:             live,
		DatasetDir:         prepare.location,
		BaseManifestSHA256: prepare.base,
		Prefix:             request.Prefix,
		AllowUnread:        prepare.allowUnread,
		AllowOtherDevice:   prepare.allowOtherDevice,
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
		prepare.err = prepare.namespaceChanged(result.Summary)
		if result.Absent {
			return result.Summary, false, listing.ErrNotFound
		}
		return result.Summary, false, nil
	}

	// Swath writes nothing more for this refresh: a removal of the
	// inventory need not wait for a plain walk, which a Bucket's may make
	// for as long as its pages keep failing.
	prepare.err = err
	prepare.completeButLeftOut = len(result.LeftOut) > 0 && result.CompleteButLeftOut
	prepare.unlock()
	switch {
	case emitErr != nil || ctx.Err() != nil:
		return result.Summary, false, err
	case !handed && emit != nil && !prepare.required:
		prepare.plain = true
		summary, err := live.Walk(ctx, request, emit)
		return summary, false, err
	}
	return result.Summary, true, err
}

// recordsLeftOut reports whether version, the version swath wrote of
// read's walk, records every entry read left out, so that a read of a
// folder that is not registered that left something out may publish
// through it: swath was asked to record such places (allowUnread), the
// read's figure of its folder is truncated only for entries it could not
// count (ObservationRecord.UnreadEntriesOnly), and the ranges the version
// replaced record exactly that many, by their places or, past swath's
// bound, by their count (reader.RefreshedRange.Unreadable), or, for a
// read split around the listing's own output folder, as an unknown count
// in every piece. A nested mount
// swath records among the places (reader.UnreadOtherDevice) is none of
// them: the tally counts it as a nested mount. The tally counts a file it
// could not size or identify among those entries, and swath records no
// such file: a read with one, beside a recorded place or not, is in no
// version.
func (prepare *rangePrepare) recordsLeftOut(read storage.PathRead, version refresh.Result) bool {
	folder, found := read.Found[read.Path]
	if !prepare.allowUnread || !read.UnregisteredTarget || !found || folder.UnreadEntriesOnly == nil {
		return false
	}

	// Swath splits the read's range around the listing's own output
	// folder, and gives each piece the places that bear on it, or, past its
	// bound, the read's whole count: a place, and that count, are counted
	// once. A piece of a split read past the bound records no count, the
	// count of the read being unknown in it: every piece then says so,
	// and records that the read left something out, which the read counts.
	places := map[string]bool{}
	var counted *int64
	unknown := false
	for _, replaced := range version.Replaced {
		switch {
		case !replaced.UnreadTruncated:
			for _, place := range replaced.Unread {
				if place.Reason != reader.UnreadOtherDevice {
					places[string(place.Key)] = true
				}
			}
		case replaced.Unreadable == nil:
			unknown = true
		case counted != nil && *counted != *replaced.Unreadable:
			return false
		default:
			counted = replaced.Unreadable
		}
	}
	if unknown {
		return counted == nil && len(places) == 0 && len(version.Replaced) > 1 && *folder.UnreadEntriesOnly > 0
	}
	recorded := int64(len(places))
	if counted != nil {
		recorded += *counted
	}
	return recorded > 0 && recorded == *folder.UnreadEntriesOnly
}

// namespaceChanged refuses to put the walk of summary, in a hierarchical
// namespace, into a listing that does not say which its account has: that
// listing may be of the account while it was flat, with no rows for
// directories. Swath refuses the same of a listing that says flat. The walk's
// own figures stand.
func (prepare *rangePrepare) namespaceChanged(summary listing.WalkSummary) error {
	if summary.Namespace != listing.NamespaceHierarchical {
		return nil
	}
	var manifest struct {
		Extensions struct {
			Swath struct {
				Source struct {
					Namespace *string `json:"namespace"`
				} `json:"source"`
			} `json:"swath"`
		} `json:"extensions"`
	}
	if err := json.Unmarshal(prepare.manifest, &manifest); err != nil {
		return fmt.Errorf("read the namespace of the listing: %w", err)
	}
	if manifest.Extensions.Swath.Source.Namespace == nil {
		return fmt.Errorf("%w: the storage account has a hierarchical namespace, which the listing does not say", refresh.ErrIncompatibleDataset)
	}
	return nil
}

// version is the version swath wrote, or why it wrote none.
func (prepare *rangePrepare) version() (refresh.Result, error) {
	switch {
	case prepare.err != nil:
		return refresh.Result{}, prepare.err
	case prepare.prepared:
		return prepare.result, nil
	}
	return refresh.Result{}, errReadNotWhole
}

// patchOut is where a client's read writes its walk: a patch of the version
// refreshed, with its parts in dir.
type patchOut struct {
	dir string

	// written is the patch, valid when the walk's write succeeded.
	written refresh.Patch
}

// write writes the walk request asks for as a version of the inventory, or, for
// a client's read, as a patch of it. The result of a patch names no version.
func (prepare *rangePrepare) write(ctx context.Context, request refresh.Request) (refresh.Result, error) {
	if prepare.patch == nil {
		return refresh.Prepare(ctx, request)
	}
	patch, read, err := refresh.ReadPatch(ctx, refresh.ReadPatchRequest{
		Source:           request.Source,
		BaseManifest:     prepare.manifest,
		PatchDir:         prepare.patch.dir,
		Prefix:           request.Prefix,
		Workers:          request.Workers,
		SortBuffer:       request.SortBuffer,
		AllowUnread:      request.AllowUnread,
		AllowOtherDevice: request.AllowOtherDevice,
		Emit:             request.Emit,
	})
	if err == nil {
		prepare.patch.written = patch
	}
	read.Replaced = patch.Ranges
	return read, err
}

// apply writes patch, staged at a held drop-off, into the inventory's folder
// as a version built on base via PatchFiles. When swath writes none,
// prepare.err records the classified error (C16-C18 refusal, reserve error,
// group-1/3 decline, or group-2 I/O failure) and the inventory's owner lock is
// released.
func (prepare *rangePrepare) apply(ctx context.Context, patch refresh.Patch, received storage.ReceivedPatch) {
	// Normalize valid client-reported range timestamps to the server's
	// [BeganAt, EndedAt] window so no client clock influences persisted
	// RefreshedRange windows (api/v1/spec/api/completePathRefresh.md).
	// Preserve malformed timestamps so Swath's C16 validation still refuses them.
	normalized := patch
	normalized.Ranges = slices.Clone(patch.Ranges)
	for i := range normalized.Ranges {
		r := &normalized.Ranges[i]
		if !r.ListingStartedAt.IsZero() && !r.ListingFinishedAt.IsZero() && !r.ListingFinishedAt.Before(r.ListingStartedAt) {
			r.ListingStartedAt = storage.Instant(received.BeganAt)
			r.ListingFinishedAt = storage.Instant(received.EndedAt)
		}
	}
	files := &patchFilesSource{
		open:    received.OpenPart,
		reserve: received.Reserve,
		parts:   normalized.Parts,
	}
	result, err := refresh.ApplyPatch(ctx, refresh.ApplyPatchRequest{
		DatasetDir:         prepare.location,
		BaseManifestSHA256: prepare.base,
		Patch:              normalized,
		PatchFiles:         files,
		Limits:             receivedLimitsWithin(prepare.limits.datasetLimits(0)),
		NotBefore:          received.BeganAt,
		NotAfter:           received.EndedAt,
	})
	if err == nil {
		prepare.result, prepare.prepared = result, true
		return
	}
	prepare.unlock()
	prepare.err = classifyApplyPatchError(ctx, patch, received, files, result, err)
}
