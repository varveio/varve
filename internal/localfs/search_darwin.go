// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import "golang.org/x/sys/unix"

// searchOnly opens a directory only to look up names in it, which needs
// search permission and not read permission.
const searchOnly = unix.O_SEARCH
