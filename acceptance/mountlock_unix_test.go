// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package acceptance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func lockMount(temp string, exclusive, initialize bool) (*os.File, error) {
	var mount unix.Stat_t
	if err := unix.Stat(temp, &mount); err != nil {
		return nil, fmt.Errorf("stat test mount at %q: %w", temp, err)
	}

	dir := filepath.Join("/tmp", mountLockDirectory)
	path := filepath.Join(dir, fmt.Sprintf("%x.lock", mount.Dev))
	f, err := openMountLock(dir, path, initialize)
	if err != nil {
		return nil, fmt.Errorf("open mount lock %q: %w", path, err)
	}

	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	if err := unix.Flock(int(f.Fd()), mode); err != nil {
		return nil, errors.Join(fmt.Errorf("lock mount file %q: %w", path, err), f.Close())
	}

	return f, nil
}

func openMountLock(dir, path string, initialize bool) (lock *os.File, err error) {
	const dirMode = 0o1777
	created := false
	if initialize {
		// TestMain creates the entries before tests start. Set their shared
		// modes at creation so a peer can open them as soon as they exist.
		oldMask := unix.Umask(0)
		defer unix.Umask(oldMask)
		err := unix.Mkdir(dir, dirMode)
		if err != nil && !errors.Is(err, unix.EEXIST) {
			return nil, fmt.Errorf("create lock directory: %w", err)
		}
		created = err == nil
	}

	dirFD, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open lock directory: %w", err)
	}
	defer func() {
		if closeErr := unix.Close(dirFD); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close lock directory: %w", closeErr))
			if lock != nil {
				err = errors.Join(err, lock.Close())
				lock = nil
			}
		}
	}()

	// macOS ignores the sticky bit in mkdir, so set it on the directory
	// this call created. One that already existed is never changed.
	if created {
		if err := unix.Fchmod(dirFD, dirMode); err != nil {
			return nil, fmt.Errorf("set lock directory mode: %w", err)
		}
	}

	var dirInfo unix.Stat_t
	if err := unix.Fstat(dirFD, &dirInfo); err != nil {
		return nil, err
	}
	if dirInfo.Mode&0o7777 != dirMode {
		return nil, errors.New("lock directory must have mode 1777")
	}

	// Nonblocking open lets us inspect and refuse a FIFO without waiting.
	const flags = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
	name := filepath.Base(path)
	var fd int
	if initialize {
		fd, err = unix.Openat(dirFD, name, flags|unix.O_CREAT|unix.O_EXCL, 0o666)
		if err == nil {
			err = unix.Fchmod(fd, 0o666)
			if err != nil {
				return nil, errors.Join(err, unix.Close(fd))
			}
		}
	}
	// Open existing files without O_CREAT for Linux protected_regular.
	if !initialize || errors.Is(err, unix.EEXIST) {
		fd, err = unix.Openat(dirFD, name, flags, 0)
	}
	if err != nil {
		return nil, err
	}

	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return nil, errors.Join(err, unix.Close(fd))
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, errors.Join(errors.New("expected a regular file"), unix.Close(fd))
	}
	return os.NewFile(uintptr(fd), path), nil
}
