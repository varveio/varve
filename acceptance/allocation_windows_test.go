// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"unsafe"

	"github.com/rogpeppe/go-internal/testscript"
	"golang.org/x/sys/windows"
)

// allocationTool is empty: allocated needs no program on Windows.
const allocationTool = ""

// measureAllocation sums the allocation size that Windows reports for each
// entry. For a small file that NTFS keeps in its file table, and that takes
// no cluster of its own, that size is a few bytes, which Varve counts too:
// see "Small files can differ from Windows' space figures" in the guide's
// known limits.
func measureAllocation(ts *testscript.TestScript, path string) (int64, error) {
	type fileID struct {
		volume uint32
		index  uint64
	}
	seen := make(map[fileID]struct{})
	var total int64
	err := filepath.WalkDir(ts.MkAbs(path), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		allocated, info, err := windowsAllocation(path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if !entry.IsDir() && info.NumberOfLinks > 1 {
			id := fileID{info.VolumeSerialNumber, uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)}
			if _, alreadyCounted := seen[id]; alreadyCounted {
				return nil
			}
			seen[id] = struct{}{}
		}
		total += allocated
		return nil
	})
	return total, err
}

func windowsAllocation(path string) (int64, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, info, err
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, info, err
	}
	defer windows.CloseHandle(handle)

	// FileStandardInfo returns native allocation bytes, including values
	// smaller than the block size exposed by MSYS du.
	var standard struct {
		allocation int64
		endOfFile  int64
		links      uint32
		deleted    uint8
		directory  uint8
		_          [2]byte
	}
	err = windows.GetFileInformationByHandleEx(handle, windows.FileStandardInfo,
		(*byte)(unsafe.Pointer(&standard)), uint32(unsafe.Sizeof(standard)))
	if err != nil {
		return 0, info, err
	}
	if standard.allocation < 0 {
		return 0, info, fmt.Errorf("invalid allocation size %d", standard.allocation)
	}
	if standard.links > 1 {
		err = windows.GetFileInformationByHandle(handle, &info)
	}
	return standard.allocation, info, err
}
