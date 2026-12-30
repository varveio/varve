// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"path/filepath"
	"strconv"
)

// InventoryFiles names one inventory's files in varve's inventories folder,
// under STORAGE-ID/: the run folder swath writes (INVENTORY-ID/), the owner
// lock its child inherits (INVENTORY-ID.owner), the supervisor lock
// (INVENTORY-ID.supervisor), and each attempt's report and child log
// (INVENTORY-ID.ATTEMPT.report.json and INVENTORY-ID.ATTEMPT.log). Beside
// the run folder there are only files, so the inventory has one folder.
type InventoryFiles struct {
	dir string
	id  string
}

// NewInventoryFiles returns the files of the inventory with the public ID
// inventoryID of the storage resource storageID, in varve's inventories
// folder inventoriesDirectory.
func NewInventoryFiles(inventoriesDirectory, storageID, inventoryID string) InventoryFiles {
	return InventoryFiles{dir: filepath.Join(inventoriesDirectory, storageID), id: inventoryID}
}

// InventoryFilesAt returns the files of the inventory whose run folder is at
// folder (Folder).
func InventoryFilesAt(folder string) InventoryFiles {
	return InventoryFiles{dir: filepath.Dir(folder), id: filepath.Base(folder)}
}

// Folder is the run folder swath writes (Listing.Output).
func (files InventoryFiles) Folder() string {
	return filepath.Join(files.dir, files.id)
}

// OwnerPath is the owner lock file, which the listing child inherits.
func (files InventoryFiles) OwnerPath() string {
	return filepath.Join(files.dir, files.ownerName())
}

func (files InventoryFiles) ownerName() string {
	return files.id + ".owner"
}

// SupervisorPath is the supervisor lock file, held only by the supervising
// process.
func (files InventoryFiles) SupervisorPath() string {
	return filepath.Join(files.dir, files.supervisorName())
}

func (files InventoryFiles) supervisorName() string {
	return files.id + ".supervisor"
}

// FolderName is the run folder's name in its storage's folder: its
// Listing.Output for a child anchored there (Workspace.StartInventory).
func (files InventoryFiles) FolderName() string {
	return files.id
}

// OutputLockPath is swath's own lock on the run folder. varve probes it only
// when the owner lock file is missing or before resuming an attempt that
// swath stopped because another process owned the output, and never takes
// it.
func (files InventoryFiles) OutputLockPath() string {
	return filepath.Join(files.Folder(), ".swath", "lock")
}

// ReportPath is the report swath writes for attempt (Listing.Report): the
// attempt's outcome of record once no process carries its listing.
func (files InventoryFiles) ReportPath(attempt int64) string {
	return filepath.Join(files.dir, files.reportName(attempt))
}

func (files InventoryFiles) reportName(attempt int64) string {
	return files.attemptName(attempt) + ".report.json"
}

// LogPath is the file that receives the attempt's child output.
func (files InventoryFiles) LogPath(attempt int64) string {
	return filepath.Join(files.dir, files.logName(attempt))
}

func (files InventoryFiles) logName(attempt int64) string {
	return files.attemptName(attempt) + ".log"
}

func (files InventoryFiles) attemptName(attempt int64) string {
	return files.id + "." + strconv.FormatInt(attempt, 10)
}

// Ownership is a held owner and supervisor lock pair of one inventory. The
// supervisor lock is close-on-exec and never passed on; the owner lock is
// inherited by a child started with Workspace.StartInventory. A Workspace
// creates or acquires it, and Abandon removes its files through that
// Workspace.
type Ownership struct {
	files      InventoryFiles
	owner      *Lock
	supervisor *Lock
	workspace  *Workspace
}

// Release closes both lock files. A child that inherited the owner lock
// keeps holding it.
func (ownership *Ownership) Release() error {
	return errors.Join(ownership.owner.Close(), ownership.supervisor.Close())
}

// Abandon closes and removes both lock files of an allocation that lost the
// uniqueness race; nothing else has seen them.
func (ownership *Ownership) Abandon() error {
	return errors.Join(
		ownership.Release(),
		ownership.workspace.root.Remove(ownership.files.ownerName()),
		ownership.workspace.root.Remove(ownership.files.supervisorName()),
	)
}
