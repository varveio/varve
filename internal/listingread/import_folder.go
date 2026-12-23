// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/localfs"
)

// ImportFolder is the folder of a listing, opened for an import. A
// listing named by an import location is opened as directory, one
// component at a time from the root, following no symbolic link, and
// each of its files is opened relative to that descriptor, again
// following none, so that no link on the way to the folder or inside it
// reads a file elsewhere. A listing made in the managed store is read
// through root, an os.Root of its folder. Every file opened either way is
// checked to be a regular file. The device a file or a directory below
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

// newImportFolder is the import folder of root; closing it closes root.
func newImportFolder(root *os.Root) *ImportFolder {
	return &ImportFolder{root: root}
}

// Directory is the folder as OpenImportFolder opened it, which the folder
// keeps and closes; nil for a folder read through an os.Root.
func (folder *ImportFolder) Directory() *os.File {
	return folder.directory
}

// Open opens the regular file at the slash-separated name in the folder.
// Through root, it is looked at before it is opened, and refused then
// when it is not a regular file, and looked at again once open, and
// refused when it is not that same regular file; one put in its place
// between the two is opened before it is refused. Through directory,
// openMember opens it.
func (folder *ImportFolder) Open(ctx context.Context, name string) (seekparquet.SourceFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if folder.directory != nil {
		return folder.openMember(ctx, name)
	}

	path := filepath.FromSlash(name)
	before, err := folder.root.Stat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}

	file, err := folder.root.Open(path)
	if err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) {
		_ = file.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return folderFile{File: file, size: after.Size()}, nil
}

// openMember opens the regular file at the slash-separated name in the
// folder's directory, one component at a time, following no symbolic
// link, and refuses a file at the end that is not a regular one.
func (folder *ImportFolder) openMember(ctx context.Context, name string) (seekparquet.SourceFile, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}

	parent := folder.directory
	release := func() {
		if parent != folder.directory {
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
		if err != nil {
			return nil, err
		}
		release()
		parent, name = next, rest
	}

	file, err := localfs.OpenMember(ctx, parent, name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return folderFile{File: file, size: info.Size()}, nil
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

// openImportListing opens the listing at location for an import: a
// folder on this machine (ImportFolder), or a key prefix in an object
// store (openRemoteDataset), with the import index allowance. A remote
// part is first read at its end only as far as its footer
// (importFooterWindow). release closes it.
func openImportListing(ctx context.Context, location string, indexAllowance int64) (*swathListing, func(), error) {
	return openImportListingWith(ctx, location, indexAllowance, openFolderListingWith, openRemoteDataset)
}

func openImportListingWith(
	ctx context.Context,
	location string,
	indexAllowance int64,
	openFolder func(context.Context, *ImportFolder, seekparquet.OpenOptions) (*swathListing, func(), error),
	openRemote func(context.Context, string, []byte, *objfile.ByteCache, seekparquet.OpenOptions) (*swathListing, error),
) (*swathListing, func(), error) {
	if indexAllowance == 0 {
		indexAllowance = importIndexCeiling
	}
	options := seekparquet.OpenOptions{
		ManifestPath: seekparquet.ManifestName,
		Limits:       seekparquet.Limits{IndexMemory: indexAllowance},
	}
	if RemoteLocation(location) {
		options.Read.MetadataPrefetchBytes = importFooterWindow
		opened, err := openRemote(ctx, location, nil, nil, options)
		if err != nil {
			return nil, nil, err
		}
		return opened, func() { _ = opened.Close() }, nil
	}

	folder, err := OpenImportFolder(ctx, location)
	if err != nil {
		return nil, nil, err
	}
	return openFolder(ctx, folder, options)
}

// openFolderListing opens the listing in folder with the reader's default
// options, as openFolderListingWith does.
func openFolderListing(ctx context.Context, folder *ImportFolder) (*swathListing, func(), error) {
	return openFolderListingWith(ctx, folder, seekparquet.OpenOptions{})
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
