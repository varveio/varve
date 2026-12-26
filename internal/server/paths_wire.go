// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"maps"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

// pathFromRecord is the one mapping of a registered path as the record holds
// it to the contract's Path. tags are the tags of the path and of the paths
// above it, as storage.MetadataState carries them. A required member the
// record cannot answer truthfully is an INTERNAL error naming the member,
// never an invented value.
func pathFromRecord(record storage.PathRecord, tags []storage.TagRecord) (apiv1.Path, error) {
	observation, err := observationFromRecord(record.Observation)
	if err != nil {
		return apiv1.Path{}, err
	}

	own, effective := pathTags(record.Path, tags)
	attributes := apiv1.Attributes{}
	maps.Copy(attributes, record.Attributes)

	return apiv1.Path{
		StorageID:          record.StorageID.String(),
		Path:               record.Path,
		RegisteredAt:       timestamp(record.RegisteredAt),
		UpdatedAt:          timestamp(record.UpdatedAt),
		Description:        record.Description,
		Tags:               own,
		EffectiveTags:      effective,
		Attributes:         attributes,
		RegistrationMethod: string(record.RegistrationMethod),
		Observation:        observation,
	}, nil
}

// pathTags splits the tags of a path and of the paths above it into the
// path's own and the effective ones. The records hold only the path and
// paths above it, so for each key the longest path that sets it is the
// nearest: a path above another is always shorter.
func pathTags(path string, records []storage.TagRecord) (apiv1.Tags, apiv1.EffectiveTags) {
	own := apiv1.Tags{}
	nearest := map[string]storage.TagRecord{}
	for _, record := range records {
		if record.Path == path {
			own[record.Key] = record.Value
		}
		if current, seen := nearest[record.Key]; !seen || len(record.Path) > len(current.Path) {
			nearest[record.Key] = record
		}
	}

	effective := make(apiv1.EffectiveTags, len(nearest))
	for key, record := range nearest {
		tag := apiv1.EffectiveTag{Value: record.Value}
		if record.Path != path {
			from := record.Path
			tag.Inherited = true
			tag.InheritedFrom = &from
		}
		effective[key] = tag
	}

	return own, effective
}

// observationFromRecord maps what the last refresh found; nil is a path never
// refreshed. Entry, subtree and exclusions follow the observed kind as the
// record stores them: exclusions go with a subtree.
func observationFromRecord(record *storage.ObservationRecord) (*apiv1.Observation, error) {
	if record == nil {
		return nil, nil
	}

	kind := apiv1.ObservedKind(record.Kind)
	if !kind.Valid() {
		return nil, unanswerable("observation.kind")
	}
	coverage := apiv1.Coverage(record.Coverage)
	if !coverage.Valid() {
		return nil, unanswerable("observation.coverage")
	}
	source, inventoryID, err := observationSource(*record)
	if err != nil {
		return nil, err
	}

	observation := &apiv1.Observation{
		ObservedAt:        timestamp(record.ObservedAt),
		ObservedFrom:      optionalTimestamp(record.ObservedFrom),
		CurrentThrough:    timestamp(record.CurrentThrough()),
		Source:            source,
		InventoryID:       inventoryID,
		Kind:              kind,
		Coverage:          coverage,
		UnreadEntriesOnly: record.UnreadEntriesOnly,
	}
	if exact := record.Exact; exact != nil {
		observation.Entry = &apiv1.EntryFacts{
			SizeBytes:      exact.SizeBytes,
			AllocatedBytes: exact.AllocatedBytes,
			LastModifiedAt: optionalTimestamp(exact.ModifiedAt),
		}
	}
	if stats := record.Stats; stats != nil {
		observation.Subtree = subtreeFacts(stats)
		observation.Exclusions = &apiv1.Exclusions{
			PermissionDenied: record.PermissionDeniedCount,
			NestedMount:      record.NestedMountCount,
			Symlink:          record.SymlinkCount,
			OverBudget:       record.BudgetCount,
			IoError:          record.IOErrorCount,
		}
	}

	return observation, nil
}

// subtreeFacts is the wire projection of a folder or prefix figure.
func subtreeFacts(stats *storage.StatsRecord) *apiv1.SubtreeFacts {
	return &apiv1.SubtreeFacts{
		FileCount:         stats.Count,
		SizeBytes:         stats.SizeBytes,
		AllocatedBytes:    stats.AllocatedBytes,
		UnsizedFiles:      stats.UnsizedFiles,
		UnmeasuredEntries: stats.UnmeasuredEntries,
		LastModifiedAt:    optionalTimestamp(stats.ModifiedAt),
	}
}

// observationSource is where an observation was read from and the
// inventory it is in: the inventory read, or the one a live refresh of a
// folder wrote it into (ObservationRecord.WrittenInto). An inventory
// observation the record does not link to its inventory cannot say which
// it was.
func observationSource(record storage.ObservationRecord) (apiv1.Source, *apiv1.InventoryID, error) {
	switch record.Source {
	case storage.ObservationSourceLive:
		if record.WrittenInto == nil {
			return apiv1.SourceLive, nil, nil
		}
		id := extid.ID{Type: extid.Inventory, Payload: record.WrittenInto.InventoryID}.String()
		return apiv1.SourceLive, &id, nil
	case storage.ObservationSourceInventory:
		if record.InventoryID == nil {
			return "", nil, unanswerable("observation.inventory_id")
		}
		id := extid.ID{Type: extid.Inventory, Payload: *record.InventoryID}.String()
		return apiv1.SourceInventory, &id, nil
	default:
		return "", nil, unanswerable("observation.source")
	}
}

// unanswerable is the failure of a response member the record cannot supply.
func unanswerable(member string) error {
	return apierr.New(apierr.CodeInternal, fmt.Sprintf("the record cannot answer %s for this path", member), nil)
}

func timestamp(at time.Time) apiv1.Timestamp {
	return wire.Time{Time: at}
}

func optionalTimestamp(at *time.Time) *apiv1.Timestamp {
	if at == nil {
		return nil
	}
	value := timestamp(*at)
	return &value
}
