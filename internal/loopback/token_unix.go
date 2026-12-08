// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package loopback

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// ensureToken returns the token kept in home, creating it on first use. home
// must be a directory owned by the current user that group and others cannot
// write, so that no one else can replace the file's entry.
func ensureToken(home string) (token, string, error) {
	if err := checkHome(home); err != nil {
		return token{}, "", err
	}

	path := filepath.Join(home, TokenFileName)
	secret, err := readToken(path)
	if errors.Is(err, fs.ErrNotExist) {
		if err := createToken(home, path); err != nil && !errors.Is(err, fs.ErrExist) {
			return token{}, "", err
		}
		secret, err = readToken(path)
	}
	if err != nil {
		return token{}, "", err
	}

	return secret, path, nil
}

// checkHome and readToken check the owner and the mode bits of the home and
// of the token file; access control lists are not inspected. That is a known,
// documented limit: an ACL can give another account the token even when the
// mode bits look private, and looking for one is the operator's job.
func checkHome(home string) error {
	info, err := os.Stat(home)
	if err != nil {
		return fmt.Errorf("inspect varve home: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("varve home %s is not a directory", home)
	}
	if !ownedByCurrentUser(info) {
		return fmt.Errorf("varve home %s is not owned by the current user", home)
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("varve home %s is writable by group or others", home)
	}

	return nil
}

// createToken writes a new token to a private temporary file in home and
// links it to path, so the token file appears only complete and only when
// path does not exist yet; a racing creator's link fails with fs.ErrExist.
func createToken(home, path string) error {
	line, err := generateTokenLine()
	if err != nil {
		return err
	}

	temporary, err := os.CreateTemp(home, "."+TokenFileName+"-*")
	if err != nil {
		return fmt.Errorf("create token file: %w", err)
	}
	defer os.Remove(temporary.Name())

	_, writeErr := temporary.WriteString(line)
	syncErr := temporary.Sync()
	closeErr := temporary.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("write token file: %w", err)
	}

	if err := os.Link(temporary.Name(), path); err != nil {
		return fmt.Errorf("create token file: %w", err)
	}

	return nil
}

// readToken opens path without following a symbolic link and checks the open
// descriptor, so the checked file is the one read.
func readToken(path string) (token, error) {
	file, info, err := openRegularTokenFile(path)
	if err != nil {
		return token{}, err
	}
	defer file.Close()

	if !ownedByCurrentUser(info) {
		return token{}, fmt.Errorf("token file %s is not owned by the current user", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return token{}, fmt.Errorf("token file %s is readable or writable by group or others; it must be mode 0600", path)
	}

	return readTokenContent(file, path)
}

func openBearerTokenFile(path string) (*os.File, error) {
	file, _, err := openRegularTokenFile(path)
	return file, err
}

func openRegularTokenFile(path string) (*os.File, fs.FileInfo, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, nil, fmt.Errorf("token file %s is a symbolic link", path)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("open token file: %w", err)
	}

	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, fmt.Errorf("inspect token file: %w", err)
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return nil, nil, fmt.Errorf("token file %s is not a regular file", path)
	}

	return file, info, nil
}

func ownedByCurrentUser(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)

	return ok && int(stat.Uid) == os.Getuid()
}

// createOwnTokenFile writes line, a listener's own token, to a new file in
// folder, or in the system's temporary folder when folder is empty, that
// only the current user can read (mode 0600), and returns its path.
func createOwnTokenFile(folder, line string) (string, error) {
	file, err := os.CreateTemp(folder, TokenFileName+"-*")
	if err != nil {
		return "", fmt.Errorf("create token file: %w", err)
	}
	path := file.Name()
	_, writeErr := file.WriteString(line)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return "", errors.Join(fmt.Errorf("write token file: %w", err), os.Remove(path))
	}

	return path, nil
}
