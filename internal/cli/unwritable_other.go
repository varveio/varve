// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package cli

import (
	"errors"
	"io/fs"
)

// accessRefused reports whether the system refused err's operation to this
// account. On Windows fs.ErrPermission covers ERROR_ACCESS_DENIED.
func accessRefused(err error) bool {
	return errors.Is(err, fs.ErrPermission)
}
