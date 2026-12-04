// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"errors"
	"io/fs"

	"github.com/varveio/varve/internal/localfs"
)

// ProbeSupervisor reports whether the supervisor lock is held. Unlike the
// owner lock, the child never inherits it. An absent lock is not held.
func (workspace *Workspace) ProbeSupervisor(ctx context.Context, files InventoryFiles) (bool, error) {
	dir, err := workspace.root.Open(".")
	if err != nil {
		return false, err
	}
	defer dir.Close()

	lock, err := localfs.OpenMember(ctx, dir, files.supervisorName())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer lock.Close()
	return probe(lock)
}

// ResumeFolder reports whether the workspace holds a journal and whether
// the run left any work behind. An absent or replaced run folder is an
// error, as it is when reopening the inventory for a new attempt.
func (workspace *Workspace) ResumeFolder(files InventoryFiles) (checkpointed, empty bool, err error) {
	folder, err := workspace.OpenFolder(files)
	if err != nil {
		return false, false, err
	}
	defer folder.Close()

	checkpointed, err = hasJournal(folder)
	if err != nil || checkpointed {
		return checkpointed, false, err
	}

	entries, err := fs.ReadDir(folder.FS(), ".")
	if err != nil || len(entries) == 0 {
		return false, err == nil, err
	}
	if len(entries) != 1 || entries[0].Name() != swathWorkspace || !entries[0].IsDir() {
		return false, false, nil
	}

	state, err := openRealFolder(folder, swathWorkspace, false)
	if err != nil {
		return false, false, err
	}
	defer state.Close()
	entries, err = fs.ReadDir(state.FS(), ".")
	return false, len(entries) == 1 && entries[0].Name() == swathLockName, err
}
