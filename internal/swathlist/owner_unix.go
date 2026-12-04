// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathlist

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
)

// ownerDescriptor is the descriptor at which a child inherits the owner
// lock: the first of exec.Cmd.ExtraFiles.
const ownerDescriptor = 3

// ownerDescriptorVariable tells the child (PrepareChild) that descriptor 3
// is an inherited owner lock.
const ownerDescriptorVariable = "VARVE_INVENTORY_OWNER_FD"

// passOwnerLock passes owner to the child at descriptor 3, so the lock
// stays held until the child and every holder in this process have closed
// it, even when this process dies first. It is the first file the child
// inherits.
func passOwnerLock(command *exec.Cmd, owner *os.File) {
	command.ExtraFiles = []*os.File{owner}
	command.Env = append(command.Env, fmt.Sprintf("%s=%d", ownerDescriptorVariable, ownerDescriptor))
}

// startOwnedChild starts command, which already holds the owner lock it
// inherits (passOwnerLock); nothing else ties it to this process.
func startOwnedChild(command *exec.Cmd, _ *os.File) (io.Closer, error) {
	return nil, command.Start()
}

// keepOwnerLockFromHelpers marks an inherited owner lock's descriptor
// close-on-exec and removes the variable naming it.
func keepOwnerLockFromHelpers() {
	if os.Getenv(ownerDescriptorVariable) != fmt.Sprint(ownerDescriptor) {
		return
	}

	syscall.CloseOnExec(ownerDescriptor)
	_ = os.Unsetenv(ownerDescriptorVariable)
}

// reportChildPreparation reports nothing on Unix, where the carrier does
// not wait for its child's preparation.
func reportChildPreparation(error) error { return nil }
