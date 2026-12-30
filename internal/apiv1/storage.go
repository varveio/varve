// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

// ShownOnDisk reports whether the byte figure of s's paths and inventories is
// space on disk, as a machine's Filesystem's is. A Bucket's is size, and so is
// a remote or imported Filesystem's, whose listings record no space on disk.
func (s Storage) ShownOnDisk() bool {
	return s.Kind == StorageKindFilesystem && !s.IsRemoteFilesystem()
}

// IsRemoteFilesystem reports whether s is a remote or imported Filesystem
// (not a local machine disk Filesystem and not a Bucket).
func (s Storage) IsRemoteFilesystem() bool {
	return s.Kind == StorageKindFilesystem && s.Filesystem == nil && s.Protocol != nil
}
