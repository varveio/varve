// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cli

import (
	"errors"
	"io/fs"

	"golang.org/x/sys/unix"
)

// accessRefused reports whether the system refused err's operation to this
// account: by permissions, or by a read-only mount, which refuses a write
// to every account.
func accessRefused(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.EROFS)
}
