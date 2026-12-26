// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// OpenMember and OpenMemberDirectory open a plain name in a directory and
// refuse a symbolic link to one, a separator and parent navigation.
func TestOpenMemberRefusesLink(t *testing.T) {
	path := t.TempDir()
	if err := os.WriteFile(filepath.Join(path, "regular"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(path, "folder"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "folder", "inner"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, "regular", filepath.Join(path, "link"))
	testtemp.DirectoryLink(t, "folder", filepath.Join(path, "folder-link"))

	dir, err := OpenDirectory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()

	file, err := OpenMember(t.Context(), dir, "regular")
	if err != nil {
		t.Fatalf("open a regular file: %v", err)
	}
	file.Close()
	folder, err := OpenMemberDirectory(t.Context(), dir, "folder")
	if err != nil {
		t.Fatalf("open a directory: %v", err)
	}
	defer folder.Close()
	inner, err := OpenMember(t.Context(), folder, "inner")
	if err != nil {
		t.Fatalf("open a file in an opened directory: %v", err)
	}
	inner.Close()

	for _, name := range []string{"link", "folder/inner", "..", "folder-link"} {
		if file, err := OpenMember(t.Context(), dir, name); err == nil {
			file.Close()
			t.Errorf("OpenMember opened %q", name)
		}
	}
	for _, name := range []string{"folder-link", "link", "..", "."} {
		folder, err := OpenMemberDirectory(t.Context(), dir, name)
		if err == nil {
			folder.Close()
			t.Errorf("OpenMemberDirectory opened %q", name)
			continue
		}
		if (name == "folder-link" || name == "link") && !RefusedAsLink(dir, name, err) {
			t.Errorf("RefusedAsLink(%q, %v) = false, want true", name, err)
		}
	}
	if folder, err := OpenMemberDirectory(t.Context(), dir, "regular"); err == nil {
		folder.Close()
		t.Errorf("OpenMemberDirectory opened regular file")
	} else if !isNotDirectory(err) || RefusedAsLink(dir, "regular", err) {
		t.Errorf("OpenMemberDirectory(regular) = %v (isNotDirectory=%t, RefusedAsLink=%t), want not-a-directory and not a link",
			err, isNotDirectory(err), RefusedAsLink(dir, "regular", err))
	}
}
