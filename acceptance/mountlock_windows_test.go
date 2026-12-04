// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func lockMount(temp string, exclusive, initialize bool) (*os.File, error) {
	serial, err := mountVolumeSerial(temp)
	if err != nil {
		return nil, fmt.Errorf("identify test volume at %q: %w", temp, err)
	}

	programData, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return nil, fmt.Errorf("locate the ProgramData mount lock directory: %w", err)
	}
	dir := filepath.Join(programData, mountLockDirectory)
	path := filepath.Join(dir, fmt.Sprintf("%x.lock", serial))
	f, err := openMountLock(dir, path, initialize)
	if err != nil {
		return nil, fmt.Errorf("open mount lock %q: %w", path, err)
	}

	var flags uint32
	if exclusive {
		flags = windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	var offset windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &offset); err != nil {
		return nil, errors.Join(fmt.Errorf("lock mount file %q: %w", path, err), f.Close())
	}
	return f, nil
}

func mountVolumeSerial(temp string) (uint32, error) {
	name, err := windows.UTF16PtrFromString(temp)
	if err != nil {
		return 0, err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, err
	}

	var serial uint32
	err = windows.GetVolumeInformationByHandle(handle, nil, 0, &serial, nil, nil, nil, 0)
	return serial, errors.Join(err, windows.CloseHandle(handle))
}

func openMountLock(dir, path string, initialize bool) (lock *os.File, err error) {
	dirName, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, err
	}

	disposition := uint32(windows.OPEN_EXISTING)
	if initialize {
		if err := createMountLockDirectory(dirName); err != nil {
			return nil, err
		}
		disposition = windows.OPEN_ALWAYS
	}

	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	const flags = windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT
	dirHandle, err := windows.CreateFile(dirName, windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := windows.CloseHandle(dirHandle); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close lock directory: %w", closeErr))
			if lock != nil {
				err = errors.Join(err, lock.Close())
				lock = nil
			}
		}
	}()

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(dirHandle, &info); err != nil {
		return nil, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY {
		return nil, errors.New("expected a directory without a reparse point")
	}

	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, share, nil, disposition, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(handle), path)
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	kind, err := windows.GetFileType(handle)
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	if kind != windows.FILE_TYPE_DISK || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return nil, errors.Join(errors.New("expected a regular file without a reparse point"), f.Close())
	}
	return f, nil
}

func createMountLockDirectory(dirName *uint16) error {
	// Authenticated users can list and add files. Lock files inherit
	// read/write access without granting other users delete access.
	const acl = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;;0x1200ab;;;AU)(A;OIIO;GRGW;;;AU)"
	sd, err := windows.SecurityDescriptorFromString(acl)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(dirName, &sa); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}

	return nil
}
