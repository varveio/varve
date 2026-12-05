// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/storage"
)

// Inspector validates local Filesystem registrations without scanning descendants.
type Inspector struct{}

// refusedFolder describes an open that already failed. Inspecting the link
// itself can clarify the refusal and never authorizes an open.
func refusedFolder(path string) error {
	const message = "filesystem locator must name an existing non-symlink directory"
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return apierr.Wrap(apierr.CodeInvalidRequest, message, nil, storage.ErrFolderSymlink)
	}
	return apierr.New(apierr.CodeInvalidRequest, message, nil)
}

func inspectFilesystem(locator string, resolvePath func(string) (string, error)) (storage.FilesystemRegistration, error) {
	path, _, err := parseFileURI(locator)
	if err != nil {
		return storage.FilesystemRegistration{}, err
	}

	path = filepath.Clean(path)
	selected, err := openDirectoryFile(path)
	if err != nil {
		return storage.FilesystemRegistration{}, refusedFolder(path)
	}
	defer selected.Close()

	selectedInfo, err := selected.Stat()
	if err != nil {
		return storage.FilesystemRegistration{}, apierr.Wrap(apierr.CodeInvalidRequest, "inspect filesystem locator", nil, err)
	}

	resolved, err := resolvePath(path)
	if err != nil {
		return storage.FilesystemRegistration{}, apierr.Wrap(apierr.CodeInvalidRequest, "resolve filesystem locator", nil, err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return storage.FilesystemRegistration{}, apierr.Wrap(apierr.CodeInvalidRequest, "resolve filesystem locator", nil, err)
	}

	canonical, err := openDirectoryFile(resolved)
	if err != nil {
		return storage.FilesystemRegistration{}, apierr.New(apierr.CodeInvalidRequest, "filesystem locator changed while it was resolved", nil)
	}
	defer canonical.Close()

	canonicalInfo, err := canonical.Stat()
	if err != nil {
		return storage.FilesystemRegistration{}, apierr.Wrap(apierr.CodeInvalidRequest, "inspect resolved filesystem locator", nil, err)
	}
	if !os.SameFile(selectedInfo, canonicalInfo) {
		return storage.FilesystemRegistration{}, apierr.New(apierr.CodeInvalidRequest, "filesystem locator changed while it was resolved", nil)
	}

	return storage.FilesystemRegistration{
		DeclaredLocator: locator,
		CurrentLocator:  fileuri.FromPath(filepath.Clean(resolved)),
	}, nil
}

// SameDirectory compares opened directory identity, not locator spelling.
func (Inspector) SameDirectory(registration storage.FilesystemRegistration, existingLocator string) bool {
	candidate, _, err := parseFileURI(registration.CurrentLocator)
	if err != nil {
		return false
	}

	existing, _, err := parseFileURI(existingLocator)
	if err != nil {
		return false
	}

	left, err := openDirectoryFile(candidate)
	if err != nil {
		return false
	}
	defer left.Close()

	right, err := openDirectoryFile(existing)
	if err != nil {
		return false
	}
	defer right.Close()

	leftInfo, err := left.Stat()
	if err != nil {
		return false
	}

	rightInfo, err := right.Stat()

	return err == nil && os.SameFile(leftInfo, rightInfo)
}

func parseFileURI(input string) (string, bool, error) {
	if !utf8.ValidString(input) || strings.ContainsRune(input, '\x00') {
		return "", false, apierr.New(apierr.CodeInvalidRequest, "invalid file URI", nil)
	}

	u, err := url.Parse(input)
	if err != nil || u.Scheme != "file" || u.RawQuery != "" || u.Fragment != "" {
		return "", false, apierr.New(apierr.CodeInvalidRequest, "filesystem locator must be an absolute file URI", nil)
	}
	path, ok := fileuri.NativePath(u)
	if !ok || !filepath.IsAbs(path) {
		return "", false, apierr.New(apierr.CodeInvalidRequest, "filesystem locator must be an absolute file URI", nil)
	}
	escaped := strings.ToLower(u.EscapedPath())
	if strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%00") || path != u.Path && strings.Contains(escaped, "%5c") {
		return "", false, apierr.New(apierr.CodeInvalidRequest, "file URI changes path component boundaries", nil)
	}

	return path, strings.HasSuffix(u.Path, "/"), nil
}
