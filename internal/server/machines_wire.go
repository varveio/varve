// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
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

// checkedPath is the recorded place of a Filesystem of the record's own
// machine, its filesystem.path.
func checkedPath(id, locator string) (string, error) {
	path, ok := storagepath.LocatorNativePath(locator, true)
	if !ok {
		return "", apierr.New(apierr.CodeInternal, fmt.Sprintf("the record holds %s at a place it cannot show", id), nil)
	}

	return path, nil
}

// machineID is the wire's mch_ ID of a machine.
func machineID(record storage.MachineRecord) apiv1.MachineID {
	return extid.NewMachineID(record.ID).String()
}
