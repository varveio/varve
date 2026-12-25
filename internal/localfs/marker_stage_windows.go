// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// stagedMarker is a complete, synced marker file held open under a
// temporary name in the directory it is published in. Its publication
// renames the file through the handle held open since it was created, so
// a file put at the temporary name meanwhile is never the one published.
type stagedMarker struct {
	// top is the directory the marker is published in.
	top int
	// name is the file's temporary name in top.
	name string
	// file is the marker file, held open with DELETE access.
	file *os.File
	// published records that the file has its marker's name.
	published bool
}

// stageMarker writes content to a new file with an unpredictable name in
// top, created exclusively, and syncs it. A file it cannot complete it
// removes.
func stageMarker(top int, content string, ops markerOps) (*stagedMarker, error) {
	name, err := temporaryMarkerName()
	if err != nil {
		return nil, err
	}
	// Marker files inherit the directory's Windows permissions.
	handle, err := openRelative(top, name, windows.FILE_GENERIC_WRITE|windows.DELETE, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	staged := &stagedMarker{top: top, name: name, file: os.NewFile(uintptr(handle), name)}

	_, err = io.WriteString(staged.file, content)
	if err == nil {
		err = ops.flushFile(staged.file)
	}
	if err != nil {
		staged.remove()
		return nil, err
	}

	return staged, nil
}

// path is the staged file's path relative to top.
func (staged *stagedMarker) path() string {
	return staged.name
}

// publish renames the file held open to name in top without replacing a
// file already there, which fails as fs.ErrExist.
func (staged *stagedMarker) publish(name string) error {
	if !validComponent(name) {
		return windows.ERROR_INVALID_NAME
	}
	encoded, err := windows.UTF16FromString(name)
	if err != nil {
		return err
	}
	if err := renameHandle(windows.Handle(staged.file.Fd()), staged.top, encoded[:len(encoded)-1], 0); err != nil {
		return err
	}
	staged.published = true

	return nil
}

// remove deletes the file held open unless it was published, and closes
// it.
func (staged *stagedMarker) remove() {
	if !staged.published {
		_ = deleteHandle(windows.Handle(staged.file.Fd()))
	}
	staged.file.Close()
}

// openMarkerForSync requests write access because FlushFileBuffers needs
// it. The relative open keeps the check and flush on one regular file.
func openMarkerForSync(parent int) (*os.File, error) {
	handle, err := openRelative(parent, MarkerName, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_OPEN, 0)
	if err != nil {
		return nil, err
	}
	metadata, err := statFile(int(handle))
	if err == nil && metadata.Mode == modeRegular {
		return os.NewFile(uintptr(handle), MarkerName), nil
	}
	windows.CloseHandle(handle)
	if err != nil {
		return nil, err
	}

	return nil, ErrNotRegularFile
}

func flushMarkerFile(file *os.File) error {
	if err := windows.FlushFileBuffers(windows.Handle(file.Fd())); err != nil {
		return &os.PathError{Op: "sync", Path: file.Name(), Err: err}
	}

	return nil
}

// flushPublishedMarker flushes file metadata after the held-handle rename,
// as well as data on retry. The traversal handle cannot do this.
func flushPublishedMarker(file *os.File, _ int, ops markerOps) error {
	return ops.flushFile(file)
}

func syncExistingMarker(file *os.File, parent int, ops markerOps) error {
	return ops.flushPublished(file, parent)
}
