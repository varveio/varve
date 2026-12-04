// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import (
	"strings"

	"github.com/varveio/varve/internal/fileuri"
)

type windowsMount struct {
	point  string
	volume string // GUID path for a local volume, drive letter for a share.
	kind   Kind
}

// windowsMountRepresentatives prefers a drive root for volume metadata.
// Among points of equal preference, the first in the table wins.
func windowsMountRepresentatives(table []windowsMount) map[string]string {
	representatives := make(map[string]string, len(table))
	for _, mount := range table {
		point, exists := representatives[mount.volume]
		if !exists || (isWindowsDriveRoot(mount.point) && !isWindowsDriveRoot(point)) {
			representatives[mount.volume] = mount.point
		}
	}
	return representatives
}

func isWindowsDriveRoot(point string) bool {
	return len(point) == 3 && fileuri.IsWindowsDrivePath(strings.ReplaceAll(point, `\`, "/"))
}
