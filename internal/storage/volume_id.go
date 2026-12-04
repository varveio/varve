// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import swathlocal "github.com/varveio/swath/source/local"

// VolumeID is the kind and UUID observed on an opened volume by Swath.
type VolumeID = swathlocal.VolumeID

// DifferentVolumeID reports whether both observations identify different volumes.
func DifferentVolumeID(first, second *VolumeID) bool {
	return first != nil && second != nil && *first != *second
}
