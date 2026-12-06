// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
	"golang.org/x/text/unicode/norm"
)

// diskSpelling asks the folder for the name it stores for component, with
// getattrlistat(2) and ATTR_CMN_NAME, without following a link: one call,
// whatever the folder holds, and no second spelling has to resolve. The
// answer is kept only when it names the entry the look checked and equals
// component under case and canonical-equivalence folding, so a hard link's
// other name, or an entry renamed meanwhile, never replaces it.
func (nativeLook) diskSpelling(_ context.Context, folder directory, component string, info fileMetadata) string {
	name, err := storedNameAt(int(folder.Fd()), component)
	if err != nil || name == component || !sameUnderFolding(name, component) {
		return component
	}
	found, err := statFileAt(int(folder.Fd()), name)
	if err != nil || !sameEntry(info, found) {
		return component
	}

	return name
}

// names lists a folder the look holds open for search only, by opening it
// again for reading, which needs permission to list it.
func (nativeLook) names(folder directory) ([]string, error) {
	listing, err := openDirectoryAt(int(folder.Fd()), ".")
	if err != nil {
		return nil, err
	}
	defer listing.Close()

	return listing.Readdirnames(-1)
}

// sameUnderFolding reports whether two names differ at most in case and in
// Unicode normalization, the differences a default APFS volume ignores.
func sameUnderFolding(left, right string) bool {
	return strings.EqualFold(norm.NFC.String(left), norm.NFC.String(right))
}

// attrBitMapCount is ATTR_BIT_MAP_COUNT of <sys/attr.h>.
const attrBitMapCount = 5

// storedNameAt is the name the folder fd stores for the entry name, by
// getattrlistat(fd, name, ATTR_CMN_NAME, FSOPT_NOFOLLOW).
func storedNameAt(fd int, name string) (string, error) {
	path, err := unix.BytePtrFromString(name)
	if err != nil {
		return "", err
	}
	attributes := unix.Attrlist{Bitmapcount: attrBitMapCount, Commonattr: unix.ATTR_CMN_NAME}
	var buffer [4 + 8 + 1024]byte
	_, _, errno := syscall.Syscall6(unix.SYS_GETATTRLISTAT, uintptr(fd), uintptr(unsafe.Pointer(path)),
		uintptr(unsafe.Pointer(&attributes)), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), unix.FSOPT_NOFOLLOW)
	if errno != 0 {
		return "", errno
	}

	// The buffer holds its length, then an attrreference_t whose offset
	// counts from the reference itself, then the name with its NUL.
	total := binary.NativeEndian.Uint32(buffer[0:4])
	offset := int32(binary.NativeEndian.Uint32(buffer[4:8]))
	length := binary.NativeEndian.Uint32(buffer[8:12])
	start := 4 + int(offset)
	end := start + int(length)
	if total > uint32(len(buffer)) || offset < 8 || length == 0 || end > int(total) {
		return "", syscall.EINVAL
	}
	stored, _, _ := bytes.Cut(buffer[start:end], []byte{0})

	return string(stored), nil
}
