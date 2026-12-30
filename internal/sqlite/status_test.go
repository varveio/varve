// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	sqliteDriver "modernc.org/sqlite"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestStatusMachineAndCountsShareSnapshot(t *testing.T) {
	disk := testtemp.NewDisk(t)
	locator := disk.Address.String()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "varve.db")
	writer, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	var writeErr error
	connector := &interleavingConnector{
		dsn:    writableDataSourceName(path, "rw"),
		inner:  &sqliteDriver.Driver{},
		before: "-- name: ListOwnContentsRows",
		run: func() {
			_, writeErr = writer.AddFilesystem(ctx, testFilesystemAddition(storage.FilesystemRecord{
				ID:              extid.Payload{1},
				Slug:            new("work"),
				DeclaredLocator: locator,
				CurrentLocator:  locator,
				CreatedAt:       inventoryTestTime,
				UpdatedAt:       inventoryTestTime,
			}, testOwnMachine))
		},
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	db.SetMaxOpenConns(1)
	reader := &Store{db: db}

	first, err := reader.ReadStatus(ctx, storage.StatusRequest{})
	if !connector.ran || writeErr != nil {
		t.Fatalf("first Filesystem creation did not commit between reads: run=%t, error=%v", connector.ran, writeErr)
	}
	if err != nil || first.OwnMachine != nil || first.Counts.FilesystemCount != 0 {
		t.Fatalf("first status machine=%+v, Filesystems=%d, error=%v; want nil, 0, nil",
			first.OwnMachine, first.Counts.FilesystemCount, err)
	}

	next, err := reader.ReadStatus(ctx, storage.StatusRequest{})
	if err != nil || next.OwnMachine == nil || next.OwnMachine.ID != testOwnMachine.ID || next.Counts.FilesystemCount != 1 {
		t.Fatalf("next status machine=%+v, Filesystems=%d, error=%v; want own machine, 1, nil",
			next.OwnMachine, next.Counts.FilesystemCount, err)
	}
}

func TestStatusRefusesExamplesCondition(t *testing.T) {
	store := testStore(t)
	filesystem := testFilesystem(t, store)
	registerTestPath(t, store, filesystem, "runs", storage.RegisterPathInput{
		Description: new("run outputs"),
		Tags:        map[string]string{"team": "atlas"},
		Attributes:  map[string]storage.AttributeValue{"env": "prod"},
	}, inventoryTestTime)

	for _, test := range []struct {
		name       string
		expression string
	}{
		{"AttributeConjunct", "@env:prod"},
		{"NegatedTag", "-team:ops"},
	} {
		t.Run(test.name, func(t *testing.T) {
			parsed, err := pathquery.Parse(test.expression, inventoryTestTime)
			if err != nil || parsed.Condition == nil {
				t.Fatalf("Parse(%q) = (%v, %v), want a Condition", test.expression, parsed.Condition, err)
			}

			status, err := store.ReadStatus(t.Context(), storage.StatusRequest{
				Examples: &storage.PathFilter{
					LeaveOutOwn:       true,
					LeaveOutAutomatic: true,
					Condition:         parsed.Condition,
				},
			})
			if err != nil {
				t.Fatalf("ReadStatus error = %v, want nil (error belongs in ExamplesError)", err)
			}
			if status.Counts.RegisteredPathCount != 2 {
				t.Errorf("RegisteredPathCount = %d, want 2", status.Counts.RegisteredPathCount)
			}
			if len(status.Examples) != 0 {
				t.Errorf("Examples = %+v, want none", status.Examples)
			}
			var refusal *apierr.Error
			if !errors.Is(status.ExamplesError, storage.ErrStatusExamplesCondition) ||
				!errors.As(status.ExamplesError, &refusal) ||
				refusal.Code() != apierr.CodeNotImplemented {
				t.Errorf("ExamplesError = %v, want ErrStatusExamplesCondition (%s)", status.ExamplesError, apierr.CodeNotImplemented)
			}
		})
	}
}
