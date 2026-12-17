// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/usage"
)

// ScanFileLimit is the most files at or under a path of a Bucket that a
// summary reads one by one from the inventory in use: above it, its
// layouts are answered from stored figures or refused; and a
// registration reads the keys of the path registered above it in its
// stead no further than this (Service.registrationFigures). A usage
// report has its own limit, UsageReadLimit. The count of a path is the
// record's: its stored profile, else the profile of the nearest
// registered path above it, else the inventory's count of files
// (StoredFigures.files). It is a variable so that tests can lower it.
var ScanFileLimit int64 = DefaultScanFileLimit

// DefaultScanFileLimit is ScanFileLimit as a server has it.
const DefaultScanFileLimit = 1_000_000

// DefaultRegisterMinObjects is FiguresOptions.RegisterMinObjects of a build
// that names none: the server's ScanFileLimit, so that every folder too
// large for a summary to read on request gets stored figures.
const DefaultRegisterMinObjects = DefaultScanFileLimit

// UsageReadLimit is the most rows of the inventory in use under a path of a
// Bucket that a usage report reads on a server that is not read-only (a
// read-only server's reader states its own, UsageLimits), one by one or
// summed by key prefix,
// where the path's stored figures do not answer it. The rows are counted
// before the read from where their keys lie in the inventory, which reads
// none of them (bucketFileCounter); a read of that many takes about half
// a minute from a local disk, and a read whose rows are not placed so is
// read within UsageTimeout. It bounds the read the request makes, never the
// Bucket: a small path of a large Bucket is read. It is a variable so
// that tests can lower it.
var UsageReadLimit int64 = DefaultUsageReadLimit

// DefaultUsageReadLimit is UsageReadLimit as a server has it.
const DefaultUsageReadLimit = 100_000_000

// UsageFolderLimit is the most folders a usage report's read holds the
// figures of at once (usage.Request.FolderLimit): the child folders, and
// the folders under them that a deeper tree or the largest view lists.
// It is chosen by the memory of the process, which is more than the
// heap the read holds, about 650 bytes for each folder: its answer, the
// copies of it on the way to the wire, and the collector's room. varve du
// on its own record, which reads, answers and prints in one process,
// grows by about 2.5 KB for each folder in a table and 4 KB with
// -o json, measured on a level of 100,000 and of 150,000 child folders
// and on 200,000 and 300,000 folders two levels down
// (service.TestUsageReadMemory and the command itself): at 300,000 a read
// takes about 0.75 GB, 1.2 GB as JSON, near 1 GB, which a person's own
// machine holds. It is a variable so that tests can lower it.
var UsageFolderLimit = DefaultUsageFolderLimit

// DefaultUsageFolderLimit is UsageFolderLimit as a server has it.
const DefaultUsageFolderLimit = 300_000

// UsageLimits bound what a usage report reads where the stored figures
// do not answer it: Rows, the rows of the inventory in use under the path
// it reads (UsageReadLimit), and Folders, the folders it holds the figures
// of at once (UsageFolderLimit).
type UsageLimits struct {
	Rows    int64
	Folders int
}

// usageLimits are the UsageLimits of the reader of usage reports: those
// it states, as a read-only server's does, and else UsageReadLimit and
// UsageFolderLimit.
func (s *Service) usageLimits() UsageLimits {
	if limited, ok := s.usages.(interface{ UsageLimits() UsageLimits }); ok {
		return limited.UsageLimits()
	}
	return UsageLimits{Rows: UsageReadLimit, Folders: UsageFolderLimit}
}

// The reasons of USAGE_FILE_LIMIT.
const (
	// UsageLimitFiguresNotCounted is a path whose stored figures could
	// answer but are not counted for the inventory in use and the paths
	// registered now: an inventory count would answer it.
	UsageLimitFiguresNotCounted = "figures_not_counted"
	// UsageLimitNeedsFiles is a question stored figures never answer: a
	// filter, a tree below the immediate children, or the largest view.
	UsageLimitNeedsFiles = "needs_files"
	// UsageLimitNotRegistered is the figures of a path that is not
	// registered, which has none stored: registering it and an inventory
	// count would answer them.
	UsageLimitNotRegistered = "not_registered"
	// UsageLimitManyFolders is a read that would hold the figures of more
	// folders than UsageLimits.Folders at once: a smaller depth, or a
	// listing of the folders by name, answers.
	UsageLimitManyFolders = "many_folders"
	// UsageLimitPrefixListing is the figures of a path while an imported
	// listing of one prefix is in use, of which no inventory count stores
	// figures: only a smaller question, or another listing, answers.
	UsageLimitPrefixListing = "prefix_listing"
)

// StoredFigures is what the record holds to answer a usage report of one
// path of a Bucket from its stored figures, read in one snapshot.
// Complete says the storage's figures were counted for its inventory in
// use at its manifest and for the paths registered now. Registered says
// the path is the root or a registered path. Profiles are the profiles of
// the path and of the registered paths above it counted from the
// inventory in use at its manifest, by path, whatever paths were
// registered then, of the version this server reads. Own are, when
// Complete, the own figures of every registered path at or under the path
// that has them. InventoryFiles is the inventory in use's count of files,
// nil when unknown. A Filesystem, or a storage with no inventory in use,
// has none of these but InventoryFiles.
//
// InventoryID and ManifestSHA256 are the inventory in use and the manifest
// of its handle in that snapshot, and Registrations the registered paths a
// usage report reads in it (usageInput): every one, or those at or under
// the path.
type StoredFigures struct {
	InventoryID    *extid.Payload
	ManifestSHA256 string
	Registrations  []Registration
	Complete       bool
	Registered     bool
	Profiles       map[string]usage.Profile
	Own            map[string]usage.OwnFigures
	InventoryFiles *int64
}

// LevelFigures is what the record holds, in one snapshot, to size the
// child prefixes of one page of a level of a Bucket from it instead of from
// the inventory (bucketNamePage). Registrations are those of the children
// asked for that are registered. Profile is the level's own stored profile
// when the storage's figures are counted for its inventory in use at
// Version and for the paths registered now (StoredFigures.Complete) and the
// level is the root or a registered path that has one; nil otherwise.
type LevelFigures struct {
	Registrations []PathRecord
	Profile       *usage.Profile
	Version       InventoryVersion
}

// LevelFiguresReader reads LevelFigures for a level and its children.
type LevelFiguresReader interface {
	LevelFigures(ctx context.Context, id extid.StorageID, path string, children []string) (LevelFigures, error)
}

// StoredFiguresReader reads StoredFigures for a path, with every
// registration of the storage when everyRegistration is set.
type StoredFiguresReader interface {
	StoredFigures(ctx context.Context, id extid.StorageID, path string, everyRegistration bool) (StoredFigures, error)
}

// errInventoryMoved says that the snapshot of stored figures is of another
// inventory, or another version of it, than the handle a usage report
// pinned: the report is read again (Service.Summarize).
var errInventoryMoved = errors.New("storage: the inventory in use changed during a usage report")

// of reports whether the snapshot is of handle's inventory, or of no
// inventory as handle is, at handle's manifest.
func (figures StoredFigures) of(handle InventoryHandleRecord) bool {
	sameID := figures.InventoryID == nil && handle.InventoryID == nil ||
		figures.InventoryID != nil && handle.InventoryID != nil && *figures.InventoryID == *handle.InventoryID
	return sameID && figures.ManifestSHA256 == handle.ManifestSHA256
}

// stored is the path's stored figures, nil unless they are complete and
// the path is the root or registered and has a profile.
func (figures StoredFigures) stored(path string) *usage.Stored {
	profile, ok := figures.Profiles[path]
	if !figures.Complete || !figures.Registered || !ok {
		return nil
	}
	return &usage.Stored{Profile: profile, Own: figures.Own}
}

// child is the entry that the complete profile of the nearest registered
// path above path, a path that is not registered, gives it as one of its
// immediate child folders, with that path's stored figures; nil where
// none does.
func (figures StoredFigures) child(id extid.StorageID, path string) (*usage.ProfileChild, *usage.Stored) {
	if !figures.Complete || figures.Registered {
		return nil, nil
	}
	ancestors := AncestorsFor(id.Type, path)
	ancestors.Next() // the path itself
	for above, ok := ancestors.Next(); ok; above, ok = ancestors.Next() {
		profile, found := figures.Profiles[above]
		if !found {
			continue
		}
		for _, child := range profile.Children.Top {
			if above+child.Key() == path {
				return &child, &usage.Stored{Profile: profile, Own: figures.Own}
			}
		}
		return nil, nil
	}
	return nil, nil
}

// files is the most files the record knows to be at or under path, and
// whether that is the path's own count: its own profile's; else, from the
// profile of the nearest registered path above it, one object for an
// exact key, the files of the named child folder that is the path or holds
// it, or, for a folder the profile does not name, what it leaves unnamed
// (Other), or one object, a folder that holds only its own key's being
// counted among the direct ones; else the inventory's count, the root's
// own. It is nil when none is known.
func (figures StoredFigures) files(id extid.StorageID, path string) (*int64, bool) {
	if profile, ok := figures.Profiles[path]; ok {
		return &profile.Total.Files, true
	}
	ancestors := AncestorsFor(id.Type, path)
	ancestors.Next() // the path itself
	for above, ok := ancestors.Next(); ok; above, ok = ancestors.Next() {
		profile, found := figures.Profiles[above]
		if !found {
			continue
		}
		rest := path[len(above):]
		slash := strings.IndexByte(rest, '/')
		if slash < 0 {
			return new(min(profile.Total.Files, 1)), false
		}
		for _, child := range profile.Children.Top {
			if child.Key() == rest[:slash+1] {
				return &child.Files, len(rest) == slash+1
			}
		}
		return new(max(profile.Children.Other.Files, min(profile.Direct.Files, 1))), false
	}
	return figures.InventoryFiles, path == "" && figures.InventoryFiles != nil
}

// manualRegistrations are the registrations a usage report counts by:
// the manual ones, an automatic registration being there for its stored
// figures alone. Its own figures go to the nearest manual registration
// above it among own, so that no share of the manual registrations (the
// registered paths, the unregistered and described objects, the tags)
// changes when a build registers folders; one whose nearest chosen
// registration is above them all is left to the report, which gives what
// no registered path in its scope owns to the path above it.
func manualRegistrations(id extid.StorageID, registrations []Registration, own map[string]usage.OwnFigures) ([]Registration, map[string]usage.OwnFigures) {
	chosen := make(map[string]bool, len(registrations))
	automatic := false
	for _, registration := range registrations {
		chosen[registration.Path] = !registration.Automatic
		automatic = automatic || registration.Automatic
	}
	if !automatic {
		return registrations, own
	}

	kept := make([]Registration, 0, len(registrations))
	folded := maps.Clone(own)
	for _, registration := range registrations {
		if !registration.Automatic {
			kept = append(kept, registration)
			continue
		}
		figures, ok := folded[registration.Path]
		delete(folded, registration.Path)
		if !ok {
			continue
		}
		ancestors := AncestorsFor(id.Type, registration.Path)
		ancestors.Next() // the path itself
		for above, more := ancestors.Next(); more; above, more = ancestors.Next() {
			if chosen[above] {
				if into, held := folded[above]; held {
					folded[above] = usage.AddOwn(into, figures)
				}
				break
			}
		}
	}
	return kept, folded
}

// storedAnswer is a usage report counted from stored figures: the result
// a scan would give, the parts asked for that it leaves out, whether it
// leaves out the panel path, and the entries the listing could not read.
// unlessRead is an answer that stands only where the read of the listing,
// which answers whole, would hold more folders than a request holds
// (UsageLimits.Folders).
type storedAnswer struct {
	result           usage.Result
	missing          usage.Parts
	missingPanelPath bool
	unread           int64
	unlessRead       bool
}

// storedUsage answers input, a usage report of path of a Bucket from the
// inventory in use that handle pins, from the stored figures when they
// answer all of it, or when they answer it in part and the read of the
// listing it would take is larger than UsageLimits.Rows (usageReadRows).
// Above the limit, a path that is not registered is answered whole from
// the entry the profile above it has for it (StoredFigures.child), where it
// has one. It reads the figures, the count and the registered paths the
// answer is counted by in one snapshot, and is errInventoryMoved where
// that snapshot is of another inventory or version than handle's, whose
// listing a fallback would read. It returns nil, or what the figures
// answer of it marked unlessRead, and no error, where the listing is to
// be read: the figures do not answer all of it, or leave out child
// folders that UsageQuery.AllChildren asks for, and the read is within
// the limit, or its size is not known. Otherwise, above the limit, it
// refuses with USAGE_FILE_LIMIT. A list of child folders the
// figures cut short (Result.OtherChildren) answers only an order by size:
// its 256 are the largest by size. Where such a list is all the figures
// hold of the children asked for in another order, largestOnly is how
// many it names, for a refusal of the read to say.
func (s *Service) storedUsage(ctx context.Context, id extid.StorageID, bucket BucketRecord, path string, input usage.Request, query UsageQuery, handle InventoryHandleRecord) (answer *storedAnswer, largestOnly int, err error) {
	reader, ok := s.repository.(StoredFiguresReader)
	if !ok {
		return nil, 0, nil
	}
	figures, err := reader.StoredFigures(ctx, id, path, query.panels())
	if err != nil {
		return nil, 0, mapStorageNotFound(id, err)
	}
	if !figures.of(handle) {
		return nil, 0, errInventoryMoved
	}
	figures.Registrations, figures.Own = manualRegistrations(id, figures.Registrations, figures.Own)

	// The answer is counted by the registered paths of the snapshot its
	// figures are of, not by those read before it.
	input.Registrations = figures.Registrations
	if !query.panels() {
		input.Registrations = registrationsAtOrUnder(input.Registrations, input.Scope, path)
	}
	// Where the stored figures cannot answer, the reason says what would:
	// an inventory count of a path that has none counted, and nothing but
	// a smaller request of one whose figures do not hold what is asked.
	reason := UsageLimitFiguresNotCounted
	if !figures.Registered {
		reason = UsageLimitNotRegistered
	}
	answered := func(result usage.Result, missing usage.Parts, stored usage.Stored, err error) (*storedAnswer, error) {
		var unanswered *usage.UnansweredError
		if err == nil && query.OtherOrder && input.ChildDepth > 0 && result.OtherChildren > 0 {
			largestOnly = len(result.Children)
			err = &usage.UnansweredError{Reason: usage.UnansweredTree, Detail: "the stored child folders are the largest by size, and another order is asked"}
		}
		switch {
		case err == nil:
			return &storedAnswer{
				result:           result,
				missing:          missing,
				missingPanelPath: input.CollapseSingleChild && (result.Undivided || mayHoldOneFolder(stored.Profile)),
				unread:           stored.Profile.Coverage.UnreadEntries,
			}, nil
		case errors.As(err, &unanswered):
			reason = UsageLimitNeedsFiles
			if unanswered.Reason == usage.UnansweredFigures {
				reason = UsageLimitFiguresNotCounted
			}
			return nil, nil
		default:
			return nil, err
		}
	}
	var partial *storedAnswer
	stored := figures.stored(path)
	if stored != nil {
		result, missing, err := usage.FromStored(input, *stored)
		answer, err := answered(result, missing, *stored, err)
		if err != nil {
			return nil, 0, err
		}
		leftOut := query.AllChildren && input.ChildDepth > 0 && result.OtherChildren > 0
		if answer != nil && answer.missing == 0 && !answer.missingPanelPath && !leftOut {
			return answer, 0, nil
		}
		partial = answer
	}

	rows, large, err := s.usageReadRows(ctx, id, bucket, path, figures, handle)
	if err != nil {
		return nil, 0, err
	}
	if !large {
		if partial != nil {
			partial.unlessRead = true
		}
		return partial, largestOnly, nil
	}
	if partial != nil {
		return partial, 0, nil
	}
	if child, above := figures.child(id, path); stored == nil && child != nil {
		// A scan, where it may read, gives the direct objects and the
		// child folders that the entry does not.
		result, missing, err := usage.FromStoredChild(input, *above, *child)
		answer, err := answered(result, missing, *above, err)
		if err != nil || answer != nil {
			return answer, 0, err
		}
	}
	if handle.ScopePrefix != "" && reason != UsageLimitNeedsFiles {
		reason = UsageLimitPrefixListing
	}
	return nil, 0, usageFileLimit(id, path, rows, s.usageLimits().Rows, reason)
}

// bucketFileCounter counts the objects at or under a path of a Bucket in
// the listing a handle names from where their keys lie, reading no
// object: nil, and no error, where the listing cannot place them. It
// counts the version handle names alone, and refuses with an error that
// wraps ErrInventoryMoved where that version is gone.
type bucketFileCounter interface {
	BucketFiles(context.Context, BucketRecord, extid.StorageID, InventoryHandleRecord, string) (*int64, error)
}

// usageReadRows is how many rows of the inventory in use a read of path
// takes, and whether they are more than UsageLimits.Rows. A count the record
// holds of the same inventory version decides where it is the path's own
// or, as one of a folder holding the path, within the limit
// (StoredFigures.files); otherwise the inventory's key index counts the
// rows (bucketFileCounter). A read whose rows neither counts is not
// large: it is read, within UsageTimeout.
func (s *Service) usageReadRows(ctx context.Context, id extid.StorageID, bucket BucketRecord, path string, figures StoredFigures, handle InventoryHandleRecord) (int64, bool, error) {
	limit := s.usageLimits().Rows
	if files, exact := figures.files(id, path); files != nil && (exact || *files <= limit) {
		return *files, *files > limit, nil
	}
	counter, ok := s.usages.(bucketFileCounter)
	if !ok {
		return 0, false, nil
	}
	files, err := counter.BucketFiles(ctx, bucket, id, handle, path)
	switch {
	case errors.Is(err, ErrInventoryMoved):
		return 0, false, errInventoryMoved
	case err != nil:
		// The read reports what keeps the inventory from being read.
		return 0, false, ctx.Err()
	case files == nil:
		return 0, false, nil
	}
	return *files, *files > limit, nil
}

// mayHoldOneFolder reports whether everything under a profile's path may
// be in one child folder, which a usage report's panel path follows down
// (UsageQuery.PanelPath): one folder and nothing directly in the path, or
// one object directly in it that may be a folder holding only its own key.
func mayHoldOneFolder(profile usage.Profile) bool {
	folders, direct := profile.Children.Folders, profile.Direct.Files
	return folders == 1 && direct == 0 || folders == 0 && direct == 1
}

// usageFileLimit is USAGE_FILE_LIMIT for a usage report of path, for
// reason: a read of it takes rows rows of the inventory, more than limit.
func usageFileLimit(id extid.StorageID, path string, rows, limit int64, reason string) error {
	held := fmt.Sprintf("holds %d files, more than the %d a request reads", rows, limit)
	var message string
	switch reason {
	case UsageLimitFiguresNotCounted:
		message = "the path " + held + ", and its stored figures are not counted for the inventory in use and the paths registered now; run an inventory count"
	case UsageLimitNotRegistered:
		message = "the path is not sized: it " + held + ", and it is not registered; run an inventory count, which registers every folder this large"
	case UsageLimitPrefixListing:
		message = "the path " + held + ", and the inventory in use is an imported listing of one prefix, of which no inventory count stores figures"
	default:
		message = "the path " + held + ", and its stored figures do not answer this: a filter, a deeper tree and the largest items need each file"
	}
	return apierr.New(apierr.CodeUsageFileLimit, message, map[string]any{
		"storage_id":  id.String(),
		"path":        path,
		"file_count":  rows,
		"exact":       true,
		"limit_files": limit,
		"reason":      reason,
	})
}

// usageFolderLimit is USAGE_FILE_LIMIT for a usage report of path whose
// read would hold the figures of more folders than limits.Folders at
// once (usage.ErrFolderLimit). largestOnly, where above 0, is how many
// child folders the path's stored figures name, the largest by size,
// which the order asked is not (storedUsage).
func usageFolderLimit(id extid.StorageID, path string, limits UsageLimits, largestOnly int) error {
	message := fmt.Sprintf("the path has more folders at the levels asked than a request holds, %d at once; a depth of 0 holds none, and a listing of the path gives its folders by name, a page at a time", limits.Folders)
	if largestOnly > 0 {
		message = fmt.Sprintf("the path has more child folders than a request holds, %d at once, and its stored figures name only its %d largest, by size, not the first in the order asked; they answer an order by size, and a listing of the path gives its folders by name, a page at a time", limits.Folders, largestOnly)
	}
	return apierr.New(apierr.CodeUsageFileLimit, message, map[string]any{
		"storage_id":    id.String(),
		"path":          path,
		"limit_files":   limits.Rows,
		"limit_folders": limits.Folders,
		"reason":        UsageLimitManyFolders,
	})
}
