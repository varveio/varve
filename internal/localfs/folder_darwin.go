// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Constants from macOS <sys/kauth.h>.
const (
	accessEntrySize = 24  // struct kauth_ace: who 16, flags 4, rights 4
	maxAccessList   = 128 // KAUTH_ACL_MAX_ENTRIES
	accessListPad   = 16  // alignment headroom for fgetattrlist output
)

// hasAccessList reports whether file has an access control list with at least
// one entry. Volumes without ACL support report no list.
func hasAccessList(file *os.File) (bool, error) {
	attributes := unix.Attrlist{Bitmapcount: attrBitMapCount, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	var buffer [4 + 8 + accessListPad + fileSecHeader + maxAccessList*accessEntrySize]byte
	_, _, errno := syscall.Syscall6(unix.SYS_FGETATTRLIST, file.Fd(), uintptr(unsafe.Pointer(&attributes)),
		uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), 0, 0)
	runtime.KeepAlive(file)
	if errno != 0 {
		return false, errno
	}
	return listsAccess(buffer[:])
}
