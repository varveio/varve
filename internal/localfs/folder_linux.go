// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import "os"

// hasAccessList reports none. The group bits of a folder's mode on Linux are
// the mask of a POSIX access list, and bound what the list gives.
func hasAccessList(*os.File) (bool, error) { return false, nil }
