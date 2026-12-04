// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/winhandle"
)

// folderDescriptorVariable names the inherited handle of the folder an
// anchored child runs in.
const folderDescriptorVariable = "VARVE_INVENTORY_FOLDER_HANDLE"

// anchorChild starts the child in folder by its name and passes it the
// held folder's handle, so the child can check that the folder it entered
// is the one that was opened (enterAnchoredFolder). The returned function
// closes this process's copy of the passed handle once the child runs.
func anchorChild(child *exec.Cmd, folder *os.File) (func(), error) {
	handle, err := passHandle(child, folder, folderDescriptorVariable)
	if err != nil {
		return nil, err
	}
	child.Dir = folder.Name()
	return func() { _ = windows.CloseHandle(handle) }, nil
}

// enterAnchoredFolder checks that the child's working directory is the
// folder it was anchored to, and enters that folder again by the final path
// of its held handle, so Swath, which makes its output path absolute from
// the working directory's name, writes through no junction a later change
// could move.
func enterAnchoredFolder() error {
	handle, err := takeHandle(folderDescriptorVariable)
	if handle == 0 {
		return err
	}
	held := os.NewFile(uintptr(handle), "inherited inventory directory")
	defer held.Close()

	expected, err := held.Stat()
	if err != nil {
		return fmt.Errorf("identify the held workspace: %w", err)
	}
	if err := verifyWorkingDirectory(expected); err != nil {
		return err
	}

	// os.Chdir takes the \\?\ path as it is, without parsing it again.
	path, err := winhandle.FinalPath(handle, winhandle.VolumeNameDOS, winhandle.KeepPrefix)
	if err != nil {
		return fmt.Errorf("resolve the held workspace: %w", err)
	}
	if err := os.Chdir(path); err != nil {
		return fmt.Errorf("enter the resolved workspace: %w", err)
	}
	return verifyWorkingDirectory(expected)
}

// verifyWorkingDirectory checks that the working directory is expected.
func verifyWorkingDirectory(expected os.FileInfo) error {
	current, err := os.Open(".")
	if err != nil {
		return fmt.Errorf("open the listing child's working directory: %w", err)
	}
	defer current.Close()

	actual, err := current.Stat()
	if err != nil {
		return fmt.Errorf("identify the listing child's working directory: %w", err)
	}
	if !os.SameFile(expected, actual) {
		return errors.New("the listing child's working directory does not match the held workspace")
	}
	return nil
}

// passHandle makes an inheritable copy of file's handle, lists it among
// the handles child inherits and names it in child's variable, and returns
// the copy for this process to close once the child runs.
func passHandle(child *exec.Cmd, file *os.File, variable string) (windows.Handle, error) {
	defer runtime.KeepAlive(file)
	var copied windows.Handle
	process := windows.CurrentProcess()
	err := windows.DuplicateHandle(process, windows.Handle(file.Fd()), process, &copied, 0, true, windows.DUPLICATE_SAME_ACCESS)
	if err != nil {
		return 0, err
	}

	if child.SysProcAttr == nil {
		child.SysProcAttr = &syscall.SysProcAttr{}
	}
	child.SysProcAttr.AdditionalInheritedHandles = append(child.SysProcAttr.AdditionalInheritedHandles, syscall.Handle(copied))
	child.Env = append(child.Env, fmt.Sprintf("%s=%d", variable, copied))
	return copied, nil
}

// takeHandle is the handle a parent passed in variable (passHandle), made
// no longer inheritable, so processes this one starts do not inherit it,
// with the variable removed; 0 when the variable is absent or empty. A
// value that names no handle, or a handle that cannot be kept from those
// processes, is an error; the handle is then closed.
func takeHandle(variable string) (windows.Handle, error) {
	value := os.Getenv(variable)
	_ = os.Unsetenv(variable)
	if value == "" {
		return 0, nil
	}
	parsed, err := strconv.ParseUint(value, 10, strconv.IntSize)
	if err != nil || parsed == 0 {
		return 0, fmt.Errorf("take the inherited handle %s=%q: not a handle", variable, value)
	}
	handle := windows.Handle(parsed)
	if err := windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		return 0, errors.Join(fmt.Errorf("take the inherited handle %s: %w", variable, err), windows.CloseHandle(handle))
	}
	return handle, nil
}
