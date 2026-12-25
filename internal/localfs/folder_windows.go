// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// nameTaken wraps errors that indicate an existing entry of the opposite kind
// so they match fs.ErrExist.
func nameTaken(err error) error {
	if errors.Is(err, syscall.EISDIR) || errors.Is(err, windows.ERROR_DIRECTORY) {
		return fmt.Errorf("%w: %w", fs.ErrExist, err)
	}
	return err
}

// beingRemoved reports whether err may result from a concurrent deletion whose
// STATUS_DELETE_PENDING was mapped to ERROR_ACCESS_DENIED.
func beingRemoved(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

// leavingAt reports whether name in parent (or parent itself for "") is deleted
// or marked for deletion.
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

type fileStandardInfo struct {
	allocationSize, endOfFile int64
	numberOfLinks             uint32
	deletePending, directory  bool
}

func (is fileStandardInfo) removed() bool {
	return is.deletePending || is.numberOfLinks == 0
}

func standardInfo(handle int) (fileStandardInfo, error) {
	var is fileStandardInfo
	err := windows.GetFileInformationByHandleEx(windows.Handle(handle), windows.FileStandardInfo, (*byte)(unsafe.Pointer(&is)), uint32(unsafe.Sizeof(is)))
	return is, err
}

// reopenAt opens a fresh read handle for folder using an empty relative name.
func reopenAt(folder int) (*os.File, error) {
	handle, err := createAt(folder, "", nil, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), "."), nil
}

func syncFolderAt(int) error { return nil }

// openFolderAt opens the folder name in parent for reading without following
// reparse points. A delete-pending folder is reported as fs.ErrNotExist.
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

func entriesOf(folder *os.File) ([]fs.DirEntry, error) { return folder.ReadDir(-1) }

func makeFolderAt(parent int, name string) error { return makeWithAccess(parent, name, nil) }

func createMemberAt(parent int, name string) (*os.File, error) {
	handle, err := openRelative(parent, name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), name), nil
}

func replaceAt(parent int, name, to string) error {
	return renameAt(parent, name, to, false, windows.FILE_RENAME_REPLACE_IF_EXISTS)
}

// makePrivateAt creates folder name in parent with a protected DACL granting
// full control only to the current account.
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

// clearInherited is a no-op because makePrivateAt sets a protected DACL.
func clearInherited(*os.File) error { return nil }

// checkPrivateFile verifies that folder grants access only to the current
// account.
func checkPrivateFile(folder *os.File) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("identify the current account: %w", err)
	}
	return CheckWindowsOwnerOnly(folder, user.User.Sid, "the folder", true)
}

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

// renameFolderAt renames folder name to to in parent without replacing an
// existing entry. Non-folders fail with ERROR_DIRECTORY.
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

// removeFileAt removes the file, symlink, or junction name in parent.
func removeFileAt(parent int, name string) error { return removeAt(parent, name, false) }

// removeFolderAt removes the empty folder name in parent.
func removeFolderAt(parent int, name string) error { return removeAt(parent, name, true) }

func removeAt(parent int, name string, folder bool) error {
	handle, err := openToRemove(parent, name, folder)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)

	// Unlink the name immediately even when another handle is open or the
	// entry is read-only, matching Unix semantics.
	how := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	err = windows.NtSetInformationFile(handle, &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&how)), uint32(unsafe.Sizeof(how)), windows.FileDispositionInformationEx)
	for _, unknown := range []error{windows.STATUS_INVALID_INFO_CLASS, windows.STATUS_INVALID_PARAMETER, windows.STATUS_NOT_SUPPORTED} {
		// Older Windows builds or filesystems such as FAT32.
		if errors.Is(err, unknown) {
			return deleteHandle(handle)
		}
	}
	return windowsError(err)
}

// openToRemove opens name in parent without following reparse points so it can
// be renamed or deleted. A type mismatch fails with ERROR_DIRECTORY.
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

// TryLock acquires an exclusive or shared advisory lock on file without
// blocking, reporting whether the lock was obtained. Closing file releases it.
func TryLock(file *os.File, exclusive bool) (bool, error) {
	defer runtime.KeepAlive(file)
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

// Unlock releases the advisory lock held on file.
func Unlock(file *os.File) error {
	defer runtime.KeepAlive(file)
	return windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &windows.Overlapped{})
}
