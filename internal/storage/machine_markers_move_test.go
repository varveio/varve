// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// movedAfterListing is a repository in which a Filesystem's place changes
// right after the Filesystems were listed, as a concurrent move makes it.
type movedAfterListing struct {
	storage.Repository

	move func()
}

func (repository *movedAfterListing) ListFilesystems(ctx context.Context) ([]storage.FilesystemRecord, error) {
	filesystems, err := repository.Repository.ListFilesystems(ctx)
	if repository.move != nil {
		repository.move()
		repository.move = nil
	}

	return filesystems, err
}

func TestTheMarkerReportChecksThePlaceItScreened(t *testing.T) {
	ctx := context.Background()
	database := filepath.Join(t.TempDir(), "varve.db")
	store := openTestStore(ctx, t, database)

	repository := &movedAfterListing{Repository: store}
	disk := newAliasDisk()
	service := markerServiceOver(t, repository, markerNow, storage.Machine{Locate: everyFolderIsATop, Markers: disk, MountTops: nativeFixtureMountTops(t)})
	if _, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: nativeFixturePath(t, "/before"), MountOnly: true, WriteMarker: true}); err != nil {
		t.Fatal(err)
	}
	repository.move = func() {
		db, err := sql.Open("sqlite", database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()

		changed, err := db.Exec(`UPDATE storage_resources
SET declared_locator = ?,
    current_locator = ?
WHERE current_locator = ?`,
			nativeFixtureURI(nativeFixturePath(t, "/share")), nativeFixtureURI(nativeFixturePath(t, "/share")), nativeFixtureURI(nativeFixturePath(t, "/before")))
		if err != nil {
			t.Fatal(err)
		}
		if count, err := changed.RowsAffected(); err != nil || count != 1 {
			t.Fatalf("moved %d Filesystems, want one: %v", count, err)
		}
	}
	disk.opened = nil

	if _, err := service.MachineMarkers(ctx); err != nil {
		t.Fatal(err)
	}

	for _, opened := range disk.opened {
		if strings.EqualFold(opened, nativeFixturePath(t, "/share")) {
			t.Fatal("the report opened a network mount the Filesystem moved to after it was screened")
		}
	}
}
