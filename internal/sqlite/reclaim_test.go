// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// Every way a record is created gives one whose free pages can be given
// back, which SQLite allows only before the first table.
func TestNewRecordsCanGiveBackFreePages(t *testing.T) {
	for name, create := range map[string]func(ctx context.Context, path string) error{
		"open": func(ctx context.Context, path string) error {
			store, err := Open(ctx, path)
			if err != nil {
				return err
			}
			return store.Close()
		},
		"open to read an empty file": func(ctx context.Context, path string) error {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				return err
			}
			store, _, err := OpenRead(ctx, path)
			if err != nil {
				return err
			}
			return store.Close()
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			folder := t.TempDir()
			if err := os.Chmod(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(folder, "varve.db")
			if err := create(ctx, path); err != nil {
				t.Fatal(err)
			}
			store, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			var mode int
			if err := store.db.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil {
				t.Fatal(err)
			}
			if mode != 2 {
				t.Fatalf("auto_vacuum = %d, want 2 (incremental)", mode)
			}
		})
	}
}

func TestStorageRemovalGivesBackItsSpace(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	// 24,000 paths of 1,000-byte descriptions, more than one step.
	if _, err := store.db.ExecContext(ctx, `
WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 24000)
INSERT INTO paths (storage_pk, path, description, registration_method, updated_at, registered_at)
SELECT s.storage_pk, printf('runs/%05d/', i), printf('%01000d', i), 'manual', 0, 0
FROM n, storages AS s`); err != nil {
		t.Fatal(err)
	}
	_, before, err := store.freePages(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if before < reclaimStep {
		t.Fatalf("the record has %d pages, too few to test more than one step", before)
	}

	judge := func(storage.RemovalSnapshot) (storage.RemovalPlan, error) {
		return storage.RemovalPlan{}, nil
	}
	if _, _, err := store.RemoveStorage(ctx, storage.StorageRef{ID: &id}, "", judge); err != nil {
		t.Fatal(err)
	}
	free, after, err := store.freePages(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if free != 0 || after > before/10 {
		t.Fatalf("after the removal the record has %d pages, %d of them free; it had %d", after, free, before)
	}
}
