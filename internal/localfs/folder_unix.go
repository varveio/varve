// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// nameTaken is err: a Unix system says that a name is there in one way,
// whatever is there.
func nameTaken(err error) error { return err }

// beingRemoved is false: a Unix system removes a name at once, whoever holds it
// open.
func beingRemoved(error) bool { return false }

func leavingAt(int, string) bool { return false }

func reopenAt(folder int) (*os.File, error) { return openFolderAt(folder, ".") }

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

// memberInfo is what a stat says of name. The os package makes no fs.FileInfo
// for a name in an open folder.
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

// makePrivateAt is makeFolderAt, whose mode lets no other account in.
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

// renameFolderAt gives the folder name in parent the name to there, and fails
// with EEXIST when to is there. RenameFolder says what renameOntoNew can
// replace.
func renameFolderAt(parent int, name, to string) error {
	err := uninterrupted(func() error { return renameNew(parent, name, parent, to) })
	if errors.Is(err, errNoRenameNew) {
		return renameOntoNew(parent, name, to, noStep)
	}
	return err
}

// renameOntoNew makes the folder to in parent, which fails with EEXIST when
// anything is there, and renames the folder name onto it. A Unix rename onto a
// folder replaces only an empty one, and only by a folder.
//
// When the rename fails, the folder made is removed, and one that took its name
// is not. between runs once the folder is made and before the rename.
func renameOntoNew(parent int, name, to string, between func()) error {
	if err := makeFolderAt(parent, to); err != nil {
		return fmt.Errorf("make the folder to rename onto: %w", err)
	}
	// Held open, so that no other folder has its device and inode meanwhile. A
	// folder swapped in between the mkdir and this open is taken for the one
	// made. Only a removal needs it, so the rename is tried without it too.
	made, openErr := openFolderAt(parent, to)
	if openErr == nil {
		defer made.Close()
	}
	between()
	err := uninterrupted(func() error { return unix.Renameat(parent, name, parent, to) })
	if err == nil {
		return nil
	}
	err = fmt.Errorf("rename onto the folder made for it: %w", err)
	if openErr != nil {
		return errors.Join(err, fmt.Errorf("open the folder made for it, which is not removed: %w", openErr))
	}
	return errors.Join(err, removeMade(parent, to, made))
}

// removeMade removes the empty folder name in parent if it is made, an open
// folder. Another that has the name stays, and is an error matching
// fs.ErrExist. None there is no error. A swap after the check is what
// RemoveFolder says.
func removeMade(parent int, name string, made *os.File) error {
	opened, err := statFile(int(made.Fd()))
	if err != nil {
		return fmt.Errorf("look at the folder made for it: %w", err)
	}
	named, err := statFileAt(parent, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look at the folder made for it: %w", err)
	}
	if !sameFolder(named, opened) {
		return fmt.Errorf("another took the name of the folder made for it: %w", fs.ErrExist)
	}
	if err := removeFolderAt(parent, name); err != nil {
		return fmt.Errorf("remove the folder made for it: %w", err)
	}
	return nil
}

// removeFileAt removes the file or link name in parent. A folder there is
// EISDIR or EPERM.
func removeFileAt(parent int, name string) error {
	return uninterrupted(func() error { return unix.Unlinkat(parent, name, 0) })
}

// removeFolderAt removes the empty folder name in parent. A file or link there
// is ENOTDIR.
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

// clearInherited takes from a folder just made the setgid bit that Linux copies
// from the folder it is in. Any other mode, or another account's folder, stays
// for checkPrivateFile to refuse.
func clearInherited(folder *os.File) error {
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

// checkPrivateFile refuses an open folder of another account, or whose mode
// lets one in. It also refuses one that has an access control list, or whose
// list cannot be read.
func checkPrivateFile(folder *os.File) error {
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

// TryLock takes the lock of file, exclusive or shared, and reports whether it
// could. Another open file, in this process or another, can hold one that
// excludes it. Closing file gives it back.
func TryLock(file *os.File, exclusive bool) (bool, error) {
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

// Unlock gives back the lock of file.
func Unlock(file *os.File) error {
	return unix.Flock(int(file.Fd()), unix.LOCK_UN)
}
