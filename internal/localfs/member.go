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
)

// OpenMember opens the regular file name in dir, a directory OpenDirectory
// or OpenMemberDirectory opened, without following a symbolic link or
// junction. name is one component: a separator, "." or ".." is refused as
// fs.ErrInvalid, and a link or anything but a regular file fails the open.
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

// checkMember refuses a name that is not one local component before it
// reaches a descriptor-relative open, which would otherwise walk it.
func checkMember(ctx context.Context, name string) error {
	hasSeparator := strings.ContainsRune(name, '/') || strings.ContainsRune(name, filepath.Separator)
	if !filepath.IsLocal(name) || name == "." || hasSeparator {
		return fs.ErrInvalid
	}

	return ctx.Err()
}
