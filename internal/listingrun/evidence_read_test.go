// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// TestManagedListingReadsItsWorkspace runs a listing of a root in a
// workspace inside that root, as the lister does, and reads it through the
// workspace's evidence: the listing left out only its own output, so it is
// full and counts the one file beside the workspace. What a listing's
// exclusions leave out is listingread's
// TestManagedListingLeftNothingOutOnlyByAnEmptyExclusionList.
func TestManagedListingReadsItsWorkspace(t *testing.T) {
	evidence, binding := listedWorkspace(t)
	read, err := evidence.ReadListing(t.Context(), binding)
	if err != nil || !read.Full || read.FileCount != 1 || read.SizeBytes == nil || *read.SizeBytes != 5 {
		t.Fatalf("settled own output exclusion: full = %t, files = %d, size = %v, err = %v", read.Full, read.FileCount, read.SizeBytes, err)
	}
}

// TestASettlementMarksItsImportStageOnceTheListingOpens reads a listing
// in its workspace as the lister settles it (ReadListingWithImportStage):
// the import stage begins once, and the listing is read. A folder whose
// listing cannot be opened begins no import stage.
func TestASettlementMarksItsImportStageOnceTheListingOpens(t *testing.T) {
	evidence, binding := listedWorkspace(t)
	began := 0
	read, err := (&listingProcess{workspaceEvidence: evidence}).ReadListingWithImportStage(t.Context(), binding, func() { began++ })
	if err != nil || read.FileCount != 1 || began != 1 {
		t.Fatalf("read = %d files, %v, import stage begun %d times, want 1 file and once", read.FileCount, err, began)
	}

	if err := os.Remove(filepath.Join(evidence.files.Folder(), "manifest.json")); err != nil {
		t.Fatal(err)
	}
	began = 0
	if _, err := (&listingProcess{workspaceEvidence: evidence}).ReadListingWithImportStage(t.Context(), binding, func() { began++ }); err == nil || began != 0 {
		t.Fatalf("a listing without its manifest = %v, import stage begun %d times, want an error and none", err, began)
	}
}

// listedWorkspace is the evidence of a listing of a root, run in a
// workspace inside that root as the lister runs it, with one file of 5
// bytes beside the workspace, and the root's binding.
func listedWorkspace(t *testing.T) (workspaceEvidence, storage.RefreshBinding) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := swathlist.OpenWorkspace(root, "inventories", "fs_one")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = workspace.Close() })
	files := workspace.Files("inv_two")
	if err := workspace.MakeFolder(files); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sibling"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Chdir(filepath.Dir(files.Folder()))
	run := swathlist.FilesystemListing(root)
	run.Output = files.FolderName()
	var log bytes.Buffer
	if code := swathlist.RunListing(t.Context(), run, io.Discard, &log); code != 0 {
		t.Fatalf("listing exited %d: %s", code, &log)
	}

	binding, err := storage.NewFilesystemRefreshBinding(storage.FormatFilesystemLocator(root))
	if err != nil {
		t.Fatal(err)
	}
	return workspaceEvidence{workspace: workspace, files: files}, binding
}
