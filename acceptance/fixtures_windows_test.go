// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"errors"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// makeHole marks file sparse and makes it size bytes long without writing,
// so that NTFS gives the hole no clusters. A file that is not sparse would
// have every cluster of its length.
func makeHole(file *os.File, size int64) error {
	const setSparse = 0x900c4 // FSCTL_SET_SPARSE
	var returned uint32
	if err := windows.DeviceIoControl(windows.Handle(file.Fd()), setSparse, nil, 0, nil, 0, &returned, nil); err != nil {
		return err
	}

	return file.Truncate(size)
}

// syncFilesystems does nothing: NTFS gives a file its clusters as it is
// written, and reports them at once.
func syncFilesystems() error {
	return nil
}

// denyReading adds to the folder at path an entry that denies the user of
// this process listing it and passing through it, as mode 000 does, and
// returns what takes the entry away. The owner of a folder can always
// change its entries, so the folder can be opened again.
func denyReading(path string) (func() error, error) {
	const (
		listDirectory = 0x1  // FILE_LIST_DIRECTORY
		traverse      = 0x20 // FILE_TRAVERSE
	)

	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	before, _, err := descriptor.DACL()
	if err != nil {
		return nil, err
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return nil, err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}

	denied, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: listDirectory | traverse,
		AccessMode:        windows.DENY_ACCESS,
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}}, before)
	if err != nil {
		return nil, err
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, denied, nil); err != nil {
		return nil, err
	}

	// The entries that the folder inherits are taken from its parent again,
	// unless the folder took none.
	inheritance := windows.SECURITY_INFORMATION(windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		inheritance = windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	return func() error {
		err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|inheritance, nil, nil, before, nil)
		runtime.KeepAlive(descriptor)
		return err
	}, nil
}

// holdFile opens the file at path and marks it for deletion, which NTFS
// does once the last handle to it is closed. Until then the file is listed
// in its folder, and every attempt to open it, even to read its attributes,
// is refused. It returns what closes the handle, and so deletes the file.
func holdFile(path string) (func() error, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	handle, err := windows.CreateFile(name, windows.DELETE|windows.SYNCHRONIZE, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}

	// FILE_DISPOSITION_INFO: one BOOLEAN, DeleteFile.
	disposition := struct{ deleteFile bool }{true}
	err = windows.SetFileInformationByHandle(handle, windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&disposition)), uint32(unsafe.Sizeof(disposition)))
	if err != nil {
		return nil, errors.Join(err, windows.CloseHandle(handle))
	}

	return func() error { return windows.CloseHandle(handle) }, nil
}
