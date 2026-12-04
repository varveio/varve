// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sqlite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// sidecarSuffixes name, after the record's path, the -wal and -shm files,
// whose modes an open repairs before it validates the database
// (prepareRecordFolder).
var sidecarSuffixes = []string{"-wal", "-shm"}

// recordFileSuffixes name, after the record's path, the record and its
// -wal and -shm files, whose modes an open repairs once it has validated
// the database and closed that connection (repairRecordFileModes).
var recordFileSuffixes = []string{"", "-wal", "-shm"}

// repairRecordFileModes opens the record's folder without following a
// symbolic link and repairs the modes of the record and its sidecars in it
// (repairRecordModes). An open runs it only once it has validated the
// database and closed that connection, so a database it refuses, such as
// one another application stamped, keeps its mode, and a sidecar that
// validation created with the record's earlier mode is repaired too. The
// record's mode is repaired only on the file validated describes, when it
// is not nil (setEntryMode).
func repairRecordFileModes(path string, validated os.FileInfo) error {
	folder, err := openRecordFolder(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(folder) }()

	return repairRecordModes(folder, path, recordFileSuffixes, validated)
}

// repairRecordModes gives the files of the record named by suffixes after
// its path, in the open folder, where they are, the owner-only read and
// write mode. SQLite creates the sidecars with the record's mode, so a read
// while the user had made the record read-only leaves them read-only, and a
// writable open would otherwise stay read-only after the user restores the
// record's mode.
// While the record is read-only nothing changes. Only the mode changes:
// nothing is removed, truncated or written, so committed frames in the -wal
// file stay for SQLite to recover. A record this open creates is created at
// that mode (createRecord).
//
// A file already a regular file of mode 0600 is not opened, so an open of a
// record at that mode whose sidecars a writable connection created opens
// none. One that needs its mode changed is opened and closed
// (setEntryMode), and closing it releases every POSIX lock this process
// holds on it, the locks SQLite holds on the record and the -shm file for
// each connection of this process included. While this process has a
// connection open on the record (openRecords), one a closed store still has
// checked out included, nothing is opened: a record or sidecar the owner
// can read and write is left for a later open, and a sidecar the owner
// cannot, as a store from OpenRead of the read-only record leaves it while
// it is still open when the user restores the record's mode and Open runs,
// is refused (refuseWhileOpen), not deferred. Deferring would let the
// writable open succeed on a sidecar it cannot write, and its first write
// would report a read-only record that is no longer read-only; the refusal
// names the sidecar, and an Open after the other store is closed repairs
// it. The open that runs the repair has no connection of its own open
// then: it repairs the sidecars before its validation (prepareRecordFolder)
// and the record after closing its validation connection
// (repairRecordFileModes), which passes the record's file as validated.
func repairRecordModes(folder int, path string, suffixes []string, validated os.FileInfo) error {
	record, found, err := statEntry(folder, path)
	if err != nil {
		return fmt.Errorf("inspect database: %w", err)
	}
	if found && record.Mode&0o200 == 0 {
		return nil
	}

	var stale []string
	for _, suffix := range suffixes {
		entry := path + suffix
		stat, found, err := statEntry(folder, entry)
		if err != nil {
			return fmt.Errorf("inspect database: %w", err)
		}
		if found && (stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0o777 != 0o600) {
			stale = append(stale, entry)
		}
	}
	if len(stale) == 0 {
		return nil
	}

	key, err := keyOfFolderRecord(folder, path)
	if err != nil {
		return err
	}
	open, release := openRecords.hold(key)
	defer release()
	for _, entry := range stale {
		if open {
			if err := refuseWhileOpen(folder, entry); err != nil {
				return err
			}
			continue
		}
		want := validated
		if entry != path {
			want = nil
		}
		if err := setEntryMode(folder, entry, want); err != nil {
			return err
		}
	}

	return nil
}

// refuseWhileOpen fails for the record or a sidecar that is not a regular
// file the owner can read and write, which this process cannot repair while
// it has the record open. One the owner can read and write, with more
// permission than that, as a record or sidecar left by an earlier version
// may be, is left as it is for a later open.
func refuseWhileOpen(folder int, entry string) error {
	stat, found, err := statEntry(folder, entry)
	if err != nil {
		return fmt.Errorf("inspect database: %w", err)
	}
	if !found || (stat.Mode&unix.S_IFMT == unix.S_IFREG && stat.Mode&0o600 == 0o600) {
		return nil
	}

	return fmt.Errorf("%s needs the owner's read and write permission back, and varve does not change it while this process has the record open; close that store and open the record again", entry)
}

// setEntryMode gives the record or the -wal or -shm file at path, in the
// open folder, the owner-only read and write mode. It opens the file
// relative to the folder without following a symbolic link or waiting on a
// named pipe and changes the mode on that descriptor only after checking,
// on the same descriptor, that it is a regular file of the effective user
// with one link and, when validated is not nil, the file it describes;
// anything else is refused and left as it is. A missing file passes,
// except that a missing validated file is refused.
func setEntryMode(folder int, path string, validated os.FileInfo) error {
	file, err := unix.Openat(folder, filepath.Base(path), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) && validated != nil {
		return replacedRecordError(path)
	}
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if errors.Is(err, unix.ELOOP) {
		return symlinkRefusal(path)
	}
	if err != nil {
		return fmt.Errorf("open database file: %w", err)
	}
	defer func() { _ = unix.Close(file) }()

	var stat unix.Stat_t
	if err := unix.Fstat(file, &stat); err != nil {
		return fmt.Errorf("inspect database file: %w", err)
	}
	if err := refuseForeignFile(path, stat); err != nil {
		return err
	}
	if validated != nil && !sameFile(stat, validated) {
		return replacedRecordError(path)
	}
	if err := unix.Fchmod(file, 0o600); err != nil {
		return fmt.Errorf("set database file permissions: %w", err)
	}

	return nil
}

// refuseForeignFile fails unless the open file stat describes is a regular
// file that belongs to the effective user and has one link.
func refuseForeignFile(path string, stat unix.Stat_t) error {
	switch {
	case stat.Mode&unix.S_IFMT != unix.S_IFREG:
		return fmt.Errorf("%s is not a regular file, which varve does not change", path)
	case stat.Uid != uint32(os.Geteuid()):
		return fmt.Errorf("%s belongs to another user, and varve does not change it", path)
	case stat.Nlink != 1:
		return hardLinkRefusal(path, uint64(stat.Nlink))
	}

	return nil
}

// sameFile reports whether the open file stat describes is the file info
// describes, by device and inode.
func sameFile(stat unix.Stat_t, info os.FileInfo) bool {
	other, ok := info.Sys().(*syscall.Stat_t)

	return ok && uint64(other.Dev) == uint64(stat.Dev) && uint64(other.Ino) == uint64(stat.Ino)
}
