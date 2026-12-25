// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// folderDrop is a drop-off in a folder. opened runs once a file is open, and
// reserved are the bytes counted for the copy, in order; past most they are
// refused.
type folderDrop struct {
	storage.DropOff
	folder   *localfs.Folder
	opened   func(name string)
	most     int64
	reserved []int64
}

var errNoRoom = apierr.New(apierr.CodeUnavailable, "no room", nil)

func (drop *folderDrop) OpenFile(name string) (*os.File, error) {
	file, err := drop.folder.OpenPath(name)
	if err == nil && drop.opened != nil {
		drop.opened(name)
	}
	return file, err
}

func (drop *folderDrop) Reserve(_ context.Context, size int64) error {
	if size > drop.most {
		return errNoRoom
	}
	drop.reserved = append(drop.reserved, size)
	return nil
}

const copiedManifest = "a manifest, which a copy does not read"

// newFolderDrop is a drop-off of a manifest and the parts, by name and
// content, and what the manifest says of them.
func newFolderDrop(t *testing.T, parts ...[2]string) (drop *folderDrop, path string, files []storage.ListedFile) {
	t.Helper()
	path = testDir(t)
	for _, part := range parts {
		sum := sha256.Sum256([]byte(part[1]))
		files = append(files, storage.ListedFile{Path: part[0], Bytes: int64(len(part[1])), SHA256: hex.EncodeToString(sum[:])})
		writeTestFile(t, filepath.Join(path, filepath.FromSlash(part[0])), part[1])
	}
	writeTestFile(t, filepath.Join(path, manifestName), copiedManifest)
	folder, err := localfs.OpenFolder(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = folder.Close() })
	return &folderDrop{folder: folder, most: 1 << 40}, path, files
}

// TestCopyListingCopiesWhatTheManifestNames copies the manifest first, and
// counts its bytes and then those of all before each is written. Another file
// at the drop-off is not copied.
func TestCopyListingCopiesWhatTheManifestNames(t *testing.T) {
	home := testDir(t)
	drop, path, files := newFolderDrop(t, [2]string{"b/c/two", "22"}, [2]string{"one", "1"})
	writeTestFile(t, filepath.Join(path, "note"), "x")
	copied, err := CopyListing(t.Context(), home, "inventories", receiveStorage, drop)
	if err != nil {
		t.Fatal(err)
	}
	if tree := testTree(t, copied.Path()); !slices.Equal(tree, []string{manifestName}) {
		t.Fatalf("before its parts the copy holds %q", tree)
	}
	if err := copied.CopyParts(t.Context(), files); err != nil {
		t.Fatal(err)
	}
	if tree := testTree(t, copied.Path()); !slices.Equal(tree, []string{"b/", "b/c/", "b/c/two", manifestName, "one"}) {
		t.Fatalf("the copy holds %q", tree)
	}
	for name, want := range map[string]string{manifestName: copiedManifest, "b/c/two": "22", "one": "1"} {
		if got, err := os.ReadFile(filepath.Join(copied.Path(), filepath.FromSlash(name))); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v, want %q", name, got, err, want)
		}
		if info, err := os.Stat(filepath.Join(copied.Path(), filepath.FromSlash(name))); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("%s is %v, %v, want it for its owner alone", name, info, err)
		}
	}
	if want := []int64{int64(len(copiedManifest)), int64(len(copiedManifest)) + 3}; !slices.Equal(drop.reserved, want) {
		t.Errorf("reserved %d, want %d", drop.reserved, want)
	}
	if err := copied.Discard(); err != nil {
		t.Fatal(err)
	}
}

// TestCopyListingRefusals leaves nothing of a copy that is refused. A file
// can change once it is open: the bytes read decide.
func TestCopyListingRefusals(t *testing.T) {
	refusal := func(reason storage.InvalidInventoryReason, part string) func(error) bool {
		return func(err error) bool {
			got, refused := errors.AsType[*storage.ListingRefusal](err)
			return refused && got.Reason == reason && got.Part == part
		}
	}
	change := func(content string) func(*testing.T, *folderDrop, string) {
		return func(t *testing.T, drop *folderDrop, path string) {
			drop.opened = func(name string) {
				if name == "a/one" {
					writeTestFile(t, filepath.Join(path, "a", "one"), content)
				}
			}
		}
	}
	for _, test := range []struct {
		name string
		make func(t *testing.T, drop *folderDrop, path string)
		want func(error) bool
	}{
		{"no room for the manifest", func(_ *testing.T, drop *folderDrop, _ string) { drop.most = 10 }, func(err error) bool { return errors.Is(err, errNoRoom) }},
		{"no room for the parts", func(t *testing.T, drop *folderDrop, path string) {
			info, err := os.Stat(filepath.Join(path, manifestName))
			if err != nil {
				t.Fatal(err)
			}
			drop.most = info.Size() + 5
		}, func(err error) bool { return errors.Is(err, errNoRoom) }},
		{"a part that is a folder", func(t *testing.T, _ *folderDrop, path string) {
			if err := errors.Join(os.Remove(filepath.Join(path, "a", "one")), os.Mkdir(filepath.Join(path, "a", "one"), 0o700)); err != nil {
				t.Fatal(err)
			}
		}, refusal(storage.InventoryNotRegularFile, "a/one")},
		{"a file where the folder of a part belongs", func(t *testing.T, _ *folderDrop, path string) {
			if err := os.RemoveAll(filepath.Join(path, "a")); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(path, "a"), "x")
		}, refusal(storage.InventoryPartMissing, "a/one")},
		{"a part that grows", change("111111"), refusal(storage.InventoryPartMismatch, "a/one")},
		{"a part that shrinks", change("1"), refusal(storage.InventoryPartMismatch, "a/one")},
		{"a part whose bytes change", change("222"), refusal(storage.InventoryPartMismatch, "a/one")},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := testDir(t)
			drop, path, files := newFolderDrop(t, [2]string{"a/one", "111"}, [2]string{"two", "222"})
			test.make(t, drop, path)
			copied, err := CopyListing(t.Context(), home, "inventories", receiveStorage, drop)
			if err == nil {
				err = copied.CopyParts(t.Context(), files)
				if discarded := copied.Discard(); discarded != nil {
					t.Error(discarded)
				}
			}
			if !test.want(err) {
				t.Errorf("the copy = %v", err)
			}
			if tree := testTree(t, filepath.Join(home, "inventories", receiveStorage)); len(tree) != 0 {
				t.Errorf("the storage's folder holds %q", tree)
			}
		})
	}
}

// TestCopyListingWhereItsFolderIsALink refuses the listing by the contract's
// rule for a link below the record's home.
func TestCopyListingWhereItsFolderIsALink(t *testing.T) {
	home := testDir(t)
	testtemp.DirectoryLink(t, testDir(t), filepath.Join(home, "inventories"))
	drop, _, _ := newFolderDrop(t)
	_, err := CopyListing(t.Context(), home, "inventories", receiveStorage, drop)
	if refusal, refused := errors.AsType[*storage.ListingRefusal](err); !refused || *refusal != (storage.ListingRefusal{Reason: storage.InventoryNotRegularFile}) {
		t.Errorf("CopyListing = %v, want not_a_regular_file", err)
	}
}

// TestCopyPartsStopsWhenCanceled cancels once the first part is open.
func TestCopyPartsStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	drop, _, files := newFolderDrop(t, [2]string{"one", "1"}, [2]string{"two", "2"})
	copied, err := CopyListing(ctx, testDir(t), "inventories", receiveStorage, drop)
	if err != nil {
		t.Fatal(err)
	}
	drop.opened = func(string) { cancel() }
	if err := copied.CopyParts(ctx, files); !errors.Is(err, context.Canceled) {
		t.Errorf("CopyParts = %v, want the context's error", err)
	}
	if tree := testTree(t, copied.Path()); slices.Contains(tree, "two") {
		t.Errorf("the copy went on to %q", tree)
	}
	if err := copied.Discard(); err != nil {
		t.Fatal(err)
	}
}

// TestAKeptCopyLastsBeforeKeepReturns has every folder synced that leads to
// a file of the copy, and those above the copy once it has its name. A record
// can name the copy after that.
func TestAKeptCopyLastsBeforeKeepReturns(t *testing.T) {
	const inventory = "inv_d6jg0q8fctc5g3p2m7n0"
	home := testDir(t)
	drop, _, files := newFolderDrop(t, [2]string{"a/b/c/one", "1"}, [2]string{"two", "2"})
	copied, err := CopyListing(t.Context(), home, "inventories", receiveStorage, drop)
	if err != nil {
		t.Fatal(err)
	}
	storageFolder := filepath.Join(home, "inventories", receiveStorage)
	paths := map[string]string{
		"home": home, "inventories": filepath.Join(home, "inventories"), "storage": storageFolder,
		"copy": copied.Path(), "copy/a": filepath.Join(copied.Path(), "a"), "copy/a/b": filepath.Join(copied.Path(), "a", "b"), "copy/a/b/c": filepath.Join(copied.Path(), "a", "b", "c"),
	}
	folders := map[string]os.FileInfo{}
	var synced []string
	recordSync := func(folder *localfs.Folder) error {
		is, err := folder.Stat()
		if err != nil {
			return err
		}
		for name, path := range paths {
			if info, err := os.Stat(path); err == nil {
				folders[name] = info
			}
		}
		name := "another folder"
		for known, info := range folders {
			if os.SameFile(is, info) {
				name = known
			}
		}
		if _, err := os.Stat(filepath.Join(storageFolder, inventory)); err == nil {
			name += ", kept"
		}
		synced = append(synced, name)
		return folder.Sync()
	}
	if err := copied.copyParts(t.Context(), files, recordSync); err != nil {
		t.Fatal(err)
	}
	if want := []string{"copy", "copy/a", "copy/a/b", "copy/a/b/c"}; !slices.Equal(synced, want) {
		t.Errorf("once the parts are copied, synced = %q, want %q", synced, want)
	}
	synced = nil
	if err := copied.keep(inventory, recordSync); err != nil {
		t.Fatal(err)
	}
	if want := []string{"storage, kept", "inventories, kept", "home, kept"}; !slices.Equal(synced, want) {
		t.Errorf("once the copy is kept, synced = %q, want %q", synced, want)
	}
}

// TestACopyThatMayNotLastIsNotKept fails the sync that follows the copy's
// naming: no inventory's name is left, and the copy can be discarded.
func TestACopyThatMayNotLastIsNotKept(t *testing.T) {
	const inventory = "inv_d6jg0q8fctc5g3p2m7n0"
	home := testDir(t)
	drop, _, files := newFolderDrop(t, [2]string{"one", "1"})
	copied, err := CopyListing(t.Context(), home, "inventories", receiveStorage, drop)
	if err != nil {
		t.Fatal(err)
	}
	if err := copied.CopyParts(t.Context(), files); err != nil {
		t.Fatal(err)
	}
	broken := errors.New("the disk is gone")
	if err := copied.keep(inventory, func(*localfs.Folder) error { return broken }); !errors.Is(err, broken) {
		t.Errorf("Keep = %v, want the disk's failure", err)
	}
	if tree := testTree(t, filepath.Join(home, "inventories", receiveStorage)); slices.Contains(tree, inventory+"/") || slices.Contains(tree, inventory+".owner") {
		t.Errorf("the storage's folder holds %q, want no inventory", tree)
	}
	if err := copied.Discard(); err != nil {
		t.Fatal(err)
	}
	if tree := testTree(t, filepath.Join(home, "inventories", receiveStorage)); len(tree) != 0 {
		t.Errorf("the storage's folder holds %q", tree)
	}
}

// TestACopyThatCannotBeTakenBackIsSwept fails the sync that follows the
// copy's naming, and its return to its first name, which another folder has
// taken. The owner file stays, by which the sweep finds the folder.
func TestACopyThatCannotBeTakenBackIsSwept(t *testing.T) {
	const inventory = "inv_d6jg0q8fctc5g3p2m7n0"
	home := testDir(t)
	drop, _, files := newFolderDrop(t, [2]string{"one", "1"})
	copied, err := CopyListing(t.Context(), home, "inventories", receiveStorage, drop)
	if err != nil {
		t.Fatal(err)
	}
	if err := copied.CopyParts(t.Context(), files); err != nil {
		t.Fatal(err)
	}
	broken := errors.New("the disk is gone")
	failSync := func(*localfs.Folder) error {
		writeTestFile(t, filepath.Join(copied.Path(), "taken"), "x")
		return broken
	}
	if err := copied.keep(inventory, failSync); !errors.Is(err, broken) {
		t.Errorf("Keep = %v, want the disk's failure", err)
	}
	_ = copied.Discard()
	storageFolder := filepath.Join(home, "inventories", receiveStorage)
	if tree := testTree(t, storageFolder); !slices.Contains(tree, inventory+"/") || !slices.Contains(tree, inventory+".owner") {
		t.Fatalf("the storage's folder holds %q, want the folder and its owner file", tree)
	}
	later := time.Now().Add(2 * AbandonedStagingAge)
	none := func(string) (bool, error) { return false, nil }
	if err := errors.Join(SweepUnrecordedInventories(t.Context(), home, "inventories", receiveStorage, later, none), SweepAbandonedStaging(home, "inventories", receiveStorage, later)); err != nil {
		t.Fatal(err)
	}
	if tree := testTree(t, storageFolder); len(tree) != 0 {
		t.Errorf("after the sweep the storage's folder holds %q, want nothing", tree)
	}
}
