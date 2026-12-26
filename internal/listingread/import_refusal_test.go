// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestImportGivesTheFaultItMeetsFirst imports a listing whose key indexes are
// all past the memory and one of whose parts has no footer: a folder has
// every footer read before any index, and an object store each part's own.
func TestImportGivesTheFaultItMeetsFirst(t *testing.T) {
	for _, test := range []struct {
		name   string
		part   string
		remote bool
		want   error
	}{
		{"folder, first part", "part-00000.parquet", false, storage.ErrNotAListing},
		{"folder, second part", "part-00001.parquet", false, storage.ErrNotAListing},
		{"object store, first part", "part-00000.parquet", true, storage.ErrNotAListing},
		{"object store, second part", "part-00001.parquet", true, storage.ErrIndexLimit},
	} {
		t.Run(test.name, func(t *testing.T) {
			location := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
			path := filepath.Join(location, "data", test.part)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, make([]byte, info.Size()), 0o600); err != nil {
				t.Fatal(err)
			}
			if test.remote {
				swathtest.ServeS3(t, location)
				location = "s3://datasets/run/"
			}

			reader := importListings{limits: &settings{importIndex: 1}}
			if _, err := reader.ReadListing(t.Context(), location, s3FixtureBinding(t), anyManifest); !errors.Is(err, test.want) {
				t.Errorf("import = %v, want %v", err, test.want)
			}
		})
	}
}

// TestImportOfAFolderTheSystemCannotRead fails the open of a manifest with
// an error of the system, which says nothing of the listing.
func TestImportOfAFolderTheSystemCannotRead(t *testing.T) {
	folder, err := OpenImportFolder(t.Context(), swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects)))
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()

	for _, failure := range []syscall.Errno{syscall.EACCES, syscall.EIO, syscall.EMFILE} {
		_, err := folder.readManifest(&failingOpen{Context: t.Context(), failure: failure}, 1<<20)
		refused, ok := errors.AsType[*storage.ListingRefusal](unopenedPlace(t.Context(), err))
		if !ok || refused.Reason != "location_unreadable" {
			t.Errorf("%v: %v, want location_unreadable", failure, unopenedPlace(t.Context(), err))
		}
	}
}

// TestCheckPartFilesTreatsRegularFileAsMissingPart tests the unexported
// openFolderImport/checkParts boundary directly (below the composed import
// flow in import_refusal_compose_test.go) so a regression in ImportFolder's
// part classification is caught without service/HTTP error remapping.
func TestCheckPartFilesTreatsRegularFileAsMissingPart(t *testing.T) {
	location := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	dataPath := filepath.Join(location, "data")
	if err := os.RemoveAll(dataPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataPath, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}

	opened, release, err := openFolderImport(t.Context(), location, importOptions(seekparquet.Limits{}).Limits)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	err = opened.checkParts(t.Context(), false)
	refused, ok := errors.AsType[*storage.ListingRefusal](err)
	if !ok || refused.Reason != storage.InventoryPartMissing || refused.Part != "data/part-00000.parquet" {
		t.Fatalf("checkParts = %v, want ListingRefusal{Reason: part_missing, Part: data/part-00000.parquet}", err)
	}
}
