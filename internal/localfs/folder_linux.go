// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import "os"

// hasAccessList reports false on Linux, where the group permission bits act as
// the POSIX ACL mask and bound effective non-owner access.
func hasAccessList(*os.File) (bool, error) { return false, nil }
