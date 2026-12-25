// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storagepath"
)

// FixtureMachineScope is the machine scope path of the absolute path
// native.
func FixtureMachineScope(t *testing.T, native string) string {
	t.Helper()
	scope := storagepath.NativeMachinePath(native)
	if !storagepath.ValidMachinePath(scope) {
		t.Fatalf("fixture path %q is not an absolute machine path", native)
	}
	return scope
}

// WriteMachineFiles writes, under root, each file of files with its size
// in bytes, making the folders it needs.
func WriteMachineFiles(t *testing.T, root string, files map[string]int) {
	t.Helper()
	for file, size := range files {
		path := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			if !utf8.ValidString(file) && errors.Is(err, syscall.EILSEQ) {
				t.Skipf("filesystem refused the non-UTF-8 fixture name: %v", err)
			}
			t.Fatal(err)
		}
	}
}

// MachineChild is the row of rows at path; the test fails without one.
func MachineChild(t *testing.T, rows []apiv1.UsageChild, path string) apiv1.UsageChild {
	t.Helper()
	for _, row := range rows {
		if row.Path != nil && *row.Path == path {
			return row
		}
	}
	t.Fatalf("no child %q in %+v", path, rows)
	return apiv1.UsageChild{}
}

// ListingWithRootAllocation lists root, kept to its filesystem, into a
// dataset of its own whose manifest records allocated as the root
// directory's allocated bytes, and returns the dataset.
func ListingWithRootAllocation(t *testing.T, root string, allocated *int64) string {
	t.Helper()
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: root, Output: dataset, Metadata: FilesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}
	EditManifest(t, dataset, func(manifest map[string]any) {
		extension := Extension(manifest)
		facts, ok := extension["root_directory"].(map[string]any)
		if !ok {
			facts = make(map[string]any)
			extension["root_directory"] = facts
		}
		facts["allocated_bytes"] = allocated
	})
	return dataset
}

// ImportMachineListing creates directory name under parent, adds it as a
// Filesystem on record, and imports a listing of it in use with finish,
// published, and optional partial coverage.
func (record *Record) ImportMachineListing(t *testing.T, parent, name string, finish, published time.Time, partial bool) apiv1.Storage {
	t.Helper()
	path := filepath.Join(parent, name)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	filesystem := record.AddFilesystem(t, path)
	dataset := OneFilesystemListing(t, path)
	EditManifest(t, dataset, func(manifest map[string]any) {
		extension := Extension(manifest)
		extension["published_at"] = published
		coverage := extension["coverage"].(map[string]any)
		coverage["listing_started_at"] = finish.Add(-time.Minute)
		coverage["listing_finished_at"] = finish
		if partial {
			coverage["complete"] = false
			coverage["unreadable"] = 2
		}
	})
	if err := record.ImportInUse(t.Context(), filesystem.ID, dataset); err != nil {
		t.Fatal(err)
	}
	return filesystem
}
