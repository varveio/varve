// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"

	"golang.org/x/sys/unix"
)

// renameNew renames from in fromFD to to in toFD without replacing an existing
// entry, failing with EEXIST when to exists. Filesystems without RENAME_EXCL
// return errNoRenameNew.
func renameNew(fromFD int, from string, toFD int, to string) error {
	err := unix.RenameatxNp(fromFD, from, toFD, to, unix.RENAME_EXCL)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) {
		return errNoRenameNew
	}

	return err
}
