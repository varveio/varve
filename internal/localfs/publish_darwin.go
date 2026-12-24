// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"

	"golang.org/x/sys/unix"
)

// renameNew gives what from is in the directory fromFD the name to in the
// directory toFD by renameatx_np with RENAME_EXCL. It replaces nothing, and
// fails with EEXIST when to is there, and with errNoRenameNew on a filesystem
// that does not take that flag.
func renameNew(fromFD int, from string, toFD int, to string) error {
	err := unix.RenameatxNp(fromFD, from, toFD, to, unix.RENAME_EXCL)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) {
		return errNoRenameNew
	}

	return err
}
