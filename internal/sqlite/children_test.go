// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestListRegistrationsForPathsAfterOpenRead(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "varve.db")
	writer, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	id := testFilesystem(t, writer)

	reader, exists, err := OpenRead(ctx, path)
	if err != nil || !exists {
		t.Fatalf("OpenRead() = (%v, %v)", exists, err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	rows, err := reader.ListRegistrationsForPaths(ctx, id, []string{""})
	if err != nil || len(rows) != 1 || rows[0].Path != "" {
		t.Fatalf("reader registration rows = (%#v, %v)", rows, err)
	}
}

func childrenFixture(t testing.TB, kind extid.Type, paths []string) (*Store, extid.StorageID) {
	t.Helper()
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "varve.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC()
	id := extid.StorageID{ID: extid.ID{Type: kind, Payload: extid.Payload{1}}}
	if kind == extid.Filesystem {
		disk := testtemp.NewDisk(t)
		locator := disk.Address.String()
		addTestFilesystem(t, store, storage.FilesystemRecord{ID: id.Payload, Slug: new("work"), DeclaredLocator: locator, CurrentLocator: locator, CreatedAt: now, UpdatedAt: now}, testOwnMachine)
	} else {
		addTestBucket(t, store, storage.BucketRecord{ID: id.Payload, Slug: "archive", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "archive", Options: map[string]string{"region": "region-1", "path_style": "false"}, CreatedAt: now, UpdatedAt: now})
	}
	writes := make([]storage.RegistrationWrite, len(paths))
	for index, path := range paths {
		writes[index] = storage.RegistrationWrite{Path: path}
	}
	if _, err := store.ApplyRegistrationsAtomically(ctx, id, writes, now); err != nil {
		t.Fatal(err)
	}

	return store, id
}
