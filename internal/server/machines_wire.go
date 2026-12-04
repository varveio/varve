// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"math"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// machineFromRecord is the one mapping of a machine to the wire. Its slug
// is the record's machines.name, the column the shared-slug rule covers.
func machineFromRecord(record storage.MachineRecord) apiv1.Machine {
	tags := apiv1.Tags{}
	for key, value := range record.Tags {
		tags[key] = value
	}

	return apiv1.Machine{
		ID:              extid.NewMachineID(record.ID).String(),
		Slug:            record.Name,
		Description:     record.Description,
		Tags:            tags,
		FilesystemCount: record.FilesystemCount,
		CreatedAt:       timestamp(record.CreatedAt),
		UpdatedAt:       timestamp(record.UpdatedAt),
	}
}

// machineUpdate is a machine's patch as the domain applies it. A null
// slug is refused: a machine always has one.
func machineUpdate(patch *apiv1.MachinePatch) (storage.MachineUpdate, error) {
	var update storage.MachineUpdate
	if patch == nil {
		return update, nil
	}

	if patch.Slug.Set {
		if patch.Slug.Null {
			return storage.MachineUpdate{}, invalidMember("slug", "is null; a machine always has a slug")
		}
		update.Slug = &patch.Slug.Value
	}
	if patch.Description.Set {
		update.SetDescription = true
		if !patch.Description.Null {
			update.Description = &patch.Description.Value
		}
	}
	if patch.Tags.Set {
		update.ClearTags = patch.Tags.Null
		update.Tags = patch.Tags.Value
	}

	return update, nil
}

// machineList is what a cursor of listMachines binds: the operation and
// the limit.
func machineList(limit int) listRequest {
	return listRequest{Operation: "listMachines", Limit: limit}
}

// machinePage is the page of machines, in slug order, after the slug
// after.
func machinePage(sorted []storage.MachineRecord, after string, limit int) apiv1.MachinePage {
	page := apiv1.MachinePage{Items: []apiv1.Machine{}, Total: int64(len(sorted))}
	for _, record := range sorted {
		if after != "" && record.Name <= after {
			continue
		}
		if len(page.Items) == limit {
			page.NextCursor = machineList(limit).next(page.Items[limit-1].Slug)
			break
		}
		page.Items = append(page.Items, machineFromRecord(record))
	}

	return page
}

// mountRecommendations are the mount table's suggestions by the
// contract's names.
var mountRecommendations = map[mounts.Suggestion]apiv1.MountRecommendation{
	mounts.Ticked:   apiv1.MountRecommendationAdd,
	mounts.Unticked: apiv1.MountRecommendationSkip,
	mounts.Hidden:   apiv1.MountRecommendationHide,
}

// mountFromEntry maps one entry of the mount table; recorded holds the
// Filesystems of the server's machine by their place.
func mountFromEntry(entry mounts.Entry, recorded map[string]apiv1.StorageID) (apiv1.Mount, error) {
	recommendation, known := mountRecommendations[entry.Suggestion]
	kind := apiv1.MountKind(entry.Kind)
	if !known || !kind.Valid() {
		return apiv1.Mount{}, apierr.New(apierr.CodeInternal, fmt.Sprintf("the mount table gives %s a kind or suggestion the contract has no name for", entry.Point), nil)
	}

	mount := apiv1.Mount{
		Path:              entry.Point,
		Device:            entry.Source,
		FilesystemType:    entry.Type,
		Kind:              kind,
		Recommendation:    recommendation,
		ContainerRoot:     entry.ContainerRoot,
		OmittedMountCount: int64(entry.MountsLeftOut),
		Label:             optionalText(entry.Name),
		DockerVolume:      optionalText(entry.DockerVolume),
		CoveredBy:         optionalText(entry.CountedIn),
		ParentPath:        optionalText(entry.Under),
	}
	if entry.LeftOut != "" {
		reason := apiv1.MountOmittedReason(entry.LeftOut)
		mount.OmittedReason = &reason
	}
	if entry.MarkerSuggestion != "" {
		recommended := entry.MarkerSuggestion == mounts.Ticked
		mount.MarkerRecommended = &recommended
	}
	// A figure int64 cannot hold would reach the wire negative, so its
	// space is unknown, as when the disk reports no size.
	if space := entry.Capacity; space != nil && space.TotalBytes > 0 &&
		max(space.TotalBytes, space.FreeBytes, space.AvailableBytes) <= math.MaxInt64 {
		mount.Space = &apiv1.Space{
			TotalBytes:     int64(space.TotalBytes),
			FreeBytes:      int64(space.FreeBytes),
			AvailableBytes: int64(space.AvailableBytes),
		}
	}
	if id, ok := recorded[entry.Point]; ok {
		mount.StorageID = &id
	}

	return mount, nil
}

func optionalText(value string) *string {
	if value == "" {
		return nil
	}

	return &value
}

// filesystemMarkerCheck maps the domain's marker report of the machine id.
func filesystemMarkerCheck(id string, report storage.MachineMarkerReport) (apiv1.FilesystemMarkerCheck, error) {
	check := apiv1.FilesystemMarkerCheck{
		MachineID:     id,
		EligibleCount: report.Eligible,
		CheckedCount:  report.Eligible - int64(len(report.Unchecked)),
		Unchecked:     []apiv1.UncheckedFilesystem{},
		Unreachable:   []apiv1.UnreachableFilesystem{},
	}

	for _, item := range report.Unchecked {
		path, err := checkedPath(item.Filesystem.ID, item.Locator)
		if err != nil {
			return apiv1.FilesystemMarkerCheck{}, err
		}
		check.Unchecked = append(check.Unchecked, apiv1.UncheckedFilesystem{StorageID: item.Filesystem.ID, Path: path, Kind: apiv1.MountKind(item.Kind)})
	}
	for _, item := range report.NotReachable {
		path, err := checkedPath(item.Filesystem.ID, item.Locator)
		if err != nil {
			return apiv1.FilesystemMarkerCheck{}, err
		}
		reason, known := unreachableReasons[item.Reason]
		if !known {
			return apiv1.FilesystemMarkerCheck{}, apierr.New(apierr.CodeInternal, fmt.Sprintf("%s is unreachable for a reason the contract has no name for (%s)", item.Filesystem.ID, item.Reason), nil)
		}
		check.Unreachable = append(check.Unreachable, apiv1.UnreachableFilesystem{StorageID: item.Filesystem.ID, Path: path, Reason: reason, MarkerID: item.MarkerID})
	}

	return check, nil
}

// checkedPath is a Filesystem's recorded place, its settings.path.
func checkedPath(id, locator string) (string, error) {
	path, ok := storagepath.LocatorNativePath(locator)
	if !ok {
		return "", apierr.New(apierr.CodeInternal, fmt.Sprintf("the record holds %s at a place it cannot show", id), nil)
	}

	return path, nil
}

// machineID is the wire's mch_ ID of a machine.
func machineID(record storage.MachineRecord) apiv1.MachineID {
	return extid.NewMachineID(record.ID).String()
}
