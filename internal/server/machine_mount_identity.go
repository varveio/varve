// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storagepath"
)

// recordedMounts joins normalized record keys to the mount table spelling
// used for inclusion and rendering.
func recordedMounts(entries []mounts.Entry, places map[string]apiv1.StorageID, windows bool) map[string]apiv1.StorageID {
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
