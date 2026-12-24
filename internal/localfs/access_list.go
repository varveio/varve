// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"encoding/binary"
	"errors"
)

// The layout of struct kauth_filesec, of macOS's <sys/kauth.h>. A magic number
// of 4 bytes, then the owner and the group of 16 each. Then the access control
// list, whose number of entries and flags are 4 each.
const (
	fileSecMagic   = 0x012cc16d // KAUTH_FILESEC_MAGIC
	fileSecNoList  = 0xffffffff // KAUTH_FILESEC_NOACL
	fileSecEntries = 36
	fileSecHeader  = 44
)

var errAccessListAnswer = errors.New("the system's answer about the access control list cannot be read")

// listsAccess reports whether the access control list has an entry in answer,
// what macOS gives for ATTR_CMN_EXTENDED_SECURITY alone. That is its length, an
// attrreference_t whose offset counts from itself, and a struct kauth_filesec
// unless the reference is empty. It is built on every system for its test.
func listsAccess(answer []byte) (bool, error) {
	if len(answer) < 12 {
		return false, errAccessListAnswer
	}
	total := binary.NativeEndian.Uint32(answer[0:4])
	offset := int32(binary.NativeEndian.Uint32(answer[4:8]))
	length := binary.NativeEndian.Uint32(answer[8:12])
	if total < 12 || uint64(total) > uint64(len(answer)) {
		return false, errAccessListAnswer
	}
	if length == 0 {
		return false, nil
	}
	start := 4 + int64(offset)
	if offset < 8 || length < fileSecHeader || start+int64(length) > int64(total) {
		return false, errAccessListAnswer
	}
	security := answer[start:]
	if binary.NativeEndian.Uint32(security[0:4]) != fileSecMagic {
		return false, errAccessListAnswer
	}
	entries := binary.NativeEndian.Uint32(security[fileSecEntries:])
	return entries != 0 && entries != fileSecNoList, nil
}
