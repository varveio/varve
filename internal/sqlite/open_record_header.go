// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/varveio/varve/internal/apierr"
)

// refuseForeignStamp refuses the database at path when the application ID it
// last committed is neither varve's nor 0. It reads the files instead of
// opening SQLite on them: a connection to a WAL database writes its -shm
// index even to read, and a refusal must leave a foreign database's files
// byte-identical. A file it cannot read, a header that is not SQLite's, or a
// record this process has open, it leaves to the open that follows to
// check. validateSchemaVersion repeats the check in a read transaction,
// which this file read cannot replace.
func refuseForeignStamp(path string) error {
	id, _, read, err := committedApplicationID(path)
	if err != nil {
		return err
	}
	if read && id != 0 && id != varveApplicationID {
		return foreignApplicationIDError(path, id)
	}
	return nil
}

// committedApplicationID returns the application ID the database at path
// last committed, signed as SQLite reports it, whether its header is in WAL
// mode, and whether it could read them. It reads no header while this
// process has a connection open on the record (openRecords): closing a
// descriptor of the database file releases every POSIX lock the process
// holds on it, the locks SQLite holds for that connection included. The
// -wal file holds no such lock. It reads the -wal file only when the header
// is in WAL mode, and refuses one that is not a regular file, which a read
// could wait on forever. When the header is in rollback-journal mode it
// refuses a nonempty regular -wal file without reading it: SQLite would
// still read that log, and write the -shm index to do so, before any check
// could refuse the database.
func committedApplicationID(path string) (id int64, walMode bool, read bool, err error) {
	header, read, err := readUnopenedHeader(path)
	if err != nil {
		return 0, false, false, err
	}
	if !read || len(header) < sqliteHeaderSize || string(header[:16]) != "SQLite format 3\x00" {
		return 0, false, false, nil
	}

	stamp := binary.BigEndian.Uint32(header[applicationIDOffset:])
	if header[readVersionOffset] != walReadVersion {
		if err := refuseLogBesideRollbackHeader(path + "-wal"); err != nil {
			return 0, false, false, err
		}
		return int64(int32(stamp)), false, true, nil
	}

	walStamp, inWAL, err := walApplicationID(path + "-wal")
	if err != nil {
		return 0, false, false, err
	}
	if inWAL {
		stamp = walStamp
	}

	return int64(int32(stamp)), true, true, nil
}

// refuseLogBesideRollbackHeader refuses the -wal file at path when it is a
// nonempty regular file. It inspects the file without opening it, and
// leaves one it cannot inspect, or that is not regular, to the open that
// follows.
func refuseLogBesideRollbackHeader(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil
	}

	return fmt.Errorf("%s holds a write-ahead log beside a database in rollback-journal mode, which varve does not read", path)
}

// validateUnstampedWAL validates the schema of a database in WAL mode whose
// files carry no application ID, before an open that may write its -wal and
// -shm files, so that a foreign database stamped with nothing is refused
// with its sidecars as they were. It reads through checkDataSourceName,
// which writes none of the database's files except where frames in the -wal
// file have no -shm index beside them. A stamped database, or one in
// rollback-journal mode, it leaves to the open that follows.
func validateUnstampedWAL(ctx context.Context, path string) error {
	id, walMode, read, err := committedApplicationID(path)
	if err != nil {
		return err
	}
	if !read || !walMode || id != 0 {
		return nil
	}

	sidecars, err := inspectSidecars(path)
	if err != nil {
		return err
	}

	db, err := openDatabase(ctx, checkDataSourceName(path, sidecars), "database for schema validation")
	if err != nil {
		return err
	}
	_, err = validateSchemaVersion(ctx, db, path)
	return errors.Join(err, db.Close())
}

const (
	// sqliteHeaderSize is the size of the header at the start of page 1.
	sqliteHeaderSize = 100
	// applicationIDOffset is where page 1 holds the application ID.
	applicationIDOffset = 68
	// readVersionOffset is where page 1 holds the file format read version,
	// which is walReadVersion when the database is in WAL mode.
	readVersionOffset = 19
	walReadVersion    = 2
	// walMagic is the write-ahead log's magic number; its low bit set means
	// big-endian checksums.
	walMagic = 0x377f0682
	// walHeaderSize and walFrameHeaderSize are the sizes of the log header
	// and of the header before each frame's page.
	walHeaderSize      = 32
	walFrameHeaderSize = 24
)

// readUnopenedHeader reads the start of the database file at path, and
// reports false without opening it while this process has a connection
// open on the record or when it cannot open it. It refuses a database file
// that is a symbolic link or not a regular file (openRecordFile).
func readUnopenedHeader(path string) ([]byte, bool, error) {
	key, err := keyOfRecord(path)
	if err != nil {
		return nil, false, nil
	}
	open, release := openRecords.hold(key)
	defer release()
	if open {
		return nil, false, nil
	}

	file, opened, err := openRecordFile(path)
	if err != nil || !opened {
		return nil, false, err
	}
	defer file.Close()

	header := make([]byte, sqliteHeaderSize)
	n, _ := io.ReadFull(file, header)
	return header[:n], true, nil
}

// walApplicationID returns the application ID on page 1 as of the last
// commit in the write-ahead log at path, and whether a commit there holds
// page 1. It reads the log as SQLite's recovery does: the header must match
// its checksum, and frames count in order while their salts match the
// header's and their cumulative checksum holds, so that frames left over
// from before a log restart, or torn by a crash, do not count. Reading stops
// at the first frame it cannot read. It refuses a log that is a symbolic
// link or not a regular file (openRecordFile), and leaves one it cannot
// open to the open that follows.
func walApplicationID(path string) (uint32, bool, error) {
	file, opened, err := openRecordFile(path)
	if err != nil || !opened {
		return 0, false, err
	}
	defer file.Close()
	reader := bufio.NewReader(file)

	header := make([]byte, walHeaderSize)
	if _, err := io.ReadFull(reader, header); err != nil {
		return 0, false, nil
	}
	magic := binary.BigEndian.Uint32(header)
	pageSize := binary.BigEndian.Uint32(header[8:])
	if magic&^1 != walMagic || pageSize < 512 || pageSize > 65536 || pageSize&(pageSize-1) != 0 {
		return 0, false, nil
	}

	var order binary.ByteOrder = binary.LittleEndian
	if magic&1 == 1 {
		order = binary.BigEndian
	}
	sum := walChecksum(order, [2]uint32{}, header[:24])
	if !walChecksumMatches(sum, header[24:]) {
		return 0, false, nil
	}

	frame := make([]byte, walFrameHeaderSize+int(pageSize))
	page := frame[walFrameHeaderSize:]
	var written, committed uint32
	var pageWritten, pageCommitted bool
	for {
		if _, err := io.ReadFull(reader, frame); err != nil {
			return committed, pageCommitted, nil
		}
		if !bytes.Equal(frame[8:16], header[16:24]) {
			return committed, pageCommitted, nil
		}
		sum = walChecksum(order, sum, frame[:8])
		sum = walChecksum(order, sum, page)
		if !walChecksumMatches(sum, frame[16:]) {
			return committed, pageCommitted, nil
		}

		if binary.BigEndian.Uint32(frame) == 1 {
			written = binary.BigEndian.Uint32(page[applicationIDOffset:])
			pageWritten = true
		}
		if binary.BigEndian.Uint32(frame[4:]) != 0 {
			committed, pageCommitted = written, pageWritten
		}
	}
}

// walChecksum extends sum over data as the write-ahead log's checksum does.
func walChecksum(order binary.ByteOrder, sum [2]uint32, data []byte) [2]uint32 {
	for i := 0; i+8 <= len(data); i += 8 {
		sum[0] += order.Uint32(data[i:]) + sum[1]
		sum[1] += order.Uint32(data[i+4:]) + sum[0]
	}
	return sum
}

func walChecksumMatches(sum [2]uint32, stored []byte) bool {
	return sum[0] == binary.BigEndian.Uint32(stored) && sum[1] == binary.BigEndian.Uint32(stored[4:])
}

func foreignApplicationIDError(path string, id int64) error {
	message := fmt.Sprintf("database %s carries application ID %d, not varve's, so it is not a record this binary can open. Set VARVE_HOME to another record folder", path, id)
	return apierr.New(apierr.CodeUnavailable, message, nil)
}
