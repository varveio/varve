// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathsummary"
)

type patternSource interface {
	BucketPatterns(context.Context, BucketRecord, extid.StorageID, InventoryHandleRecord, string, int64) (pathsummary.Summary, error)
}

type filesystemPatternSource interface {
	FilesystemPatterns(context.Context, FilesystemRecord, extid.StorageID, InventoryHandleRecord, string, int64) (pathsummary.Summary, int64, bool, error)
}

// bucketFileCounter counts the objects at or under a path of a Bucket in
// the listing a handle names from where their keys lie, reading no
// object: nil, and no error, where the listing cannot place them. It
// counts the version handle names alone, and refuses with an error that
// wraps ErrInventoryMoved where that version is gone.
type bucketFileCounter interface {
	BucketFiles(context.Context, BucketRecord, extid.StorageID, InventoryHandleRecord, string) (*int64, error)
}

// largePatternSource reads the patterns of a Bucket path with no limit on
// the objects it reads (PatternsRequest.ReadLarge). Where the context has a
// deadline, the first pass stops once a share of the time left is spent,
// and both passes read the objects it read by then, the first in the
// order of their keys: stopped reports that. Like the patternSource of a
// Bucket, it reads the version handle names alone, and refuses with an
// error that wraps ErrInventoryMoved where that version is gone.
type largePatternSource interface {
	LargeBucketPatterns(context.Context, BucketRecord, extid.StorageID, InventoryHandleRecord, string) (summary pathsummary.Summary, stopped bool, err error)
}

// PatternsRequest is how PathPatterns answers one summary.
type PatternsRequest struct {
	// ReadLarge reads the listing under a path of a Bucket that holds
	// more than ScanFileLimit objects, which is otherwise refused before
	// any object is read; it lifts the limit on objects read, so the
	// deadline of the context Begin gives alone bounds the read.
	ReadLarge bool

	// Begin, when set, is called once, before the summary first reads the
	// inventory's listing: its key index for a count or its objects. It
	// gives the context that reading is done in and what ends it, which
	// is called once on every return after it, a panic included. A server
	// takes its turn among the reads of inventories there and starts the
	// read's time limit, so that a wait for the turn spends none of it. A
	// stored answer, and a refusal by the record's own count, read no
	// listing and do not call it.
	Begin func(context.Context) (context.Context, func(), error)
}

// Patterns is a summary PathPatterns made and what it was read from.
type Patterns struct {
	Summary pathsummary.Summary

	// Inventory is the inventory record whose listing supplied it.
	Inventory InventoryRecord

	// Stored says the summary is one an analysis stored: no listing was
	// read for it, so no time limit of a reading bears on it.
	Stored bool

	// Stopped says a read with ReadLarge stopped before it read every
	// object under the path: the summary is of the objects it read, the
	// first in the order of their keys, and Inventory.Result is marked
	// truncated.
	Stopped bool

	// Files is the objects the record, or the listing's key index, counts
	// under a path of a Bucket that was read; nil where neither knows.
	Files *int64
}

// PatternsLimitPrefixListing is the reason a summary of a Bucket path above
// ScanFileLimit gives while an imported listing of one prefix is in use,
// of which no inventory analysis stores patterns (analyzeInventory refuses it).
const PatternsLimitPrefixListing = "prefix_listing"

// patternsRead is the reading of one summary's listing: Begin called at
// most once across the attempts of PathPatterns, and the context it gave.
type patternsRead struct {
	begin func(context.Context) (context.Context, func(), error)
	ctx   context.Context
	end   func()
}

// start calls begin the first time, and gives the context the reading is
// done in.
func (read *patternsRead) start(ctx context.Context) (context.Context, error) {
	if read.ctx != nil {
		return read.ctx, nil
	}
	if read.begin == nil {
		read.ctx, read.end = ctx, func() {}
		return ctx, nil
	}
	readCtx, end, err := read.begin(ctx)
	if err != nil {
		return nil, err
	}
	read.ctx, read.end = readCtx, end
	return readCtx, nil
}

// outOfTime reports whether the reading began and its context has ended.
func (read *patternsRead) outOfTime() bool {
	return read.ctx != nil && read.ctx.Err() != nil
}

// close ends the reading, where it began.
func (read *patternsRead) close() {
	if read.end != nil {
		read.end()
	}
}

// SupportsPathPatterns reports whether the inventory reader supplies Bucket patterns.
func (s *Service) SupportsPathPatterns() bool {
	_, ok := s.usages.(patternSource)
	return ok
}

// PathPatterns computes patterns and returns the inventory record whose
// listing supplied them. The pattern source refuses a listing that cannot be
// read as recorded, such as one whose manifest changed since it was
// attached, with INVALID_REQUEST; getPathPatterns answers that with
// INVENTORY_NOT_USABLE and the reason unreadable. Every other failure of
// the source keeps its identity. When ctx is done (canceled or past its
// deadline), ctx.Err() takes precedence over any failure of the source, a
// refusal included.
//
// A stored summary answers the root or a registered path of a Bucket
// with no read where it is counted, and where it is an estimate only
// for a path of more than ScanFileLimit objects: a smaller path is read
// and counted, as a path with no stored summary is, and the estimate
// answers only where its listing is refused (listingRefused).
//
// A path of a Bucket with no stored answer that holds more than
// ScanFileLimit objects, by the record's count or else by the listing's key
// index, is refused with PATH_PATTERNS_READ_LIMIT and the reason no patterns
// are stored for it, before any object is read, unless request.ReadLarge.
// One whose count neither knows is read under the summary's own limits.
// The count and the read are of one version of the inventory: where it
// moves to another between them, the summary is decided again, once, at
// the version in use then.
func (s *Service) PathPatterns(ctx context.Context, id extid.StorageID, path string, request PatternsRequest) (Patterns, error) {
	read := &patternsRead{begin: request.Begin}
	defer read.close()

	answer, err := s.pathPatterns(ctx, id, path, request, read)
	if errors.Is(err, ErrInventoryMoved) && !read.outOfTime() {
		answer, err = s.pathPatterns(ctx, id, path, request, read)
	}
	if errors.Is(err, ErrInventoryMoved) {
		// A reading that has run out of its time ends the summary with
		// its limit: another attempt could only answer past it.
		if read.outOfTime() {
			return Patterns{}, read.ctx.Err()
		}
		return Patterns{}, apierr.Wrap(apierr.CodeUnavailable, "the inventory in use moved to another version during the summary; try again", nil, err)
	}
	return answer, err
}

func (s *Service) pathPatterns(ctx context.Context, id extid.StorageID, path string, request PatternsRequest, read *patternsRead) (Patterns, error) {
	var answer Patterns
	var filesystem FilesystemRecord
	var bucket BucketRecord
	var err error
	if id.Type == extid.Filesystem {
		filesystem, err = s.entriesFilesystem(ctx, id)
	} else {
		bucket, err = s.entriesBucket(ctx, id)
	}
	if err != nil {
		return answer, err
	}

	if request.ReadLarge && id.Type != extid.Bucket {
		return answer, apierr.New(apierr.CodeInvalidRequest, "read_large reads the inventory of a Bucket alone", map[string]any{"field": "read_large"})
	}
	if err := validateEntriesPath(id, path); err != nil {
		return answer, err
	}
	handle, err := s.inventoryHandle(ctx, id)
	if err != nil {
		return answer, err
	}
	if handle == nil {
		return answer, InventoryRequired(id.Owner(), ReasonNoInventory, "no inventory is in use for this storage")
	}

	reader, ok := s.repository.(usageInventoryRecordReader)
	if !ok || handle.InventoryID == nil {
		return answer, apierr.New(apierr.CodeUnavailable, "inventory reader unavailable", nil)
	}
	answer.Inventory, err = reader.GetInventoryRecord(ctx, *handle.InventoryID)
	if err != nil {
		return answer, err
	}
	if result := answer.Inventory.Result; result != nil && result.ManifestSHA256 != handle.ManifestSHA256 {
		return answer, ErrInventoryMoved
	}
	stored, found, err := s.storedPathPatterns(ctx, id, *handle, path)
	if err != nil {
		return answer, err
	}
	// A stored estimate answers only a path too large to read on request:
	// a smaller one is read and counted exactly.
	if found && (stored.Inference.Estimate == nil || stored.Total.Count > ScanFileLimit) {
		answer.Summary, answer.Stored = stored, true
		return answer, nil
	}
	recorded, known, err := s.recordedFiles(ctx, id, *handle, answer.Inventory, path)
	if err != nil {
		return answer, err
	}
	if id.Type == extid.Bucket && CheckInventoryScope(id, *handle, path) == nil {
		// A listing of one prefix that does not cover the path is refused
		// by the read, which says so.
		if known {
			answer.Files = &recorded
		} else if counter, ok := s.usages.(bucketFileCounter); ok {
			readCtx, err := read.start(ctx)
			if err != nil {
				return answer, err
			}
			if answer.Files, err = counter.BucketFiles(readCtx, bucket, id, *handle, path); err != nil {
				return answer, s.patternsReadError(readCtx, id, answer.Inventory.ID, err)
			}
		}
		if !request.ReadLarge && answer.Files != nil && *answer.Files > ScanFileLimit {
			reason, err := s.patternsLimitReason(ctx, id, *handle, path)
			if err != nil {
				return answer, err
			}
			return answer, patternsFileLimit(*answer.Files, reason)
		}
	}
	readCtx, err := read.start(ctx)
	if err != nil {
		return answer, err
	}

	if id.Type == extid.Filesystem {
		source, available := s.usages.(filesystemPatternSource)
		if !available {
			return answer, apierr.New(apierr.CodeUnavailable, "inventory reader unavailable", nil)
		}
		var unread int64
		var omitted bool
		answer.Summary, unread, omitted, err = source.FilesystemPatterns(readCtx, filesystem, id, *handle, path, recorded)
		if err == nil && answer.Inventory.Result != nil && (unread > 0 || omitted) {
			facts := *answer.Inventory.Result
			if omitted {
				facts.UnreadEntriesOnly = nil
			} else if facts.Coverage == InventoryCoverageFull {
				facts.UnreadEntriesOnly = &unread
			}
			facts.Coverage = InventoryCoverageTruncated
			answer.Inventory.Result = &facts
		}
	} else if request.ReadLarge {
		source, available := s.usages.(largePatternSource)
		if !available {
			return answer, apierr.New(apierr.CodeUnavailable, "inventory reader unavailable", nil)
		}
		answer.Summary, answer.Stopped, err = source.LargeBucketPatterns(readCtx, bucket, id, *handle, path)
		if err == nil && answer.Stopped && answer.Inventory.Result != nil {
			facts := *answer.Inventory.Result
			facts.Coverage, facts.UnreadEntriesOnly = InventoryCoverageTruncated, nil
			answer.Inventory.Result = &facts
		}
	} else {
		source, available := s.usages.(patternSource)
		if !available {
			return answer, apierr.New(apierr.CodeUnavailable, "inventory reader unavailable", nil)
		}
		answer.Summary, err = source.BucketPatterns(readCtx, bucket, id, *handle, path, recorded)
	}
	if err != nil {
		answer.Summary, answer.Stopped = pathsummary.Summary{}, false
		err = s.patternsReadError(readCtx, id, answer.Inventory.ID, err)
		if found && listingRefused(err) {
			answer.Summary, answer.Stored = stored, true
			return answer, nil
		}
		return answer, err
	}
	return answer, nil
}

// listingRefused reports whether err refuses the read of a listing
// itself: a read-only server's refusal of an inventory kept in an object
// store, or a listing that cannot be read as recorded (patternsReadError).
func listingRefused(err error) bool {
	var refusal *apierr.Error
	return errors.As(err, &refusal) && (refusal.Code() == apierr.CodeReadOnly || refusal.Code() == codeInventoryNotUsable)
}

// patternsReadError is err, a failure of a read of the listing of inventory
// under ctx, as PathPatterns answers it: the context's end, a
// *pathsummary.Stopped among them, as it is; a listing the source refuses
// as INVENTORY_NOT_USABLE with the reason unreadable; any other as it is,
// a move to another version among them.
func (s *Service) patternsReadError(ctx context.Context, id extid.StorageID, inventory extid.Payload, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
		return err
	}
	var refusal *apierr.Error
	if !errors.Is(err, ErrInventoryMoved) && errors.As(err, &refusal) && refusal.Code() == apierr.CodeInvalidRequest {
		return inventoryNotUsable(id, inventory)
	}
	return err
}

// patternsLimitReason is why no patterns are stored to answer a summary of
// path, the root or a folder of a Bucket: PatternsLimitPrefixListing under
// a listing of one prefix, of which no inventory analysis stores them; and in
// the names USAGE_READ_LIMIT gives the same causes,
// UsageLimitNotRegistered for a folder that is not registered, which
// registering and an inventory analysis give them, and
// UsageLimitFiguresNotCounted for the root or a registered folder, which
// an inventory analysis gives them.
func (s *Service) patternsLimitReason(ctx context.Context, id extid.StorageID, handle InventoryHandleRecord, path string) (string, error) {
	switch {
	case handle.ScopePrefix != "":
		return PatternsLimitPrefixListing, nil
	case path == "":
		return UsageLimitFiguresNotCounted, nil
	}
	_, err := s.repository.GetRegisteredPath(ctx, id.Owner(), path)
	if errors.Is(err, ErrPathRecordNotFound) {
		return UsageLimitNotRegistered, nil
	}
	if err != nil {
		return "", err
	}
	return UsageLimitFiguresNotCounted, nil
}

// patternsFileLimit is PATH_PATTERNS_READ_LIMIT for a summary of a Bucket
// path that holds files objects, more than ScanFileLimit, which is not
// read on request, for reason; it has read nothing.
func patternsFileLimit(files int64, reason string) error {
	details := map[string]any{"entries_read": int64(0), "limit_entries": ScanFileLimit, "file_count": files, "reason": reason}
	held := fmt.Sprintf("the path holds %d objects, more than the %d a summary reads on request", files, ScanFileLimit)
	next := "ask with read_large to read it within the time limit"
	switch reason {
	case UsageLimitNotRegistered, UsageLimitFiguresNotCounted:
		next = "run an inventory analysis to store its patterns, or " + next
	}
	return apierr.New(apierr.CodePathPatternsReadLimit, held+"; "+next, details)
}

// storedPathPatterns is the summary stored for path, the root or a
// registered path of a Bucket, when the storage's figures are complete
// and counted from the inventory handle names at its manifest; false
// otherwise, when the listing is read instead. It reads no listing,
// whatever the files under path.
func (s *Service) storedPathPatterns(ctx context.Context, id extid.StorageID, handle InventoryHandleRecord, path string) (pathsummary.Summary, bool, error) {
	reader, ok := s.repository.(StoredPatternsReader)
	if id.Type != extid.Bucket || !ok || handle.InventoryID == nil {
		return pathsummary.Summary{}, false, nil
	}
	stored, err := reader.StoredPatterns(ctx, id, path)
	if err != nil {
		return pathsummary.Summary{}, false, err
	}
	if stored.InventoryID == nil || *stored.InventoryID != *handle.InventoryID || stored.ManifestSHA256 != handle.ManifestSHA256 {
		// Patterns of another version are no answer. Where the inventory
		// in use has moved since handle was read, to a version with
		// patterns stored or not, or to none, decide again there.
		current, err := s.inventoryHandle(ctx, id)
		if err != nil {
			return pathsummary.Summary{}, false, err
		}
		if current == nil || current.InventoryID == nil || *current.InventoryID != *handle.InventoryID || current.ManifestSHA256 != handle.ManifestSHA256 {
			return pathsummary.Summary{}, false, ErrInventoryMoved
		}
		return pathsummary.Summary{}, false, nil
	}
	if !stored.Complete || stored.Summary == nil {
		return pathsummary.Summary{}, false, nil
	}
	summary, err := pathsummary.DecodeStored(stored.Summary)
	if err != nil {
		// A summary of another format is no answer; the listing is.
		return pathsummary.Summary{}, false, nil
	}
	return summary, true, nil
}

// recordedFiles is the files the record counts under path in the listing
// handle names, at its version, without reading it, and whether it counts
// them: the inventory's own count at the root of its listing (the
// storage's root, or the prefix of a listing of one prefix), the
// observation of a registered path read from that version or written into
// it, or, in a Bucket, the path's own count in the profiles stored from
// that version: its own, or the child folder that the nearest registered
// path above it names (StoredFigures.files). A count of 0 is a count.
func (s *Service) recordedFiles(ctx context.Context, id extid.StorageID, handle InventoryHandleRecord, inventory InventoryRecord, path string) (int64, bool, error) {
	if handle.InventoryID == nil || CheckInventoryScope(id, handle, path) != nil {
		return 0, false, nil
	}
	version := InventoryVersion{InventoryID: *handle.InventoryID, ManifestSHA256: handle.ManifestSHA256}
	if path == handle.ScopePrefix {
		result := inventory.Result
		if result != nil && result.FileCount != nil && result.ManifestSHA256 == version.ManifestSHA256 {
			return *result.FileCount, true, nil
		}
		return 0, false, nil
	}

	row, err := s.repository.GetRegisteredPath(ctx, id.Owner(), path)
	if errors.Is(err, ErrPathRecordNotFound) {
		return s.storedFiles(ctx, id, handle, path)
	}
	if err != nil {
		return 0, false, err
	}
	observed := row.Observation
	if observed == nil || observed.Stats == nil {
		return s.storedFiles(ctx, id, handle, path)
	}
	read := observed.Source == ObservationSourceInventory && observed.InventoryID != nil &&
		InventoryVersion{InventoryID: *observed.InventoryID, ManifestSHA256: observed.Run} == version
	if read || observed.WrittenInto != nil && *observed.WrittenInto == version {
		return observed.Stats.Count, true, nil
	}
	return s.storedFiles(ctx, id, handle, path)
}

// storedFiles is path's own count of files in the profiles stored from the
// inventory handle names at its manifest, and whether they hold one: none
// where the record's inventory in use is another one now.
func (s *Service) storedFiles(ctx context.Context, id extid.StorageID, handle InventoryHandleRecord, path string) (int64, bool, error) {
	reader, ok := s.repository.(StoredFiguresReader)
	if id.Type != extid.Bucket || !ok {
		return 0, false, nil
	}
	figures, err := reader.StoredFigures(ctx, id, path, false)
	if err != nil {
		return 0, false, err
	}
	if !figures.of(handle) {
		return 0, false, nil
	}
	if files, exact := figures.files(id, path); exact && files != nil {
		return *files, true, nil
	}
	return 0, false, nil
}
