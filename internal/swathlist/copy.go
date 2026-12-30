// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
)

// MaxReceivedManifestBytes is the longest manifest.json a received listing may
// have, read whole in memory at every opening of the listing. That is the
// manifest of a listing larger than a drop-off holds: Swath writes under 1 KiB
// for each part of about 8 MiB of rows.
const MaxReceivedManifestBytes = 16 << 20

const copyStep = 1 << 20

// ReadReceivedFunc opens and validates a staged listing folder.
type ReadReceivedFunc func(ctx context.Context, open func() (*os.Root, error), binding storage.RefreshBinding, check storage.ManifestCheck) (storage.ImportedListing, error)

type listingInbox struct {
	root              string
	home              *localfs.Folder
	inventoriesFolder string
	readReceived      ReadReceivedFunc
}

// NewListingInbox returns a storage.ListingInbox that stages copied listings
// under root/inventoriesFolder and reads them via readReceived.
func NewListingInbox(root, inventoriesFolder string, readReceived ReadReceivedFunc) storage.ListingInbox {
	return listingInbox{root: root, inventoriesFolder: inventoriesFolder, readReceived: readReceived}
}

// NewListingInboxIn returns a storage.ListingInbox that stages copied listings
// under home's subdirectory inventoriesFolder without reopening home by path,
// and reads them via readReceived. The caller owns home, must keep it open
// while the inbox is in use, and is responsible for closing it.
func NewListingInboxIn(home *localfs.Folder, inventoriesFolder string, readReceived ReadReceivedFunc) storage.ListingInbox {
	return listingInbox{home: home, inventoriesFolder: inventoriesFolder, readReceived: readReceived}
}

func (inbox listingInbox) Copy(ctx context.Context, id extid.StorageID, drop storage.DropOff) (storage.CopiedListing, error) {
	var (
		copied *CopiedListing
		err    error
	)
	if inbox.home != nil {
		copied, err = CopyListingIn(ctx, inbox.home, inbox.inventoriesFolder, id.String(), drop)
	} else {
		copied, err = CopyListing(ctx, inbox.root, inbox.inventoriesFolder, id.String(), drop)
	}
	if err != nil {
		return nil, err
	}
	copied.readReceived = inbox.readReceived
	return copied, nil
}

func (inbox listingInbox) Sweep(ctx context.Context, id extid.StorageID, recorded func(context.Context, extid.Payload) (bool, error)) error {
	now := time.Now()
	if inbox.home != nil {
		staged := SweepAbandonedStagingIn(inbox.home, inbox.inventoriesFolder, id.String(), now)
		return errors.Join(staged, SweepUnrecordedInventoriesIn(ctx, inbox.home, inbox.inventoriesFolder, id.String(), now, namedBy(ctx, recorded)))
	}
	staged := SweepAbandonedStaging(inbox.root, inbox.inventoriesFolder, id.String(), now)
	return errors.Join(staged, SweepUnrecordedInventories(ctx, inbox.root, inbox.inventoriesFolder, id.String(), now, namedBy(ctx, recorded)))
}

func (inbox listingInbox) SweepAll(ctx context.Context, recorded func(context.Context, extid.Payload) (bool, error)) error {
	home := inbox.home
	if home == nil {
		opened, err := localfs.OpenFolder(inbox.root)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("open the record's home: %w", err)
		}
		defer opened.Close()
		home = opened
	}
	now := time.Now()
	return eachStorageFolder(ctx, home, inbox.inventoriesFolder, func(storageID string) error {
		staged := SweepAbandonedStagingIn(home, inbox.inventoriesFolder, storageID, now)
		return errors.Join(staged, SweepUnrecordedInventoriesIn(ctx, home, inbox.inventoriesFolder, storageID, now, namedBy(ctx, recorded)))
	})
}

// namedBy is recorded for the name of a folder. One that is no inventory's ID
// stays.
func namedBy(ctx context.Context, recorded func(context.Context, extid.Payload) (bool, error)) func(name string) (bool, error) {
	return func(name string) (bool, error) {
		inventory, err := extid.ParseInventoryID(name)
		if err != nil {
			return true, nil
		}
		return recorded(ctx, inventory.Payload)
	}
}

// CopiedListing is the copy of a listing at a drop-off, in a staging folder. It
// is the manifest alone until CopyParts has succeeded. The drop-off has to stay
// held until then.
type CopiedListing struct {
	*staging
	drop          storage.DropOff
	readReceived  ReadReceivedFunc
	manifestBytes int64
}

// CopyListing copies the manifest.json of the listing at drop into a new
// staging folder of storageID, in home's folder inventories. Folders that are
// missing are made owner-only. It reserves the bytes at drop first.
//
// A manifest that is not there or is longer than MaxReceivedManifestBytes is
// storage.ErrNotAListing. One that is no regular file, or cannot be read, is a
// *storage.ListingRefusal. A disk that does not take the copy is UNAVAILABLE.
// On any failure nothing of the copy is left.
func CopyListing(ctx context.Context, home, inventories, storageID string, drop storage.DropOff) (*CopiedListing, error) {
	staged, err := newStaging(home, inventories, storageID)
	if err != nil {
		return nil, notCopied(fmt.Errorf("create the folder of a copy: %w", err))
	}
	return copyManifestInto(ctx, staged, drop)
}

// CopyListingIn is CopyListing relative to the already-open folder home without
// reopening home by path. The caller owns home and is responsible for closing
// it.
func CopyListingIn(ctx context.Context, home *localfs.Folder, inventories, storageID string, drop storage.DropOff) (*CopiedListing, error) {
	staged, err := newStagingIn(home, inventories, storageID)
	if err != nil {
		return nil, notCopied(fmt.Errorf("create the folder of a copy: %w", err))
	}
	return copyManifestInto(ctx, staged, drop)
}

func copyManifestInto(ctx context.Context, staged *staging, drop storage.DropOff) (*CopiedListing, error) {
	copied := &CopiedListing{staging: staged, drop: drop}
	if err := copied.copyManifest(ctx); err != nil {
		return nil, errors.Join(err, staged.Discard())
	}
	return copied, nil
}

// Read validates and reads the copied listing through the inbox's reader.
func (copied *CopiedListing) Read(ctx context.Context, binding storage.RefreshBinding, check storage.ManifestCheck) (storage.ImportedListing, error) {
	if copied.readReceived == nil {
		return storage.ImportedListing{}, errors.New("copied listing has no reader configured")
	}
	return copied.readReceived(ctx, copied.Open, binding, check)
}

func (copied *CopiedListing) copyManifest(ctx context.Context) error {
	source, size, err := openSource(ctx, copied.drop, manifestName)
	if errors.Is(err, fs.ErrNotExist) || err == nil && size > MaxReceivedManifestBytes {
		err = storage.ErrNotAListing
	}
	if source != nil {
		defer source.Close()
	}
	if err != nil {
		return err
	}
	if err := copied.drop.Reserve(ctx, size); err != nil {
		return err
	}

	manifest, err := readAllBounded(ctx, source, size+1)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return unreadableSource
	}
	if int64(len(manifest)) > MaxReceivedManifestBytes {
		return storage.ErrNotAListing
	}
	if int64(len(manifest)) != size {
		return &storage.ListingRefusal{Reason: storage.InventoryDigestMismatch}
	}
	copied.manifestBytes = int64(len(manifest))

	file, err := copied.folder().CreateFile(manifestName)
	if err != nil {
		return notCopied(err)
	}
	_, err = file.Write(manifest)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return notCopied(err)
	}
	return nil
}

func readAllBounded(ctx context.Context, r io.Reader, limit int64) ([]byte, error) {
	var out []byte
	buf := make([]byte, min(int64(copyStep), max(limit, 1)))
	remaining := limit
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := r.Read(buf[:min(int64(len(buf)), remaining)])
		if n > 0 {
			out = append(out, buf[:n]...)
			remaining -= int64(n)
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (copied *CopiedListing) folder() *localfs.Folder { return copied.heldFolder }

// CopyParts copies files, those that the manifest names, in their order. It
// first reserves at the drop-off the bytes that they and the manifest hold
// together, by the manifest's sizes.
//
// The first file that is missing or not regular, or whose size or SHA-256 is
// not the manifest's, is a *storage.ListingRefusal that names it. A disk that
// does not take the copy is UNAVAILABLE. The caller discards what a failure
// leaves.
func (copied *CopiedListing) CopyParts(ctx context.Context, files []storage.ListedFile) error {
	return copied.copyParts(ctx, files, (*localfs.Folder).Sync)
}

func (copied *CopiedListing) copyParts(ctx context.Context, files []storage.ListedFile, syncFn func(*localfs.Folder) error) error {
	total := copied.manifestBytes
	for _, file := range files {
		total += file.Bytes
	}
	if err := copied.drop.Reserve(ctx, total); err != nil {
		return err
	}

	folder := copied.folder()
	folders := map[string]bool{".": true}
	buffer := make([]byte, copyStep)
	for _, file := range files {
		if err := copied.copyPart(ctx, folder, file, buffer); err != nil {
			return err
		}
		for name := path.Dir(file.Path); name != "."; name = path.Dir(name) {
			folders[name] = true
		}
	}
	// The files at the drop-off are deleted once the copy is recorded. Keep
	// syncs the folders above.
	for _, name := range slices.Sorted(maps.Keys(folders)) {
		if err := syncDir(folder, name, syncFn); err != nil {
			return notCopied(err)
		}
	}
	return nil
}

// syncDir opens the existing directory at name under top without creating any
// directory and calls syncFn on it. "." is top itself.
func syncDir(top *localfs.Folder, name string, syncFn func(*localfs.Folder) error) error {
	if name == "." {
		return syncFn(top)
	}
	first, rest, deeper := strings.Cut(name, "/")
	if !deeper {
		rest = "."
	}
	folder, err := top.Folder(first)
	if err != nil {
		return err
	}
	defer folder.Close()
	return syncDir(folder, rest, syncFn)
}

func (copied *CopiedListing) copyPart(ctx context.Context, folder *localfs.Folder, file storage.ListedFile, buffer []byte) error {
	refuse := func(reason storage.InvalidInventoryReason) error {
		return &storage.ListingRefusal{Reason: reason, Part: file.Path}
	}
	source, size, err := openSource(ctx, copied.drop, file.Path)
	var refusal *storage.ListingRefusal
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return refuse(storage.InventoryPartMissing)
	case errors.As(err, &refusal) && refusal.Reason == storage.InventoryNotRegularFile:
		return refuse(refusal.Reason)
	case err != nil:
		return err
	}
	defer source.Close()
	if size != file.Bytes {
		return refuse(storage.InventoryPartMismatch)
	}

	target, err := folder.CreatePath(file.Path)
	if errors.Is(err, fs.ErrExist) || errors.Is(err, localfs.ErrNotFolder) {
		// This disk takes the paths of two parts for one.
		return storage.ErrNotAListing
	}
	if err != nil {
		return notCopied(err)
	}
	digest := sha256.New()
	// No more than a byte past the size is read, and none past it kept.
	left := size
	for {
		if ctx.Err() != nil {
			return errors.Join(ctx.Err(), target.Close())
		}
		n, err := source.Read(buffer[:min(int64(len(buffer)), left+1)])
		if int64(n) > left {
			_ = target.Close()
			return refuse(storage.InventoryPartMismatch)
		}
		left -= int64(n)
		digest.Write(buffer[:n])
		if _, err := target.Write(buffer[:n]); err != nil {
			return notCopied(errors.Join(err, target.Close()))
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = target.Close()
			return unreadableSource
		}
	}
	if err := errors.Join(target.Sync(), target.Close()); err != nil {
		return notCopied(err)
	}
	if left != 0 || hex.EncodeToString(digest.Sum(nil)) != file.SHA256 {
		return refuse(storage.InventoryPartMismatch)
	}
	return nil
}

// unreadableSource is a drop-off that the server's own disk does not read.
var unreadableSource error = &storage.ListingRefusal{Reason: storage.InventoryLocationUnreadable}

// openSource opens the file name of the drop-off, and tells its size. One that
// is not there matches fs.ErrNotExist. Any other failure is a
// *storage.ListingRefusal that names no part.
func openSource(ctx context.Context, drop storage.DropOff, name string) (*os.File, int64, error) {
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	file, err := drop.OpenFile(name)
	switch {
	case errors.Is(err, localfs.ErrNotRegularFile):
		return nil, 0, &storage.ListingRefusal{Reason: storage.InventoryNotRegularFile}
	case errors.Is(err, fs.ErrNotExist):
		return nil, 0, err
	case err != nil:
		return nil, 0, unreadableSource
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, 0, unreadableSource
	}
	return file, info.Size(), nil
}

// notCopied is the answer to err, the refusal of the server's disk to keep a
// copy. No portable error tells a full disk, UNAVAILABLE by the contract, from
// its other refusals. A link, or something else, in the place of one of Varve's
// folders is a *storage.ListingRefusal.
func notCopied(err error) error {
	if errors.Is(err, ErrNotRealFolder) || errors.Is(err, localfs.ErrNotFolder) {
		return &storage.ListingRefusal{Reason: storage.InventoryNotRegularFile}
	}
	return apierr.Wrap(apierr.CodeUnavailable, "the server's disk cannot keep a copy of the listing now", nil, apierr.RecordFailure(err))
}
