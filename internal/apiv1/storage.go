// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

// IsRemoteFilesystem reports whether s is a remote or imported Filesystem
// (not a local machine disk Filesystem and not a Bucket).
func (s Storage) IsRemoteFilesystem() bool {
	return s.Kind == StorageKindFilesystem && s.Filesystem == nil && s.Protocol != nil
}
