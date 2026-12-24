// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package sqlite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

// noFollow is no flag: on Windows an open by path has no flag that refuses
// a reparse point, and prepareRecordFolder and refuseLinkedRecord check the
// entries before the open.
const noFollow = 0

// noWait is no flag: on Windows an open of a file does not wait on a named
// pipe.
const noWait = 0

// recordShare lets every other open of the record's folder and entries go
// on while they are inspected.
const recordShare = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

// prepareRecordFolder opens the record's folder once without following a
// junction, symbolic link or other reparse point, and refuses a folder that
// is one, as Unix refuses a symbolic link. Then it inspects, relative to the
// open folder, the record and each entry kept beside it
// (recordEntrySuffixes), refusing a reparse point, a directory, or a file
// with more than one hard link.
// The folder keeps the access control list it inherited, and nothing
// repairs a sidecar (repairRecordFileModes), so what the open then opens by
// path is only as safe as that list.
func prepareRecordFolder(path string) error {
	directory := filepath.Dir(path)
	folder, err := openRecordFolder(directory)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(folder) }()

	return refuseLinkedEntries(folder, path)
}

// refuseLinkedRecord uses the same handle checks as prepareRecordFolder.
// A missing folder passes so databaseExists can report an absent record.
func refuseLinkedRecord(path string) error {
	err := prepareRecordFolder(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	return err
}

// openRecordFolder opens the record's folder without following a reparse
// point, and refuses a folder that is a reparse point or not a directory.
func openRecordFolder(directory string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(directory)
	if err != nil {
		return 0, fmt.Errorf("open record folder: %w", err)
	}
	folder, err := windows.CreateFile(name, windows.FILE_TRAVERSE|windows.FILE_READ_ATTRIBUTES, recordShare, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, fmt.Errorf("open record folder: %w", err)
	}

	info, err := handleInformation(folder)
	switch {
	case err != nil:
		err = fmt.Errorf("inspect record folder: %w", err)
	case info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0:
		err = linkedFolderRefusal(directory)
	case info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0:
		err = fmt.Errorf("open record folder: %w", windows.ERROR_DIRECTORY)
	}
	if err != nil {
		_ = windows.CloseHandle(folder)
		return 0, err
	}

	return folder, nil
}

// deletedSuffixes name, after the record's path, the entries SQLite deletes
// in normal use: the -shm and -wal files when the record's last connection
// closes, and the -journal file when a rollback-journal transaction ends.
var deletedSuffixes = []string{"-journal", "-wal", "-shm"}

// refuseLinkedEntries fails when the record or an entry kept beside it, in
// the open folder, is a reparse point, such as a symbolic link or a
// junction, is a directory, or is a file with more than one hard link. An
// absent entry passes, and so does one of deletedSuffixes whose deletion is
// pending: an open takes no lock that would keep it from the moment another
// connection deletes them. A pending deletion of the record itself or of
// its migration lock is refused: varve deletes neither, and were it to
// complete after this check, Open would create a new record in place of the
// one deleted.
func refuseLinkedEntries(folder windows.Handle, path string) error {
	for _, suffix := range append([]string{""}, recordEntrySuffixes...) {
		entry := path + suffix
		info, found, err := inspectEntry(folder, filepath.Base(entry))
		if errors.Is(err, windows.STATUS_DELETE_PENDING) && slices.Contains(deletedSuffixes, suffix) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect database: %w", err)
		}
		if !found {
			continue
		}

		switch {
		case info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0:
			return symlinkRefusal(entry)
		case info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0:
			return notRegularRefusal(entry)
		case info.NumberOfLinks > 1:
			return hardLinkRefusal(entry, uint64(info.NumberOfLinks))
		}
	}

	return nil
}

// inspectEntry reads the attributes and link count of the entry called name
// in the open folder without following a reparse point, and reports whether
// it is there. While the deletion of an entry is pending, Windows refuses
// every open of it, and the error is both STATUS_DELETE_PENDING, for a
// caller to recognize, and the ERROR_ACCESS_DENIED of any refused open.
func inspectEntry(folder windows.Handle, name string) (windows.ByHandleFileInformation, bool, error) {
	component, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return windows.ByHandleFileInformation{}, false, err
	}
	attributes := windows.OBJECT_ATTRIBUTES{
		RootDirectory: folder,
		ObjectName:    component,
		Attributes:    windows.OBJ_CASE_INSENSITIVE,
	}
	attributes.Length = uint32(unsafe.Sizeof(attributes))

	var entry windows.Handle
	err = windows.NtCreateFile(&entry, windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, &attributes,
		&windows.IO_STATUS_BLOCK{}, nil, 0, recordShare, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	// Checked before Errno, which turns STATUS_DELETE_PENDING into
	// ERROR_ACCESS_DENIED alone.
	if errors.Is(err, windows.STATUS_DELETE_PENDING) {
		err = fmt.Errorf("%w: %w", windows.ERROR_ACCESS_DENIED, windows.STATUS_DELETE_PENDING)
		return windows.ByHandleFileInformation{}, false, err
	}
	var status windows.NTStatus
	if errors.As(err, &status) {
		err = status.Errno()
	}
	if errors.Is(err, os.ErrNotExist) {
		return windows.ByHandleFileInformation{}, false, nil
	}
	if err != nil {
		return windows.ByHandleFileInformation{}, false, err
	}
	defer func() { _ = windows.CloseHandle(entry) }()

	info, err := handleInformation(entry)
	if err != nil {
		return info, false, err
	}

	return info, true, nil
}

// sidecarDeleted reports whether err, from os.Stat of the sidecar at path,
// is a refused access because the sidecar is being deleted, or was by the
// time this looks. os.Stat keeps only ERROR_ACCESS_DENIED, so this asks for
// the status itself. Any other refusal is not a deletion.
func sidecarDeleted(path string, err error) bool {
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return false
	}
	folder, err := openRecordFolder(filepath.Dir(path))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(folder) }()

	_, found, err := inspectEntry(folder, filepath.Base(path))
	return errors.Is(err, windows.STATUS_DELETE_PENDING) || err == nil && !found
}

// handleInformation reads the attributes and link count of the open file
// or folder.
func handleInformation(handle windows.Handle) (windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(handle, &info)

	return info, err
}

// repairRecordFileModes repairs nothing: on Windows, SQLite does not give
// the -wal and -shm files the record's mode (prepareRecordFolder).
func repairRecordFileModes(path string, validated os.FileInfo) error {
	return nil
}

// keyOfRecord names the record at path in openRecords by its absolute
// path. On Windows no sidecar repair reads the count.
func keyOfRecord(path string) (recordKey, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return recordKey{}, fmt.Errorf("inspect record folder: %w", err)
	}

	return recordKey{name: absolute}, nil
}

// folderWriteRefusal returns the system's error when dir denies this process
// adding a file, by opening dir for that access alone, which creates and
// changes nothing. SQLite's own error does not carry the system's. Any other
// answer is not known to mean that a file can be created.
func folderWriteRefusal(dir string) (refusal error, known bool) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, false
	}
	// On a folder, FILE_WRITE_DATA is the right to add a file.
	folder, err := windows.CreateFile(name, windows.FILE_WRITE_DATA, recordShare, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("write record folder %s: %w", dir, err), true
	}
	if err == nil {
		_ = windows.CloseHandle(folder)
	}

	return nil, false
}

// lockRecordShared takes SQLite's SHARED lock on the open record without
// waiting, until record is closed.
func lockRecordShared(record *os.File) error {
	err := windows.LockFileEx(windows.Handle(record.Fd()), windows.LOCKFILE_FAIL_IMMEDIATELY, 0,
		sqliteSharedSize, 0, &windows.Overlapped{Offset: sqliteSharedFirst})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errRecordLocked
	}

	return err
}
