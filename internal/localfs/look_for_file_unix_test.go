// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/testwalk"
)

// TestLookForFile looks at trees given by names: "a/" is a folder, "a/!" one
// that cannot be read, "a" a file, and "a@" a symbolic link to a file.
func TestLookForFile(t *testing.T) {
	const none = "-"
	for _, test := range []struct {
		name    string
		entries []string
		most    int64
		found   bool
		stopped bool
		unread  string
	}{
		{name: "empty", unread: none},
		{name: "folders alone", entries: []string{"a/b/", "c/"}, unread: none},
		{name: "a link to a file", entries: []string{"a@"}, unread: none},
		{name: "a file", entries: []string{"a"}, found: true, unread: none},
		{name: "a file far down", entries: []string{"a/b/c/d", "e/"}, found: true, unread: none},
		{name: "a folder that cannot be read", entries: []string{"a/", "b/c/!"}, unread: "b/c"},
		{name: "a file beside a folder that cannot be read", entries: []string{"a/!", "b/c"}, found: true, unread: "a"},
		{
			name: "folders that systems make at the top",
			entries: []string{
				"lost+found/!", ".Trash-1000/files/old.bin", "System Volume Information/WPSettings.dat", "$RECYCLE.BIN/S-1/desktop.ini",
				".fseventsd/fseventsd-uuid", ".Spotlight-V100/!", ".Trashes/!", ".TemporaryItems/!", ".DocumentRevisions-V100/!",
			},
			unread: none,
		},
		{name: "such a folder elsewhere", entries: []string{"a/lost+found/#1"}, found: true, unread: none},
		{name: "a file of such a name", entries: []string{"lost+found"}, found: true, unread: none},
		{name: "a folder of a like name", entries: []string{".Trash-old/a"}, found: true, unread: none},
		{name: "as many folders as the limit", entries: []string{"a/", "b/", "lost+found/"}, most: 2, unread: none},
		{name: "a file past the limit", entries: []string{"a/", "b/", "c"}, most: 2, stopped: true, unread: none},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			for _, entry := range test.entries {
				plantEntry(t, root, entry)
			}
			look, err := bindFolder(t, root).LookForFile(t.Context(), observation.Limits{MaxEntries: test.most, MaxDuration: time.Minute})
			unread := none
			if look.Unread != nil {
				unread = *look.Unread
			}
			if err != nil || look.Found != test.found || look.Stopped != test.stopped || unread != test.unread {
				t.Errorf("LookForFile = (found %t, stopped %t, unread %q, %v), want (%t, %t, %q)", look.Found, look.Stopped, unread, err, test.found, test.stopped, test.unread)
			}
		})
	}
}

// TestLookForFileReadsPastOnePage finds a file after more folders than one page
// holds, when no limit ends the look.
func TestLookForFileReadsPastOnePage(t *testing.T) {
	root := t.TempDir()
	for index := range 1001 {
		mustMkdir(t, filepath.Join(root, strconv.Itoa(index)))
	}
	writeFile(t, filepath.Join(root, "z"), nil)
	bound := bindFolder(t, root)
	if look, err := bound.LookForFile(t.Context(), observation.Limits{}); err != nil || !look.Found {
		t.Errorf("LookForFile = (%+v, %v), want the file", look, err)
	}
	if look, err := bound.LookForFile(t.Context(), observation.Limits{MaxEntries: 1000}); err != nil || !look.Stopped {
		t.Errorf("LookForFile of 1,000 entries = (%+v, %v), want it stopped", look, err)
	}
}

func TestLookForFileStopsAtItsTimeLimit(t *testing.T) {
	look, err := bindFolder(t, t.TempDir()).LookForFile(t.Context(), observation.Limits{MaxDuration: 1})
	if err != nil || !look.Stopped {
		t.Errorf("LookForFile = (%+v, %v), want it stopped", look, err)
	}
}

func TestLookForFileRequiresTheRootFoundBefore(t *testing.T) {
	bound := bindFolder(t, t.TempDir())
	bound.RequireRoot(storage.TopMarker{Device: 1, Inode: 1})
	if look, err := bound.LookForFile(t.Context(), observation.Limits{}); err == nil {
		t.Errorf("LookForFile of another root = %+v, want it refused", look)
	}
}

func bindFolder(t *testing.T, root string) *BoundSource {
	t.Helper()
	bound, err := NewSource("test").Bind(storage.FormatFilesystemLocator(root))
	if err != nil {
		t.Fatal(err)
	}
	return bound
}

func plantEntry(t *testing.T, root, entry string) {
	t.Helper()
	path := filepath.Join(root, strings.TrimRight(entry, "/!@"))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	switch {
	case strings.HasSuffix(entry, "/!"):
		if os.Geteuid() == 0 {
			t.Skip("root reads any folder")
		}
		mustMkdir(t, path)
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
	case strings.HasSuffix(entry, "/"):
		mustMkdir(t, path)
	case strings.HasSuffix(entry, "@"):
		target := filepath.Join(t.TempDir(), "target")
		writeFile(t, target, nil)
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	default:
		writeFile(t, path, nil)
	}
}

// walkOnly is a listing that is only walked.
type walkOnly struct {
	swathsource.Lister
	testwalk.Listing
}

func (lister walkOnly) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	return lister.Listing.Walk(ctx, request, emit)
}

// TestListsUsersFile tells a listing with a file of the user's by the rule a
// look at the disk uses, and reports a walk that failed.
func TestListsUsersFile(t *testing.T) {
	broken := errors.New("broken")
	for _, test := range []struct {
		name    string
		entries []listing.Entry
		fails   error
		want    bool
	}{
		{name: "empty"},
		{name: "folders and links", entries: []listing.Entry{{Key: []byte("a/"), Kind: listing.KindDir}, {Key: []byte("b"), Kind: listing.KindSymlink}}},
		{name: "a file", entries: []listing.Entry{{Key: []byte("a/b"), Kind: listing.KindFile}}, want: true},
		{
			name: "in the systems' folders alone",
			entries: []listing.Entry{
				{Key: []byte("System Volume Information/"), Kind: listing.KindDir},
				{Key: []byte("System Volume Information/IndexerVolumeGuid"), Kind: listing.KindFile},
				{Key: []byte("$Recycle.Bin/S-1/desktop.ini"), Kind: listing.KindFile},
				{Key: []byte("lost+found/#12"), Kind: listing.KindFile},
			},
		},
		{name: "in such a folder elsewhere", entries: []listing.Entry{{Key: []byte("a/lost+found/#12"), Kind: listing.KindFile}}, want: true},
		{name: "a file of such a name", entries: []listing.Entry{{Key: []byte("lost+found"), Kind: listing.KindFile}}, want: true},
		{name: "not read", entries: []listing.Entry{{Key: []byte("a/"), Kind: listing.KindDir}}, fails: broken},
	} {
		t.Run(test.name, func(t *testing.T) {
			lister := walkOnly{Listing: testwalk.Listing{Entries: test.entries}}
			if test.fails != nil {
				lister.StopAfter, lister.Err = 1, test.fails
			}
			if got, err := ListsUsersFile(t.Context(), lister); got != test.want || !errors.Is(err, test.fails) {
				t.Errorf("ListsUsersFile = (%t, %v), want (%t, %v)", got, err, test.want, test.fails)
			}
		})
	}
}
