// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storagepath"
)

// MountTops reads the mount points a path lookup reaches on this machine,
// with their kinds; mounts.ErrNoLookup where the platform has none.
type MountTops func(ctx context.Context) ([]mounts.Top, error)

// MachineMarkerReport contains the registered filesystems skipped or
// refused by the marker check of the record's own machine. Machine is nil
// when the record has no machine of its own.
type MachineMarkerReport struct {
	Machine *CheckedMachine `json:"machine"`
	// Eligible counts the Filesystems of the machine that expect a marker:
	// those checked and those left unchecked.
	Eligible     int64                   `json:"eligible"`
	NotReachable []UnreachableFilesystem `json:"not_reachable"`
	Unchecked    []UncheckedFilesystem   `json:"unchecked"`
}

// CheckedMachine names the machine a marker report checked by its
// canonical ID and name.
type CheckedMachine struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CheckedFilesystem names a Filesystem in a marker report by its canonical
// ID and its slug, nil when it has none.
type CheckedFilesystem struct {
	ID   string  `json:"id"`
	Slug *string `json:"slug"`
}

// UncheckedFilesystem identifies a remote mount skipped by the marker check.
type UncheckedFilesystem struct {
	Filesystem CheckedFilesystem `json:"filesystem"`
	Locator    string            `json:"locator"`
	Kind       mounts.Kind       `json:"kind"`
}

// UnreachableFilesystem records a failed marker check at the registered locator.
type UnreachableFilesystem struct {
	Filesystem CheckedFilesystem           `json:"filesystem"`
	Locator    string                      `json:"locator"`
	Reason     UnreachableFilesystemReason `json:"reason"`
	MarkerID   *string                     `json:"marker_id,omitempty"`
}

// MachineMarkers reports, for each Filesystem of the machine the server
// runs on that expects a marker, whether it is reachable. It reads the mount
// table once. One whose recorded place lies at or under a network or FUSE
// mount point is unchecked and never opened; every other one gets the check
// a read of its disk gets (CheckReachable), and is reported not reachable
// with the reason that check gives. It writes nothing.
func (s *Service) MachineMarkers(ctx context.Context) (MachineMarkerReport, error) {
	report := MachineMarkerReport{NotReachable: []UnreachableFilesystem{}, Unchecked: []UncheckedFilesystem{}}
	if s.markers == nil || s.mountTops == nil {
		return MachineMarkerReport{}, apierr.New(apierr.CodeCapabilityUnavailable, "this server does not read markers", nil)
	}
	own, err := s.repository.GetRecordMachine(ctx)
	if err != nil {
		return MachineMarkerReport{}, err
	}
	if own == nil {
		return report, nil
	}
	report.Machine = &CheckedMachine{ID: extid.NewMachineID(own.ID).String(), Name: own.Name}

	tops, err := s.mountTops(ctx)
	if err != nil && !errors.Is(err, mounts.ErrNoLookup) {
		return MachineMarkerReport{}, errMountsUnreadable(err)
	}
	filesystems, err := s.repository.ListFilesystems(ctx)
	if err != nil {
		return MachineMarkerReport{}, err
	}
	slices.SortFunc(filesystems, func(a, b FilesystemRecord) int { return slices.Compare(a.ID[:], b.ID[:]) })

	for _, record := range filesystems {
		if !record.OnRecordMachine || !record.MarkerExpected {
			continue
		}
		report.Eligible++
		ref := CheckedFilesystem{ID: filesystemStorageID(record.ID).String(), Slug: record.Slug}
		directory, err := locatorDirectory(record.CurrentLocator)
		if err != nil {
			return MachineMarkerReport{}, err
		}
		if kind, remote := remoteMount(tops, directory); remote {
			report.Unchecked = append(report.Unchecked, UncheckedFilesystem{Filesystem: ref, Locator: record.CurrentLocator, Kind: kind})
			continue
		}

		_, err = s.checkReachableRecord(ctx, record)
		if err == nil {
			continue
		}
		entry, ok := unreachableEntry(ref, record, err)
		if !ok {
			return MachineMarkerReport{}, err
		}
		report.NotReachable = append(report.NotReachable, entry)
	}

	return report, nil
}

// remoteMount reports whether directory lies at or under a network or FUSE
// mount point, and its kind. Paths are compared by components and without
// regard to letter case, so a place spelled in another case on a
// case-insensitive volume is excluded too; excluding more than needed only
// leaves a place unchecked.
func remoteMount(tops []mounts.Top, directory string) (mounts.Kind, bool) {
	folded := remoteMountKey(directory)
	for _, top := range tops {
		if top.Kind != mounts.KindNetwork && top.Kind != mounts.KindFUSE {
			continue
		}
		point := remoteMountKey(top.Point)
		if point == "/" || folded == point || strings.HasPrefix(folded, point+"/") {
			return top.Kind, true
		}
	}

	return "", false
}

// unreachableEntry is the report's entry for a Filesystem whose check
// refused it as not reachable, with that check's reason.
func unreachableEntry(ref CheckedFilesystem, record FilesystemRecord, err error) (UnreachableFilesystem, bool) {
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeFilesystemNotReachable {
		return UnreachableFilesystem{}, false
	}
	reason, _ := portable.Details()["reason"].(string)
	entry := UnreachableFilesystem{Filesystem: ref, Locator: record.CurrentLocator, Reason: UnreachableFilesystemReason(reason)}
	if id, ok := portable.Details()["marker_id"].(string); ok {
		entry.MarkerID = &id
	}

	return entry, true
}

// remoteMountKey also folds POSIX paths to avoid opening a possibly remote mount.
func remoteMountKey(path string) string {
	if storagepath.NativeWindows {
		return storagepath.MountKey(path, true)
	}
	return strings.ToLower(path)
}
