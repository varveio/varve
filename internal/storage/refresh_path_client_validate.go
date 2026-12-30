// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// checkClientInputs runs C6 (storage kind and results) and C7 (unregistered
// Filesystem target that results show is not a folder).
func (service *Refresher) checkClientInputs(ctx context.Context, id extid.StorageID, path string, refresh ClientRefresh) error {
	if err := service.CheckClientRefresh(ctx, id, path); err != nil {
		return err
	}
	if err := checkClientResults(id.Type, refresh); err != nil {
		return err
	}
	if empty := refresh.StorageEmpty; empty != nil && empty.Unread != nil && (id.Type != extid.Filesystem || ValidatePath(id, *empty.Unread) != nil) {
		return refusedMember("unread_path", "is not a path of a Filesystem")
	}
	if !refresh.Plan.Registered && id.Type == extid.Filesystem && clientResultNotFolder(refresh.Results) {
		return ErrPathRecordNotFound
	}
	return nil
}

func (service *Refresher) buildClientRead(id extid.StorageID, path string, refresh ClientRefresh) (PathRead, error) {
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
		StorageEmpty:   refresh.StorageEmpty,
		Captured:       make(map[string]bool, len(refresh.Plan.Paths)),
		Found:          make(map[string]ObservationRecord, len(refresh.Results)),
	}
	for _, planned := range refresh.Plan.Paths {
		read.Captured[planned] = true
	}
	var named observation.Kind
	for index, result := range refresh.Results {
		var found *ObservationRecord
		if result.Reached && result.Observation.Kind != observation.KindAbsent {
			record := result.Observation.record()
			found = &record
		}
		if index == 0 && result.Reached && result.Observation != nil {
			named = result.Observation.Kind
		}
		// A path the read did not reach is one it says nothing of, blocked or not.
		read.note(result.Path, found, result.Blocked || !result.Reached, false, result.Unwalked)
	}
	read.LeftOut = len(refresh.Results) == 0 || !refresh.Results[0].Reached || refresh.Results[0].Observation.Coverage != observation.CoverageFull
	if !refresh.Plan.Registered {
		return read.forUnregisteredTarget(named)
	}
	return read, nil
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
	case !WritableYear(entry.ModifiedAt):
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
	case !WritableYear(subtree.ModifiedAt):
		return refusedMember(field+".last_modified_at", "its year is outside 1 to 9999")
	}
	return nil
}

func negative(value *int64) bool {
	return value != nil && *value < 0
}

// WritableYear reports whether at is nil, or in a year that RFC 3339 writes and
// the record reads back (years 1 to 9999 in UTC).
func WritableYear(at *time.Time) bool {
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
