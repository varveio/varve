// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"encoding/binary"
	"errors"
)

// The layout of struct kauth_filesec, of macOS's <sys/kauth.h>: a magic number
// of 4 bytes, the owner and the group of 16 each, then the access control
// list, whose number of entries and flags are 4 each.
const (
	fileSecMagic   = 0x012cc16d // KAUTH_FILESEC_MAGIC
	fileSecNoList  = 0xffffffff // KAUTH_FILESEC_NOACL
	fileSecEntries = 36
	fileSecHeader  = 44
)

var errAccessListAnswer = errors.New("the system's answer about the access control list cannot be read")

// listsAccess reads what macOS answers to a request for
// ATTR_CMN_EXTENDED_SECURITY alone, and reports whether the access control
// list has an entry. The answer is its length, an attrreference_t whose offset
// counts from the reference itself, then, unless the reference is empty, a
// struct kauth_filesec. It is here, and not with the request, so that its test
// runs on every system.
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
