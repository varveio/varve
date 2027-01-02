// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathremote"
)

// ImportFolder is the folder of a listing, opened for an import. A
// listing named by an import location is opened as directory, one
// component at a time from the root, following no symbolic link; a
// listing made in the managed store is opened as the directory of root,
// an os.Root of its folder. Each of its files is opened relative to that
// descriptor, again following no link and without waiting on a named
// pipe, and checked to be a regular file, so that no link on the way to
// the folder or inside it reads a file elsewhere and nothing put in a
// file's place blocks the read. The device a file or a directory below
// the folder is on is not looked at: stopping at another device is the
// rule of a walk of a Filesystem, not of reading a listing where its
// folder is, and a file system that stacks others, as overlayfs does, can
// report a file on another device than the directory that holds it.
type ImportFolder struct {
	root      *os.Root
	directory *os.File
}

var _ seekparquet.Source = (*ImportFolder)(nil)

// OpenImportFolder opens the folder at the absolute path location. A
// location with a symbolic link anywhere in it, or that is anything but
// a folder, is refused.
func OpenImportFolder(ctx context.Context, location string) (*ImportFolder, error) {
	directory, err := localfs.OpenDirectory(ctx, location)
	if err != nil {
		return nil, err
	}
	return &ImportFolder{directory: directory}, nil
}

// ImportFolderOf wraps an already-open os.Root as an ImportFolder; closing the
// returned ImportFolder closes root.
func ImportFolderOf(root *os.Root) *ImportFolder {
	return newImportFolder(root)
}

// newImportFolder is the import folder of root; closing it closes root.
func newImportFolder(root *os.Root) *ImportFolder {
	return &ImportFolder{root: root}
}

// Directory is the folder as OpenImportFolder opened it, which the folder
// keeps and closes; nil for a folder read through an os.Root.
func (folder *ImportFolder) Directory() *os.File {
	return folder.directory
}

// Open opens the regular file at the slash-separated name in the folder
// (openMember); through root, from the directory root opens.
func (folder *ImportFolder) Open(ctx context.Context, name string) (seekparquet.SourceFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if folder.directory != nil {
		return openMember(ctx, folder.directory, name)
	}

	directory, err := folder.root.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = directory.Close() }()
	return openMember(ctx, directory, name)
}

// errNotRegular is a name that is a link or not a regular file's, or that a
// link is on the way to. It is fs.ErrNotExist too, since no later read would
// open the name either.
var errNotRegular = fmt.Errorf("a link or not a regular file: %w", fs.ErrNotExist)

// openMember opens the regular file at the slash-separated name in
// directory, one component at a time, following no symbolic link and
// waiting on no named pipe (localfs.OpenMember). An open refused because
// the name is not a regular file's (refusedAsNotRegular), or because a link
// is on the way to it, is errNotRegular. Any other failure is returned
// as it is, for a later read to try again.
func openMember(ctx context.Context, directory *os.File, name string) (seekparquet.SourceFile, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}

	parent := directory
	release := func() {
		if parent != directory {
			_ = parent.Close()
		}
	}
	defer release()
	for {
		component, rest, nested := strings.Cut(name, "/")
		if !nested {
			break
		}
		next, err := localfs.OpenMemberDirectory(ctx, parent, component)
		if localfs.RefusedAsLink(parent, component, err) {
			return nil, &fs.PathError{Op: "open", Path: component, Err: errNotRegular}
		}
		if err != nil {
			return nil, err
		}
		release()
		parent, name = next, rest
	}

	file, err := localfs.OpenMember(ctx, parent, name)
	if err != nil {
		if refusedAsNotRegular(parent, name, err) {
			return nil, &fs.PathError{Op: "open", Path: name, Err: errNotRegular}
		}
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: errNotRegular}
	}
	return folderFile{File: file, size: info.Size()}, nil
}

// refusedAsNotRegular reports whether err, from localfs.OpenMember of name
// in directory, says that name is not a regular file's. ErrNotRegularFile
// and, for a link, ELOOP say so by themselves. A socket's ENXIO or
// EOPNOTSUPP can also be a device that failed, so it counts only when a
// look at the name finds something that is not a regular file. That look
// decides nothing for any other error: what is at the name now does not
// explain it.
func refusedAsNotRegular(directory *os.File, name string, err error) bool {
	if errors.Is(err, localfs.ErrNotRegularFile) || errors.Is(err, syscall.ELOOP) {
		return true
	}
	if !errors.Is(err, syscall.ENXIO) && !errors.Is(err, syscall.EOPNOTSUPP) {
		return false
	}
	return localfs.MemberIsNotRegular(directory, name)
}

// Close closes the folder; the dataset over it is closed first.
func (folder *ImportFolder) Close() error {
	if folder.directory != nil {
		return folder.directory.Close()
	}
	return folder.root.Close()
}

// folderFile is an opened regular file of an import folder and its size.
type folderFile struct {
	*os.File
	size int64
}

func (file folderFile) Size() int64 {
	return file.size
}

// openImportListing opens the listing at location, a key prefix in an object
// store, by its manifest (openRemoteManifest), with importOptions. release
// closes it.
func openImportListing(ctx context.Context, location string, limits seekparquet.Limits, openRemote RemoteOpener) (*swathListing, func(), error) {
	opened, err := openRemoteManifest(ctx, location, importOptions(limits), openRemote, false)
	if err != nil {
		return nil, nil, err
	}
	return opened, func() { _ = opened.Close() }, nil
}

// importOptions read a listing that stays in an object store within limits.
// They take no manifest of more bytes or parts than the contract does. A part
// is first read at its end only as far as its footer (importFooterWindow).
func importOptions(limits seekparquet.Limits) seekparquet.OpenOptions {
	limits.IndexMemory = cmp.Or(limits.IndexMemory, importIndexCeiling)
	limits.ManifestBytes = min(cmp.Or(limits.ManifestBytes, swathlist.MaxReceivedManifestBytes), swathlist.MaxReceivedManifestBytes)
	limits.Parts = min(cmp.Or(limits.Parts, reader.MaxParts), reader.MaxParts)
	options := seekparquet.OpenOptions{ManifestPath: seekparquet.ManifestName, Limits: limits}
	options.Read.MetadataPrefetchBytes = importFooterWindow
	return options
}

// openFolderListingWith opens the listing in folder with options, which
// release closes with it; an error closes the folder.
func openFolderListingWith(ctx context.Context, folder *ImportFolder, options seekparquet.OpenOptions) (*swathListing, func(), error) {
	dataset, err := reader.Open(ctx, folder, options)
	if err != nil {
		_ = folder.Close()
		return nil, nil, err
	}

	opened := &swathListing{dataset: dataset}
	release := func() {
		_ = opened.Close()
		_ = folder.Close()
	}
	return opened, release, nil
}

// openFolderManifest opens the listing in folder by its manifest's bytes
// (readManifest). release closes it with the folder, and an error closes the
// folder.
func openFolderManifest(ctx context.Context, folder *ImportFolder, options seekparquet.OpenOptions) (*swathListing, func(), error) {
	manifest, err := folder.readManifest(ctx, options.Limits.ManifestBytes)
	if err != nil {
		_ = folder.Close()
		return nil, nil, err
	}

	opened := &swathListing{folder: folder}
	opened.readManifest(ctx, folderOfManifest{ImportFolder: folder, manifest: manifest}, manifest, options)
	return opened, func() { _ = opened.Close() }, nil
}

// openRemoteManifest is openFolderManifest of the listing at location, in an
// object store, and pins the manifest it reads.
func openRemoteManifest(ctx context.Context, location string, options seekparquet.OpenOptions, openRemote RemoteOpener, inRecord bool) (*swathListing, error) {
	if swathremote.ValidateLocation(location) != nil {
		return nil, storage.ErrNotAListing
	}
	objects, err := openRemoteObjects(ctx, location, nil, nil, openRemote, inRecord)
	if err != nil {
		return nil, err
	}
	manifest, _, err := objects.ReadManifest(ctx, options.Limits.ManifestBytes)
	if err != nil {
		return nil, errors.Join(err, objects.Close())
	}

	opened := &swathListing{objects: objects}
	opened.readManifest(ctx, objectsOfManifest{ObjectSource: objects, manifest: manifest}, manifest, options)
	return opened, nil
}

// unopenedPlace is the refusal of err, met opening the place of a listing or
// reading its manifest. A place that holds no manifest, or one too long, holds
// no listing. A store that does not answer now is storage.ErrListingUnreachable,
// and any other failure that says nothing of what is there
// storage.InventoryLocationUnreadable.
func unopenedPlace(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, errNotRegular), errors.Is(err, listing.ErrLink):
		return &storage.ListingRefusal{Reason: storage.InventoryNotRegularFile}
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, listing.ErrNotDirectory), isNameTooLong(err),
		errors.Is(err, seekparquet.ErrObjectTooLarge), errors.Is(err, storage.ErrNotAListing):
		return storage.ErrNotAListing
	case storeOutage(err):
		return storage.ErrListingUnreachable
	}
	return &storage.ListingRefusal{Reason: storage.InventoryLocationUnreadable}
}

func (folder *ImportFolder) readManifest(ctx context.Context, limit int64) ([]byte, error) {
	file, err := folder.Open(ctx, seekparquet.ManifestName)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	if file.Size() > limit {
		return nil, seekparquet.ErrObjectTooLarge
	}
	manifest := make([]byte, file.Size())
	_, err = io.ReadFull(io.NewSectionReader(file, 0, file.Size()), manifest)
	return manifest, err
}

type folderOfManifest struct {
	*ImportFolder
	manifest []byte
}

// ReadManifest is the manifest read before.
func (folder folderOfManifest) ReadManifest(context.Context, int64) ([]byte, string, error) {
	return bytes.Clone(folder.manifest), "", nil
}
