// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/varveio/varve/internal/localfs"
)

// HeldListing is a listing in a folder of this machine, to put at a server's
// drop-off.
type HeldListing struct {
	// ManifestSHA256 is the hex SHA-256 of the manifest's bytes.
	ManifestSHA256 string

	// Files are the manifest and then the parts it names, each once.
	Files []HeldFile

	// Bytes is what the files hold together.
	Bytes int64

	folder *localfs.Folder
}

// HeldFile is a file of a held listing. Name is its path in it, components
// joined by "/".
type HeldFile struct {
	Name  string
	Bytes int64
}

type namedParts struct {
	Parts []struct {
		Path string `json:"path"`
	} `json:"parts"`
}

// NoListingError is why a folder that can be read holds no listing to send.
// Found says what is there in place of one.
type NoListingError struct{ Found string }

func (failure *NoListingError) Error() string { return failure.Found }

// HoldListing holds the listing in folder, which it then owns: the caller
// closes the listing. No link in folder is followed. A folder is a
// *NoListingError without a manifest of at most MaxReceivedManifestBytes, or
// when a file the manifest names is not a regular file.
func HoldListing(folder *localfs.Folder) (*HeldListing, error) {
	held := &HeldListing{folder: folder}
	if err := held.read(); err != nil {
		return nil, errors.Join(err, folder.Close())
	}
	return held, nil
}

func (held *HeldListing) read() error {
	manifest, err := held.manifest()
	if err != nil {
		return err
	}
	sum := sha256.Sum256(manifest)
	held.ManifestSHA256 = hex.EncodeToString(sum[:])
	var named namedParts
	if err := json.Unmarshal(manifest, &named); err != nil {
		return &NoListingError{manifestName + " is not a listing's manifest"}
	}

	names, seen := []string{manifestName}, map[string]bool{manifestName: true}
	for _, part := range named.Parts {
		// A file whose rows several entries select is one file.
		if !seen[part.Path] {
			seen[part.Path] = true
			names = append(names, part.Path)
		}
	}
	for _, name := range names {
		size, err := held.look(name)
		if err != nil {
			return err
		}
		held.Files = append(held.Files, HeldFile{Name: name, Bytes: size})
		held.Bytes += size
	}
	return nil
}

func (held *HeldListing) manifest() ([]byte, error) {
	file, err := held.open(manifestName)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	manifest, err := io.ReadAll(io.LimitReader(file, MaxReceivedManifestBytes+1))
	if err == nil && len(manifest) > MaxReceivedManifestBytes {
		return nil, &NoListingError{fmt.Sprintf("%s is longer than %d bytes", manifestName, int64(MaxReceivedManifestBytes))}
	}
	return manifest, err
}

func (held *HeldListing) look(name string) (int64, error) {
	file, err := held.open(name)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func (held *HeldListing) open(name string) (*os.File, error) {
	file, err := held.folder.OpenPath(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, &NoListingError{name + " is not there"}
	case errors.Is(err, localfs.ErrNotRegularFile):
		return nil, &NoListingError{name + " is not a regular file"}
	}
	return file, err
}

// Open opens a file of the listing to read it.
func (held *HeldListing) Open(file HeldFile) (*os.File, error) {
	return held.folder.OpenPath(file.Name)
}

// Close closes the listing.
func (held *HeldListing) Close() error { return held.folder.Close() }
