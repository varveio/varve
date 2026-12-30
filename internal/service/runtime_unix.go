// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Serve exposes handler, the API of NewAPIHandler, on an owner-only Unix
// socket until ctx ends.
func Serve(ctx context.Context, socketPath string, handler http.Handler) error {
	listener, entry, err := listen(socketPath)
	if err != nil {
		return err
	}
	defer closeSocket(listener, entry)

	return serveSocket(ctx, listener, handler)
}

// OpenSocket binds the owner-only Unix socket at path, before the record it
// will serve is opened: serve then answers on it with a handler until ctx
// ends. The caller must close the socket on return; a second close does
// nothing. A folder that is not this account's alone is a
// *SocketFolderError, and a path this system cannot bind a
// *SocketPathTooLongError.
func OpenSocket(path string) (serve func(context.Context, http.Handler) error, close func(), err error) {
	listener, entry, err := listen(path)
	if err != nil {
		return nil, nil, err
	}

	serve = func(ctx context.Context, handler http.Handler) error {
		return serveSocket(ctx, listener, handler)
	}
	close = sync.OnceFunc(func() { closeSocket(listener, entry) })

	return serve, close, nil
}

func closeSocket(listener *net.UnixListener, entry socketEntry) {
	_ = listener.Close()
	_ = removeSameSocket(entry)
	_ = unix.Close(entry.directory)
}

type socketIdentity struct {
	device uint64
	inode  uint64
}

// socketEntry is a socket named name in the checked directory open as
// directory. Cleanup removes it through that descriptor, so it never
// reaches a directory that replaced the checked one.
type socketEntry struct {
	directory int
	name      string
	identity  socketIdentity
}

// socketAddressLimit is the longest Unix socket address, in bytes, this
// system binds and connects to.
var socketAddressLimit = len(unix.RawSockaddrUnix{}.Path) - 1

// CheckSocketPath refuses, with a *SocketPathTooLongError, a path longer than
// the Unix socket address a client connects to. OpenSocket can bind one on
// Linux, through its folder (heldSocketAddress), but no client reaches it there
// by its path.
func CheckSocketPath(path string) error {
	if len(path) > socketAddressLimit {
		return &SocketPathTooLongError{Path: path, Limit: socketAddressLimit}
	}
	return nil
}

// listen binds socketPath in its checked directory. On success the returned
// entry holds that directory open until closeSocket.
func listen(socketPath string) (*net.UnixListener, socketEntry, error) {
	if !filepath.IsAbs(socketPath) {
		return nil, socketEntry{}, errors.New("socket path must be absolute")
	}

	directory, err := openSocketDirectory(filepath.Dir(socketPath))
	if err != nil {
		return nil, socketEntry{}, err
	}
	listener, entry, err := listenIn(directory, socketPath)
	if err != nil {
		unix.Close(directory)
		return nil, socketEntry{}, err
	}

	return listener, entry, nil
}

// listenIn removes a stale socket from directory, the checked directory of
// socketPath, binds the socket there, and then requires socketPath to name
// the bound socket; if it no longer does, the socket is removed from
// directory and the bind is refused. The identity checks and every removal
// use the directory descriptor.
//
// On Linux the stale-socket probe and the bind also reach the directory
// through its descriptor, so they cannot land in another directory. Other
// Unix systems have no such name and probe and bind socketPath: they never
// remove a stale socket, a directory swapped before the bind is refused,
// and the socket bound in the replacement directory is left there.
func listenIn(directory int, socketPath string) (*net.UnixListener, socketEntry, error) {
	name := filepath.Base(socketPath)
	address, held := heldSocketAddress(directory, socketPath)
	// An address too long to bind is refused by name. Through the folder's
	// descriptor a long path binds, and the limit is on the name alone: the
	// descriptor's spelling of the folder can be longer than the folder's.
	if len(address) > socketAddressLimit {
		long := &SocketPathTooLongError{Path: socketPath, Limit: socketAddressLimit}
		if held {
			long.NameLimit = socketAddressLimit - (len(address) - len(name))
		}

		return nil, socketEntry{}, long
	}
	if err := removeStaleSocket(directory, name, address, held); err != nil {
		if errors.Is(err, errServiceRunning) {
			return nil, socketEntry{}, fmt.Errorf("%w on %s; to serve another record, use --socket PATH", err, socketPath)
		}

		return nil, socketEntry{}, err
	}

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
	if err != nil {
		return nil, socketEntry{}, fmt.Errorf("listen on Unix socket: %w", err)
	}
	listener.SetUnlinkOnClose(false)

	// The name was absent from directory before the bind and only this
	// account creates names there, so the socket found now is the one bound.
	identity, err := ownedSocketAt(directory, name)
	if err != nil {
		_ = listener.Close()
		return nil, socketEntry{}, errSocketDirectoryChanged
	}
	entry := socketEntry{directory: directory, name: name, identity: identity}
	if !pathNamesSocket(socketPath, identity) {
		_ = listener.Close()
		_ = removeSameSocket(entry)
		return nil, socketEntry{}, errSocketDirectoryChanged
	}

	if err := unix.Fchmodat(directory, name, 0o600, 0); err != nil {
		_ = listener.Close()
		_ = removeSameSocket(entry)
		return nil, socketEntry{}, fmt.Errorf("set socket permissions: %w", err)
	}

	return listener, entry, nil
}

func pathNamesSocket(socketPath string, identity socketIdentity) bool {
	var stat unix.Stat_t
	if err := unix.Lstat(socketPath, &stat); err != nil {
		return false
	}

	return uint64(stat.Dev) == identity.device && uint64(stat.Ino) == identity.inode
}

var errSocketDirectoryChanged = errors.New("socket directory changed while the socket was bound")

// openSocketDirectory creates directory if it is absent and opens it
// without following a symlink. The open descriptor, not the name, is
// checked: a directory owned by the effective user and closed to others.
// A directory or parent that fails a check is a *SocketFolderError.
func openSocketDirectory(directory string) (int, error) {
	parent := filepath.Dir(directory)
	parentInfo, err := os.Lstat(parent)
	if err != nil {
		return -1, fmt.Errorf("inspect socket directory parent: %w", err)
	}
	if parentInfo.Mode()&os.ModeSymlink != 0 {
		return -1, &SocketFolderError{Folder: directory, Link: parent, err: errSocketDirectoryLink}
	}
	if !parentInfo.IsDir() {
		return -1, errors.New("socket directory parent must be a directory, not a symlink")
	}

	if err := os.Mkdir(directory, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return -1, fmt.Errorf("create socket directory: %w", err)
	}

	fd, err := unix.Open(directory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	var info os.FileInfo
	if err != nil {
		info, _ = os.Lstat(directory)
	}
	switch {
	case info != nil && info.Mode()&os.ModeSymlink != 0:
		return -1, &SocketFolderError{Folder: directory, Link: directory, err: errSocketDirectoryLink}
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.EACCES) && info != nil && !ownedByCurrentUser(info):
		return -1, &SocketFolderError{Folder: directory, err: errNotOwnedSocketDirectory}
	case err != nil:
		return -1, fmt.Errorf("open socket directory: %w", err)
	}
	if err := checkSocketDirectory(fd); err != nil {
		unix.Close(fd)
		return -1, &SocketFolderError{Folder: directory, err: err}
	}

	return fd, nil
}

// ownedByCurrentUser reports whether info, of a file not followed if it is
// a symlink, belongs to the effective user.
func ownedByCurrentUser(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}

var errNotOwnedSocketDirectory = errors.New("socket directory must be an owner-controlled directory")

func checkSocketDirectory(fd int) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return fmt.Errorf("inspect socket directory: %w", err)
	}
	if uint32(stat.Mode)&unix.S_IFMT != unix.S_IFDIR || int(stat.Uid) != os.Geteuid() {
		return errNotOwnedSocketDirectory
	}
	if stat.Mode&0o077 != 0 {
		return errSocketDirectoryOpenToOthers
	}

	return nil
}

// removeStaleSocket removes name from directory when it is this account's
// socket and no service accepts connections on address. A refused dial
// describes name only when address is held in directory; otherwise it may
// describe a socket in a directory that replaced the checked one, so the
// socket is left in place and startup fails naming it.
func removeStaleSocket(directory int, name, address string, held bool) error {
	stale, err := ownedSocketAt(directory, name)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}

	connection, err := net.DialTimeout("unix", address, 250*time.Millisecond)
	if err == nil {
		_ = connection.Close()
		return errServiceRunning
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("check existing Unix socket: %w", err)
	}
	if !held {
		return fmt.Errorf("%w: %s accepts no connections; if no varve service uses it, remove it: rm -- %s", errStaleSocketLeft, address, shellQuoted(address))
	}

	entry := socketEntry{directory: directory, name: name, identity: stale}
	if err := removeSameSocket(entry); err != nil {
		return fmt.Errorf("remove stale Unix socket: %w", err)
	}

	return nil
}

// errServiceRunning means a service already accepts connections on the socket.
var errServiceRunning = errors.New("varve service is already running")

var errStaleSocketLeft = errors.New("stale Unix socket left in place")

// shellQuoted returns path quoted so that a POSIX shell reads it as one
// literal word.
func shellQuoted(path string) string {
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

// ownedSocketAt returns the identity of name in directory, which must be a
// Unix socket owned by the effective user.
func ownedSocketAt(directory int, name string) (socketIdentity, error) {
	var stat unix.Stat_t
	if err := unix.Fstatat(directory, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return socketIdentity{}, fmt.Errorf("inspect socket path: %w", err)
	}
	if uint32(stat.Mode)&unix.S_IFMT != unix.S_IFSOCK {
		return socketIdentity{}, errors.New("socket path must be a Unix socket, not a symlink or other file")
	}
	if int(stat.Uid) != os.Geteuid() {
		return socketIdentity{}, errors.New("unix socket is not owned by the current user")
	}

	return socketIdentity{device: uint64(stat.Dev), inode: uint64(stat.Ino)}, nil
}

// removeSameSocket removes entry's name from its directory only while that
// name is still the socket entry identifies.
func removeSameSocket(entry socketEntry) error {
	current, err := ownedSocketAt(entry.directory, entry.name)
	if err != nil || current != entry.identity {
		return nil
	}

	return unix.Unlinkat(entry.directory, entry.name, 0)
}
