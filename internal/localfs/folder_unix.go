// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// nameTaken returns err unchanged on Unix, where EEXIST is uniform across entry
// types.
func nameTaken(err error) error { return err }

// beingRemoved is always false on Unix, where unlinked names vanish immediately
// even while open.
func beingRemoved(error) bool { return false }

func leavingAt(int, string) bool { return false }

func reopenAt(folder int) (*os.File, error) { return openFolderAt(folder, ".") }

func syncFolderAt(handle int) error {
	return uninterrupted(func() error { return unix.Fsync(handle) })
}

func openFolderAt(parent int, name string) (opened *os.File, err error) {
	err = uninterrupted(func() error {
		opened, err = openDirectoryAt(parent, name)
		return err
	})
	return opened, err
}

func lookAt(parent int, name string) (fs.FileInfo, error) {
	info := memberInfo{name: name}
	err := uninterrupted(func() error { return unix.Fstatat(parent, name, &info.stat, unix.AT_SYMLINK_NOFOLLOW) })
	if err != nil {
		return nil, err
	}
	return info, nil
}

// memberInfo wraps a unix.Stat_t as fs.FileInfo for descriptor-relative
// lookups.
type memberInfo struct {
	name string
	stat unix.Stat_t
}

func (info memberInfo) Name() string       { return info.name }
func (info memberInfo) Size() int64        { return info.stat.Size }
func (info memberInfo) ModTime() time.Time { return time.Unix(info.stat.Mtim.Unix()) }
func (info memberInfo) IsDir() bool        { return info.Mode().IsDir() }
func (info memberInfo) Sys() any           { return nil }

func (info memberInfo) Mode() fs.FileMode {
	is := uint32(info.stat.Mode)
	mode := fs.FileMode(is & 0o777)
	switch is & unix.S_IFMT {
	case unix.S_IFREG:
	case unix.S_IFDIR:
		mode |= fs.ModeDir
	case unix.S_IFLNK:
		mode |= fs.ModeSymlink
	case unix.S_IFIFO:
		mode |= fs.ModeNamedPipe
	case unix.S_IFSOCK:
		mode |= fs.ModeSocket
	case unix.S_IFCHR:
		mode |= fs.ModeDevice | fs.ModeCharDevice
	case unix.S_IFBLK:
		mode |= fs.ModeDevice
	default:
		mode |= fs.ModeIrregular
	}
	if is&unix.S_ISUID != 0 {
		mode |= fs.ModeSetuid
	}
	if is&unix.S_ISGID != 0 {
		mode |= fs.ModeSetgid
	}
	if is&unix.S_ISVTX != 0 {
		mode |= fs.ModeSticky
	}
	return mode
}

func entriesOf(folder *os.File) ([]fs.DirEntry, error) {
	defer runtime.KeepAlive(folder)
	names, err := folder.Readdirnames(-1)
	entries := make([]fs.DirEntry, 0, len(names))
	for _, name := range names {
		info, lookErr := lookAt(int(folder.Fd()), name)
		if errors.Is(lookErr, fs.ErrNotExist) {
			continue
		}
		if lookErr != nil {
			return nil, &fs.PathError{Op: "look at", Path: name, Err: lookErr}
		}
		entries = append(entries, fs.FileInfoToDirEntry(info))
	}
	return entries, err
}

func makeFolderAt(parent int, name string) error {
	return uninterrupted(func() error { return unix.Mkdirat(parent, name, 0o700) })
}

// makePrivateAt creates a mode-0700 folder accessible only to its owner.
func makePrivateAt(parent int, name string) error { return makeFolderAt(parent, name) }

func createMemberAt(parent int, name string) (*os.File, error) {
	var file int
	err := uninterrupted(func() (err error) {
		file, err = unix.Openat(parent, name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		return err
	})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(file), name), nil
}

func replaceAt(parent int, name, to string) error {
	return uninterrupted(func() error { return unix.Renameat(parent, name, parent, to) })
}

// renameFolderAt renames the folder name to to in parent without replacing an
// existing entry, failing with EEXIST when to exists.
func renameFolderAt(parent int, name, to string) error {
	err := uninterrupted(func() error { return renameNew(parent, name, parent, to) })
	if errors.Is(err, errNoRenameNew) {
		return renameOntoNew(parent, name, to)
	}
	return err
}

// renameOntoNew is the fallback for filesystems without non-replacing rename.
// It creates an empty folder at to (failing with EEXIST if anything exists) and
// renames the folder name onto it.
func renameOntoNew(parent int, name, to string) error {
	if err := makeFolderAt(parent, to); err != nil {
		return fmt.Errorf("make the folder to rename onto: %w", err)
	}
	err := uninterrupted(func() error { return unix.Renameat(parent, name, parent, to) })
	if err == nil {
		return nil
	}
	err = fmt.Errorf("rename onto the folder made for it: %w", err)
	if removeErr := removeFolderAt(parent, to); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
		return errors.Join(err, fmt.Errorf("remove the folder made for it: %w", removeErr))
	}
	return err
}

// removeFileAt unlinks the file or symlink name in parent. A folder fails with
// EISDIR or EPERM.
func removeFileAt(parent int, name string) error {
	return uninterrupted(func() error { return unix.Unlinkat(parent, name, 0) })
}

// removeFolderAt removes the empty folder name in parent. Non-directories fail
// with ENOTDIR.
func removeFolderAt(parent int, name string) error {
	return uninterrupted(func() error { return unix.Unlinkat(parent, name, unix.AT_REMOVEDIR) })
}

func uninterrupted(call func() error) error {
	for {
		if err := call(); !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// clearInherited strips the setgid bit that Linux copies from a setgid parent
// directory. Any other unexpected mode or owner is left for checkPrivateFile to
// refuse.
func clearInherited(folder *os.File) error {
	defer runtime.KeepAlive(folder)
	handle := int(folder.Fd())
	var is unix.Stat_t
	if err := unix.Fstat(handle, &is); err != nil {
		return err
	}
	if uint32(is.Mode)&0o7777 != unix.S_ISGID|0o700 || is.Uid != uint32(os.Geteuid()) {
		return nil
	}
	return unix.Fchmod(handle, 0o700)
}

var errAccessList = errors.New("the folder has an access control list, which can let another account in")

// checkPrivateFile refuses a folder owned by another account, with non-owner
// permission bits, or with an access control list.
func checkPrivateFile(folder *os.File) error {
	defer runtime.KeepAlive(folder)
	var is unix.Stat_t
	if err := unix.Fstat(int(folder.Fd()), &is); err != nil {
		return err
	}
	if uint32(is.Mode)&0o7077 != 0 || is.Uid != uint32(os.Geteuid()) {
		return errors.New("the disk does not keep a folder for its owner alone")
	}
	listed, err := hasAccessList(folder)
	if err != nil {
		return fmt.Errorf("read the folder's access control list: %w", err)
	}
	if listed {
		return errAccessList
	}
	return nil
}

// TryLock acquires an exclusive or shared advisory lock on file without
// blocking, reporting whether the lock was obtained. Closing file releases it.
func TryLock(file *os.File, exclusive bool) (bool, error) {
	defer runtime.KeepAlive(file)
	how := unix.LOCK_SH
	if exclusive {
		how = unix.LOCK_EX
	}
	for {
		err := unix.Flock(int(file.Fd()), how|unix.LOCK_NB)
		switch {
		case errors.Is(err, unix.EINTR):
		case errors.Is(err, unix.EWOULDBLOCK):
			return false, nil
		default:
			return err == nil, err
		}
	}
}

// Unlock releases the advisory lock held on file.
func Unlock(file *os.File) error {
	defer runtime.KeepAlive(file)
	return unix.Flock(int(file.Fd()), unix.LOCK_UN)
}
