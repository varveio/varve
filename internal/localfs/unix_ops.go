// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type nativeOperations struct{}

func (nativeOperations) openRoot(ctx context.Context, path string) (directory, error) {
	return OpenDirectory(ctx, path)
}

func (nativeOperations) stat(directory directory) (fileMetadata, error) {
	return statFile(int(directory.Fd()))
}

func (nativeOperations) statAt(parent directory, name string) (fileMetadata, error) {
	return statFileAt(int(parent.Fd()), name)
}

// directoryPath is path cleaned for Swath's opens.
func directoryPath(path string) (string, error) {
	return filepath.Clean(path), nil
}

// adoptRegularFile takes ownership of fd and returns it only when it is a
// regular file, closing it otherwise. Marker opens pass O_NONBLOCK so a FIFO
// swapped in after the pre-open stat cannot block the open; this rejects that
// descriptor before any read or write reaches it.
func adoptRegularFile(fd int) (*os.File, error) {
	file := os.NewFile(uintptr(fd), "")
	info, err := statFile(fd)
	if err != nil {
		file.Close()
		return nil, err
	}
	if info.Mode != modeRegular {
		file.Close()
		return nil, ErrNotRegularFile
	}

	return file, nil
}

func openDirectoryFile(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}

	return os.NewFile(uintptr(fd), ""), nil
}

func openDirectoryAt(parentFD int, name string) (*os.File, error) {
	fd, err := unix.Openat(parentFD, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}

	return os.NewFile(uintptr(fd), ""), nil
}

func openFileAt(parentFD int, name string) (*os.File, error) {
	fd, err := unix.Openat(parentFD, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}

	return adoptRegularFile(fd)
}

func openMemberFileAt(parent int, name string) (*os.File, error) {
	return openFileAt(parent, name)
}

func openMemberFileRWAt(parent int, name string) (*os.File, error) {
	fd, err := unix.Openat(parent, name, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}

	return adoptRegularFile(fd)
}

func openMemberDirectoryAt(parent int, name string) (*os.File, error) {
	return openSearchAt(parent, name)
}

func namesNoFile(err error) bool { return errors.Is(err, unix.ENAMETOOLONG) }

func createFileAt(parentFD int, name string, permissions uint32) (*os.File, error) {
	fd, err := unix.Openat(parentFD, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, permissions)
	if err != nil {
		return nil, err
	}

	return adoptRegularFile(fd)
}

var errNoRenameNew = errors.New("the filesystem has no rename that replaces nothing")

// publishAt uses renameNew, falling back to publishByLink on filesystems that
// do not support non-replacing rename.
func publishAt(fromFD int, from string, toFD int, to string) error {
	err := renameNew(fromFD, from, toFD, to)
	if errors.Is(err, errNoRenameNew) {
		return publishByLink(fromFD, from, toFD, to)
	}

	return err
}

// publishByLink gives the file from in the directory fromFD the second
// name to in the directory toFD, which fails with EEXIST when to exists.
// The caller removes the name from.
func publishByLink(fromFD int, from string, toFD int, to string) error {
	return unix.Linkat(fromFD, from, toFD, to, 0)
}

// syncDirectoryAt syncs the directory parentFD refers to, so the names
// created in it last. A search-only descriptor cannot be synced, so the
// directory is opened again for reading through it.
func syncDirectoryAt(parentFD int) error {
	fd, err := unix.Openat(parentFD, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)

	return unix.Fsync(fd)
}

func statFile(fd int) (fileMetadata, error) {
	var value unix.Stat_t
	if err := unix.Fstat(fd, &value); err != nil {
		return fileMetadata{}, err
	}

	return metadataFromStat(&value), nil
}

func statFileAt(parentFD int, name string) (fileMetadata, error) {
	var value unix.Stat_t
	if err := unix.Fstatat(parentFD, name, &value, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fileMetadata{}, err
	}

	return metadataFromStat(&value), nil
}

// metadataFromStat is a stat's kind, device, space on disk and size. The
// mode's and device's integer types differ between Linux and macOS.
func metadataFromStat(value *unix.Stat_t) fileMetadata {
	kind := modeOther
	switch uint32(value.Mode) & unix.S_IFMT {
	case unix.S_IFREG:
		kind = modeRegular
	case unix.S_IFDIR:
		kind = modeDirectory
	case unix.S_IFLNK:
		kind = modeSymlink
	}

	return fileMetadata{
		Mode:      kind,
		Device:    uint64(value.Dev),
		Inode:     uint64(value.Ino),
		Allocated: value.Blocks * 512,
		Size:      value.Size,
	}
}

// isGone reports whether an open failed because a component does not
// exist or is not a directory, the only failures that say a place is gone;
// any other failure means it could not be inspected.
func isGone(err error) bool {
	return errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR)
}

func openSearchAt(parent int, name string) (*os.File, error) {
	fd, err := unix.Openat(parent, name, searchOnly|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), ""), nil
}

func isNotDirectory(err error) bool { return errors.Is(err, unix.ENOTDIR) }

func isSymlink(err error) bool { return errors.Is(err, unix.ELOOP) }
