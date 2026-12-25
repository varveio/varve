// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/swathrun"
)

// ErrNotRealFolder is a folder of the workspace that is a symbolic link,
// or anything but a folder, or that another replaced while it was opened.
var ErrNotRealFolder = errors.New("not a folder, or a symbolic link to one")

// workspaceOps holds optional device-lookup and open-ordering seams for opening
// a workspace. The zero value uses the platform's own device lookup and opens
// immediately after looking.
type workspaceOps struct {
	deviceOf   func(fs.FileInfo) (uint64, bool)
	beforeOpen func(name string)
}

// Workspace is one storage's folder in varve's inventories folder,
// HOME/inventories/STORAGE-ID, opened rooted from the home: each folder
// below the home is a real folder, never a symbolic link, and every file
// the lister writes there, and the listing child it starts, is anchored to
// the folder as it was opened, never to a path looked up again.
type Workspace struct {
	root   *os.Root
	folder *localfs.Folder
	path   string

	// ownDevice is whether the inventories folder and the storage's folder
	// are each on the device of the folder that holds them (onOwnDevice).
	// Cleanup removes nothing from a workspace that is not, a mount.
	ownDevice bool
}

// OpenWorkspace opens the workspace of the storage storageID in the
// inventories folder inventories of the home, creating each folder that
// is missing owner-only.
func OpenWorkspace(home, inventories, storageID string) (*Workspace, error) {
	return (workspaceOps{}).openWorkspace(home, inventories, storageID, true)
}

// OpenWorkspaceIn opens the workspace of storageID in the inventories folder
// inventories of the already-open folder home without reopening home by path,
// creating each missing folder owner-only. The caller owns home and closes it.
func OpenWorkspaceIn(home *localfs.Folder, inventories, storageID string) (*Workspace, error) {
	return (workspaceOps{}).openWorkspaceIn(home, inventories, storageID, true)
}

// InspectWorkspace opens the workspace as OpenWorkspace does, and creates
// nothing: a folder that is missing when looked at is an error matching
// fs.ErrNotExist, and one that is not a real folder, or is gone between
// the look and the open, an error matching ErrNotRealFolder.
func InspectWorkspace(home, inventories, storageID string) (*Workspace, error) {
	return (workspaceOps{}).openWorkspace(home, inventories, storageID, false)
}

// InspectWorkspaceIn opens the workspace as InspectWorkspace does, relative to
// the already-open folder home without reopening home by path. The caller owns
// home and closes it.
func InspectWorkspaceIn(home *localfs.Folder, inventories, storageID string) (*Workspace, error) {
	return (workspaceOps{}).openWorkspaceIn(home, inventories, storageID, false)
}

func (ops workspaceOps) openWorkspace(home, inventories, storageID string, create bool) (*Workspace, error) {
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, fmt.Errorf("open the record's home: %w", err)
	}
	return ops.openWorkspaceFromRoot(root, inventories, storageID, create)
}

func (ops workspaceOps) openWorkspaceIn(home *localfs.Folder, inventories, storageID string, create bool) (*Workspace, error) {
	root, err := home.OpenRoot()
	if err != nil {
		return nil, fmt.Errorf("open the record's home: %w", err)
	}
	return ops.openWorkspaceFromRoot(root, inventories, storageID, create)
}

func (ops workspaceOps) openWorkspaceFromRoot(root *os.Root, inventories, storageID string, create bool) (*Workspace, error) {
	cleanup := cleanupOps{deviceOf: ops.deviceOf}
	ownDevice := true
	for _, name := range []string{inventories, storageID} {
		next, err := ops.openRealFolder(root, name, create)
		if err == nil {
			own, deviceErr := cleanup.onOwnDevice(root.FS(), next.FS())
			ownDevice = ownDevice && own && deviceErr == nil
		}
		_ = root.Close()
		if err != nil {
			return nil, fmt.Errorf("open inventory directory: %w", err)
		}
		root = next
	}
	folder, err := localfs.FolderOf(root)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open inventory directory: %w", err), root.Close())
	}
	return &Workspace{root: root, folder: folder, path: filepath.Clean(root.Name()), ownDevice: ownDevice}, nil
}

// openRealFolder opens the folder name in parent, made when missing and
// create. The name is opened without following links or blocking on a named
// pipe, and verified against its pre-open and post-open metadata: a folder
// that is a symbolic link, even to a folder inside parent, or that another
// replaced meanwhile, is refused. The Name of the root it returns can end in
// "/.", which filepath.Clean removes.
func openRealFolder(parent *os.Root, name string, create bool) (*os.Root, error) {
	return (workspaceOps{}).openRealFolder(parent, name, create)
}

func (ops workspaceOps) openRealFolder(parent *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := parent.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	named, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !named.IsDir() {
		return nil, &fs.PathError{Op: "open", Path: name, Err: ErrNotRealFolder}
	}

	if ops.beforeOpen != nil {
		ops.beforeOpen(name)
	}
	child, err := localfs.OpenChildRoot(parent, name)
	if errors.Is(err, localfs.ErrNotFolder) || errors.Is(err, fs.ErrNotExist) {
		// The folder was there when looked at: another moved it away, or
		// put a link, named pipe, or another entry in its place, and it may
		// still be in use.
		return nil, &fs.PathError{Op: "open", Path: name, Err: ErrNotRealFolder}
	}
	if err != nil {
		return nil, err
	}
	opened, err := child.Stat(".")
	if err != nil {
		_ = child.Close()
		return nil, err
	}
	if !os.SameFile(named, opened) {
		_ = child.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: ErrNotRealFolder}
	}
	return child, nil
}

// Files are the files of the inventory inventoryID in the workspace.
func (workspace *Workspace) Files(inventoryID string) InventoryFiles {
	return InventoryFiles{dir: workspace.path, id: inventoryID}
}

// CreateOwnership creates and locks a new inventory's owner and supervisor
// lock files in the workspace. It fails when either file already exists,
// and then leaves no file it created.
func (workspace *Workspace) CreateOwnership(files InventoryFiles) (*Ownership, error) {
	owner, err := workspace.createLock(files.ownerName())
	if err != nil {
		return nil, err
	}
	supervisor, err := workspace.createLock(files.supervisorName())
	if err != nil {
		return nil, errors.Join(err, owner.Close(), workspace.root.Remove(files.ownerName()))
	}

	return &Ownership{files: files, owner: owner, supervisor: supervisor, workspace: workspace}, nil
}

// createLock is CreateLock of the file name in the workspace.
func (workspace *Workspace) createLock(name string) (*Lock, error) {
	file, err := workspace.folder.CreateFile(name)
	if err != nil {
		return nil, fmt.Errorf("create lock %s: %w", name, err)
	}
	if err := lockNonblocking(file, true); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("lock %s: %w", name, err)
	}
	return &Lock{file: file}, nil
}

// MakeFolder makes the inventory's run folder, owner-only.
func (workspace *Workspace) MakeFolder(files InventoryFiles) error {
	if err := workspace.root.Mkdir(files.id, 0o700); err != nil {
		return fmt.Errorf("create inventory folder: %w", err)
	}
	return nil
}

// RemoveFolder removes the inventory's run folder while it is empty.
func (workspace *Workspace) RemoveFolder(files InventoryFiles) error {
	return workspace.root.Remove(files.id)
}

// StartInventory starts child as the listing child of attempt of the
// inventory whose files are files (startChild), for listing into the
// inventory's run folder with the attempt's report beside it. The child is anchored to the
// workspace: it runs in the folder that was opened, and its output, report
// and log are names in it. It inherits ownership's owner lock and writes
// its log to the attempt's log, never to this process's. It follows this
// process: once this process has ended, however it ended, the child is
// asked to stop and exits when stopAllowance has passed (FollowCarrier).
func (workspace *Workspace) StartInventory(files InventoryFiles, attempt int64, listing Listing, child Command, ownership *Ownership, stopAllowance time.Duration) (*InventoryChild, error) {
	log, err := workspace.root.OpenFile(files.logName(attempt), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create inventory log: %w", err)
	}
	// The child has its own descriptor of the log once it runs.
	defer log.Close()
	folder, err := workspace.root.Open(".")
	if err != nil {
		return nil, fmt.Errorf("open inventory directory: %w", err)
	}
	defer folder.Close()

	listing.Output = files.FolderName()
	listing.Report = files.reportName(attempt)
	return startChild(listing, child, log, ownership.owner, folder, stopAllowance)
}

// ProbeOwner reports, as ProbeLock does, whether the inventory's owner
// lock in the workspace is held. A missing lock file is an error matching
// fs.ErrNotExist.
func (workspace *Workspace) ProbeOwner(files InventoryFiles) (bool, error) {
	file, err := workspace.folder.OpenFile(files.ownerName())
	if err != nil {
		return false, fmt.Errorf("open lock %s: %w", files.ownerName(), err)
	}
	defer file.Close()
	return probe(file)
}

// ReadReport is ReadReport of the report of the inventory's attempt in the
// workspace.
func (workspace *Workspace) ReadReport(files InventoryFiles, attempt int64) (*swathrun.Outcome, error) {
	return decodeReport(readRunFile(workspace.root, files.reportName(attempt), reportLimit))
}

// ReadManifest is ReadManifest of the inventory's run folder in the
// workspace, without an opener: it reads no listing. It reads at most
// manifestLimit (64 MiB) of the manifest, whatever a host admits or bounds
// for listing reads (listingread.Options).
func (workspace *Workspace) ReadManifest(files InventoryFiles, source ListedSource) (*swathrun.Manifest, error) {
	folder, err := workspace.OpenFolder(files)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read inventory manifest: %w", err)
	}
	defer folder.Close()
	content, err := readRunFile(folder, manifestName, manifestLimit)
	facts, _, err := decodeManifest(content, err, source, filepath.Clean(folder.Name()))
	return facts, err
}

// ReadProgress is ReadProgress of the inventory's run folder in the
// workspace.
func (workspace *Workspace) ReadProgress(files InventoryFiles) (*swathrun.Sample, error) {
	folder, err := workspace.OpenFolder(files)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Swath progress: %w", err)
	}
	defer folder.Close()
	return decodeProgress(readRunFile(folder, swathWorkspace+"/"+progressName, progressLimit))
}

// OpenFolder opens the inventory's run folder in the workspace, rooted
// and as a real folder (openRealFolder); it creates nothing.
func (workspace *Workspace) OpenFolder(files InventoryFiles) (*os.Root, error) {
	return openRealFolder(workspace.root, files.id, false)
}

// Close closes the workspace. A child it started keeps its own folder.
func (workspace *Workspace) Close() error {
	return errors.Join(workspace.folder.Close(), workspace.root.Close())
}

// OpenFolderIn opens the slash-separated relative directory path rel inside
// the already-open folder home as an os.Root without reopening home by path,
// following links, or blocking on a named pipe. The caller owns the returned
// Root and must close it; home is not closed.
func OpenFolderIn(home *localfs.Folder, rel string) (*os.Root, error) {
	if !fs.ValidPath(rel) || rel == "." {
		return nil, &fs.PathError{Op: "open", Path: rel, Err: fs.ErrInvalid}
	}
	root, err := home.OpenRoot()
	if err != nil {
		return nil, err
	}
	for component := range strings.SplitSeq(rel, "/") {
		next, err := localfs.OpenChildRoot(root, component)
		_ = root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}

// OpenChildFolder opens the single-component child folder name inside parent
// without following links or blocking on a named pipe.
func OpenChildFolder(parent *os.Root, name string) (*os.Root, error) {
	return localfs.OpenChildRoot(parent, name)
}
