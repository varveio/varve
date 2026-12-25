// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/testtemp"
)

// TestHoldListingHoldsWhatTheManifestNames gives the manifest and each part
// once, with their sizes, and leaves out what else the folder holds.
func TestHoldListingHoldsWhatTheManifestNames(t *testing.T) {
	const manifest = `{"parts": [{"path": "data/b"}, {"path": "a"}, {"path": "data/b"}]}`
	path := testDir(t)
	for name, content := range map[string]string{manifestName: manifest, "a": "1", "data/b": "22", "run.json": "{}"} {
		writeTestFile(t, filepath.Join(path, filepath.FromSlash(name)), content)
	}
	held, err := holdListingAt(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	want := []HeldFile{{manifestName, int64(len(manifest))}, {"data/b", 2}, {"a", 1}}
	sum := sha256.Sum256([]byte(manifest))
	if !slices.Equal(held.Files, want) || held.Bytes != int64(len(manifest))+3 || held.ManifestSHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("held = %+v, %d bytes, %s, want %+v", held.Files, held.Bytes, held.ManifestSHA256, want)
	}
	file, err := held.Open(held.Files[1])
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if content, err := io.ReadAll(file); err != nil || string(content) != "22" {
		t.Errorf("data/b = %q, %v", content, err)
	}
}

func holdListingAt(t *testing.T, path string) (*HeldListing, error) {
	t.Helper()
	folder, err := localfs.OpenFolder(path)
	if err != nil {
		t.Fatal(err)
	}
	return HoldListing(folder)
}

func TestHoldListingRefusesWhatIsNotWhole(t *testing.T) {
	manifest := func(path string) string { return `{"parts": [{"path": "` + path + `"}]}` }
	for _, test := range []struct {
		name  string
		make  func(t *testing.T, path string)
		words string
	}{
		{"no manifest", func(*testing.T, string) {}, manifestName},
		{"a manifest that is not JSON", func(t *testing.T, path string) { writeTestFile(t, filepath.Join(path, manifestName), "x") }, manifestName},
		{"a part that is not there", func(t *testing.T, path string) {
			writeTestFile(t, filepath.Join(path, manifestName), manifest("data/gone"))
		}, "gone"},
		{"a part that is a folder", func(t *testing.T, path string) {
			writeTestFile(t, filepath.Join(path, manifestName), manifest("part"))
			if err := os.Mkdir(filepath.Join(path, "part"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "part is not a regular file"},
		{"a part that a link leads to", func(t *testing.T, path string) {
			writeTestFile(t, filepath.Join(path, manifestName), manifest("part"))
			testtemp.DirectoryLink(t, testDir(t), filepath.Join(path, "part"))
		}, "part is not a regular file"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := testDir(t)
			test.make(t, path)
			if _, err := holdListingAt(t, path); err == nil || !strings.Contains(err.Error(), test.words) {
				t.Errorf("HoldListing = %v, want an error with %q", err, test.words)
			}
		})
	}
}
