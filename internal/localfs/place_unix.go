// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import "os"

// searchMountedVolume returns nil: on Unix a mount is crossed as a
// directory, and a symlink is never followed.
func searchMountedVolume(int, string) (*os.File, error) {
	return nil, nil
}
