// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

type statusRequest struct {
	snapshot    storage.StatusRequest
	unplaced    apiv1.RecordStatusHereState
	under       *apiv1.RecordScope
	tags        apiv1.TagFilter
	conventions bool
}

func readStatusRequest(params apiv1.GetRecordParams) (statusRequest, error) {
	request := statusRequest{unplaced: apiv1.RecordStatusHereStateUnavailable, under: params.Under, tags: apiv1.TagFilter{}}
	if params.View == nil {
		for _, field := range []struct {
			name string
			set  bool
		}{
			{"location", params.Location != nil},
			{"include", params.Include != nil},
			{"under", params.Under != nil},
			{"tag", params.Tag != nil},
		} {
			if field.set {
				return request, invalidParameter(field.name, field.name+" requires view=status")
			}
		}
		return request, nil
	}

	if params.Location != nil {
		place, err := statusScope("location", params.Location)
		if err != nil {
			return request, err
		}
		request.snapshot.Place = place.storage
		request.snapshot.Machine = place.machine
		request.snapshot.OwnMachinePath = place.ownMachinePath
		request.unplaced = place.unplaced
	}
	if params.Include != nil && !params.Include.Valid() {
		return request, invalidParameter("include", "include must be conventions")
	}
	if params.Include == nil && params.Under == nil && params.Tag == nil {
		return request, nil
	}

	request.conventions = true
	filter := storage.PathFilter{LeaveOutOwn: true, LeaveOutAutomatic: true}
	if params.Under != nil {
		place, err := statusScope("under", params.Under)
		if err != nil {
			return request, err
		}
		if place.storage != nil {
			filter.StorageIDs = []extid.StorageID{place.storage.StorageID}
			filter.Ancestor = &place.storage.Path
		}
		filter.Machine = place.machine
	}
	meant := map[string][]string{}
	if params.Tag != nil {
		for _, condition := range *params.Tag {
			key, value, found := strings.Cut(condition, "=")
			if !found || storage.CheckReadKey(key) != nil || value == "" || !utf8.ValidString(value) || strings.ContainsRune(value, '\x00') {
				return request, invalidParameter("tag", "tag must be KEY=VALUE with a valid key and value")
			}
			request.tags[key] = append(request.tags[key], value)
			meant[key] = append(meant[key], pathcond.TagValuesMeant(value)...)
		}
	}

	if request.unplaced != apiv1.RecordStatusHereStateAmbiguous && request.unplaced != apiv1.RecordStatusHereStateConflicting {
		request.snapshot.Examples = &filter
		request.snapshot.ExampleTags = meant
	}
	return request, nil
}

type statusPlacement struct {
	storage        *storage.StatusPlace
	machine        *storage.MachineScope
	ownMachinePath string
	unplaced       apiv1.RecordStatusHereState
}

// statusScope reads the closed shapes carried by the generated JSON unions.
func statusScope(field string, value json.Marshaler) (statusPlacement, error) {
	invalid := invalidParameter(field, field+" must name one exact place")
	data, err := value.MarshalJSON()
	var members map[string]*string
	if err != nil || !utf8.Valid(data) || json.Unmarshal(data, &members) != nil {
		return statusPlacement{}, invalid
	}

	if raw := members["storage_id"]; len(members) == 2 && raw != nil && members["path"] != nil {
		id, err := extid.ParseStorageID(*raw)
		path := *members["path"]
		if err == nil && storagepath.Valid(id, path) {
			return statusPlacement{storage: &storage.StatusPlace{StorageID: id, Path: path}}, nil
		}
	}
	if id := members["id"]; id != nil {
		path, hasPath := members["path"]
		if field == "location" && *id == string(apiv1.RecordLocation3IDMinus) &&
			len(members) == 2 && path != nil && storagepath.ValidMachinePath(*path) {
			return statusPlacement{ownMachinePath: *path, unplaced: apiv1.RecordStatusHereStateOutsideRecordedFilesystem}, nil
		}
		if (len(members) == 2 && path != nil) || (field == "under" && len(members) == 1 && !hasPath) {
			scope, err := machineScope(apiv1.MachineScope{ID: *id, Path: path})
			if err == nil {
				return statusPlacement{machine: &scope, unplaced: apiv1.RecordStatusHereStateOutsideRecordedFilesystem}, nil
			}
		}
	}
	if raw := members["unplaced"]; field == "location" && len(members) == 1 && raw != nil {
		state := apiv1.RecordLocation2Unplaced(*raw)
		if state.Valid() {
			return statusPlacement{unplaced: apiv1.RecordStatusHereState(state)}, nil
		}
	}
	return statusPlacement{}, invalid
}

func recordStatus(snapshot storage.StatusSnapshot, request statusRequest) (*apiv1.RecordStatus, error) {
	answer := &apiv1.RecordStatus{}
	answer.Counts.FilesystemCount = snapshot.Counts.FilesystemCount
	answer.Counts.BucketCount = snapshot.Counts.BucketCount
	answer.Counts.RegisteredPathCount = snapshot.Counts.RegisteredPathCount
	answer.Activity.PendingInventoryCount = snapshot.Activity.PendingCount
	answer.Activity.RunningInventoryCount = snapshot.Activity.RunningCount
	answer.Activity.CancelingInventoryCount = snapshot.Activity.CancelingCount
	answer.Activity.InterruptedInventoryCount = snapshot.Activity.InterruptedCount
	answer.Measurements.NeverRefreshedPathCount = snapshot.Counts.NeverRefreshedPathCount
	answer.Measurements.NewerObservationStorageCount = snapshot.Counts.NewerObservationStorageCount
	if snapshot.ExampleStorage != nil {
		answer.Measurements.ExampleStorageID = new(snapshot.ExampleStorage.String())
	}

	writeStatusHere(answer, snapshot, request.unplaced)
	if snapshot.ExamplesError != nil {
		var machine string
		if scope := request.snapshot.Examples.Machine; scope != nil {
			machine = scope.ID.String()
		}
		answer.ConventionsError = new(errorBody(machineError(snapshot.ExamplesError, machine)))
	} else if request.conventions {
		if err := writeStatusConventions(answer, snapshot, request); err != nil {
			return nil, err
		}
	}
	return answer, nil
}

func writeStatusHere(answer *apiv1.RecordStatus, snapshot storage.StatusSnapshot, unplaced apiv1.RecordStatusHereState) {
	answer.Here.State = unplaced
	if snapshot.Place == nil {
		return
	}

	place := statusWirePlace(*snapshot.Place)
	answer.Here.Target = &place
	answer.Here.StorageSlug = snapshot.StorageSlug
	answer.Here.Address = snapshot.PlaceAddress
	answer.Here.State = apiv1.RecordStatusHereStateNoRegistration
	if snapshot.Nearest == nil {
		return
	}

	nearest := newStatusSection(&answer.Here.Nearest)
	nearest.Target = statusWirePlace(*snapshot.Nearest)
	nearest.Address = snapshot.NearestAddress
	_, nearest.EffectiveTags = pathTags(snapshot.Nearest.Path, snapshot.NearestTags)
	answer.Here.State = apiv1.RecordStatusHereStateRegisteredAncestor
	if place == nearest.Target {
		answer.Here.State = apiv1.RecordStatusHereStateExact
	}
}

func statusWirePlace(place storage.StatusPlace) apiv1.StoragePath {
	return apiv1.StoragePath{StorageID: place.StorageID.String(), Path: place.Path}
}

// newStatusSection initializes an optional anonymous section of RecordStatus.
func newStatusSection[T any](field **T) *T {
	*field = new(T)
	return *field
}

func writeStatusConventions(answer *apiv1.RecordStatus, snapshot storage.StatusSnapshot, request statusRequest) error {
	conventions := newStatusSection(&answer.Conventions)
	conventions.Under = request.under
	conventions.Tags = request.tags
	conventions.Items = slices.Grow(conventions.Items, 5)[:0]
	conventions.Scope = apiv1.RecordStatusConventionsScopeNone
	switch {
	case request.snapshot.Examples == nil:
		return nil
	case request.under != nil:
		conventions.Scope = apiv1.RecordStatusConventionsScopeUnder
	case snapshot.LocalExampleCount > 0:
		conventions.Scope = apiv1.RecordStatusConventionsScopeNearest
	case len(snapshot.Examples) > 0:
		conventions.Scope = apiv1.RecordStatusConventionsScopeBroader
	}

	conventions.More = snapshot.MoreExamples
	for candidate, record := range snapshot.Examples {
		if len(conventions.Items) == 5 {
			conventions.More = true
			break
		}
		index := len(conventions.Items)
		conventions.Items = conventions.Items[:index+1]
		item := &conventions.Items[index]
		item.Target = apiv1.StoragePath{StorageID: record.StorageID.String(), Path: record.Path}
		item.Reason = apiv1.RecordStatusConventionsItemsReason(conventions.Scope)
		if snapshot.LocalExampleCount > 0 && candidate >= snapshot.LocalExampleCount {
			item.Reason = apiv1.RecordStatusConventionsItemsReasonShared
		}
		if record.Description != nil {
			item.Description = *record.Description
			if len(item.Description) > 256 {
				end := 256
				for !utf8.RuneStart(item.Description[end]) {
					end--
				}
				item.Description = item.Description[:end]
				item.DescriptionTruncated = true
			}
		}
		item.TagValues, item.TagsTruncated = statusExampleTags(record, snapshot.ExampleTags[record.StorageID.String()])
		data, err := json.Marshal(conventions.Items)
		if err != nil {
			return err
		}
		if len(data) > 4096 {
			conventions.Items = conventions.Items[:index]
			conventions.More = true
		}
	}
	return nil
}

func statusExampleTags(record storage.PathRecord, records []storage.TagRecord) (apiv1.Tags, bool) {
	var ancestors []storage.TagRecord
	for _, tag := range records {
		for paths := storage.AncestorsFor(record.StorageID.Type, record.Path); ; {
			path, ok := paths.Next()
			if !ok {
				break
			}
			if path == tag.Path {
				ancestors = append(ancestors, tag)
				break
			}
		}
	}
	_, effective := pathTags(record.Path, ancestors)
	keys := make([]string, 0, len(effective))
	for key := range effective {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	answer := apiv1.Tags{}
	for _, key := range keys[:min(len(keys), 4)] {
		answer[key] = effective[key].Value
	}
	return answer, len(keys) > 4
}
