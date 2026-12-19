// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/fileuri"
)

// createRecord creates the record at path, when it is missing, as an empty
// file of the owner-only read and write mode, which SQLite then gives the
// -wal and -shm files it creates beside it. It holds the connection counts
// (openRecords) from the creation until the close has returned, so no
// connection of this process, such as one of OpenRead, which finds the new
// file, opens on the record in between and has the close release its
// locks. An existing file is left as it is for the validation that follows,
// which refuses one another application created, whether before the open
// or just before the creation; its mode is repaired only after that
// validation (repairRecordFileModes).
func createRecord(path string) error {
	if recordCreating != nil {
		recordCreating(path)
	}

	key, err := keyOfRecord(path)
	if err != nil {
		return err
	}
	_, release := openRecords.hold(key)
	defer release()

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create database: %w", err)
	}
	if recordCreated != nil {
		recordCreated(path)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("create database: %w", err)
	}

	return nil
}

// recordCreating, when set, runs in createRecord before it creates the
// record. Tests set it.
var recordCreating func(path string)

// recordCreated, when set, runs after createRecord has created the record
// and before it closes it. Tests set it.
var recordCreated func(path string)

type recordPathFlavor uint8

const (
	posixRecordPath recordPathFlavor = iota
	windowsRecordPath
)

func recordFileURL(path string) url.URL {
	return nativeRecordPathFlavor.fileURL(path)
}

func (flavor recordPathFlavor) fileURL(path string) url.URL {
	if flavor == windowsRecordPath {
		path = strings.ReplaceAll(path, "\\", "/")
		if fileuri.IsWindowsDrivePath(path) {
			path = "/" + path
		}
	}

	// SQLite requires UNC filenames in the path, with an empty authority.
	return url.URL{Scheme: "file", Path: path}
}

func (flavor recordPathFlavor) pathFromURL(location *url.URL) (string, error) {
	// Relative filenames can occupy the authority field when serialized by net/url.
	path := location.Host + location.Path
	if flavor == posixRecordPath {
		return path, nil
	}

	if drivePath, ok := strings.CutPrefix(path, "/"); location.Host == "" && ok &&
		fileuri.IsWindowsDrivePath(strings.ReplaceAll(drivePath, "\\", "/")) {
		native, ok := fileuri.WindowsDrivePath(location)
		if !ok {
			return "", fmt.Errorf("invalid Windows record file path %q", location.Path)
		}
		return native, nil
	}

	return strings.ReplaceAll(path, "/", "\\"), nil
}

func existingDataSourceName(path string) string {
	u := recordFileURL(path)
	u.RawQuery = "mode=rw&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)&_txlock=immediate"

	return u.String()
}

// lockMigrations takes the record's migration lock. It opens the lock file
// without following a symbolic link or waiting on a named pipe where the
// platform can (noFollow, noWait), so a link put in its place after the
// folder's check is refused, not followed, and it refuses, on the
// descriptor it locked, a lock file that is not a regular file.
func lockMigrations(ctx context.Context, path string) (*flock.Flock, error) {
	lockPath := path + ".migrate.lock"
	lock := flock.New(lockPath, flock.SetFlag(os.O_CREATE|os.O_RDONLY|noFollow|noWait))
	locked, err := lock.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil {
		if info, lstatErr := os.Lstat(lockPath); lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
			return nil, symlinkRefusal(lockPath)
		}
		return nil, fmt.Errorf("lock migrations: %w", err)
	}
	if !locked {
		return nil, errors.New("lock migrations: context ended before lock acquired")
	}

	info, err := lock.Stat()
	if err != nil {
		_ = lock.Unlock()
		return nil, fmt.Errorf("inspect migration lock: %w", err)
	}
	if !info.Mode().IsRegular() {
		_ = lock.Unlock()
		return nil, notRegularRefusal(lockPath)
	}

	return lock, nil
}

// recordFolderPrepared, when set, runs after prepareApplicationDirectory
// has checked the record's folder and the entries in it, before an open
// uses them. Tests set it.
var recordFolderPrepared func(path string)

// prepareApplicationDirectory creates the record's folder, makes it the
// owner's alone, checks the entries in it and repairs the modes of the
// sidecars (prepareRecordFolder). An open repairs the record's own mode
// (repairRecordFileModes) only once it has validated the database and
// closed that connection.
func prepareApplicationDirectory(path string) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create application directory: %w", err)
	}
	if err := prepareRecordFolder(path); err != nil {
		return err
	}
	if recordFolderPrepared != nil {
		recordFolderPrepared(path)
	}

	return nil
}

// linkedFolderRefusal refuses a record folder that is a symbolic link.
func linkedFolderRefusal(directory string) error {
	return fmt.Errorf("record folder %s is a symbolic link, which varve does not follow", directory)
}

// symlinkRefusal refuses an entry of the record that is a symbolic link.
func symlinkRefusal(entry string) error {
	return fmt.Errorf("%s is a symbolic link, which varve does not follow", entry)
}

// hardLinkRefusal refuses a file of the record that has another name.
func hardLinkRefusal(entry string, links uint64) error {
	return fmt.Errorf("%s has %d hard links, and varve does not change a file that has another name", entry, links)
}

// notRegularRefusal refuses a file of the record that is not a regular
// file, such as a named pipe, whose read could wait forever.
func notRegularRefusal(entry string) error {
	return fmt.Errorf("%s is not a regular file, which varve does not read", entry)
}

// openRecordFile opens the record or a file kept beside it at path to read
// it, without following a symbolic link or waiting on a named pipe where
// the platform can (noFollow, noWait), and refuses, on the open
// descriptor, one that is not a regular file. When the open fails it
// refuses a symbolic link or another file that is not regular, such as a
// socket, and reports false, with no error, for a regular file it cannot
// open, which it leaves to the open that follows.
func openRecordFile(path string) (*os.File, bool, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|noFollow|noWait, 0)
	if err != nil {
		switch info, lstatErr := os.Lstat(path); {
		case lstatErr != nil || info.Mode().IsRegular():
			return nil, false, nil
		case info.Mode()&os.ModeSymlink != 0:
			return nil, false, symlinkRefusal(path)
		default:
			return nil, false, notRegularRefusal(path)
		}
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, false, fmt.Errorf("inspect database: %w", err)
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, false, notRegularRefusal(path)
	}

	return file, true, nil
}

// refuseEmptyRecord refuses a record at path that has no bytes, which no
// open leaves once it has set the record's journal mode: one truncated or
// replaced by an empty file would otherwise be opened as a new empty
// record. A writable open checks it under the migration lock before it
// creates the record, and a read under that lock before it completes one,
// so that a record another process is creating is not mistaken for it; a
// read-only open, which finishes no record, refuses it before it reads.
func refuseEmptyRecord(path string) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("inspect database: %w", err)
	case info.Mode().IsRegular() && info.Size() == 0:
		message := fmt.Sprintf("database %s is empty, so it holds no record, and varve leaves it as it is. Restore the record from a backup, or remove the file to start a new record", path)
		return apierr.New(apierr.CodeUnavailable, message, nil)
	}
	return nil
}

// databaseExists reports whether the record is at path. It first refuses a
// record folder, record or entry beside it that is a symbolic link, a
// record or entry that is not a regular file, or one with another hard
// link (refuseLinkedRecord), and then a database whose files carry another
// application's ID (refuseForeignStamp), so that every open path checks
// before it opens.
func databaseExists(path string) (bool, error) {
	if err := refuseLinkedRecord(path); err != nil {
		return false, err
	}

	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect database: %w", err)
	}

	if err := refuseForeignStamp(path); err != nil {
		return false, err
	}

	return true, nil
}

func readDataSourceName(path string) string {
	return nativeRecordPathFlavor.readDataSourceName(path)
}

func (flavor recordPathFlavor) readDataSourceName(path string) string {
	u := flavor.fileURL(path)
	u.RawQuery = "mode=ro&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"

	return u.String()
}
