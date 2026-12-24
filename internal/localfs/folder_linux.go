// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import "os"

// hasAccessList reports none: the mode of a folder on Linux, whose group bits
// are the mask of a POSIX access list, bounds what a list gives.
func hasAccessList(*os.File) (bool, error) { return false, nil }
