// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package swathlist

import (
	"os/exec"
	"syscall"
)

// ownProcessGroup leaves command as it is and returns nil: only Linux
// starts a child in a process group of its own (Command.OwnProcessGroup).
func ownProcessGroup(*exec.Cmd) processGroup { return nil }

// observeExit and signalGroup are never called: no child here has a
// process group of its own.
func (*InventoryChild) observeExit() error               { return nil }
func (*InventoryChild) signalGroup(syscall.Signal) error { return nil }
