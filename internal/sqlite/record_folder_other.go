// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !unix && !windows

package sqlite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// noFollow is no flag: outside Unix an open has no flag that refuses a
// symbolic link, and refuseLinkedRecord checks the entries by name.
const noFollow = 0

// noWait is no flag: outside Unix an open of a file does not wait on a
// named pipe.
const noWait = 0

// prepareRecordFolder checks the record's folder and the entries in it by
// name (refuseLinkedRecord), then gives the folder the owner-only mode.
// Nothing repairs a sidecar (repairRecordFileModes): outside Unix, SQLite
// does not give the -wal and -shm files the record's mode, so a read of a
// read-only record leaves none that a later writable open cannot write.
func prepareRecordFolder(path string) error {
	if err := refuseLinkedRecord(path); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("set application directory permissions: %w", err)
	}

	return nil
}

// repairRecordFileModes repairs nothing: outside Unix, SQLite does not
// give the -wal and -shm files the record's mode (prepareRecordFolder).
func repairRecordFileModes(path string, validated os.FileInfo) error {
	return nil
}

// keyOfRecord names the record at path in openRecords by its absolute
// path. Outside Unix no sidecar repair reads the count.
func keyOfRecord(path string) (recordKey, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return recordKey{}, fmt.Errorf("inspect record folder: %w", err)
	}

	return recordKey{name: absolute}, nil
}

// folderWriteRefusal cannot tell here whether dir refuses a write.
func folderWriteRefusal(dir string) (refusal error, known bool) {
	return nil, false
}

// lockRecordShared refuses: this platform has no lock SQLite shares.
func lockRecordShared(record *os.File) error {
	return errors.ErrUnsupported
}
