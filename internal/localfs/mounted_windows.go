// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"encoding/binary"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/winhandle"
)

// openIdentifiedVolume opens the root of the volume mounted in the folder
// name in parent, as a path lookup crosses a mount on Unix. The directory
// the open reaches must be the root of volume, the one the folder's mount
// point names (mountedVolumeName), or the open fails with errReparsePoint.
func openIdentifiedVolume(parent int, name, volume string, access uint32) (*os.File, error) {
	handle, err := openRelativeFollowing(parent, name, access, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}

	reached, err := volumeRootName(handle)
	if err != nil {
		windows.CloseHandle(handle)
		return nil, err
	}
	if !strings.EqualFold(reached, volume) {
		windows.CloseHandle(handle)
		return nil, errReparsePoint
	}
	return checkedDirectory(handle, name)
}

// mountedVolumeName reads the reparse point of the folder name in parent
// and returns the volume it mounts, as \\?\Volume{GUID}\, or
// errReparsePoint for any other reparse point.
func mountedVolumeName(parent int, name string) (string, error) {
	handle, err := openRelative(parent, name, 0, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return "", errReparsePoint
	}
	defer windows.CloseHandle(handle)

	buffer := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var size uint32
	if err := windows.DeviceIoControl(handle, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &buffer[0], uint32(len(buffer)), &size, nil); err != nil {
		return "", errReparsePoint
	}
	target, ok := mountPointTarget(buffer[:size])
	if !ok {
		return "", errReparsePoint
	}
	guid, ok := strings.CutPrefix(target, `\??\Volume{`)
	if !ok || !strings.HasSuffix(guid, `}\`) || strings.ContainsAny(strings.TrimSuffix(guid, `}\`), `\{}`) {
		return "", errReparsePoint
	}
	return `\\?\Volume{` + guid, nil
}

// mountPointTarget is the substitute name of a mount point reparse buffer:
// the tag, two lengths, then the offsets and lengths of the substitute and
// print names in the path buffer that follows them. An empty substitute
// name is no target.
func mountPointTarget(data []byte) (string, bool) {
	const pathBuffer = 16
	if len(data) < pathBuffer || binary.LittleEndian.Uint32(data) != windows.IO_REPARSE_TAG_MOUNT_POINT {
		return "", false
	}
	offset := int(binary.LittleEndian.Uint16(data[8:]))
	length := int(binary.LittleEndian.Uint16(data[10:]))
	start := pathBuffer + offset
	if offset%2 != 0 || length%2 != 0 || length == 0 || start+length > len(data) {
		return "", false
	}
	return windows.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(&data[start])), length/2)), true
}

// volumeRootName is the GUID name of the volume whose root handle is, or an
// error when handle is not a volume's root.
func volumeRootName(handle windows.Handle) (string, error) {
	name, err := winhandle.FinalPath(handle, winhandle.VolumeNameGUID, winhandle.KeepPrefix)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(name, `\\?\Volume{`) || !strings.HasSuffix(name, `}\`) {
		return "", errReparsePoint
	}

	return name, nil
}
