// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"

	"golang.org/x/sys/unix"
)

// renameNew renames from in fromFD to to in toFD without replacing an existing
// entry, failing with EEXIST when to exists. Filesystems without
// RENAME_NOREPLACE return errNoRenameNew.
func renameNew(fromFD int, from string, toFD int, to string) error {
	err := unix.Renameat2(fromFD, from, toFD, to, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
		return errNoRenameNew
	}

	return err
}
