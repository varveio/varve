// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// MaxPathBatchItems is the most items one batch takes.
const MaxPathBatchItems = 1000

// PathBatch is many paths of one storage to register or edit in one call.
// Each item is one CreatePath without its first observation. Atomic writes
// every item in one transaction, or none when any item is refused. DryRun
// checks every item, looks at the disk as a write would, and writes
// nothing.
type PathBatch struct {
	Items  []PathBatchItem
	Atomic bool
	DryRun bool
}

// PathBatchItem is one path of a batch and what to write on it.
type PathBatchItem struct {
	Path  string
	Patch PathPatch
}

// PathBatchStatus is what happened to one item of a batch.
type PathBatchStatus string

const (
	// PathBatchCreated is an item whose path the batch registered, or in a
	// dry run would.
	PathBatchCreated PathBatchStatus = "created"

	// PathBatchUpdated is an item whose path was registered and had
	// something changed.
	PathBatchUpdated PathBatchStatus = "updated"

	// PathBatchUnchanged is an item whose path was registered and needed
	// no change.
	PathBatchUnchanged PathBatchStatus = "unchanged"

	// PathBatchInvalid is an item refused for what it holds.
	PathBatchInvalid PathBatchStatus = "invalid"

	// PathBatchFailed is an item whose write failed.
	PathBatchFailed PathBatchStatus = "failed"

	// PathBatchSkipped is a valid item of an atomic batch left unwritten
	// because another item was refused or failed.
	PathBatchSkipped PathBatchStatus = "skipped"
)

// PathBatchOutcome is what happened to one item. Write holds the item's
// stored path and what the write did, or in a dry run would do; it is
// zero for an item that was not written. State is a written item's stored
// state after the whole batch, so it holds what a later item wrote on a
// path above it; where another request unregistered the path before that
// read, it is the state its own write left. Err says why an item is
// invalid or failed.
type PathBatchOutcome struct {
	Status PathBatchStatus
	Write  PathWrite
	State  MetadataState
	Err    error
}

// ApplyPathBatch checks every item as CreatePath does, the look at the
// disk included, before anything is written, then writes the valid items:
// each in its own transaction, or all in one when the batch is atomic. An
// atomic batch with a refused item writes nothing, and a dry run writes
// nothing at all. The outcomes are in the items' order. A batch with no
// item, more than MaxPathBatchItems, or one path given twice, and a
// storage that does not exist, are refused whole.
func (s *Service) ApplyPathBatch(ctx context.Context, id extid.StorageID, batch PathBatch) ([]PathBatchOutcome, error) {
	if err := checkPathBatch(batch.Items); err != nil {
		return nil, err
	}
	if err := requireStorageKind(id); err != nil {
		return nil, err
	}
	if _, err := s.repository.GetMetadataState(ctx, id.Owner(), ""); err != nil {
		return nil, mapStorageNotFound(id, err)
	}

	prepared, err := s.preparePathBatch(ctx, id, batch.Items)
	if err != nil {
		return nil, err
	}

	if batch.Atomic && prepared.refused() {
		return prepared.outcomes(), nil
	}
	if batch.DryRun {
		return prepared.preview(), nil
	}
	return s.writePathBatch(ctx, id, prepared, batch.Atomic)
}

// checkPathBatch refuses a batch whose form the contract does not admit.
func checkPathBatch(items []PathBatchItem) error {
	if len(items) == 0 || len(items) > MaxPathBatchItems {
		return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"items" holds %d items; a batch takes from 1 to %d`, len(items), MaxPathBatchItems), map[string]any{"field": "items"})
	}

	seen := make(map[string]int, len(items))
	for index, item := range items {
		if first, ok := seen[item.Path]; ok {
			return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"items" gives the path "%s" twice, as items %d and %d; a batch takes each path once`, item.Path, first, index), map[string]any{"field": "items"})
		}
		seen[item.Path] = index
	}

	return nil
}

// preparedItem is one item of a batch after its checks: the write and the
// path's state before it, or the outcome of a refusal.
type preparedItem struct {
	write   RegistrationWrite
	state   MetadataState
	outcome PathBatchOutcome
}

// preparedBatch is every item of a batch after its checks, in the items'
// order.
type preparedBatch []preparedItem

// preparePathBatch checks every item, the look at the disk included. A
// refusal is that item's outcome; cancellation, and a failure of the record
// itself, which is no item's, end the batch. Two items that the disk spells
// as one path are one path given twice, and the later is refused.
func (s *Service) preparePathBatch(ctx context.Context, id extid.StorageID, items []PathBatchItem) (preparedBatch, error) {
	prepared := make(preparedBatch, len(items))
	stored := make(map[string]int, len(items))
	for index, item := range items {
		write, state, err := s.preparePathWrite(ctx, id, item.Path, item.Patch, true)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if apierr.IsRecordFailure(err) {
				return nil, err
			}
			prepared[index].outcome = refusedItem(err)
			continue
		}

		if first, ok := stored[write.Path]; ok {
			prepared[index].outcome = PathBatchOutcome{
				Status: PathBatchInvalid,
				Err:    apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"%s" is the path "%s" of item %d as the disk spells it; a batch takes each path once`, item.Path, write.Path, first), map[string]any{"field": "items"}),
			}
			continue
		}
		stored[write.Path] = index
		prepared[index].write = write
		prepared[index].state = state
	}

	return prepared, nil
}

// refusedItem is the outcome of an item whose check or write failed:
// invalid when the failure is the item's own, failed otherwise.
func refusedItem(err error) PathBatchOutcome {
	var failure *apierr.Error
	if errors.As(err, &failure) {
		switch failure.Code() {
		case apierr.CodeInvalidRequest, apierr.CodeInvalidPath, apierr.CodeInvalidKey:
			return PathBatchOutcome{Status: PathBatchInvalid, Err: err}
		}
	}

	return PathBatchOutcome{Status: PathBatchFailed, Err: err}
}

// refused reports whether any item was refused.
func (prepared preparedBatch) refused() bool {
	for _, item := range prepared {
		if item.outcome.Err != nil {
			return true
		}
	}

	return false
}

// outcomes is every refusal as it is and every valid item skipped: an
// atomic batch that writes nothing.
func (prepared preparedBatch) outcomes() []PathBatchOutcome {
	outcomes := make([]PathBatchOutcome, len(prepared))
	for index, item := range prepared {
		outcomes[index] = item.outcome
		if item.outcome.Err == nil {
			outcomes[index] = PathBatchOutcome{Status: PathBatchSkipped}
		}
	}

	return outcomes
}

// preview is what writing the valid items would do, from the state each
// was checked against. It writes nothing, so it serves a record opened
// read-only.
func (prepared preparedBatch) preview() []PathBatchOutcome {
	outcomes := make([]PathBatchOutcome, len(prepared))
	for index, item := range prepared {
		if item.outcome.Err != nil {
			outcomes[index] = item.outcome
			continue
		}

		path := item.write.Path
		switch {
		// An automatic registration is not registered: the write registers it (pathcond.RegistrationMethod).
		case item.state.Registration == nil || item.state.Registration.RegistrationMethod.Automatic():
			outcomes[index] = PathBatchOutcome{Status: PathBatchCreated, Write: PathWrite{Path: path, Created: true, Changed: true}}
		case patchChanges(item.state, item.write):
			outcomes[index] = PathBatchOutcome{Status: PathBatchUpdated, Write: PathWrite{Path: path, Changed: true}}
		default:
			outcomes[index] = PathBatchOutcome{Status: PathBatchUnchanged, Write: PathWrite{Path: path}}
		}
	}

	return outcomes
}

// patchChanges reports whether writing the input to a manual registration
// would change anything stored, as the repository's write reports it: a
// removal of a key the path has, a value it does not have, or a
// description that differs. Removing a whole member leaves Varve's keys.
func patchChanges(state MetadataState, write RegistrationWrite) bool {
	input := write.Input
	record := state.Registration

	tags := map[string]string{}
	for _, tag := range state.Tags {
		if tag.Path == write.Path {
			tags[tag.Key] = tag.Value
		}
	}
	if input.ClearTags && hasWritableKey(tags) {
		return true
	}
	for _, key := range input.RemoveTags {
		if _, ok := tags[key]; ok {
			return true
		}
	}
	for key, value := range input.Tags {
		if current, ok := tags[key]; !ok || current != value {
			return true
		}
	}

	if input.Description != nil && (record.Description == nil || *record.Description != *input.Description) {
		return true
	}
	if input.ClearDescription && record.Description != nil {
		return true
	}

	if input.ClearAttributes && hasWritableKey(record.Attributes) {
		return true
	}
	for _, key := range input.RemoveAttributes {
		if _, ok := record.Attributes[key]; ok {
			return true
		}
	}
	for key, value := range input.Attributes {
		current, ok := record.Attributes[key]
		if !ok {
			return true
		}
		currentJSON, currentErr := CanonicalAttributeValue(current)
		valueJSON, valueErr := CanonicalAttributeValue(value)
		if currentErr != nil || valueErr != nil || currentJSON != valueJSON {
			return true
		}
	}

	return false
}

// hasWritableKey reports whether values has a key outside Varve's
// namespace, which removing a whole member removes.
func hasWritableKey[V any](values map[string]V) bool {
	for key := range values {
		if !strings.HasPrefix(key, ReservedKeyPrefix) {
			return true
		}
	}

	return false
}

// writePathBatch writes the valid items of a batch and reports each item's
// outcome. An atomic batch writes in one transaction: a write that fails
// rolls back every write, that item is invalid or failed, and the others
// are skipped; a failure of the record itself, in its one transaction,
// fails the whole batch. An independent batch writes each item in its own
// transaction, so a failed write, the record's own included, is that
// item's outcome. The figures of a new path of a Bucket that another path of
// the batch changes are published once the batch is written
// (publishFiguresAfter).
func (s *Service) writePathBatch(ctx context.Context, id extid.StorageID, prepared preparedBatch, atomic bool) ([]PathBatchOutcome, error) {
	writes := make([]RegistrationWrite, 0, len(prepared))
	indexes := make([]int, 0, len(prepared))
	for index, item := range prepared {
		if item.outcome.Err == nil {
			writes = append(writes, item.write)
			indexes = append(indexes, index)
		}
	}

	outcomes := prepared.outcomes()
	if len(writes) == 0 {
		return outcomes, nil
	}
	added, deferred, err := s.batchFigures(ctx, id, prepared, indexes, writes)
	if err != nil {
		return nil, err
	}

	var results []RegistrationWriteResult
	if atomic {
		results, err = s.repository.ApplyRegistrationsAtomically(ctx, id, writes, Instant(s.now()))
	} else {
		results, err = s.repository.ApplyRegistrations(ctx, id, writes, Instant(s.now()))
	}
	var attributed *RegistrationWriteError
	if errors.As(err, &attributed) && ctx.Err() == nil && !apierr.IsRecordFailure(err) {
		outcomes[indexes[attributed.Index]] = refusedItem(mapStorageNotFound(id, attributed.Err))
		return outcomes, nil
	}
	if err != nil {
		return nil, mapStorageNotFound(id, err)
	}

	for writeIndex, result := range results {
		index := indexes[writeIndex]
		if result.Err != nil {
			outcomes[index] = refusedItem(mapStorageNotFound(id, result.Err))
			continue
		}
		outcomes[index] = writtenItem(writes[writeIndex].Path, result)
	}
	s.publishFiguresAfter(ctx, id, writes, results, added, deferred)

	return outcomes, nil
}

// batchFigures reads the figures that each write of a batch that
// registers a new path of a Bucket publishes (registrationFigures), as
// registering the batch's paths one at a time, in its order, publishes
// them. added are the positions in writes of those writes. deferred are
// those of a path that a new path before it changes the figures of: one
// above or under it, or under the nearest registered path above it with
// own totals, its holder, which that path takes objects from. Each of
// those is read once the batch is written (publishFiguresAfter). Every
// other is read now, against the stored totals before the batch, which
// the writes before it leave as they are for it.
func (s *Service) batchFigures(ctx context.Context, id extid.StorageID, prepared preparedBatch, indexes []int, writes []RegistrationWrite) (added, deferred []int, err error) {
	source, err := s.UpdatableFiguresSource(ctx, id)
	if err != nil || source == nil {
		return nil, nil, err
	}
	var earlier []string
	for at, index := range indexes {
		if prepared[index].state.Registration != nil {
			continue
		}
		path := writes[at].Path
		if changedByEarlier(id, source, path, earlier) {
			deferred = append(deferred, at)
		} else if writes[at].Figures, err = s.registrationFigures(ctx, id, source, path, len(earlier)); err != nil {
			return nil, nil, err
		}
		added = append(added, at)
		earlier = append(earlier, path)
	}
	return added, deferred, nil
}

// changedByEarlier reports whether registering earlier, new paths of the
// same batch, changes what registering path reads: one of them is above
// or under path, or under its holder in source, the snapshot path's
// figures are read against (batchFigures): the nearest registered path
// above it with own totals, or the root where none has them.
func changedByEarlier(id extid.StorageID, source *FiguresSource, path string, earlier []string) bool {
	if len(earlier) == 0 {
		return false
	}
	holder := ""
	ancestors := AncestorsFor(id.Type, path)
	ancestors.Next() // the path itself
	for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
		if _, registered := slices.BinarySearch(source.Paths, ancestor); registered && !source.Uncounted[ancestor] {
			holder = ancestor
			break
		}
	}
	return slices.ContainsFunc(earlier, func(other string) bool {
		return AtOrUnder(id, holder, other) || AtOrUnder(id, other, path)
	})
}

// publishFiguresAfter reads and publishes, once the batch is written, the
// figures of the writes at deferred, in the batch's order, each against
// the stored totals the writes before it left, as registering it alone
// then would (FiguresRepository.PublishRegistrationFigures): its own
// row, which has no own totals yet, and those of the new paths after it,
// which have none either, are not yet registered to that read. added are
// the positions of the writes of new paths (batchFigures). A write that
// failed or registered no path is passed over. A path whose figures
// cannot be read, published or kept exact keeps none, as a registration
// does, and the next is read. Cancellation, or stored totals no longer
// complete, leave it and those after it with none, the batch being
// written.
func (s *Service) publishFiguresAfter(ctx context.Context, id extid.StorageID, writes []RegistrationWrite, results []RegistrationWriteResult, added, deferred []int) {
	registered := func(at int) bool { return at < len(results) && results[at].Err == nil && results[at].Created }
	for _, at := range deferred {
		if ctx.Err() != nil {
			return
		}
		if !registered(at) {
			continue
		}
		later := 0
		for _, after := range added {
			if after > at && registered(after) {
				later++
			}
		}
		source, err := s.UpdatableFiguresSource(ctx, id)
		if err != nil {
			continue
		}
		if source == nil {
			return
		}
		figures, err := s.registrationFigures(ctx, id, source, writes[at].Path, -1-later)
		if err != nil || figures == nil {
			continue
		}
		// A path whose publication fails keeps no own totals.
		_ = s.repository.PublishRegistrationFigures(ctx, id, *figures)
	}
}

// writtenItem is the outcome of an item the batch wrote.
func writtenItem(path string, result RegistrationWriteResult) PathBatchOutcome {
	outcome := PathBatchOutcome{
		Status: PathBatchUnchanged,
		Write:  PathWrite{Path: path, Created: result.Created, Changed: result.Created || result.MetadataChanged},
		State:  result.State,
	}
	switch {
	case outcome.Write.Created:
		outcome.Status = PathBatchCreated
	case outcome.Write.Changed:
		outcome.Status = PathBatchUpdated
	}

	return outcome
}
