// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sqlite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// noFollow makes an open of a symbolic link fail.
const noFollow = unix.O_NOFOLLOW

// noWait makes an open of a named pipe return at once instead of waiting
// for a writer.
const noWait = unix.O_NONBLOCK

// prepareRecordFolder opens the record's folder once without following a
// symbolic link and gives that open folder the owner-only mode before it
// inspects anything in it. Only then does it inspect, relative to the open
// folder, the record and each entry kept beside it (recordEntrySuffixes),
// refusing a symbolic link, a file that is not regular or a regular file
// with more than one hard link, and only then repairs the modes of the
// -wal and -shm files (repairRecordModes) through the same folder. The
// record's own mode is repaired once the open has validated the database
// (repairRecordFileModes).
// From the folder's change of mode on, no other user can replace an entry,
// so what the open then opens by path is what was inspected. The folder's
// parent is the user's and is trusted not to be swapped.
func prepareRecordFolder(path string) error {
	directory := filepath.Dir(path)
	folder, err := openRecordFolder(directory)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(folder) }()

	if err := unix.Fchmod(folder, 0o700); err != nil {
		return fmt.Errorf("set application directory permissions: %w", err)
	}
	if err := refuseLinkedEntries(folder, path); err != nil {
		return err
	}

	return repairRecordModes(folder, path, sidecarSuffixes, nil)
}

// openRecordFolder opens the record's folder without following a symbolic
// link.
func openRecordFolder(directory string) (int, error) {
	folder, err := unix.Open(directory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err == nil {
		return folder, nil
	}
	if info, lstatErr := os.Lstat(directory); lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
		return -1, linkedFolderRefusal(directory)
	}

	return -1, fmt.Errorf("open record folder: %w", err)
}

// refuseLinkedEntries fails when the record or an entry kept beside it, in
// the open folder, is a symbolic link, is not a regular file, such as a
// named pipe or a socket, or is a regular file with more than one hard
// link. An absent entry passes.
func refuseLinkedEntries(folder int, path string) error {
	for _, suffix := range append([]string{""}, recordEntrySuffixes...) {
		entry := path + suffix
		stat, found, err := statEntry(folder, entry)
		if err != nil {
			return fmt.Errorf("inspect database: %w", err)
		}
		if !found {
			continue
		}

		switch {
		case stat.Mode&unix.S_IFMT == unix.S_IFLNK:
			return symlinkRefusal(entry)
		case stat.Mode&unix.S_IFMT != unix.S_IFREG:
			return notRegularRefusal(entry)
		case stat.Nlink > 1:
			return hardLinkRefusal(entry, uint64(stat.Nlink))
		}
	}

	return nil
}

// statEntry inspects the entry named by entry's base name in the open
// folder without following a symbolic link, and reports whether it is
// there.
func statEntry(folder int, entry string) (unix.Stat_t, bool, error) {
	var stat unix.Stat_t
	err := unix.Fstatat(folder, filepath.Base(entry), &stat, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return stat, false, nil
	}
	if err != nil {
		return stat, false, err
	}

	return stat, true, nil
}

// keyOfRecord names the record at path in openRecords by its folder's
// device and inode and its base name. The folder is there before any
// connection opens, a record's first creation included.
func keyOfRecord(path string) (recordKey, error) {
	var stat unix.Stat_t
	if err := unix.Stat(filepath.Dir(path), &stat); err != nil {
		return recordKey{}, fmt.Errorf("inspect record folder: %w", err)
	}

	return folderRecordKey(stat, path), nil
}

// keyOfFolderRecord names the record at path, in the open folder, in
// openRecords.
func keyOfFolderRecord(folder int, path string) (recordKey, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(folder, &stat); err != nil {
		return recordKey{}, fmt.Errorf("inspect record folder: %w", err)
	}

	return folderRecordKey(stat, path), nil
}

// folderRecordKey names the record at path in the folder that folder
// describes.
func folderRecordKey(folder unix.Stat_t, path string) recordKey {
	return recordKey{
		device: uint64(folder.Dev),
		inode:  uint64(folder.Ino),
		name:   filepath.Base(path),
	}
}

// folderWriteRefusal returns why dir refuses the effective user a write, or
// nil, without creating or modifying any file. known reports whether the
// platform can tell.
func folderWriteRefusal(dir string) (refusal error, known bool) {
	err := unix.Faccessat(unix.AT_FDCWD, dir, unix.W_OK, unix.AT_EACCESS)
	if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EROFS) {
		return fmt.Errorf("write record folder %s: %w", dir, err), true
	}

	return nil, true
}

// lockRecordShared takes SQLite's SHARED lock on the open record without
// waiting, until this process closes any descriptor of it.
func lockRecordShared(record *os.File) error {
	lock := unix.Flock_t{
		Type:   unix.F_RDLCK,
		Whence: 0,
		Start:  sqliteSharedFirst,
		Len:    sqliteSharedSize,
	}
	err := unix.FcntlFlock(record.Fd(), unix.F_SETLK, &lock)
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EACCES) {
		return errRecordLocked
	}

	return err
}
