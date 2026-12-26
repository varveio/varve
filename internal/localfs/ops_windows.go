// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/varveio/swath/reader/listing"
	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/fileuri"
)

type nativeOperations struct{}

func (nativeOperations) openRoot(ctx context.Context, path string) (directory, error) {
	return OpenDirectory(ctx, path)
}

func (nativeOperations) stat(dir directory) (fileMetadata, error) {
	return statFile(int(dir.Fd()))
}

func (nativeOperations) statAt(parent directory, name string) (fileMetadata, error) {
	return statFileAt(int(parent.Fd()), name)
}

// directoryPath is path cleaned for Swath's opens. A UNC anchor that does
// not name an ordinary server and share, such as the WebDAV path
// \\host@SSL\share, is refused with ERROR_INVALID_NAME before any open
// can reach the network.
func directoryPath(path string) (string, error) {
	path = filepath.Clean(path)
	if volume := filepath.VolumeName(path); strings.HasPrefix(volume, `\\`) {
		server, share, _ := strings.Cut(volume[2:], `\`)
		if !fileuri.ValidUNC(server, share) {
			return "", windows.ERROR_INVALID_NAME
		}
	}
	return path, nil
}

// openDirectoryFile opens a registration path without following reparse points.
func openDirectoryFile(path string) (*os.File, error) {
	return OpenDirectory(context.Background(), path)
}

const windowsShare = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

func checkedDirectory(handle windows.Handle, name string) (*os.File, error) {
	metadata, err := statFile(int(handle))
	if err == nil {
		switch metadata.Mode {
		case modeDirectory:
			return os.NewFile(uintptr(handle), name), nil
		case modeSymlink:
			err = errReparsePoint
		default:
			err = windows.ERROR_DIRECTORY
		}
	}
	windows.CloseHandle(handle)
	return nil, err
}

func openSearchAt(parent int, name string) (*os.File, error) {
	return openDirectoryAt(parent, name, windows.FILE_TRAVERSE)
}

func openDirectoryAt(parent int, name string, access uint32) (*os.File, error) {
	handle, err := openRelative(parent, name, access, windows.FILE_OPEN, 0)
	if err != nil {
		return nil, err
	}
	return checkedDirectory(handle, name)
}

// validComponent excludes separators, parent navigation, device names and
// alternate data streams before a name reaches the NT relative namespace.
func validComponent(name string) bool {
	return filepath.IsLocal(name) && name != "." && name != ".." && !strings.ContainsAny(name, `/\:`)
}

func openRelative(parent int, name string, access, disposition, options uint32) (windows.Handle, error) {
	return openRelativeFollowing(parent, name, access, disposition, options|windows.FILE_OPEN_REPARSE_POINT)
}

// openRelativeFollowing opens name in parent as options say, following a
// reparse point unless they hold FILE_OPEN_REPARSE_POINT.
func openRelativeFollowing(parent int, name string, access, disposition, options uint32) (windows.Handle, error) {
	handle, err := openRelativeStatus(parent, name, access, disposition, options)
	return handle, windowsError(err)
}

func openRelativeStatus(parent int, name string, access, disposition, options uint32) (windows.Handle, error) {
	if !validComponent(name) {
		return 0, windows.ERROR_INVALID_NAME
	}
	component, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	attributes := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(parent),
		ObjectName:    component,
		Attributes:    windows.OBJ_CASE_INSENSITIVE,
	}
	attributes.Length = uint32(unsafe.Sizeof(attributes))

	var handle windows.Handle
	err = windows.NtCreateFile(&handle, access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES, &attributes,
		&windows.IO_STATUS_BLOCK{}, nil, windows.FILE_ATTRIBUTE_NORMAL, windowsShare, disposition,
		options|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return handle, err
}

func windowsError(err error) error {
	var status windows.NTStatus
	switch {
	case errors.Is(err, windows.STATUS_NOT_A_DIRECTORY), errors.Is(err, windows.STATUS_FILE_IS_A_DIRECTORY):
		return windows.ERROR_DIRECTORY
	case errors.As(err, &status):
		return status.Errno()
	default:
		return err
	}
}

func openFileAt(parent int, name string) (*os.File, error) {
	handle, err := openRelative(parent, name, windows.FILE_GENERIC_READ, windows.FILE_OPEN, 0)
	if err != nil {
		return nil, err
	}
	return checkedRegularFile(handle, name)
}

func openMemberFileAt(parent int, name string) (*os.File, error) {
	handle, err := openMemberHandle(parent, name, windows.FILE_GENERIC_READ)
	if err != nil {
		return nil, err
	}
	return checkedRegularFile(handle, name)
}

func openMemberFileRWAt(parent int, name string) (*os.File, error) {
	handle, err := openMemberHandle(parent, name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE)
	if err != nil {
		return nil, err
	}
	return checkedRegularFile(handle, name)
}

func openMemberDirectoryAt(parent int, name string) (*os.File, error) {
	handle, err := openMemberHandleWith(parent, name, windows.FILE_TRAVERSE, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	return checkedDirectory(handle, name)
}

// openMemberHandle treats an unlinked member as absent even while another
// handle keeps its deletion pending. DOS error conversion loses this
// distinction by turning STATUS_DELETE_PENDING into ERROR_ACCESS_DENIED.
func openMemberHandle(parent int, name string, access uint32) (windows.Handle, error) {
	return openMemberHandleWith(parent, name, access, 0)
}

func openMemberHandleWith(parent int, name string, access, options uint32) (windows.Handle, error) {
	handle, err := openRelativeStatus(parent, name, access, windows.FILE_OPEN, options|windows.FILE_OPEN_REPARSE_POINT)
	if errors.Is(err, windows.STATUS_DELETE_PENDING) {
		return 0, os.ErrNotExist
	}
	return handle, windowsError(err)
}

// namesNoFile reports whether err refuses a name that no file can have, such as
// one that is too long or contains a disallowed character.
func namesNoFile(err error) bool {
	for _, refusal := range []error{windows.ERROR_INVALID_NAME, windows.ERROR_BAD_PATHNAME, windows.ERROR_FILENAME_EXCED_RANGE, windows.STATUS_OBJECT_NAME_INVALID} {
		if errors.Is(err, refusal) {
			return true
		}
	}
	return false
}

func checkedRegularFile(handle windows.Handle, name string) (*os.File, error) {
	metadata, err := statFile(int(handle))
	if err == nil && metadata.Mode == modeRegular {
		return os.NewFile(uintptr(handle), name), nil
	}
	windows.CloseHandle(handle)
	if err != nil {
		return nil, err
	}
	return nil, ErrNotRegularFile
}

// syncDirectoryAt does nothing: Windows syncs no directory through a
// traversal handle, and has no mount lookup for a marker write to reach
// it.
func syncDirectoryAt(int) error {
	return nil
}

// renameHandle renames the file handle refers to, which must have been
// opened with DELETE access, to name, a UTF-16 name without its trailing
// zero in parent, replacing a file there only when replace holds
// FILE_RENAME_REPLACE_IF_EXISTS.
func renameHandle(handle windows.Handle, parent int, name []uint16, replace uint32) error {
	// FILE_RENAME_INFORMATION ends with the variable-length UTF-16 name.
	type renameInformation struct {
		replace    uint32
		root       windows.Handle
		nameLength uint32
		name       uint16
	}
	var layout renameInformation
	size := int(unsafe.Offsetof(layout.name)) + 2*len(name)
	buffer := make([]byte, max(size, int(unsafe.Sizeof(layout))))
	info := (*renameInformation)(unsafe.Pointer(&buffer[0]))
	info.replace = replace
	info.root = windows.Handle(parent)
	info.nameLength = uint32(2 * len(name))
	copy(unsafe.Slice(&info.name, len(name)), name)
	return windowsError(windows.NtSetInformationFile(handle, &windows.IO_STATUS_BLOCK{}, &buffer[0], uint32(len(buffer)), windows.FileRenameInformation))
}

// deleteHandle deletes the file handle refers to, which must have been
// opened with DELETE access, when its last handle closes.
func deleteHandle(handle windows.Handle) error {
	deleteFile := byte(1)
	return windowsError(windows.NtSetInformationFile(handle, &windows.IO_STATUS_BLOCK{}, &deleteFile, 1, windows.FileDispositionInformation))
}

func statFile(fd int) (fileMetadata, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(fd), &info); err != nil {
		return fileMetadata{}, err
	}

	mode := modeRegular
	switch {
	case info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0:
		mode = modeSymlink
	case info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0:
		mode = modeDirectory
	}

	// Use the live reader's identity while retaining the marker's mode policy.
	identity := windowsFileMetadata(info)
	return fileMetadata{Mode: mode, Device: identity.Device, Inode: identity.Inode}, nil
}

func statFileAt(parent int, name string) (fileMetadata, error) {
	handle, err := openRelative(parent, name, 0, windows.FILE_OPEN, 0)
	if err != nil {
		return fileMetadata{}, err
	}
	defer windows.CloseHandle(handle)
	return statFile(int(handle))
}

func isGone(err error) bool {
	return errors.Is(err, os.ErrNotExist) || isNotDirectory(err)
}

// isNotDirectory reports an open that met an entry other than a directory.
// Swath's opens report one as listing.ErrNotDirectory, and a reparse point
// they refused as listing.ErrLink beside it, which is not this.
func isNotDirectory(err error) bool {
	return errors.Is(err, windows.ERROR_DIRECTORY) ||
		errors.Is(err, listing.ErrNotDirectory) && !errors.Is(err, listing.ErrLink)
}

var errReparsePoint = errors.New("selected path is a reparse point")

func isSymlink(err error) bool {
	return errors.Is(err, errReparsePoint)
}
