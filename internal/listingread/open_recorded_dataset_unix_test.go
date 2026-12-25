// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread

import (
	"os"
	"path/filepath"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestOpenRecordedDatasetWithHeldHomeStaysBoundAfterRename verifies that
// openRecordedDataset stays anchored to ListingHomeFolder after ListingHome is
// renamed and replaced by a symlink to another directory, and refuses
// a managed handle whose path falls outside ListingHome.
func TestOpenRecordedDatasetWithHeldHomeStaysBoundAfterRename(t *testing.T) {
	base := t.TempDir()
	homeDir := filepath.Join(base, "home-a")
	movedDir := filepath.Join(base, "home-a-moved")
	decoyDir := filepath.Join(base, "home-b")

	realLoc := filepath.Join(homeDir, "inventories", "bk_one", "inv_one")
	decoyLoc := filepath.Join(decoyDir, "inventories", "bk_one", "inv_one")
	if err := os.CopyFS(realLoc, os.DirFS(swathtest.Dataset(t, swathtest.S3Objects))); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(decoyLoc, os.DirFS(swathtest.Dataset(t, swathtest.LocalEntries))); err != nil {
		t.Fatal(err)
	}

	realDS, err := reader.OpenDir(t.Context(), realLoc, seekparquet.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	realDigest := ManifestSHA256(realDS.Metadata())
	_ = realDS.Close()

	decoyDS, err := reader.OpenDir(t.Context(), decoyLoc, seekparquet.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	decoyDigest := ManifestSHA256(decoyDS.Metadata())
	_ = decoyDS.Close()

	held, err := localfs.OpenFolder(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	if err := os.Rename(homeDir, movedDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(decoyDir, homeDir); err != nil {
		t.Fatal(err)
	}

	reads := DatasetReads{listingHome: homeDir, listingHomeFolder: held}
	opened, err := openRecordedDataset(t.Context(), storage.InventoryHandleRecord{
		Location:       realLoc,
		ManifestSHA256: realDigest,
		Managed:        true,
	}, nil, reads)
	if err != nil {
		t.Fatalf("openRecordedDataset after home rename = %v", err)
	}
	gotDigest := ManifestSHA256(opened.Metadata())
	_ = opened.Close()
	if gotDigest != realDigest {
		t.Fatalf("opened digest = %s, want home A %s", gotDigest, realDigest)
	}

	// Asking for the decoy digest through home A's path must NOT resolve
	// into the symlinked decoy directory.
	if _, err := openRecordedDataset(t.Context(), storage.InventoryHandleRecord{
		Location:       realLoc,
		ManifestSHA256: decoyDigest,
		Managed:        true,
	}, nil, reads); err == nil {
		t.Fatalf("openRecordedDataset resolved into symlinked decoy directory")
	}

	// A managed location outside ListingHome must be refused.
	if _, err := openRecordedDataset(t.Context(), storage.InventoryHandleRecord{
		Location:       decoyLoc,
		ManifestSHA256: decoyDigest,
		Managed:        true,
	}, nil, reads); err == nil {
		t.Fatalf("openRecordedDataset accepted managed location outside ListingHome")
	}
}
