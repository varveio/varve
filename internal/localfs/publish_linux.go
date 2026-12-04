// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"

	"golang.org/x/sys/unix"
)

// publishAt gives the file from in the directory fromFD the name to in the
// directory toFD without replacing a file already there, failing with
// EEXIST when one is: by renameat2 with RENAME_NOREPLACE, or, on a
// filesystem that does not take that flag, by a hard link.
func publishAt(fromFD int, from string, toFD int, to string) error {
	err := unix.Renameat2(fromFD, from, toFD, to, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
		return publishByLink(fromFD, from, toFD, to)
	}

	return err
}
