// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathlist

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// folderDescriptor is the descriptor at which an anchored child inherits
// the folder it runs in: the second of exec.Cmd.ExtraFiles.
const folderDescriptor = ownerDescriptor + 1

// folderDescriptorVariable tells the listing child (PrepareChild) that
// descriptor 4 is the folder it runs in.
const folderDescriptorVariable = "VARVE_INVENTORY_FOLDER_FD"

// anchorChild passes folder to the child, which makes it its working
// directory before swath runs, so a path that changes after the folder was
// opened never moves where the child writes.
func anchorChild(child *exec.Cmd, folder *os.File) (func(), error) {
	child.ExtraFiles = append(child.ExtraFiles, folder)
	child.Env = append(child.Env, fmt.Sprintf("%s=%d", folderDescriptorVariable, folderDescriptor))
	return func() {}, nil
}

// enterAnchoredFolder makes the folder an anchored child inherited its
// working directory, closes it and removes the variable naming it.
func enterAnchoredFolder() error {
	if os.Getenv(folderDescriptorVariable) != fmt.Sprint(folderDescriptor) {
		return nil
	}

	_ = os.Unsetenv(folderDescriptorVariable)
	err := syscall.Fchdir(folderDescriptor)
	_ = syscall.Close(folderDescriptor)
	if err != nil {
		return fmt.Errorf("enter the inventory directory: %w", err)
	}
	return nil
}
