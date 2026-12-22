// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// addTestBucket adds record's Bucket through the v1 writer, admitting it and
// any repeat, and returns the Bucket the store holds.
func addTestBucket(t testing.TB, store *Store, record storage.BucketRecord) storage.BucketRecord {
	t.Helper()
	resource, _, err := store.AddBucket(t.Context(), storage.BucketAddition{
		Record: record,
		Repeat: func(storage.Resource) error { return nil },
		Admit:  func() error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	return *resource.Bucket
}

// testFilesystemAddition adds record's Filesystem on own at its UpdatedAt,
// with no placement check or marker.
func testFilesystemAddition(record storage.FilesystemRecord, own storage.OwnMachine) storage.FilesystemAddition {
	return storage.FilesystemAddition{
		Record:  record,
		Own:     own,
		Now:     record.UpdatedAt,
		Judge:   func(*storage.Resource, storage.FilesystemByID) (bool, error) { return false, nil },
		Recheck: func(context.Context) error { return nil },
	}
}

// addTestFilesystem adds record's Filesystem on own (testFilesystemAddition)
// and returns the Filesystem the store holds.
func addTestFilesystem(t testing.TB, store *Store, record storage.FilesystemRecord, own storage.OwnMachine) storage.FilesystemRecord {
	t.Helper()
	added, err := store.AddFilesystem(t.Context(), testFilesystemAddition(record, own))
	if err != nil {
		t.Fatal(err)
	}

	return *added.Resource.Filesystem
}

// registerTestPath registers path with input through ApplyRegistrationsAtomically.
func registerTestPath(t testing.TB, store *Store, id extid.StorageID, path string, input storage.RegisterPathInput, now time.Time) {
	t.Helper()
	if _, err := store.ApplyRegistrationsAtomically(t.Context(), id, []storage.RegistrationWrite{{Path: path, Input: input}}, now); err != nil {
		t.Fatal(err)
	}
}
