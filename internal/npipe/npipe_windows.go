// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package npipe

import (
	"context"
	"errors"
	"fmt"
	"net"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// errForeignPipe refuses a pipe that is not the current account's alone:
// one another account owns, so that a pipe created first under a
// predictable name by someone else gets no request, and one whose DACL
// lets another account serve an instance of it.
var errForeignPipe = errors.New("the pipe is not the current account's alone")

// DefaultURL returns npipe:///varveio-SID, SID the current account's.
func DefaultURL() (string, error) {
	user, err := currentUser()
	if err != nil {
		return "", err
	}

	return scheme + "varveio-" + user.String(), nil
}

// Listen creates the pipe that endpoint names, owned by the current account
// and open to it alone, behind a protected DACL with that one entry. It
// fails when the pipe already exists, whoever made it, and creates nothing
// when the account cannot be identified.
func Listen(endpoint string) (net.Listener, error) {
	user, err := currentUser()
	if err != nil {
		return nil, err
	}
	path, ok := Path(endpoint)
	if !ok {
		return nil, fmt.Errorf("%q is not npipe:///NAME", endpoint)
	}

	owner := user.String()
	return listenPipe(path, "O:"+owner+"D:P(A;;GA;;;"+owner+")")
}

func listenPipe(path, descriptor string) (net.Listener, error) {
	return winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: descriptor})
}

// Dial connects to the pipe at path, as Path returns it, and returns the
// connection only when the pipe has the security descriptor Listen gives
// it: owned by the current account, behind a protected DACL whose one
// entry allows that account. Otherwise, or when the descriptor cannot be
// read, it closes the connection before a byte is sent.
func Dial(ctx context.Context, path string) (net.Conn, error) {
	user, err := currentUser()
	if err != nil {
		return nil, err
	}

	return dialOwned(ctx, path, user)
}

func dialOwned(ctx context.Context, path string, owner *windows.SID) (net.Conn, error) {
	conn, err := winio.DialPipeContext(ctx, path)
	if err != nil {
		return nil, err
	}

	if err := checkOwnerOnly(conn, owner); err != nil {
		_ = conn.Close()
		return nil, err
	}

	return conn, nil
}

type fdConn interface {
	Fd() uintptr
}

// checkOwnerOnly reads the owner and the DACL of the connected pipe and
// requires the shape Listen builds. Any other entry, even one that allows
// want, could be a grant that let another account create this instance.
func checkOwnerOnly(conn net.Conn, want *windows.SID) error {
	file, ok := conn.(fdConn)
	if !ok {
		return fmt.Errorf("read the pipe's security: %T has no handle", conn)
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_KERNEL_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read the pipe's security: %w", err)
	}
	return checkOwnerOnlyDescriptor(sd, want)
}

func checkOwnerOnlyDescriptor(sd *windows.SECURITY_DESCRIPTOR, want *windows.SID) error {
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("read the pipe's owner: %w", err)
	}
	control, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("read the pipe's security: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("read the pipe's DACL: %w", err)
	}

	if owner == nil || !owner.Equals(want) || control&windows.SE_DACL_PROTECTED == 0 || dacl == nil || dacl.AceCount != 1 {
		return errForeignPipe
	}
	var entry *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &entry); err != nil {
		return fmt.Errorf("read the pipe's DACL: %w", err)
	}
	if entry.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !(*windows.SID)(unsafe.Pointer(&entry.SidStart)).Equals(want) {
		return errForeignPipe
	}
	return nil
}

func currentUser() (*windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("identify the current account: %w", err)
	}

	return user.User.Sid, nil
}
