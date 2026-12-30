// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/varveio/varve/internal/storage"
)

// ErrNotRegularFile reports that what an open reached is not a regular
// file. A stat before the open cannot prove the type of what the open
// reaches, so the opened descriptor decides.
var ErrNotRegularFile = storage.ErrNotRegularFile

// OpenMember opens the regular file name in dir, a directory OpenDirectory
// or OpenMemberDirectory opened, without following a symbolic link or
// junction. name is one component: a separator, "." or ".." is refused as
// fs.ErrInvalid, and a link or anything but a regular file fails the open:
// with ErrNotRegularFile when it could be opened to see what it is, as a
// directory or a named pipe can and, on Windows, a link can; otherwise with
// the system's error, on Unix ELOOP for a link, and for a socket ENXIO on
// Linux and EOPNOTSUPP on macOS.
func OpenMember(ctx context.Context, dir *os.File, name string) (*os.File, error) {
	if err := checkMember(ctx, name); err != nil {
		return nil, err
	}
	defer runtime.KeepAlive(dir)

	return openMemberFileAt(int(dir.Fd()), name)
}

// OpenMemberDirectory opens the directory name in dir for search only, so
// that OpenMember and OpenMemberDirectory can open names in it, without
// following a symbolic link or junction. name is one component, as for
// OpenMember.
func OpenMemberDirectory(ctx context.Context, dir *os.File, name string) (*os.File, error) {
	if err := checkMember(ctx, name); err != nil {
		return nil, err
	}
	defer runtime.KeepAlive(dir)

	return openMemberDirectoryAt(int(dir.Fd()), name)
}

// MemberIsNotRegular reports whether name in dir is there and is not a
// regular file. A symbolic link or junction is looked at and not followed,
// so it is not regular. It only says why an open of it failed: a name that
// cannot be looked at is false.
func MemberIsNotRegular(dir *os.File, name string) bool {
	if checkMember(context.Background(), name) != nil {
		return false
	}
	defer runtime.KeepAlive(dir)

	info, err := statFileAt(int(dir.Fd()), name)
	return err == nil && info.Mode != modeRegular
}

// RefusedAsLink reports whether err, from OpenMemberDirectory of name in dir,
// refuses a symbolic link or junction. Linux refuses a link there as it does a
// file, so that error alone needs a look at the name.
func RefusedAsLink(dir *os.File, name string, err error) bool {
	if isSymlink(err) {
		return true
	}
	if !isNotDirectory(err) || checkMember(context.Background(), name) != nil {
		return false
	}
	defer runtime.KeepAlive(dir)

	info, err := statFileAt(int(dir.Fd()), name)
	return err == nil && info.Mode == modeSymlink
}

// IsNotFolder reports whether err, from OpenMemberDirectory, refuses an entry
// that is no folder: a file, or a link, which it does not follow.
func IsNotFolder(err error) bool {
	return isNotDirectory(err) || isSymlink(err)
}

// checkMember refuses a name that is not one local component before it
// reaches a descriptor-relative open, which would otherwise walk it.
func checkMember(ctx context.Context, name string) error {
	hasSeparator := strings.ContainsRune(name, '/') || strings.ContainsRune(name, filepath.Separator)
	if !filepath.IsLocal(name) || name == "." || hasSeparator {
		return fs.ErrInvalid
	}

	return ctx.Err()
}
