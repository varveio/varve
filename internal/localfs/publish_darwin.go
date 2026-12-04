// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"

	"golang.org/x/sys/unix"
)

// publishAt gives the file from in the directory fromFD the name to in the
// directory toFD without replacing a file already there, failing with
// EEXIST when one is: by renameatx_np with RENAME_EXCL, or, on a
// filesystem that does not take that flag, by a hard link.
func publishAt(fromFD int, from string, toFD int, to string) error {
	err := unix.RenameatxNp(fromFD, from, toFD, to, unix.RENAME_EXCL)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) {
		return publishByLink(fromFD, from, toFD, to)
	}

	return err
}
