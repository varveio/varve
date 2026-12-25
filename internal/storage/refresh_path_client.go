// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// PathRefreshPlan is a client's path refresh as the server began it
// (api/v1/spec/api/beginPathRefresh.md). BeganAt is by the server's clock.
// Paths is the path named, then every registered path under it, in byte order.
// Registered is true for a registered path.
type PathRefreshPlan struct {
	BeganAt    time.Time
	Paths      []string
	Registered bool
}

// ClientObservation is what a client's read found at one path. Entry, Subtree
// and Exclusions are nil where none was given.
type ClientObservation struct {
	Kind              observation.Kind
	Coverage          observation.Coverage
	UnreadEntriesOnly *int64
	Entry             *ExactRecord
	Subtree           *StatsRecord
	Exclusions        *observation.Exclusions
}

// ClientPathResult is what a client's read says of one path. Observation is
// given exactly when Reached is true. Blocked says that the read cannot tell
// what is there, and Unwalked that a lookup alone found it.
type ClientPathResult struct {
	Path        string
	Reached     bool
	Blocked     bool
	Unwalked    bool
	Observation *ClientObservation
}

// ClientRefresh is a client's path refresh, to complete. Results has one for
// each of the plan's Paths in their order, or is empty when nothing was found
// at the path named.
type ClientRefresh struct {
	Plan                  PathRefreshPlan
	Results               []ClientPathResult
	RequireFull           bool
	AllowNewRegistrations bool
}

// PublicationState records whether a client refresh completion may have been
// published by the store.
type PublicationState uint8

const (
	// PublicationNotPublished means the store was never called, or definitively
	// refused the publication without writing.
	PublicationNotPublished PublicationState = iota
	// PublicationUncertain means the store was called to publish and either
	// failed ambiguously or panicked before returning.
	PublicationUncertain
	// PublicationPublished means the store committed the publication.
	PublicationPublished
)

// ClientRefreshOutcome is the single outcome returned by CompletePathRefresh.
type ClientRefreshOutcome struct {
	Result PathRefreshResult
	State  PublicationState
}

// publicationUncertain reports whether err, a failure of the store's
// publication of a read, leaves open whether the read was published.
func publicationUncertain(err error) bool {
	return writeUncertain(err, ErrInventoryVersionChanged, errPathRegisteredDuringRead, ErrPathRecordNotFound, ErrStorageNotFound, ErrFilesystemNotFound, ErrBucketNotFound)
}

// The reasons of PATH_REFRESH_CONFLICT.
const (
	ReasonPlanExpired    = "expired"
	ReasonPlanUsed       = "plan_used"
	ReasonPathRegistered = "path_registered"
)

// PathRefreshConflict is PATH_REFRESH_CONFLICT for reason: the server cannot
// publish the read, and the client may make it again from a new plan.
func PathRefreshConflict(id extid.StorageID, path, reason string) error {
	message := "the path, or a path under it, was registered while it was read; refresh it again"
	switch reason {
	case ReasonPlanExpired:
		message = "the refresh plan expired; refresh the path again"
	case ReasonPlanUsed:
		message = "a completion used the refresh plan already; refresh the path again"
	}
	return PathRefreshConflictSaying(id, path, reason, message)
}

// PathRefreshConflictSaying is PathRefreshConflict in the words of message.
func PathRefreshConflictSaying(id extid.StorageID, path, reason, message string) error {
	return apierr.New(apierr.CodePathRefreshConflict, message, map[string]any{
		"storage_id": id.String(),
		"path":       path,
		"reason":     reason,
	})
}

// BeginPathRefresh plans a client's refresh of path in the storage id, and
// writes nothing (api/v1/spec/api/beginPathRefresh.md#the-order-of-the-checks).
func (service *Refresher) BeginPathRefresh(ctx context.Context, id extid.StorageID, path string) (PathRefreshPlan, error) {
	if err := service.CheckClientRefresh(ctx, id, path); err != nil {
		return PathRefreshPlan{}, err
	}

	// Taken first, so that no path registered since is settled absent.
	began := Instant(service.now())
	rows, err := service.repository.RegisteredPathsUnder(ctx, id, path)
	if err != nil {
		return PathRefreshPlan{}, err
	}
	// An automatic registration of path counts as none.
	if len(rows) == 0 || rows[0].Path != path || rows[0].Automatic {
		return PathRefreshPlan{}, ErrPathRecordNotFound
	}
	plan := PathRefreshPlan{BeganAt: began, Paths: make([]string, 0, len(rows)), Registered: true}
	for _, row := range rows {
		plan.Paths = append(plan.Paths, row.Path)
	}
	return plan, nil
}

// CompletePathRefresh publishes a client's refresh of path in the storage id,
// as a live read that began with the plan and ended now. The caller has checked
// that the plan is the server's own, for this storage and path, and has not
// expired.
//
// When state is non-nil, it is updated in place before and after the store call
// so the caller observes PublicationUncertain even if the store panics.
func (service *Refresher) CompletePathRefresh(ctx context.Context, id extid.StorageID, path string, refresh ClientRefresh, state *PublicationState) (ClientRefreshOutcome, error) {
	setState := func(s PublicationState) {
		if state != nil {
			*state = s
		}
	}
	setState(PublicationNotPublished)

	if err := service.CheckClientRefresh(ctx, id, path); err != nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, err
	}
	if err := checkClientResults(id.Type, refresh); err != nil {
		return ClientRefreshOutcome{State: PublicationNotPublished}, err
	}
	if !refresh.Plan.Registered {
		return ClientRefreshOutcome{State: PublicationNotPublished}, ErrPathRecordNotFound
	}

	ended := Instant(service.now())
	if ended.Before(refresh.Plan.BeganAt) {
		// A clock set back since the plan: the read ended no earlier
		// than it began.
		ended = refresh.Plan.BeganAt
	}
	read := PathRead{
		StorageID:      id,
		Path:           path,
		Source:         ObservationSourceLive,
		BeganAt:        refresh.Plan.BeganAt,
		EndedAt:        ended,
		RequireFull:    refresh.RequireFull,
		KeepUncaptured: refresh.AllowNewRegistrations,
		ClientRead:     true,
		Captured:       make(map[string]bool, len(refresh.Plan.Paths)),
		Found:          make(map[string]ObservationRecord, len(refresh.Results)),
	}
	for _, planned := range refresh.Plan.Paths {
		read.Captured[planned] = true
	}
	for _, result := range refresh.Results {
		var found *ObservationRecord
		if result.Reached && result.Observation.Kind != observation.KindAbsent {
			record := result.Observation.record()
			found = &record
		}
		// A path the read did not reach is one it says nothing of, blocked or not.
		read.note(result.Path, found, result.Blocked || !result.Reached, false, result.Unwalked)
	}
	read.LeftOut = len(refresh.Results) == 0 || !refresh.Results[0].Reached || refresh.Results[0].Observation.Coverage != observation.CoverageFull

	setState(PublicationUncertain)
	result, err := service.repository.PublishPathRefresh(ctx, id, read)
	if err == nil {
		result.Source = EntrySourceLive
		setState(PublicationPublished)
		return ClientRefreshOutcome{Result: result, State: PublicationPublished}, nil
	}

	outcomeState := PublicationUncertain
	if !publicationUncertain(err) {
		outcomeState = PublicationNotPublished
	}
	setState(outcomeState)
	if errors.Is(err, errPathRegisteredDuringRead) {
		return ClientRefreshOutcome{State: outcomeState}, PathRefreshConflict(id, path, ReasonPathRegistered)
	}
	return ClientRefreshOutcome{State: outcomeState}, err
}

// CheckClientRefresh makes checks 3 to 5 of beginPathRefresh for path in the
// storage id.
func (service *Refresher) CheckClientRefresh(ctx context.Context, id extid.StorageID, path string) error {
	target, err := service.pathStorage(ctx, id)
	if err != nil {
		return err
	}
	if path == "" {
		return refusedMember("path", "a root is listed whole, and its listing is sent (commitInventory)")
	}
	if err := CheckClientRead(id, target.filesystem, target.bucket); err != nil {
		return err
	}
	if !target.liveListing {
		return InventoryRequired(id.Owner(), ReasonLiveListingOff, "a read of the storage is a live read, which needs live_listing on")
	}
	return nil
}

// CheckClientRead refuses a read of the storage id that a client made and
// sends, unless clients read that storage
// (api/v1/spec/api/beginPathRefresh.md#the-order-of-the-checks). filesystem or
// bucket is the storage's record, by its kind.
func CheckClientRead(id extid.StorageID, filesystem FilesystemRecord, bucket BucketRecord) error {
	if id.Type == extid.Filesystem {
		if filesystem.OnRecordMachine {
			return apierr.New(apierr.CodeInvalidRequest, "a client reads only a Filesystem of another machine; the server reads this one itself", map[string]any{"field": "storage"})
		}
		return nil
	}

	switch {
	case bucket.Reader != ReaderClient:
		return apierr.New(apierr.CodeInvalidRequest, "a client reads only a Bucket read by the client; the server reads this one itself (reader server)", map[string]any{"field": "storage"})
	case !bucket.Provider.Known() || bucket.UnreadSettings:
		return ProviderNotListable(id, bucket.Provider)
	case IsDirectoryBucket(bucket.Provider, bucket.Name):
		return notListable(id, bucket, "Varve cannot list "+bucket.Slug+": it is an S3 directory bucket, which Varve does not read live")
	}
	return nil
}

// checkClientResults refuses results that are not one for each planned path in
// its order, or none, and an observation that checkClientObservation refuses.
func checkClientResults(kind extid.Type, refresh ClientRefresh) error {
	if len(refresh.Results) == 0 {
		return nil
	}
	paths := refresh.Plan.Paths
	if len(refresh.Results) != len(paths) {
		return refusedMember("results", fmt.Sprintf("gives %d results for %d paths: one is given for each path, or none", len(refresh.Results), len(paths)))
	}
	for index, result := range refresh.Results {
		field := fmt.Sprintf("results[%d]", index)
		switch {
		case result.Path != paths[index]:
			return refusedMember(field+".path", "is not the path of the refresh plan at that place")
		case result.Reached != (result.Observation != nil):
			return refusedMember(field+".observation", "is given exactly when reached is true")
		case result.Observation != nil:
			if err := checkClientObservation(kind, field+".observation", *result.Observation); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkClientObservation refuses an observation that the record cannot hold as
// a live read of a storage of kind. These are the rules of the record's own
// checks, made here so that none fails the write.
func checkClientObservation(kind extid.Type, field string, client ClientObservation) error {
	has := func(entry, subtree, exclusions bool) bool {
		return (client.Entry != nil) == entry && (client.Subtree != nil) == subtree && (client.Exclusions != nil) == exclusions
	}
	var facts bool
	switch client.Kind {
	case observation.KindAbsent, observation.KindSymlink, observation.KindOther:
		facts = has(false, false, false)
	case observation.KindFile, observation.KindObject:
		facts = has(true, false, false)
	case observation.KindDirectory, observation.KindPrefix:
		facts = has(false, true, true)
	case observation.KindObjectAndPrefix:
		facts = has(true, true, true)
	}

	switch {
	case !observation.KindValidFor(kind, client.Kind):
		return refusedMember(field+".kind", fmt.Sprintf("%q is not a kind of this storage", client.Kind))
	case client.Coverage != observation.CoverageFull && client.Coverage != observation.CoverageTruncated:
		return refusedMember(field+".coverage", "must be full or truncated")
	case client.Kind == observation.KindAbsent && client.Coverage != observation.CoverageFull:
		return refusedMember(field+".coverage", "absent is always full")
	case !facts:
		return refusedMember(field, fmt.Sprintf("entry, subtree and exclusions are not those of %s", client.Kind))
	case client.UnreadEntriesOnly != nil && (*client.UnreadEntriesOnly < 1 || client.Coverage != observation.CoverageTruncated):
		return refusedMember(field+".unread_entries_only", "is at least 1, and given only with truncated")
	}
	if entry := client.Entry; entry != nil {
		if err := checkClientEntry(field+".entry", client.Kind, *entry); err != nil {
			return err
		}
	}
	if subtree := client.Subtree; subtree != nil {
		if err := checkClientSubtree(field+".subtree", client.Kind, *subtree); err != nil {
			return err
		}
	}
	if exclusions := client.Exclusions; exclusions != nil {
		if exclusions.PermissionDenied < 0 || exclusions.NestedMount < 0 || exclusions.Symlink < 0 || exclusions.Budget < 0 || exclusions.IOError < 0 {
			return refusedMember(field+".exclusions", "has a count below 0")
		}
	}
	return nil
}

func checkClientEntry(field string, kind observation.Kind, entry ExactRecord) error {
	switch {
	case negative(entry.SizeBytes):
		return refusedMember(field+".size_bytes", "is below 0")
	case negative(entry.AllocatedBytes):
		return refusedMember(field+".allocated_bytes", "is below 0")
	case entry.SizeBytes == nil:
		return refusedMember(field+".size_bytes", "a live read gives the length of a file or an object")
	case kind != observation.KindFile && entry.AllocatedBytes != nil:
		return refusedMember(field+".allocated_bytes", "only a file has space on disk of its own")
	case !writableYear(entry.ModifiedAt):
		return refusedMember(field+".last_modified_at", "its year is outside 1 to 9999")
	}
	return nil
}

func checkClientSubtree(field string, kind observation.Kind, subtree StatsRecord) error {
	switch {
	case subtree.Count < 0:
		return refusedMember(field+".file_count", "is below 0")
	case negative(subtree.SizeBytes):
		return refusedMember(field+".size_bytes", "is below 0")
	case negative(subtree.AllocatedBytes):
		return refusedMember(field+".allocated_bytes", "is below 0")
	case subtree.UnsizedFiles < 0:
		return refusedMember(field+".unsized_files", "is below 0")
	case subtree.UnmeasuredEntries < 0:
		return refusedMember(field+".unmeasured_entries", "is below 0")
	case kind == observation.KindDirectory && subtree.SizeBytes == nil:
		return refusedMember(field+".size_bytes", "a live read of a directory gives the sum of its lengths")
	case kind != observation.KindDirectory && subtree.AllocatedBytes != nil:
		return refusedMember(field+".allocated_bytes", "only a directory has space on disk")
	case kind != observation.KindDirectory && subtree.SizeBytes == nil && subtree.UnsizedFiles == 0:
		return refusedMember(field+".size_bytes", "is known when no file is unsized")
	case !writableYear(subtree.ModifiedAt):
		return refusedMember(field+".last_modified_at", "its year is outside 1 to 9999")
	}
	return nil
}

func negative(value *int64) bool {
	return value != nil && *value < 0
}

// writableYear reports whether at is nil, or in a year that RFC 3339 writes and
// the record reads back.
func writableYear(at *time.Time) bool {
	if at == nil {
		return true
	}
	year := at.UTC().Year()
	return year >= 1 && year <= 9999
}

// record is the observation record of client, without when or where from, which
// settling the read stamps.
func (client ClientObservation) record() ObservationRecord {
	record := ObservationRecord{Kind: client.Kind, Coverage: client.Coverage, UnreadEntriesOnly: client.UnreadEntriesOnly}
	if entry := client.Entry; entry != nil {
		exact := *entry
		exact.Bytes = known(exact.AllocatedBytes, exact.SizeBytes)
		record.Exact = &exact
	}
	if subtree := client.Subtree; subtree != nil {
		stats := *subtree
		stats.Bytes = known(stats.AllocatedBytes, stats.SizeBytes)
		record.Stats = &stats
	}
	if exclusions := client.Exclusions; exclusions != nil {
		record.PermissionDeniedCount = exclusions.PermissionDenied
		record.NestedMountCount = exclusions.NestedMount
		record.SymlinkCount = exclusions.Symlink
		record.BudgetCount = exclusions.Budget
		record.IOErrorCount = exclusions.IOError
	}
	return record
}

// known is the first of figures that is known, 0 when none is.
func known(figures ...*int64) int64 {
	for _, figure := range figures {
		if figure != nil {
			return *figure
		}
	}
	return 0
}

// ClientObservationOf is result as a client's path refresh sends it.
func ClientObservationOf(result observation.Result) ClientObservation {
	record := observationRecord(result)
	client := ClientObservation{Kind: record.Kind, Coverage: record.Coverage, UnreadEntriesOnly: record.UnreadEntriesOnly, Entry: record.Exact, Subtree: record.Stats}
	if record.Stats != nil {
		client.Exclusions = &observation.Exclusions{
			PermissionDenied: record.PermissionDeniedCount,
			NestedMount:      record.NestedMountCount,
			Symlink:          record.SymlinkCount,
			Budget:           record.BudgetCount,
			IOError:          record.IOErrorCount,
		}
	}
	return client
}
