// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package localfs

import (
	"encoding/binary"
	"errors"
)

// Layout of struct kauth_filesec from macOS <sys/kauth.h>: 4-byte magic,
// 16-byte owner UUID, 16-byte group UUID, then 4-byte entry count and 4-byte
// flags.
const (
	fileSecMagic   = 0x012cc16d // KAUTH_FILESEC_MAGIC
	fileSecNoList  = 0xffffffff // KAUTH_FILESEC_NOACL
	fileSecEntries = 36
	fileSecHeader  = 44
)

var errAccessListAnswer = errors.New("the system's answer about the access control list cannot be read")

// listsAccess reports whether the ATTR_CMN_EXTENDED_SECURITY response from
// fgetattrlist contains at least one ACL entry.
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
