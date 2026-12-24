// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"

	"golang.org/x/sys/unix"
)

// renameNew gives what from is in the directory fromFD the name to in the
// directory toFD by renameat2 with RENAME_NOREPLACE. It replaces nothing, and
// fails with EEXIST when to is there, and with errNoRenameNew on a filesystem
// that does not take that flag.
func renameNew(fromFD int, from string, toFD int, to string) error {
	err := unix.Renameat2(fromFD, from, toFD, to, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
		return errNoRenameNew
	}

	return err
}
