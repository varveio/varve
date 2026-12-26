// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
)

// AcquireOwnership locks the existing owner and supervisor lock files of
// an inventory in the workspace, for another attempt in its folder. A lock
// another process holds is an error matching ErrLockHeld; a missing lock
// file is created.
func (workspace *Workspace) AcquireOwnership(files InventoryFiles) (*Ownership, error) {
	owner, err := workspace.acquireLock(files.ownerName())
	if err != nil {
		return nil, err
	}
	supervisor, err := workspace.acquireLock(files.supervisorName())
	if err != nil {
		return nil, errors.Join(err, owner.Close())
	}

	return &Ownership{files: files, owner: owner, supervisor: supervisor, workspace: workspace}, nil
}

// acquireLock opens, creating it when it is missing, and locks the file
// name in the workspace, without waiting, following links, or blocking on a
// named pipe. A concurrent unlink between CreateFile and OpenFileReadWrite is
// retried.
func (workspace *Workspace) acquireLock(name string) (*Lock, error) {
	var (
		file *os.File
		err  error
	)
	for range 4 {
		file, err = workspace.folder.CreateFile(name)
		if !errors.Is(err, fs.ErrExist) {
			break
		}
		file, err = workspace.folder.OpenFileReadWrite(name)
		if !errors.Is(err, fs.ErrNotExist) {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", name, err)
	}
	if err := lockNonblocking(file, true); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("lock %s: %w", name, err)
	}
	return &Lock{file: file}, nil
}

// HasJournal reports whether the inventory's run folder holds a run's
// journal, from which swath resume carries the run on.
func (workspace *Workspace) HasJournal(files InventoryFiles) (bool, error) {
	folder, err := workspace.OpenFolder(files)
	if err != nil {
		return false, err
	}
	defer folder.Close()

	return hasJournal(folder)
}

func hasJournal(folder *os.Root) (bool, error) {
	_, err := folder.Stat(path.Join(swathWorkspace, journalName))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// ClearUnfinishedRun removes from the inventory's run folder what a swath
// run left that wrote no journal and committed no dataset: by swath's own
// names (runLayout), every entry but its output lock. Nothing of it can be
// carried on, and a fresh run refuses a folder that holds it. The run
// folder stays. A folder that holds a journal or a manifest is left as it
// is, and so is a run folder or workspace on another device than the
// folder that holds it, a mount. A folder that holds an entry swath does
// not write, which another program put there, is left as it is too, and
// refused with an error that names the entry: a fresh run could not use
// the folder without removing it.
func (workspace *Workspace) ClearUnfinishedRun(files InventoryFiles) error {
	return workspace.clearUnfinishedRun(files, cleanupOps{})
}

func (workspace *Workspace) clearUnfinishedRun(files InventoryFiles, ops cleanupOps) error {
	folder, err := workspace.OpenFolder(files)
	if err != nil {
		return err
	}
	defer folder.Close()

	own, err := ops.onOwnDevice(workspace.root.FS(), folder.FS())
	if err != nil {
		return fmt.Errorf("inspect the unfinished run: %w", err)
	}
	if !own || !workspace.ownDevice {
		return nil
	}

	for _, kept := range []string{path.Join(swathWorkspace, journalName), manifestName} {
		_, err := folder.Lstat(kept)
		if err == nil {
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("inspect the unfinished run: %w", err)
		}
	}
	foreign, err := foreignEntry(folder, runLayout)
	if err != nil {
		return fmt.Errorf("inspect the unfinished run: %w", err)
	}
	if foreign != "" {
		return fmt.Errorf("%w: %s", errForeignEntry, foreign)
	}

	entries, err := fs.ReadDir(folder.FS(), ".")
	errs := []error{err}
	for _, entry := range entries {
		if inner, ok := unfinishedRunLayout.folders[entry.Name()]; ok && entry.IsDir() {
			errs = append(errs, ops.removeLayoutFolder(folder, entry.Name(), inner))
		} else if unfinishedRunLayout.file(entry.Name()) {
			errs = append(errs, ops.removeFile(folder, entry.Name()))
		}
	}
	return errors.Join(errs...)
}

// errForeignEntry is an entry of an inventory's run folder that swath does
// not write there.
var errForeignEntry = errors.New("the inventory's folder holds an entry that the lister did not write")

// foreignEntry is the path below folder of the first entry that shape does
// not name, "" when every entry is one it names: a regular file whose name
// its file accepts, or a folder it names whose own entries are all named
// too. Any other entry at a name it accepts, as a symbolic link, is
// foreign: swath writes none.
func foreignEntry(folder *os.Root, shape layout) (string, error) {
	entries, err := fs.ReadDir(folder.FS(), ".")
	if err != nil {
		return "", err
	}

	for _, entry := range entries {
		name := entry.Name()
		inner, isFolder := shape.folders[name]
		switch {
		case isFolder && entry.IsDir():
			found, err := foreignEntryIn(folder, name, inner)
			if err != nil || found != "" {
				return found, err
			}
		case !isFolder && entry.Type().IsRegular() && shape.file != nil && shape.file(name):
			// a file swath writes here
		default:
			return name, nil
		}
	}
	return "", nil
}

// foreignEntryIn is foreignEntry of the folder name in parent, as a path
// below parent.
func foreignEntryIn(parent *os.Root, name string, shape layout) (string, error) {
	folder, err := openFolder(parent, name)
	if errors.Is(err, errNotOwnFolder) {
		return name, nil
	}
	if err != nil {
		return "", err
	}
	defer folder.Close()

	found, err := foreignEntry(folder, shape)
	if err != nil || found == "" {
		return "", err
	}
	return path.Join(name, found), nil
}

// unfinishedRunLayout is runLayout less swath's output lock, which a fresh
// run takes again.
var unfinishedRunLayout = layout{
	file: datasetFile,
	folders: map[string]layout{
		"data": runLayout.folders["data"],
		swathWorkspace: {
			file: func(name string) bool {
				return name != swathLockName && workspaceFile(name)
			},
			folders: runLayout.folders[swathWorkspace].folders,
		},
	},
}
