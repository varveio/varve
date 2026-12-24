// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// nameTaken is err, the failure to make a new name, and matches fs.ErrExist
// when a name of the other kind is there. Windows then says that a file is a
// directory, or that a folder is not one, and not that the name is taken.
func nameTaken(err error) error {
	if errors.Is(err, syscall.EISDIR) || errors.Is(err, windows.ERROR_DIRECTORY) {
		return fmt.Errorf("%w: %w", fs.ErrExist, err)
	}
	return err
}

// beingRemoved reports whether err can come of another removal under way. A
// removal marks the file through a handle, and the name goes when that
// closes. An open in between fails with STATUS_DELETE_PENDING, which Go
// gives as ERROR_ACCESS_DENIED, as it does a lack of permission.
func beingRemoved(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

// leavingAt reports whether name in parent is marked for removal, or gone.
// So is every name in a parent that is itself removed and still held, where
// Windows refuses each as if permission were missing. "" is parent alone.
func leavingAt(parent int, name string) bool {
	if is, err := standardInfo(parent); err == nil && is.removed() {
		return true
	}
	if name == "" {
		return false
	}
	handle, err := openMemberHandle(parent, name, 0)
	if err == nil {
		windows.CloseHandle(handle)
	}
	return errors.Is(err, fs.ErrNotExist)
}

// fileStandardInfo is FILE_STANDARD_INFO.
type fileStandardInfo struct {
	allocationSize, endOfFile int64
	numberOfLinks             uint32
	deletePending, directory  bool
}

// removed reports whether the file was removed: it is marked for that, or
// the removal took its last name already.
func (is fileStandardInfo) removed() bool {
	return is.deletePending || is.numberOfLinks == 0
}

func standardInfo(handle int) (fileStandardInfo, error) {
	var is fileStandardInfo
	err := windows.GetFileInformationByHandleEx(windows.Handle(handle), windows.FileStandardInfo, (*byte)(unsafe.Pointer(&is)), uint32(unsafe.Sizeof(is)))
	return is, err
}

// reopenAt opens the open folder again to read it: an empty name in it is the
// folder itself.
func reopenAt(folder int) (*os.File, error) {
	handle, err := createAt(folder, "", nil, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), "."), nil
}

// openFolderAt opens the folder name in parent to read it, in one call that
// opens a link itself, which is then refused by what the handle says. One that
// is being removed is absent.
func openFolderAt(parent int, name string) (*os.File, error) {
	handle, err := openRelativeStatus(parent, name, windows.FILE_GENERIC_READ, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT)
	if errors.Is(err, windows.STATUS_DELETE_PENDING) {
		return nil, fs.ErrNotExist
	}
	if err != nil {
		return nil, windowsError(err)
	}
	return checkedDirectory(handle, name)
}

// lookAt is what name in parent is, itself.
func lookAt(parent int, name string) (fs.FileInfo, error) {
	handle, err := openMemberHandle(parent, name, 0)
	if err != nil {
		return nil, err
	}
	opened := os.NewFile(uintptr(handle), name)
	info, err := opened.Stat()
	if err := errors.Join(err, opened.Close()); err != nil {
		return nil, err
	}
	return info, nil
}

// entriesOf are the names in the open folder. The listing tells what each is.
func entriesOf(folder *os.File) ([]fs.DirEntry, error) { return folder.ReadDir(-1) }

// makeFolderAt makes the folder name in parent, with the access that it
// inherits.
func makeFolderAt(parent int, name string) error { return makeWithAccess(parent, name, nil) }

// createMemberAt makes the file name in parent, and opens it.
func createMemberAt(parent int, name string) (*os.File, error) {
	handle, err := openRelative(parent, name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), name), nil
}

// replaceAt gives the file name in parent the name to there, which replaces a
// file.
func replaceAt(parent int, name, to string) error {
	return renameAt(parent, name, to, false, windows.FILE_RENAME_REPLACE_IF_EXISTS)
}

// makePrivateAt makes the folder name in parent. Its access list has one
// entry and inherits none: full access for this process's account, which
// what is made in the folder inherits. checkPrivateFile says whether the
// disk kept it.
func makePrivateAt(parent int, name string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("identify the current account: %w", err)
	}
	account := user.User.Sid.String()
	access, err := windows.SecurityDescriptorFromString("O:" + account + "D:P(A;OICI;FA;;;" + account + ")")
	if err != nil {
		return fmt.Errorf("prepare the folder's access: %w", err)
	}
	return makeWithAccess(parent, name, access)
}

// makeWithAccess makes the folder name in parent, with access, or, for nil,
// what it inherits.
func makeWithAccess(parent int, name string, access *windows.SECURITY_DESCRIPTOR) error {
	if !validComponent(name) {
		return windows.ERROR_INVALID_NAME
	}
	handle, err := createAt(parent, name, access, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT)
	if err != nil {
		return err
	}
	return windows.CloseHandle(handle)
}

// createAt opens or makes name in parent as disposition and options say, to
// read it.
func createAt(parent int, name string, access *windows.SECURITY_DESCRIPTOR, disposition, options uint32) (windows.Handle, error) {
	component, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	attributes := windows.OBJECT_ATTRIBUTES{
		RootDirectory:      windows.Handle(parent),
		ObjectName:         component,
		Attributes:         windows.OBJ_CASE_INSENSITIVE,
		SecurityDescriptor: access,
	}
	attributes.Length = uint32(unsafe.Sizeof(attributes))

	var handle windows.Handle
	err = windows.NtCreateFile(&handle, windows.FILE_GENERIC_READ, &attributes, &windows.IO_STATUS_BLOCK{},
		nil, windows.FILE_ATTRIBUTE_NORMAL, windowsShare, disposition, options|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return handle, windowsError(err)
}

// clearInherited does nothing: a folder that makePrivateAt made inherits
// nothing.
func clearInherited(*os.File) error { return nil }

// checkPrivateFile refuses an open folder whose access is not the one that
// makePrivateAt gives.
func checkPrivateFile(folder *os.File) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("identify the current account: %w", err)
	}
	return CheckWindowsOwnerOnly(folder, user.User.Sid, "the folder", true)
}

// publishAt gives the file from in the folder fromHandle the name to in the
// folder toHandle, without replacing a file there.
func publishAt(fromHandle int, from string, toHandle int, to string) error {
	if !validComponent(to) {
		return windows.ERROR_INVALID_NAME
	}
	encoded, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	file, err := openRelative(fromHandle, from, windows.DELETE, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(file)
	return renameHandle(file, toHandle, encoded[:len(encoded)-1], 0)
}

// renameFolderAt gives the folder name in parent the name to there, without
// replacing anything. It fails with ERROR_DIRECTORY when name is no folder.
func renameFolderAt(parent int, name, to string) error {
	return renameAt(parent, name, to, true, 0)
}

func renameAt(parent int, name, to string, folder bool, replace uint32) error {
	if !validComponent(to) {
		return windows.ERROR_INVALID_NAME
	}
	encoded, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	handle, err := openToRemove(parent, name, folder)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	return renameHandle(handle, parent, encoded[:len(encoded)-1], replace)
}

// removeFileAt removes the file or link name in parent, a junction among
// them. It fails with ERROR_DIRECTORY when a folder is there.
func removeFileAt(parent int, name string) error { return removeAt(parent, name, false) }

// removeFolderAt removes the empty folder name in parent. It fails with
// ERROR_DIRECTORY when a file or link is there.
func removeFolderAt(parent int, name string) error { return removeAt(parent, name, true) }

func removeAt(parent int, name string, folder bool) error {
	handle, err := openToRemove(parent, name, folder)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)

	// The name goes at once, whoever holds the file open, and a read-only
	// file is no exception: as on Unix.
	how := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	err = windows.NtSetInformationFile(handle, &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&how)), uint32(unsafe.Sizeof(how)), windows.FileDispositionInformationEx)
	for _, unknown := range []error{windows.STATUS_INVALID_INFO_CLASS, windows.STATUS_INVALID_PARAMETER, windows.STATUS_NOT_SUPPORTED} {
		// An older system, or a disk such as FAT32.
		if errors.Is(err, unknown) {
			return deleteHandle(handle)
		}
	}
	return windowsError(err)
}

// openToRemove opens name in parent, itself and not what a link there leads
// to, so that it can be renamed or removed through the handle. It fails with
// ERROR_DIRECTORY unless that is a folder, or, without folder, anything else.
func openToRemove(parent int, name string, folder bool) (windows.Handle, error) {
	handle, err := openRelative(parent, name, windows.DELETE, windows.FILE_OPEN, 0)
	if err != nil {
		return 0, err
	}
	is, err := statFile(int(handle))
	if err == nil && (is.Mode == modeDirectory) != folder {
		err = windows.ERROR_DIRECTORY
	}
	if err != nil {
		windows.CloseHandle(handle)
		return 0, err
	}
	return handle, nil
}

// TryLock takes the lock of file, an open lock file, exclusive or shared,
// and reports whether it could. Another open file, in this process or
// another, can hold one that excludes it. Closing file gives it back.
func TryLock(file *os.File, exclusive bool) (bool, error) {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	err := windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

// Unlock gives back the lock of file.
func Unlock(file *os.File) error {
	return windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &windows.Overlapped{})
}
