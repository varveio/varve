// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// FilesUnder is every entry but a folder under root, relative to it. It
// follows no symbolic link below root.
func FilesUnder(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			relative, _ := filepath.Rel(root, path)
			files = append(files, filepath.ToSlash(relative))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(files)
	return files
}

// FilesOf is the files of the inventory id among files: those in its
// folder and those beside it named for it.
func FilesOf(files []string, id string) []string {
	var of []string
	for _, file := range files {
		if strings.Contains(file, "/"+id) {
			of = append(of, file)
		}
	}
	return of
}
