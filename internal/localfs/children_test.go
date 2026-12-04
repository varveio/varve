// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

// Live fixtures require Unix byte names and device metadata from swath.
package localfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestListFilesystemChildrenPagesInKeyByteOrder(t *testing.T) {
	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, "a"))
	writeFile(t, filepath.Join(root, "a.txt"), []byte("contents"))
	mustMkdir(t, filepath.Join(root, "b"))
	testtemp.Symlink(t, "a.txt", filepath.Join(root, "d"))
	last := string([]byte{0xff})
	if err := os.WriteFile(filepath.Join(root, last), nil, 0o600); errors.Is(err, syscall.EILSEQ) {
		t.Logf("this filesystem refuses a name that is not UTF-8 (%v); the last entry is named \u00ff instead", err)
		last = "\u00ff"
		writeFile(t, filepath.Join(root, last), nil)
	} else if err != nil {
		t.Fatal(err)
	}
	opened := openChildrenRoot(t, root)
	source := NewSource("test")

	var keys []string
	var pages []storage.FilesystemContentsResult
	request := storage.FilesystemContentsRequest{Limit: 2}
	for {
		page, err := source.ListFilesystemChildren(context.Background(), opened, request)
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, page)
		for _, entry := range page.Items {
			keys = append(keys, string(entry.Key))
		}
		if page.NextCursor == nil {
			break
		}
		request.Cursor = page.NextCursor
	}
	if want := []string{"a.txt", "a/", "b/", "d", last}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %q, want %q", keys, want)
	}
	if len(pages) != 3 || pages[0].Total != nil || pages[2].Total != nil || pages[0].Truncated {
		t.Fatalf("pages = %#v", pages)
	}

	file, dir, link := pages[0].Items[0], pages[0].Items[1], pages[1].Items[1]
	if file.Kind != "file" || file.Size == nil || *file.Size != onDisk(t, filepath.Join(root, "a.txt")) || file.LastModified == nil {
		t.Fatalf("file = %#v", file)
	}
	if dir.Kind != "dir" || dir.Issue != nil || link.Kind != "symlink" {
		t.Fatalf("directory = %#v, symlink = %#v", dir, link)
	}

	whole, err := source.ListFilesystemChildren(context.Background(), opened, storage.FilesystemContentsRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if whole.Total == nil || *whole.Total != 5 || whole.NextCursor != nil {
		t.Fatalf("one page = %#v", whole)
	}
}

func TestListFilesystemChildrenGivesAFilesModificationTimeToTheNanosecond(t *testing.T) {
	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, "dir"))
	modified := time.Date(2026, 1, 1, 0, 0, 0, 123456789, time.UTC)
	for _, path := range []string{"a", "dir/b"} {
		writeFile(t, filepath.Join(root, path), []byte("abcd"))
		if err := os.Chtimes(filepath.Join(root, path), modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Lstat(filepath.Join(root, "a"))
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(modified) {
		t.Skipf("this filesystem keeps %v of %v", info.ModTime(), modified)
	}
	opened := openChildrenRoot(t, root)

	for _, scope := range []string{"", "dir"} {
		page, err := NewSource("test").ListFilesystemChildren(context.Background(), opened, storage.FilesystemContentsRequest{Scope: scope, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		file := page.Items[0]
		if file.Kind != "file" || file.LastModified == nil || !file.LastModified.Equal(modified) {
			t.Fatalf("scope %q: file = %#v, modified %v, want %v", scope, file, file.LastModified, modified)
		}
	}
}

func TestListFilesystemChildrenRefusesWhatIsNoDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	mustMkdir(t, filepath.Join(root, "dir"))
	writeFile(t, filepath.Join(root, "dir", "1"), nil)
	writeFile(t, filepath.Join(root, "dir", "2"), nil)
	writeFile(t, filepath.Join(root, "file"), nil)
	testtemp.DirectoryLink(t, outside, filepath.Join(root, "link"))
	opened := openChildrenRoot(t, root)
	source := NewSource("test")
	list := func(scope string, cursor *string) error {
		_, err := source.ListFilesystemChildren(context.Background(), opened, storage.FilesystemContentsRequest{Scope: scope, Limit: 1, Cursor: cursor})
		return err
	}

	assertAPIErrorCode(t, list("file", nil), apierr.CodeNotAContainer)
	assertAPIErrorCode(t, list("link", nil), apierr.CodeNotAContainer)
	assertAPIErrorCode(t, list("link/below", nil), apierr.CodeNotAContainer)
	assertAPIErrorCode(t, list("missing", nil), apierr.CodeInvalidPath)
	assertAPIErrorCode(t, list("../escape", nil), apierr.CodeInvalidPath)

	first, err := source.ListFilesystemChildren(context.Background(), opened, storage.FilesystemContentsRequest{Scope: "dir", Limit: 1})
	if err != nil || first.NextCursor == nil {
		t.Fatalf("first page = %#v, %v", first, err)
	}
	assertAPIErrorCode(t, list("", first.NextCursor), apierr.CodeInvalidCursor)
}

func TestListFilesystemChildrenRefusesASymlinkedRoot(t *testing.T) {
	parent := t.TempDir()
	testtemp.DirectoryLink(t, t.TempDir(), filepath.Join(parent, "root"))

	_, err := NewSource("test").openFilesystemRoot(t.Context(), fileLocator(filepath.Join(parent, "root")))
	assertAPIErrorCode(t, err, apierr.CodeInvalidPath)
}

// TestListFilesystemChildrenReadsTheHeldRoot swaps the root's path for a
// symlink to another directory, and the selected directory for one, once
// the root is open: the page reads the opened root and follows neither.
func TestListFilesystemChildrenReadsTheHeldRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	outside := t.TempDir()
	mustMkdir(t, root)
	mustMkdir(t, filepath.Join(root, "selected"))
	writeFile(t, filepath.Join(root, "inside"), nil)
	writeFile(t, filepath.Join(outside, "secret"), nil)
	opened := openChildrenRoot(t, root)
	moved := filepath.Join(parent, "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, outside, root)
	selected := filepath.Join(moved, "selected")
	if err := os.Rename(selected, selected+".aside"); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, outside, selected)

	source := NewSource("test")
	listed, err := source.ListFilesystemChildren(context.Background(), opened, storage.FilesystemContentsRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, entry := range listed.Items {
		keys = append(keys, string(entry.Key))
	}
	if want := []string{"inside", "selected", "selected.aside/"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %q, want %q", keys, want)
	}

	_, err = source.ListFilesystemChildren(t.Context(), opened, storage.FilesystemContentsRequest{Scope: "selected", Limit: 10})
	assertAPIErrorCode(t, err, apierr.CodeNotAContainer)
	if strings.Contains(err.Error(), outside) {
		t.Fatalf("error leaked a path: %v", err)
	}
}

func openChildrenRoot(t *testing.T, path string) *os.File {
	t.Helper()
	root, err := OpenDirectory(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func TestLiveEntryMarksDirectoriesItCannotBrowse(t *testing.T) {
	device, other := uint64(7), uint64(8)
	for _, test := range []struct {
		entry listing.Entry
		want  *storage.EntryIssue
	}{
		{listing.Entry{Key: []byte("same/"), Kind: listing.KindDir, Device: &device}, nil},
		{listing.Entry{Key: []byte("file"), Kind: listing.KindFile, Device: &other}, nil},
		{listing.Entry{Key: []byte("mount/"), Kind: listing.KindDir, Device: &other}, issuePointer(storage.EntryIssueNestedMount)},
		{listing.Entry{Key: []byte("unstatted/"), Kind: listing.KindDir}, issuePointer(storage.EntryIssueError)},
		{listing.Entry{Key: []byte("unknown"), Kind: listing.KindUnknown}, issuePointer(storage.EntryIssueError)},
	} {
		got := liveEntry(test.entry, &device)
		if !reflect.DeepEqual(got.Issue, test.want) {
			t.Fatalf("%s issue = %v, want %v", test.entry.Key, got.Issue, test.want)
		}
	}
}

func TestLiveEntryWithUnknownRootDevice(t *testing.T) {
	device := uint64(7)
	entry := listing.Entry{Key: []byte("dir/"), Kind: listing.KindDir, Device: &device}

	got := liveEntry(entry, nil)
	if got.Issue == nil || *got.Issue != storage.EntryIssueError {
		t.Fatalf("issue with unknown root device = %v, want %s", got.Issue, storage.EntryIssueError)
	}
}

func issuePointer(issue storage.EntryIssue) *storage.EntryIssue {
	return &issue
}
