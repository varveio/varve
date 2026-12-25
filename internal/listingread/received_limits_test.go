// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// TestReceivedListingIsReadWithinItsLimits opens again a listing whose
// manifest.json, padded past swathlist.MaxReceivedManifestBytes, a
// received inventory's handle records: the opening is refused by the
// reader's limit, before anything else is read, where an external
// inventory's is opened with the reader's defaults. A received listing
// opened within the limits walks with receivedWalkWorkers, and one past a
// host's lower limit (Options.Datasets) is refused by it.
func TestReceivedListingIsReadWithinItsLimits(t *testing.T) {
	disk := t.TempDir()
	if err := os.WriteFile(filepath.Join(disk, "f"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	location := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: disk, Output: location, OneFileSystem: true, Metadata: "stat", Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile(filepath.Join(location, seekparquet.ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	digest := func(manifest []byte) string {
		sum := sha256.Sum256(manifest)
		return hex.EncodeToString(sum[:])
	}

	opened, err := openRecordedDataset(t.Context(), storage.InventoryHandleRecord{Location: location, ManifestSHA256: digest(manifest), Received: true}, nil, DatasetReads{})
	if err != nil {
		t.Fatal(err)
	}
	if opened.walkWorkers != receivedWalkWorkers {
		t.Errorf("walk workers = %d, want %d", opened.walkWorkers, receivedWalkWorkers)
	}
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}

	// A host's lower limit applies to a received listing as well, though
	// the listing is within receivedLimits.
	handle := storage.InventoryHandleRecord{Location: location, ManifestSHA256: digest(manifest), Received: true}
	_, err = openRecordedDataset(t.Context(), handle, nil, DatasetReads{Limits: seekparquet.Limits{ManifestBytes: int64(len(manifest)) - 1}})
	var hostLimit *seekparquet.LimitError
	if !errors.As(err, &hostLimit) || hostLimit.Limit != seekparquet.LimitManifestBytes {
		t.Fatalf("a received listing past the host's manifest limit = %v, want the manifest's limit", err)
	}

	padded := append(bytes.TrimRight(manifest, "\n"), bytes.Repeat([]byte(" "), swathlist.MaxReceivedManifestBytes)...)
	if err := os.WriteFile(filepath.Join(location, seekparquet.ManifestName), padded, 0o600); err != nil {
		t.Fatal(err)
	}
	external := storage.InventoryHandleRecord{Location: location, ManifestSHA256: digest(padded)}
	opened, err = openRecordedDataset(t.Context(), external, nil, DatasetReads{})
	if err != nil {
		t.Fatalf("an external listing = %v, want it opened", err)
	}
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}

	received := external
	received.Received = true
	_, err = openRecordedDataset(t.Context(), received, nil, DatasetReads{})
	var limit *seekparquet.LimitError
	if !errors.As(err, &limit) || limit.Limit != seekparquet.LimitManifestBytes {
		t.Fatalf("a received listing = %v, want the manifest's limit", err)
	}
}

// TestCopyableFiles is api/v1/spec/api/commitInventory-checks.md#a-manifest-the-server-takes
// for a listing the server copies.
func TestCopyableFiles(t *testing.T) {
	digest := hex.EncodeToString(make([]byte, sha256.Size))
	for name, test := range map[string]struct {
		paths    []string
		noDigest bool
		want     bool
	}{
		"paths that differ":                    {paths: []string{"data/part-0", "data/part-1", "Data/part-2"}, want: true},
		"no file":                              {want: true},
		"a character Windows has not":          {paths: []string{"data/part:0"}},
		"a device of Windows":                  {paths: []string{"data/con.parquet"}},
		"a final space":                        {paths: []string{"data /part-0"}},
		"a component of 256 bytes":             {paths: []string{strings.Repeat("p", 256)}},
		"a component of 255 bytes":             {paths: []string{strings.Repeat("p", 255)}, want: true},
		"no SHA-256":                           {paths: []string{"data/part-0"}, noDigest: true},
		"another case":                         {paths: []string{"data/part-0", "data/Part-0"}},
		"another case of a folder":             {paths: []string{"data/part-0", "DATA/part-0"}},
		"another case of the manifest":         {paths: []string{"MANIFEST.json"}},
		"the manifest":                         {paths: []string{"manifest.json"}},
		"another case of a letter with accent": {paths: []string{"\u00e9", "\u00c9"}},
		"another small form of a letter":       {paths: []string{"\u03c3", "\u03c2"}},
	} {
		t.Run(name, func(t *testing.T) {
			var files []seekparquet.PartFile
			for _, path := range test.paths {
				file := seekparquet.PartFile{Path: path, SHA256: digest}
				if test.noDigest {
					file.SHA256 = ""
				}
				files = append(files, file)
			}
			if got := copyable(files); got != test.want {
				t.Errorf("copyable %q = %t, want %t", test.paths, got, test.want)
			}
		})
	}
}
