// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// TestListenRefusesANameTooLongForTheHeldFolder binds a socket whose path
// is within the limit of a Unix socket address while the spelling of its
// folder's descriptor, through which Linux binds it, leaves no room for its
// name: the bind is refused with the longest name the folder takes.
func TestListenRefusesANameTooLongForTheHeldFolder(t *testing.T) {
	directory := shortDirectory(t)
	checked, err := openSocketDirectory(directory)
	if err != nil {
		t.Fatal(err)
	}
	// A descriptor number of four digits makes its spelling longer than
	// the folder's.
	const held = 1000
	if err := unix.Dup3(checked, held, unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	unix.Close(checked)
	defer unix.Close(held)

	prefix := fmt.Sprintf("/proc/self/fd/%d/", held)
	name := strings.Repeat("s", socketAddressLimit+1-len(prefix))
	socketPath := filepath.Join(directory, name)
	if len(socketPath) > socketAddressLimit {
		t.Skipf("the temporary folder %s is too long for this test", directory)
	}

	listener, _, err := listenIn(held, socketPath)
	if listener != nil {
		listener.Close()
	}
	var long *SocketPathTooLongError
	if !errors.As(err, &long) || long.NameLimit != len(name)-1 {
		t.Fatalf("listen error = %v, want the name refused with a limit of %d", err, len(name)-1)
	}
	if _, err := os.Lstat(socketPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket was bound: %v", err)
	}
}

// TestListenBindsAPathLongerThanASocketAddress binds a socket whose path
// is longer than a Unix socket address holds: Linux binds it through its
// folder, so a record kept under a long path is still served on its
// other addresses.
func TestListenBindsAPathLongerThanASocketAddress(t *testing.T) {
	directory := filepath.Join(shortDirectory(t), strings.Repeat("d", socketAddressLimit))
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(directory, "varve.sock")

	listener, entry, err := listen(socketPath)
	if err != nil {
		t.Fatalf("listen on a path of %d bytes: %v", len(socketPath), err)
	}
	defer closeSocket(listener, entry)

	if info, err := os.Lstat(socketPath); err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Errorf("the socket is not at its path: %v", err)
	}
}
