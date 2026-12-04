// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"os"

	"github.com/varveio/swath/reader/listing"
	"golang.org/x/sys/windows"
)

type liveLook struct {
	nativeLook
}

func (liveLook) openSearch(parent directory, name string) (directory, error) {
	handle, err := openRelative(int(parent.Fd()), name, windows.FILE_TRAVERSE, windows.FILE_OPEN, windows.FILE_OPEN_NO_RECALL)
	if err != nil {
		return nil, err
	}

	info, err := liveFileMetadata(handle)
	if err == nil && info.Mode == modeDirectory {
		return os.NewFile(uintptr(handle), name), nil
	}
	windows.CloseHandle(handle)
	if err != nil {
		return nil, err
	}
	return nil, listing.ErrNotDirectory
}

func (liveLook) stat(dir directory) (fileMetadata, error) {
	return liveFileMetadata(windows.Handle(dir.Fd()))
}

func (liveLook) statAt(parent directory, name string) (fileMetadata, error) {
	handle, err := openRelative(int(parent.Fd()), name, 0, windows.FILE_OPEN, windows.FILE_OPEN_NO_RECALL)
	if err != nil {
		return fileMetadata{}, err
	}
	defer windows.CloseHandle(handle)

	return liveFileMetadata(handle)
}

func liveFileMetadata(handle windows.Handle) (fileMetadata, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return fileMetadata{}, err
	}

	return windowsFileMetadata(info), nil
}

func windowsFileMetadata(info windows.ByHandleFileInformation) fileMetadata {
	mode := modeRegular
	switch {
	case info.FileAttributes&cloudOrReparseAttributes != 0:
		mode = modeSymlink
	case info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0:
		mode = modeDirectory
	}
	return fileMetadata{
		Mode:   mode,
		Device: uint64(info.VolumeSerialNumber),
		Inode:  uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
		Size:   int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow),
	}
}

// Both offline attributes and reparse tags can describe provider-managed data.
const cloudOrReparseAttributes = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_OFFLINE |
	windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS
