// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
)

// layout names what swath writes in one folder: the files whose names
// file accepts, and the folders named in folders, each with its own layout.
// Nothing else in the folder is swath's.
type layout struct {
	file    func(name string) bool
	folders map[string]layout
}

// Cleanup accepts only complete part and spill names written by swath.
var (
	partName            = regexp.MustCompile(`\Apart-[0-9]{5}\.parquet\z`).MatchString
	unpublishedPartName = regexp.MustCompile(`\Apart-[0-9]{5}\.parquet(\.claimed)?\z`).MatchString
	spillName           = regexp.MustCompile(`\A[0-9]{8}\.spill\z`).MatchString
	durableSpillName    = regexp.MustCompile(`\A(ledger|[0-9a-f]{32}\.spill)\z`).MatchString
)

// runLayout is what the pinned swath writes in a run folder that Varve's
// lister starts (never with --overwrite, so never a workspace's next
// dataset): the files of the dataset's top, the parts published in data,
// and swath's workspace with its lock, journal, progress and stack dumps,
// unpublished and suspect parts, and spill files with their durable ledger.
var runLayout = layout{
	file: datasetFile,
	folders: map[string]layout{
		"data": {file: partName},
		swathWorkspace: {
			file: workspaceFile,
			folders: map[string]layout{
				"parts":   {file: unpublishedPartName},
				"suspect": {file: partName},
				"spill": {
					file:    spillName,
					folders: map[string]layout{"durable": {file: durableSpillName}},
				},
			},
		},
	},
}

// datasetFiles are the files swath writes at the top of a run folder.
var datasetFiles = []string{manifestName, "run.json", "error.json", "cuts.txt", "commit.json"}

// errNotOwnFolder reports a folder whose name holds something else, a
// symbolic link included.
var errNotOwnFolder = errors.New("not a folder")

// errOtherDevice is a folder on another device than the folder that holds
// it, a mount point, where the lister wrote nothing. It is errNotOwnFolder
// too.
var errOtherDevice = fmt.Errorf("%w: on another device", errNotOwnFolder)

// cleanupOps holds the filesystem and version-pruning dependencies of cleanup
// operations. The zero value uses the platform's own device lookup,
// refresh.PruneIn, and no lock-wait observer.
type cleanupOps struct {
	deviceOf   func(fs.FileInfo) (uint64, bool)
	prune      func(context.Context, *os.Root, []string) error
	onLockWait func(how int)
}

func (ops cleanupOps) device(info fs.FileInfo) (uint64, bool) {
	if ops.deviceOf != nil {
		return ops.deviceOf(info)
	}
	return fileDevice(info)
}

// RemoveInventoryFiles removes what Varve's lister wrote for the inventory
// files names, whose row a committed transaction deleted, and nothing
// else. Through the held run folder, it first removes Swath's snapshot
// pointer and later versions (pruneVersions), then removes the entries
// from the initial listing by their known names (runLayout). A manifest
// names nothing to remove.
// Beside it: the owner and supervisor locks and the report and log of
// each of attempts attempts. A folder is removed when that leaves it
// empty; the storage's folder stays. A file or folder another program put
// there stays, and so does the folder that holds it. Versions that cannot
// be removed leave every file of the inventory but the pointer as it is,
// and the error says why.
//
// The owner lock is held exclusive from before the versions are removed
// until after its file is, so that a folder refresh that writes a version
// either finishes first or writes none (LockVersions).
//
// The storage's folder is reached from the filesystem's root one component
// at a time without following a symbolic link, and a link on that path
// refuses the removal with an error matching errNotOwnFolder. The
// inventories folder and the storage's folder below the home, and every
// folder below them, are left with everything in them when on another
// device than the folder that holds them, a mount point: Varve and swath
// wrote nothing there. Below the storage's folder, a link is removed as a
// link where swath writes a file, and left with everything behind it where
// swath writes a folder. An entry already gone is no error, so the same
// call can be repeated after a crash.
func RemoveInventoryFiles(ctx context.Context, files InventoryFiles, attempts int64) error {
	return (cleanupOps{}).removeInventoryFiles(ctx, files, attempts)
}

// RemoveInventoryFilesIn is RemoveInventoryFiles relative to the already-open
// listing home folder home without reopening home by path. The caller owns
// home and is responsible for closing it.
func RemoveInventoryFilesIn(ctx context.Context, home *localfs.Folder, inventories, storageID, inventoryID string, attempts int64) error {
	return (cleanupOps{}).removeInventoryFilesIn(ctx, home, inventories, storageID, inventoryID, attempts)
}

func (ops cleanupOps) removeInventoryFiles(ctx context.Context, files InventoryFiles, attempts int64) error {
	folder, err := ops.openPathNoFollow(files.dir, 2)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errOtherDevice) {
		return nil
	}
	if err != nil {
		return err
	}
	defer folder.Close()
	return ops.removeInventoryInStorage(ctx, folder, files, attempts)
}

func (ops cleanupOps) removeInventoryFilesIn(ctx context.Context, home *localfs.Folder, inventories, storageID, inventoryID string, attempts int64) error {
	folder, err := ops.openManagedIn(home, inventories, storageID)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errOtherDevice) {
		return nil
	}
	if err != nil {
		return err
	}
	defer folder.Close()
	return ops.removeInventoryInStorage(ctx, folder, InventoryFiles{dir: filepath.Clean(folder.Name()), id: inventoryID}, attempts)
}

func (ops cleanupOps) removeInventoryInStorage(ctx context.Context, folder *os.Root, files InventoryFiles, attempts int64) error {
	run, err := ops.openOwnFolder(folder, files.id)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errNotOwnFolder) {
		return err
	}

	var versions *Lock
	var errs []error
	if run != nil {
		defer run.Close()
		versions, err = pruneVersions(ctx, folder, run, files, ops)
		if err != nil {
			return err
		}

		errs = append(errs, ops.removeLayoutContents(run, runLayout), removeEmptyRun(folder, files.id, run))
	}
	for _, name := range besideFiles(files, attempts) {
		errs = append(errs, ops.removeFile(folder, name))
	}
	if versions != nil {
		errs = append(errs, versions.Close())
	}
	return errors.Join(errs...)
}

// RemoveCopiedInventory removes the copy of a client's listing, the inventory
// files names, whose row a committed transaction deleted. Its folder goes with
// all that is in it, and so does its owner lock, which it holds meanwhile. A
// link is removed as a link. A folder on another device than the one that holds
// it is left.
func RemoveCopiedInventory(files InventoryFiles) error {
	return (cleanupOps{}).removeCopiedInventory(files)
}

// RemoveCopiedInventoryIn is RemoveCopiedInventory relative to the already-open
// listing home folder home without reopening home by path. The caller owns
// home and is responsible for closing it.
func RemoveCopiedInventoryIn(home *localfs.Folder, inventories, storageID, inventoryID string) error {
	return (cleanupOps{}).removeCopiedInventoryIn(home, inventories, storageID, inventoryID)
}

func (ops cleanupOps) removeCopiedInventory(files InventoryFiles) error {
	folder, err := ops.openPathNoFollow(files.dir, 2)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errOtherDevice) {
		return nil
	}
	if err != nil {
		return err
	}
	defer folder.Close()
	return ops.removeCopiedInStorage(folder, files)
}

func (ops cleanupOps) removeCopiedInventoryIn(home *localfs.Folder, inventories, storageID, inventoryID string) error {
	folder, err := ops.openManagedIn(home, inventories, storageID)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errOtherDevice) {
		return nil
	}
	if err != nil {
		return err
	}
	defer folder.Close()
	return ops.removeCopiedInStorage(folder, InventoryFiles{dir: filepath.Clean(folder.Name()), id: inventoryID})
}

func (ops cleanupOps) removeCopiedInStorage(folder *os.Root, files InventoryFiles) error {
	owner, err := lockOwner(folder, files, ops.onLockWait)
	if err != nil {
		return err
	}
	err = errors.Join(ops.removeTree(folder, files.id), ops.removeFile(folder, files.ownerName()))
	if owner != nil {
		err = errors.Join(err, owner.Close())
	}
	return err
}

// removeTree removes name from parent and, when it is a folder (openOwnFolder),
// all that is in it. A folder on another device stays, and so do those that
// hold it.
func (ops cleanupOps) removeTree(parent *os.Root, name string) error {
	folder, err := ops.openOwnFolder(parent, name)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, errOtherDevice):
		return nil
	case errors.Is(err, errNotOwnFolder):
		return ops.removeFile(parent, name)
	case err != nil:
		return err
	}
	entries, err := fs.ReadDir(folder.FS(), ".")
	errs := []error{err}
	for _, entry := range entries {
		if entry.IsDir() {
			errs = append(errs, ops.removeTree(folder, entry.Name()))
		} else {
			errs = append(errs, ops.removeFile(folder, entry.Name()))
		}
	}
	return errors.Join(append(errs, folder.Close(), ops.removeIfEmpty(parent, name))...)
}

// RemoveStorageFolder removes the folder storageID names in Varve's
// inventories folder inventoriesDirectory when it holds nothing, after
// the transaction that removed that storage has committed. The
// inventories folder is reached as RemoveInventoryFiles reaches a
// storage's folder, and a link on that path refuses the removal with an
// error matching errNotOwnFolder; a link or anything but a folder in the
// storage folder's place stays, and so does an inventories or storage
// folder on another device than the folder that holds it. A folder already
// gone is no error.
func RemoveStorageFolder(inventoriesDirectory, storageID string) error {
	return (cleanupOps{}).removeStorageFolder(inventoriesDirectory, storageID)
}

// RemoveStorageFolderIn is RemoveStorageFolder relative to the already-open
// listing home folder home without reopening home by path. The caller owns
// home and is responsible for closing it.
func RemoveStorageFolderIn(home *localfs.Folder, inventories, storageID string) error {
	return (cleanupOps{}).removeStorageFolderIn(home, inventories, storageID)
}

func (ops cleanupOps) removeStorageFolder(inventoriesDirectory, storageID string) error {
	if !filepath.IsLocal(storageID) || filepath.Base(storageID) != storageID {
		return fmt.Errorf("storage folder %q is not one name", storageID)
	}

	inventories, err := ops.openPathNoFollow(inventoriesDirectory, 1)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errOtherDevice) {
		return nil
	}
	if err != nil {
		return err
	}

	return errors.Join(ops.removeIfEmpty(inventories, storageID), inventories.Close())
}

func (ops cleanupOps) removeStorageFolderIn(home *localfs.Folder, inventories, storageID string) error {
	if !filepath.IsLocal(storageID) || filepath.Base(storageID) != storageID {
		return fmt.Errorf("storage folder %q is not one name", storageID)
	}

	folder, err := ops.openManagedIn(home, inventories)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errOtherDevice) {
		return nil
	}
	if err != nil {
		return err
	}

	return errors.Join(ops.removeIfEmpty(folder, storageID), folder.Close())
}

// besideFiles are the lister's files beside the run folder, relative to
// the storage's folder.
func besideFiles(files InventoryFiles, attempts int64) []string {
	paths := []string{files.OwnerPath(), files.SupervisorPath()}
	for attempt := int64(1); attempt <= attempts; attempt++ {
		paths = append(paths, files.ReportPath(attempt), files.LogPath(attempt))
	}

	names := make([]string, 0, len(paths))
	for _, path := range paths {
		if name, err := filepath.Rel(files.dir, path); err == nil && filepath.IsLocal(name) {
			names = append(names, name)
		}
	}
	return names
}

// removeLayoutFolder removes from the folder name in parent the entries
// shape names, folder by folder, and then the folder itself when that
// leaves it empty. A name that holds no folder of parent's own
// (openOwnFolder) removes nothing.
func (ops cleanupOps) removeLayoutFolder(parent *os.Root, name string, shape layout) error {
	folder, err := ops.openOwnFolder(parent, name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotOwnFolder) {
		return nil
	}
	if err != nil {
		return err
	}

	return errors.Join(ops.removeLayoutContents(folder, shape), folder.Close(), ops.removeIfEmpty(parent, name))
}

// removeLayoutContents removes entries named by shape through the held folder.
func (ops cleanupOps) removeLayoutContents(folder *os.Root, shape layout) error {
	entries, err := fs.ReadDir(folder.FS(), ".")
	errs := []error{err}
	for _, entry := range entries {
		if inner, ok := shape.folders[entry.Name()]; ok && entry.IsDir() {
			errs = append(errs, ops.removeLayoutFolder(folder, entry.Name(), inner))
		} else if shape.file != nil && shape.file(entry.Name()) {
			errs = append(errs, ops.removeFile(folder, entry.Name()))
		}
	}
	return errors.Join(errs...)
}

// removeEmptyRun checks emptiness through the held run and verifies its name
// in parent before removing it. A replacement can still race the name check
// and the pathname removal. Layout contents are removed through the held run.
func removeEmptyRun(parent *os.Root, name string, run *os.Root) error {
	entries, err := fs.ReadDir(run.FS(), ".")
	if err != nil || len(entries) > 0 {
		return err
	}
	held, err := run.Stat(".")
	if err != nil {
		return err
	}
	named, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !named.IsDir() || !os.SameFile(held, named) {
		return errNotOwnFolder
	}
	if err := parent.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove inventory folder: %w", err)
	}
	return nil
}

// datasetFile reports whether name is a file swath writes at the top of a
// run folder, or a temporary file of one.
func datasetFile(name string) bool {
	return slices.ContainsFunc(datasetFiles, func(file string) bool {
		return name == file || temporaryFile(name, file)
	})
}

// workspaceFile reports whether name is a file swath writes at the top of
// its workspace: the output lock, the journal, the progress file and its
// temporary files, and the two stack dumps (stacks-stuck.txt and
// stacks-forced-exit.txt).
func workspaceFile(name string) bool {
	switch name {
	case "lock", "journal", "progress.json", "stacks-stuck.txt", "stacks-forced-exit.txt":
		return true
	}
	return temporaryFile(name, "progress.json")
}

// temporaryFile reports whether name is a temporary file swath replaces
// file through (.FILE.anything.tmp).
func temporaryFile(name, file string) bool {
	return strings.HasPrefix(name, "."+file+".") && strings.HasSuffix(name, ".tmp")
}

// removeFile removes the entry at the local path name below root, reached
// one folder at a time without following a link, unless it is a folder,
// which is not a file the lister wrote. Each folder on the way that the
// removal leaves empty is removed too.
func (ops cleanupOps) removeFile(root *os.Root, name string) error {
	parent, rest, nested := strings.Cut(name, string(filepath.Separator))
	if nested {
		folder, err := ops.openOwnFolder(root, parent)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotOwnFolder) {
			return nil
		}
		if err != nil {
			return err
		}
		err = ops.removeFile(folder, rest)
		return errors.Join(err, folder.Close(), ops.removeIfEmpty(root, parent))
	}

	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect inventory file: %w", err)
	}
	if info.IsDir() {
		return nil
	}
	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove inventory file: %w", err)
	}
	return nil
}

// removeIfEmpty removes the folder name in root when it holds nothing and
// is root's own (openOwnFolder).
func (ops cleanupOps) removeIfEmpty(root *os.Root, name string) error {
	folder, err := ops.openOwnFolder(root, name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotOwnFolder) {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := fs.ReadDir(folder.FS(), ".")
	if closeErr := folder.Close(); err == nil {
		err = closeErr
	}
	if err != nil || len(entries) > 0 {
		return err
	}

	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove inventory folder: %w", err)
	}
	return nil
}

// openFolder opens the folder name, one component, in parent without
// following a link or blocking on a named pipe: an entry that is not a
// folder, or that is no longer the folder it was when it was inspected, is
// errNotOwnFolder.
func openFolder(parent *os.Root, name string) (*os.Root, error) {
	child, err := localfs.OpenChildRoot(parent, name)
	if errors.Is(err, localfs.ErrNotFolder) {
		return nil, errNotOwnFolder
	}
	return child, err
}

// openManagedIn opens each managed folder component in names below the
// already-open folder home via openOwnFolder, never reopening home by path.
func (ops cleanupOps) openManagedIn(home *localfs.Folder, names ...string) (*os.Root, error) {
	folder, err := home.OpenRoot()
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		next, err := ops.openOwnFolder(folder, name)
		folder.Close() // read only: its close reports nothing to act on
		if errors.Is(err, errNotOwnFolder) {
			return nil, fmt.Errorf("inventory folder %q: %w", name, err)
		}
		if err != nil {
			return nil, err
		}
		folder = next
	}
	return folder, nil
}

// openOwnFolder opens the folder name in parent as openFolder does, and
// refuses with errOtherDevice a folder on another device than parent
// (onOwnDevice).
func (ops cleanupOps) openOwnFolder(parent *os.Root, name string) (*os.Root, error) {
	folder, err := openFolder(parent, name)
	if err != nil {
		return nil, err
	}

	own, err := ops.onOwnDevice(parent.FS(), folder.FS())
	if err == nil && !own {
		err = errOtherDevice
	}
	if err != nil {
		return nil, errors.Join(err, folder.Close())
	}
	return folder, nil
}

// onOwnDevice reports whether folder is on the device of parent, the
// folder that holds it. One that is not is a mount point inside a managed
// folder, where the lister wrote nothing. Where a device is not known, on
// Windows, every folder counts as on its parent's.
func (ops cleanupOps) onOwnDevice(parent, folder fs.FS) (bool, error) {
	outer, err := fs.Stat(parent, ".")
	if err != nil {
		return false, err
	}
	inner, err := fs.Stat(folder, ".")
	if err != nil {
		return false, err
	}

	outerDevice, outerKnown := ops.device(outer)
	innerDevice, innerKnown := ops.device(inner)
	return !outerKnown || !innerKnown || outerDevice == innerDevice, nil
}

// openPathNoFollow opens the folder at the absolute path one component at
// a time from the filesystem's root, as openFolder opens each: a link or
// another entry where a folder belongs is errNotOwnFolder. Its last managed
// components are Varve's folders below the home, each opened as
// openOwnFolder opens it: one on another device is errOtherDevice.
func (ops cleanupOps) openPathNoFollow(path string, managed int) (*os.Root, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("inventory folder %q is not an absolute path", path)
	}
	volume := filepath.VolumeName(path)
	folder, err := os.OpenRoot(volume + string(filepath.Separator))
	if err != nil {
		return nil, err
	}

	rest := strings.TrimPrefix(filepath.Clean(path)[len(volume):], string(filepath.Separator))
	names := strings.FieldsFunc(rest, func(r rune) bool { return r == filepath.Separator })
	for i, name := range names {
		open := openFolder
		if i >= len(names)-managed {
			open = ops.openOwnFolder
		}
		next, err := open(folder, name)
		folder.Close() // read only: its close reports nothing to act on
		if errors.Is(err, errNotOwnFolder) {
			return nil, fmt.Errorf("inventory folder %q: %q: %w", path, name, err)
		}
		if err != nil {
			return nil, err
		}
		folder = next
	}
	return folder, nil
}

// ListingFiles is the storage.ListingFilesRemover of the listings Varve
// writes in InventoriesDirectory. It removes one its lister made by the
// lister's own names, and one it copied whole, following no link.
type ListingFiles struct {
	InventoriesDirectory string

	// Home, when non-nil, is the already-open listing home folder whose
	// subdirectory InventoriesDir holds inventories. When Home is set,
	// removals and sweeps operate relative to Home without reopening
	// InventoriesDirectory by path. The caller owns Home and is responsible
	// for closing it.
	Home           *localfs.Folder
	InventoriesDir string
}

func (files ListingFiles) inventoriesDir() string {
	if files.InventoriesDir != "" {
		return files.InventoriesDir
	}
	return filepath.Base(files.InventoriesDirectory)
}

// RemoveListings removes what Varve wrote for each listing, and
// reports every failure.
func (files ListingFiles) RemoveListings(ctx context.Context, listings []storage.ListingFiles) error {
	var errs []error
	for _, listing := range listings {
		storageID := listing.StorageID.String()
		inventoryID := extid.NewInventoryID(listing.InventoryID).String()
		if files.Home != nil {
			invDir := files.inventoriesDir()
			if listing.Copied {
				errs = append(errs, RemoveCopiedInventoryIn(files.Home, invDir, storageID, inventoryID))
			} else {
				errs = append(errs, RemoveInventoryFilesIn(ctx, files.Home, invDir, storageID, inventoryID, listing.Attempts))
			}
			continue
		}
		inventoryFiles := NewInventoryFiles(files.InventoriesDirectory, storageID, inventoryID)
		if listing.Copied {
			errs = append(errs, RemoveCopiedInventory(inventoryFiles))
		} else {
			errs = append(errs, RemoveInventoryFiles(ctx, inventoryFiles, listing.Attempts))
		}
	}
	return errors.Join(errs...)
}

// RemoveStorageFolder removes the storage's folder of inventories when it holds
// nothing. It first sweeps what sends that crashed left there
// (SweepAbandonedStaging, SweepInventories), whether or not the record had its
// inventory. What a send still under way staged or kept stays, and keeps this
// folder too.
func (files ListingFiles) RemoveStorageFolder(ctx context.Context, storageID extid.StorageID) error {
	now := time.Now()
	if files.Home != nil {
		invDir := files.inventoriesDir()
		swept := SweepAbandonedStagingIn(files.Home, invDir, storageID.String(), now)
		kept := SweepInventoriesIn(ctx, files.Home, invDir, storageID.String(), now, func(string) (bool, error) { return true, nil })
		return errors.Join(swept, kept, RemoveStorageFolderIn(files.Home, invDir, storageID.String()))
	}
	home, inventories := filepath.Dir(files.InventoriesDirectory), filepath.Base(files.InventoriesDirectory)
	swept := SweepAbandonedStaging(home, inventories, storageID.String(), now)
	kept := SweepInventories(ctx, home, inventories, storageID.String(), now, func(string) (bool, error) { return true, nil })
	return errors.Join(swept, kept, RemoveStorageFolder(files.InventoriesDirectory, storageID.String()))
}
