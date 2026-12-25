// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// stagedMarker is a complete, synced marker file held open in a private
// directory made for it at the top of a mount. The directory is the
// process's own and no one else may write it, so another user who may
// write the top cannot replace the file between its write and its
// publication; the publication moves the file out of the directory held
// open, wherever that directory now is.
type stagedMarker struct {
	// top is the directory the marker is published in.
	top int
	// name is the private directory's name in top.
	name string
	// directory is the private directory, held open.
	directory *os.File
	// file is the marker file written in it, held open.
	file *os.File
}

// errStagingNotPrivate reports a staging directory that another user may
// write, as on a filesystem without its own permissions mounted for every
// user to write.
var errStagingNotPrivate = errors.New("the marker's staging directory is writable by another user")

// errStagedMarkerReplaced reports a staged marker whose name no longer
// leads to the file written there.
var errStagedMarkerReplaced = errors.New("the staged marker was replaced before it was published")

// stageMarker writes content to a new marker file in a new private
// directory with an unpredictable name in top, both created exclusively,
// and syncs the file. Whatever it cannot complete it removes.
func stageMarker(top int, content string, ops markerOps) (*stagedMarker, error) {
	name, err := temporaryMarkerName()
	if err != nil {
		return nil, err
	}
	if err := unix.Mkdirat(top, name, 0o700); err != nil {
		return nil, err
	}
	directory, err := openDirectoryAt(top, name)
	if err != nil {
		// What has the name now is not known to be the directory made.
		return nil, err
	}
	staged := &stagedMarker{top: top, name: name, directory: directory}

	if err := requirePrivate(int(directory.Fd())); err != nil {
		staged.remove()
		return nil, err
	}
	file, err := createFileAt(int(directory.Fd()), MarkerName, markerPermissions)
	if err != nil {
		staged.remove()
		return nil, err
	}
	staged.file = file

	_, err = io.WriteString(file, content)
	if err == nil {
		err = ops.flushFile(file)
	}
	if err != nil {
		staged.remove()
		return nil, err
	}

	return staged, nil
}

// requirePrivate requires the directory fd to be the process's own and
// writable by no one else.
func requirePrivate(fd int) error {
	var value unix.Stat_t
	if err := unix.Fstat(fd, &value); err != nil {
		return err
	}
	if int(value.Uid) != os.Geteuid() || uint32(value.Mode)&0o022 != 0 {
		return errStagingNotPrivate
	}

	return nil
}

// path is the staged file's path relative to top.
func (staged *stagedMarker) path() string {
	return filepath.Join(staged.name, MarkerName)
}

// publish gives the staged file the name name in top, after checking that
// the staged name still leads to the file held open, without replacing a
// file already there: a file there is fs.ErrExist.
func (staged *stagedMarker) publish(name string) error {
	held, err := statFile(int(staged.file.Fd()))
	if err != nil {
		return err
	}
	there, err := statFileAt(int(staged.directory.Fd()), MarkerName)
	if err != nil || there.Device != held.Device || there.Inode != held.Inode {
		return errStagedMarkerReplaced
	}

	return publishAt(int(staged.directory.Fd()), MarkerName, staged.top, name)
}

// remove takes away what staging left: the staged name, which a
// publication by hard link also leaves, and the private directory while
// its name in top still leads to it.
func (staged *stagedMarker) remove() {
	if staged.file != nil {
		_ = unix.Unlinkat(int(staged.directory.Fd()), MarkerName, 0)
		staged.file.Close()
	}

	held, err := statFile(int(staged.directory.Fd()))
	if err == nil {
		there, err := statFileAt(staged.top, staged.name)
		if err == nil && there.Device == held.Device && there.Inode == held.Inode {
			_ = unix.Unlinkat(staged.top, staged.name, unix.AT_REMOVEDIR)
		}
	}
	staged.directory.Close()
}

func flushMarkerFile(file *os.File) error {
	return file.Sync()
}

func openMarkerForSync(parent int) (*os.File, error) {
	return openFileAt(parent, MarkerName)
}

func flushPublishedMarker(_ *os.File, parent int, ops markerOps) error {
	return ops.flushDirectory(parent)
}

func syncExistingMarker(file *os.File, parent int, ops markerOps) error {
	if err := ops.flushFile(file); err != nil {
		return err
	}

	return ops.flushPublished(file, parent)
}
