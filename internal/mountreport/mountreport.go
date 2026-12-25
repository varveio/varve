// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package mountreport describes a machine's mount table as
// listMachineMounts reports it: which mounts are listed, and each one's
// kind, recommendation, space and the Filesystem recorded at it. The
// server reports its own machine's table; the command line reports the
// table of the machine VARVE_MACHINE names, on that machine.
package mountreport

import (
	"fmt"
	"math"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storagepath"
)

// Mounts is the report of entries, a machine's mount table: each entry
// that is listed, in the table's order. places holds the Filesystems of
// the machine by storagepath.MountKey of their path, in the grammar of
// Windows when windows is set; all lists the hidden mounts too. An entry
// whose kind or suggestion the contract has no name for is INTERNAL.
func Mounts(entries []mounts.Entry, places map[string]apiv1.StorageID, windows, all bool) ([]apiv1.Mount, error) {
	found := recorded(entries, places, windows)
	report := []apiv1.Mount{}
	for _, entry := range entries {
		if !listed(entry, found, all) {
			continue
		}
		mount, err := fromEntry(entry, found)
		if err != nil {
			return nil, err
		}
		report = append(report, mount)
	}

	return report, nil
}

// recorded joins normalized record keys to the mount table spelling
// used for inclusion and rendering.
func recorded(entries []mounts.Entry, places map[string]apiv1.StorageID, windows bool) map[string]apiv1.StorageID {
	if !windows {
		return places
	}

	recorded := make(map[string]apiv1.StorageID)
	for _, entry := range entries {
		if id, ok := places[storagepath.MountKey(entry.Point, windows)]; ok {
			recorded[entry.Point] = id
		}
	}
	return recorded
}

// listed reports whether the report lists entry: always when a
// Filesystem of the machine is recorded at it, never when it is a System
// mount, and a hidden one only when all is set.
func listed(entry mounts.Entry, recorded map[string]apiv1.StorageID, all bool) bool {
	if _, ok := recorded[entry.Point]; ok {
		return true
	}
	if entry.System {
		return false
	}

	return all || entry.Suggestion != mounts.Hidden
}

// mountRecommendations are the mount table's suggestions by the
// contract's names.
var mountRecommendations = map[mounts.Suggestion]apiv1.MountRecommendation{
	mounts.Ticked:   apiv1.MountRecommendationAdd,
	mounts.Unticked: apiv1.MountRecommendationSkip,
	mounts.Hidden:   apiv1.MountRecommendationHide,
}

// fromEntry maps one entry of the mount table; recorded holds the
// Filesystems of the machine by their place.
func fromEntry(entry mounts.Entry, recorded map[string]apiv1.StorageID) (apiv1.Mount, error) {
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
