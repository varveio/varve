// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathrun"
	"github.com/varveio/varve/internal/swathsource"
)

// The run folder's files this package reads, as swath names them.
const (
	swathWorkspace = ".swath"
	swathLockName  = "lock"
	progressName   = "progress.json"
	journalName    = "journal"
	manifestName   = "manifest.json"
)

// swathMetadataVersion is the extensions.swath version whose coverage this
// package reads.
const swathMetadataVersion = 1

// outputLockedMessage is swath's error for a run refused because another
// process owns its output (swath's journal.ErrLocked), as its report gives
// it (reportOutputOwned).
const outputLockedMessage = "another swath process owns this output directory"

// progressFile is the members of swath's .swath/progress.json varve reads.
type progressFile struct {
	AttemptID    string    `json:"attempt_id"`
	State        string    `json:"state"`
	RowsFetched  int64     `json:"rows_fetched"`
	RowsRetained *int64    `json:"rows_retained"`
	ObjectBytes  *int64    `json:"object_bytes"`
	AsOf         time.Time `json:"as_of"`
}

// ReadProgress returns the progress sample swath keeps in the run folder
// (.swath/progress.json), or nil when there is none or it does not parse.
// swath replaces the file atomically, so a read never sees a partial one.
// A link, anything but a regular file, or one over progressLimit, is an
// error (readRunFile).
func ReadProgress(folder string) (*swathrun.Sample, error) {
	return decodeProgress(readFileAt(folder, swathWorkspace+"/"+progressName, progressLimit))
}

// decodeProgress is the progress sample of content, the progress file as
// read with err.
func decodeProgress(content []byte, err error) (*swathrun.Sample, error) {
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Swath progress: %w", err)
	}

	var progress progressFile
	if err := json.Unmarshal(content, &progress); err != nil {
		return nil, nil
	}
	return &swathrun.Sample{
		AttemptID:    progress.AttemptID,
		State:        progress.State,
		RowsFetched:  progress.RowsFetched,
		RowsRetained: progress.RowsRetained,
		ObjectBytes:  progress.ObjectBytes,
		AsOf:         progress.AsOf,
	}, nil
}

// reportFile is the members of a swath run report (--report) or import
// envelope (importer.Envelope) varve reads.
type reportFile struct {
	Kind    string `json:"kind"`
	Outcome struct {
		Class     string `json:"class"`
		Cause     string `json:"cause"`
		Resumable bool   `json:"resumable"`
		Error     string `json:"error"`
	} `json:"outcome"`
}

// ReadReport returns the outcome of record of the report at path, or nil
// when the report is missing, does not parse or records no outcome class.
// swath replaces a report atomically, so a report it wrote is whole. A
// link, anything but a regular file, or one over reportLimit, is an error
// (readRunFile).
func ReadReport(path string) (*swathrun.Outcome, error) {
	return decodeReport(readFileAt(filepath.Dir(path), filepath.Base(path), reportLimit))
}

// decodeReport is the outcome of record of content, the report as read
// with err.
func decodeReport(content []byte, err error) (*swathrun.Outcome, error) {
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Swath report: %w", err)
	}

	var report reportFile
	if err := json.Unmarshal(content, &report); err != nil {
		return nil, nil
	}
	outcome := report.Outcome
	if outcome.Class == "" {
		return nil, nil
	}
	resumable := outcome.Resumable
	if report.Kind != "" {
		resumable = false
	}
	return &swathrun.Outcome{
		Class:       outcome.Class,
		Cause:       outcome.Cause,
		Resumable:   resumable,
		OutputOwned: reportOutputOwned(outcome.Class, outcome.Cause, outcome.Error),
		Message:     outcome.Error,
	}, nil
}

// reportOutputOwned reports whether a report's outcome, its class, cause
// and error, is a run refused because another process owns its output.
// It is the one place varve reads that from words: swath v0.5.0-rc.1's
// report gives no reason for it (its class is fatal with no cause), only
// the error's message, the same gap as its missing typed resume
// (https://github.com/varveio/swath/issues/704). It is read for a resume
// and for a listing no process carries any more; a child this process
// carries says so with swath.ErrOutputInUse. It goes once swath's report
// gives the reason.
func reportOutputOwned(class, cause, message string) bool {
	return class == "fatal" && cause == "" && strings.Contains(message, outputLockedMessage)
}

// swath's vocabulary for a local listing: its source.kind, and the coverage
// filter of a listing kept to its root's filesystem, which takes no value.
const (
	localKind           = "local"
	oneFileSystemFilter = "one_file_system"
)

// ListedSource is the source a manifest must name to be a listing of one
// resource. A Bucket's is swath's source.kind (the provider, s3 or gcs) and
// source.container (the bucket's name). A Filesystem's is the kind "local"
// and Root, the path swath records as source.uri; one trailing separator on
// either path is ignored.
type ListedSource struct {
	Kind      string
	Container string
	Root      string
}

// names reports whether a manifest's source members are this source. A
// manifest without a source.uri names no Filesystem, the root "/" included.
func (source ListedSource) names(kind, container, uri string) bool {
	if kind != source.Kind || container != source.Container {
		return false
	}
	if source.Root == "" {
		return true
	}
	return uri != "" && trimSeparator(uri) == trimSeparator(source.Root)
}

// trimSeparator removes one trailing path separator from a root path.
func trimSeparator(root string) string {
	if n := len(root); n > 0 && (root[n-1] == '/' || root[n-1] == filepath.Separator) {
		return root[:n-1]
	}
	return root
}

// accepts reports whether a listing filtered by filters still lists what a
// refresh of this source would. A local listing kept to its root's
// filesystem does: a refresh of a Filesystem stops at the same mount
// points. Any other filter leaves out entries a refresh would count.
func (source ListedSource) accepts(filters []manifestFilter) bool {
	for _, filter := range filters {
		if source.Kind != localKind || filter.Filter != oneFileSystemFilter || filter.Value != nil {
			return false
		}
	}
	return true
}

// manifestFilter is one member of a manifest's coverage.filters.
type manifestFilter struct {
	Filter string           `json:"filter"`
	Value  *json.RawMessage `json:"value"`
}

// manifestFile is the members of a committed manifest.json varve reads.
// Each of its parts is an entry: a file, or a range of a file's rows, whose
// rows are the entry's own. Swath's metadata is kept as written and decoded
// apart (decodeSwath).
type manifestFile struct {
	Parts []struct {
		Path  string `json:"path"`
		Rows  int64  `json:"rows"`
		Bytes *int64 `json:"bytes"`
	} `json:"parts"`
	Extensions struct {
		Swath json.RawMessage `json:"swath"`
	} `json:"extensions"`
}

// manifestSwath is the members of a manifest's extensions.swath varve reads.
type manifestSwath struct {
	Version int `json:"version"`
	Source  struct {
		Kind      string `json:"kind"`
		Container string `json:"container"`
		URI       string `json:"uri"`
	} `json:"source"`
	Scope struct {
		Kind   string          `json:"kind"`
		Prefix json.RawMessage `json:"prefix"`
	} `json:"scope"`
	Origin *struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	SourceTime *struct {
		Basis string     `json:"basis"`
		At    *time.Time `json:"at"`
	} `json:"source_time"`
	Coverage *struct {
		Complete            *bool            `json:"complete"`
		StopReason          *string          `json:"stop_reason"`
		Unreadable          *int64           `json:"unreadable"`
		Exclusions          []string         `json:"exclusions"`
		OwnOutputExclusions []string         `json:"own_output_exclusions"`
		Filters             []manifestFilter `json:"filters"`
		ListingStartedAt    *time.Time       `json:"listing_started_at"`
		ListingFinishedAt   *time.Time       `json:"listing_finished_at"`
	} `json:"coverage"`
	CommittedObjectBytes *int64 `json:"committed_object_bytes"`
}

// decodeSwath returns a manifest's swath metadata, or nil when it has none
// or holds a member of another type than swath writes. Such a manifest is
// read as one without the metadata, so its run settles as a result that
// shows no coverage and never holds its resource's live slot on a parse
// error.
func decodeSwath(raw json.RawMessage) *manifestSwath {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}

	var swath manifestSwath
	if err := json.Unmarshal(raw, &swath); err != nil {
		return nil
	}
	return &swath
}

// ReadManifest returns the facts of the run folder's committed manifest,
// or nil when none is committed. The manifest is of the resource when it
// names source as what it listed, and whole when its scope is the whole
// source and names no prefix. Its filter is unaccepted when it leaves out
// entries a refresh of source would count. A manifest without swath's
// metadata at the version this package reads is neither; one without
// swath's coverage, without the time its listing finished, without
// coverage's complete, stop_reason, unreadable or filters member, or with a
// negative unreadable, is reported incomplete and short of its end: nothing
// in it shows that it covers its scope, and the use checks would refuse it.
// Its rows are its entries' rows. Its dataset's size is the bytes of each
// file its entries name, counted once, plus the manifest file's own size,
// and absent when a part records no size, a negative one, or a total that
// does not fit an int64. A manifest file that does not
// parse is a committed manifest that shows nothing, so its run settles on
// it. Only a failure to read the file, or the end of ctx, is an error: a
// link, anything but a regular file, or one over manifestLimit, cannot be
// read (readRunFile).
//
// It left nothing out (swathrun.Manifest.NothingLeftOut) when it is
// complete, excludes at most its own output folder (CoverageExclusions),
// and has no filter, or only the one that keeps a local listing to its
// root's filesystem. Such a listing is checked against its committed rows
// when open is available.
func ReadManifest(ctx context.Context, folder string, source ListedSource, open OpenListing) (*swathrun.Manifest, error) {
	content, err := readFileAt(folder, manifestName, manifestLimit)
	facts, keptToOneFilesystem, err := decodeManifest(content, err, source, folder)
	if err != nil || !keptToOneFilesystem || open == nil {
		return facts, err
	}

	incomplete, err := listingMayBeIncomplete(ctx, folder, facts, open)
	if err != nil {
		return nil, err
	}
	facts.NothingLeftOut = !incomplete
	return facts, nil
}

// OpenedListing is the listing in a run folder, opened to read its rows.
type OpenedListing struct {
	// Rows reads the listing's rows.
	Rows swathsource.Lister
	// ManifestSHA256 is the SHA-256 of the manifest the listing was opened
	// from.
	ManifestSHA256 string
	// RootDevice is the device of the listed root as the opener opened it,
	// nil when it could not open it or its device is not known.
	RootDevice *uint64
	// Release closes Rows and everything opened to read them.
	Release func()
}

// OpenListing opens the listing in a run folder to read its rows. The
// caller releases what it returns.
type OpenListing func(ctx context.Context, folder string) (OpenedListing, error)

// ExcludesNothing reports whether a manifest's coverage.exclusions shows
// that the listing excluded nothing: an empty list, and never an omitted
// or null one, which gives no evidence about exclusions.
func ExcludesNothing(exclusions []string) bool {
	return exclusions != nil && len(exclusions) == 0
}

// CoverageExclusions returns the exclusions that count against coverage of
// a managed listing. It removes only the run folder's exact directory key
// when the lister identifies it as its own output. A nil list stays unknown.
func CoverageExclusions(exclusions, ownOutputExclusions []string, root, folder string) []string {
	if len(exclusions) == 0 || len(ownOutputExclusions) == 0 || !filepath.IsAbs(root) || !filepath.IsAbs(folder) {
		return exclusions
	}
	relative, err := filepath.Rel(root, folder)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return exclusions
	}
	key := filepath.ToSlash(relative) + "/"
	if !slices.Contains(ownOutputExclusions, key) || !slices.Contains(exclusions, key) {
		return exclusions
	}
	return slices.DeleteFunc(slices.Clone(exclusions), func(excluded string) bool { return excluded == key })
}

// decodeManifest is the facts of content, the manifest as read with err,
// as ReadManifest reports them. It also reports whether the listing left
// nothing out subject to verification of its rows:
// NothingLeftOut is then false until they are read.
func decodeManifest(content []byte, err error, source ListedSource, folder string) (*swathrun.Manifest, bool, error) {
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read inventory manifest: %w", err)
	}

	sum := sha256.Sum256(content)
	facts := swathrun.Manifest{SHA256: hex.EncodeToString(sum[:])}

	var manifest manifestFile
	if err := json.Unmarshal(content, &manifest); err != nil {
		return &facts, false, nil
	}
	partBytes := make([]int64, 0, len(manifest.Parts))
	sized := true
	counted := make(map[string]bool, len(manifest.Parts))
	for _, part := range manifest.Parts {
		facts.Rows += part.Rows
		if part.Bytes == nil {
			sized = false
			continue
		}
		if counted[part.Path] {
			continue
		}
		counted[part.Path] = true
		partBytes = append(partBytes, *part.Bytes)
	}
	if sized {
		facts.DatasetBytes = swathrun.DatasetSize(len(content), partBytes)
	}

	swath := decodeSwath(manifest.Extensions.Swath)
	if swath == nil || swath.Version != swathMetadataVersion {
		return &facts, false, nil
	}
	facts.OfResource = source.names(swath.Source.Kind, swath.Source.Container, swath.Source.URI)
	facts.Whole = swath.Scope.Kind == "whole" && noScopePrefix(swath.Scope.Prefix)
	if swath.Coverage == nil {
		return &facts, false, nil
	}
	coverage := swath.Coverage
	stated := coverage.Complete != nil && coverage.StopReason != nil && coverage.Unreadable != nil && coverage.Filters != nil
	if coverage.Unreadable != nil {
		facts.Unreadable = *coverage.Unreadable
	}
	facts.Filtered = len(coverage.Filters) > 0
	facts.UnacceptedFilter = !source.accepts(coverage.Filters)
	facts.CommittedObjectBytes = swath.CommittedObjectBytes
	if coverage.ListingStartedAt != nil && swathrun.RecordableTime(*coverage.ListingStartedAt) {
		started := coverage.ListingStartedAt.UTC()
		facts.ListingStartedAt = &started
	}
	if coverage.ListingFinishedAt != nil && swathrun.RecordableTime(*coverage.ListingFinishedAt) {
		facts.ListingFinishedAt = coverage.ListingFinishedAt.UTC()
		facts.ReachedEnd = stated && facts.Unreadable >= 0 && *coverage.StopReason == "end_of_scope"
		facts.Complete = facts.ReachedEnd && *coverage.Complete
	} else if swath.Origin != nil && storage.IsStoreReportFormat(swath.Origin.Kind) &&
		swath.SourceTime != nil && swath.SourceTime.Basis == "report" && swath.SourceTime.At != nil &&
		swathrun.RecordableTime(*swath.SourceTime.At) {
		at := swath.SourceTime.At.UTC()
		facts.ListingStartedAt = &at
		facts.ListingFinishedAt = at
		reportStated := coverage.Complete != nil && coverage.StopReason != nil && coverage.Unreadable != nil
		facts.ReachedEnd = reportStated && facts.Unreadable >= 0 && *coverage.StopReason == "end_of_scope"
		facts.Complete = facts.ReachedEnd && *coverage.Complete
	}

	exclusions := coverage.Exclusions
	if facts.OfResource && facts.Whole && source.Kind == localKind {
		exclusions = CoverageExclusions(exclusions, coverage.OwnOutputExclusions, source.Root, folder)
	}
	if !facts.Complete || facts.Unreadable != 0 || !ExcludesNothing(exclusions) || facts.UnacceptedFilter {
		return &facts, false, nil
	}
	facts.NothingLeftOut = !facts.Filtered
	return &facts, facts.Filtered, nil
}

// listingMayBeIncomplete checks the opened rows against the same manifest.
// Only cancellation is returned as an error.
func listingMayBeIncomplete(ctx context.Context, folder string, facts *swathrun.Manifest, open OpenListing) (bool, error) {
	opened, err := open(ctx, folder)
	if err != nil {
		return true, ctx.Err()
	}
	defer opened.Release()
	if opened.ManifestSHA256 != facts.SHA256 {
		return true, nil
	}

	incomplete, err := ListedFilesystemShortfall(ctx, opened.Rows, facts.Rows, opened.RootDevice)
	if err != nil {
		return true, ctx.Err()
	}
	return incomplete, nil
}

// ListedFilesystemShortfall checks that a one-filesystem listing read its
// committed rows and established the device of each directory it met.
func ListedFilesystemShortfall(ctx context.Context, listed swathsource.Lister, committedRows int64, openedRootDevice *uint64) (bool, error) {
	rootDevice, err := localfs.InventoryRootDevice(ctx, listed)
	if err != nil {
		return false, err
	}
	if rootDevice == nil {
		rootDevice = openedRootDevice
	}

	rows := FilesystemRows{RootDevice: rootDevice}
	var walked int64
	var shortfall bool
	summary, err := listed.Walk(ctx, listing.WalkRequest{Workers: 1}, func(batch listing.WalkBatch) error {
		walked += int64(len(batch.Entries))
		for _, entry := range batch.Entries {
			_, uncertain := rows.Keep(entry)
			shortfall = shortfall || uncertain
		}
		return nil
	})
	return shortfall || walked != committedRows || summary.Unread != 0, err
}

// FilesystemRows classifies rows of a one-filesystem listing in key order.
type FilesystemRows struct {
	// RootDevice is nil when neither the listing nor an opened root establishes it.
	RootDevice *uint64
	stops      localfs.DirectoryStops
}

// Keep reports whether to tally the row and whether it casts doubt on the
// listing's coverage. Descendants contradict a one-filesystem listing's
// claim that it stopped at the boundary.
func (rows *FilesystemRows) Keep(entry listing.Entry) (keep, uncertain bool) {
	key := string(entry.Key)
	if rows.stops.HasAncestor(key) {
		return false, true
	}
	switch {
	case entry.Kind == listing.KindUnknown:
		rows.stops.Add(key)
		return false, true
	case entry.Kind == listing.KindDir:
		if entry.Device == nil || rows.RootDevice == nil || *entry.Device != *rows.RootDevice {
			rows.stops.Add(key)
			return false, entry.Device == nil || rows.RootDevice == nil
		}
	}
	return true, false
}

// noScopePrefix reports whether a manifest's scope prefix is absent, null or
// the empty string. Any other value, a malformed one included, is a prefix:
// the listing is then not of the whole source.
func noScopePrefix(prefix json.RawMessage) bool {
	switch strings.TrimSpace(string(prefix)) {
	case "", "null", `""`:
		return true
	default:
		return false
	}
}
