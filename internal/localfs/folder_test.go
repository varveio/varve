// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs_test

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/testtemp"
)

func openFolder(t *testing.T, path string) *localfs.Folder {
	t.Helper()
	folder, err := localfs.OpenFolder(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = folder.Close() })
	return folder
}

func TestAFolderStaysTheOneThatWasOpened(t *testing.T) {
	path := t.TempDir()
	top := openFolder(t, path)
	if err := errors.Join(top.MakeFolder("a"), top.MakeFolder("b")); err != nil {
		t.Fatal(err)
	}
	a, err := top.Folder("a")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	moveOpenFolder(t, filepath.Join(path, "a"), filepath.Join(path, "away"))
	testtemp.Symlink(t, "b", filepath.Join(path, "a"))
	if _, err := top.Folder("a"); !errors.Is(err, localfs.ErrNotFolder) {
		t.Errorf("Folder of a link = %v, want ErrNotFolder", err)
	}
	file, err := a.CreateFile("f")
	if err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	if _, err := os.Lstat(filepath.Join(path, "away", "f")); err != nil {
		t.Errorf("the file is not in the folder opened: %v", err)
	}
	if _, err := top.CreateFile("a"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("CreateFile where a link is = %v, want ErrExist", err)
	}
	if err := top.RemoveAll("a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(path, "b")); err != nil {
		t.Errorf("RemoveAll followed the link: %v", err)
	}
}

func TestFolderOfOwnsItsOwnDescriptor(t *testing.T) {
	path := t.TempDir()
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	folder, err := localfs.FolderOf(root)
	if err != nil {
		_ = root.Close()
		t.Fatal(err)
	}
	defer folder.Close()

	// Closing root leaves folder usable because it holds its own descriptor.
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	if err := folder.MakeFolder("sub"); err != nil {
		t.Fatal(err)
	}
	if err := folder.RemoveAll("sub"); err != nil {
		t.Fatal(err)
	}
}

func TestAFolderTakesOneComponent(t *testing.T) {
	top := openFolder(t, t.TempDir())
	for _, name := range []string{"", ".", "..", "a/b", "/a"} {
		if _, err := top.Look(name); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("Look(%q) = %v, want ErrInvalid", name, err)
		}
	}
}

func TestPublishReplacesNothing(t *testing.T) {
	path := t.TempDir()
	top := openFolder(t, path)
	if err := top.MakeFolder("a"); err != nil {
		t.Fatal(err)
	}
	a, err := top.Folder("a")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, name := range []string{"one", "two"} {
		if err := os.WriteFile(filepath.Join(path, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := top.Publish("one", a, "f"); err != nil {
		t.Fatal(err)
	}
	if err := top.Publish("two", a, "f"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Publish over a file = %v, want ErrExist", err)
	}
	if content, err := os.ReadFile(filepath.Join(path, "a", "f")); err != nil || string(content) != "one" {
		t.Errorf("the file = %q, %v, want the first", content, err)
	}
	if err := a.Sync(); err != nil {
		t.Error(err)
	}
}

func TestLocksExclude(t *testing.T) {
	top := openFolder(t, t.TempDir())
	first, err := top.CreateFile("lock")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := top.OpenFile("lock")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	take := func(file *os.File, exclusive, want bool) {
		t.Helper()
		if free, err := localfs.TryLock(file, exclusive); err != nil || free != want {
			t.Fatalf("TryLock = %t, %v, want %t", free, err, want)
		}
	}
	take(first, false, true)
	take(second, true, false)
	take(second, false, true)
	if err := errors.Join(localfs.Unlock(first), localfs.Unlock(second)); err != nil {
		t.Fatal(err)
	}
	take(second, true, true)
	take(first, false, false)
}

// TestAPrivateFolder is complemented on Windows by TestAPrivateFolderOnWindows.
func TestAPrivateFolder(t *testing.T) {
	for _, test := range []struct {
		name string
		in   fs.FileMode
	}{
		{"in a folder of its owner's", 0o700},
		{"in a setgid folder open to all", 0o777 | fs.ModeSetgid},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := t.TempDir()
			chmod(t, path, test.in)
			made, err := openFolder(t, path).MakePrivateFolder("a")
			if err != nil {
				t.Fatal(err)
			}
			defer made.Close()
			info, err := os.Stat(filepath.Join(path, "a"))
			if err != nil {
				t.Fatal(err)
			}
			if !info.IsDir() || runtime.GOOS != "windows" && info.Mode() != fs.ModeDir|0o700 {
				t.Fatalf("the folder has the mode %v, want 0700 and no other bit", info.Mode())
			}
		})
	}
}

// chmod sets mode on path, skipping if the platform refuses or drops setgid.
func chmod(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		if mode&fs.ModeSetgid != 0 {
			t.Skipf("a folder is not made setgid here: %v", err)
		}
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode&fs.ModeSetgid != 0 && info.Mode()&fs.ModeSetgid == 0 {
		t.Skipf("the disk keeps no setgid bit: the mode is %v", info.Mode())
	}
}

// moveOpenFolder renames an open folder, skipping only when the platform
// forbids renaming open directories.
func moveOpenFolder(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}
}

// swap moves name under path to away and puts a new folder with kept in its
// place, returning away.
func swap(t *testing.T, path, name string) (away string) {
	t.Helper()
	away = filepath.Join(path, "away")
	moveOpenFolder(t, filepath.Join(path, name), away)
	if err := os.Mkdir(filepath.Join(path, name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, name, "kept"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return away
}

func wantNames(t *testing.T, path string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, want) {
		t.Errorf("%s holds %q, want %q", path, names, want)
	}
}

// TestAPrivateFolderIsFilledThroughItsCheck writes through the verified handle
// even after another folder takes its name.
func TestAPrivateFolderIsFilledThroughItsCheck(t *testing.T) {
	path := t.TempDir()
	made, err := openFolder(t, path).MakePrivateFolder("a")
	if err != nil {
		t.Fatal(err)
	}
	defer made.Close()
	away := swap(t, path, "a")
	file, err := made.CreateFile("f")
	if err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	wantNames(t, away, "f")
	wantNames(t, filepath.Join(path, "a"), "kept")
}

// TestAHeldFolderIsRemovedAndNoOther refuses to remove a different folder that
// took the original name.
func TestAHeldFolderIsRemovedAndNoOther(t *testing.T) {
	path := t.TempDir()
	top := openFolder(t, path)
	if err := errors.Join(top.MakeFolder("a"), os.WriteFile(filepath.Join(path, "a", "f"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	held, err := top.Folder("a")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	away := swap(t, path, "a")
	if err := held.RemoveAll("f"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := top.RemoveFolder("a", held); !errors.Is(err, localfs.ErrNotFolder) {
			t.Errorf("RemoveFolder of another = %v, want ErrNotFolder", err)
		}
		_ = os.Remove(filepath.Join(path, "a", "kept"))
	}
	wantNames(t, path, "a", "away")
	wantNames(t, away)
	if err := top.RemoveFolder("away", held); err != nil {
		t.Fatal(err)
	}
	wantNames(t, path, "a")
}

// TestANameThatIsThereIsTaken verifies that creating or publishing onto any
// existing entry fails with fs.ErrExist without following links.
func TestANameThatIsThereIsTaken(t *testing.T) {
	link := func(target string) func(*testing.T, string) {
		return func(t *testing.T, at string) { testtemp.Symlink(t, target, at) }
	}
	check := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, there := range []struct {
		name string
		make func(t *testing.T, at string)
	}{
		{"a file", func(t *testing.T, at string) { check(t, os.WriteFile(at, nil, 0o600)) }},
		{"a folder", func(t *testing.T, at string) { check(t, os.Mkdir(at, 0o700)) }},
		{"a link to a file", link("file")},
		{"a link to a folder", link("folder")},
		{"a link to nothing", link("nothing")},
		// A junction on Windows, which any account can create.
		{"a folder's link", func(t *testing.T, at string) { testtemp.DirectoryLink(t, "folder", at) }},
	} {
		t.Run(there.name, func(t *testing.T) {
			path := t.TempDir()
			top := openFolder(t, path)
			if err := errors.Join(os.WriteFile(filepath.Join(path, "file"), nil, 0o600), os.Mkdir(filepath.Join(path, "folder"), 0o700)); err != nil {
				t.Fatal(err)
			}
			there.make(t, filepath.Join(path, "taken"))
			for name, try := range map[string]func() error{
				"CreateFile": func() error {
					file, err := top.CreateFile("taken")
					if err == nil {
						_ = file.Close()
					}
					return err
				},
				"MakeFolder": func() error { return top.MakeFolder("taken") },
				"MakePrivateFolder": func() error {
					made, err := top.MakePrivateFolder("taken")
					if err == nil {
						_ = made.Close()
					}
					return err
				},
				"Publish": func() error { return top.Publish("file", top, "taken") },
			} {
				if err := try(); !errors.Is(err, fs.ErrExist) {
					t.Errorf("%s = %v, want ErrExist", name, err)
				}
				if _, err := os.Lstat(filepath.Join(path, "nothing")); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("%s followed the link and made what it leads to: %v", name, err)
				}
			}
			wantNames(t, path, "file", "folder", "taken")
			wantNames(t, filepath.Join(path, "folder"))
		})
	}
}

// TestOpenPath opens files through nested folders and distinguishes links from
// missing paths.
func TestOpenPath(t *testing.T) {
	path := t.TempDir()
	top := openFolder(t, path)
	if err := os.MkdirAll(filepath.Join(path, "a", "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"a/b/f": "1", "g": "2"} {
		if err := os.WriteFile(filepath.Join(path, filepath.FromSlash(name)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	file, err := top.OpenPath("a/b/f")
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(file)
	if err := errors.Join(err, file.Close()); err != nil || string(content) != "1" {
		t.Fatalf("a/b/f = %q, %v", content, err)
	}
	for name, target := range map[string]string{"folder-link": "a", "file-link": "g", "a/b/link": "f"} {
		testtemp.Symlink(t, target, filepath.Join(path, filepath.FromSlash(name)))
	}
	for _, test := range []struct {
		name string
		want error
	}{
		{"none", fs.ErrNotExist},
		{"none/f", fs.ErrNotExist},
		{"a/none", fs.ErrNotExist},
		{"g/f", fs.ErrNotExist},
		{"a//f", fs.ErrNotExist},
		{"../g", fs.ErrNotExist},
		{strings.Repeat("x", 300), fs.ErrNotExist},
		{strings.Repeat("x", 300) + "/f", fs.ErrNotExist},
		{"a/b", localfs.ErrNotRegularFile},
		{"file-link", localfs.ErrNotRegularFile},
		{"folder-link/b/f", localfs.ErrNotRegularFile},
		{"a/b/link", localfs.ErrNotRegularFile},
	} {
		if file, err := top.OpenPath(test.name); !errors.Is(err, test.want) {
			t.Errorf("OpenPath(%.20q) = %v, %v, want %v", test.name, file, err, test.want)
		}
	}
}

// TestRenameFolderRenamesTheOneHeld refuses another folder that took the name
// and refuses to replace an existing folder.
func TestRenameFolderRenamesTheOneHeld(t *testing.T) {
	top := openFolder(t, t.TempDir())
	if err := top.MakeFolder("one"); err != nil {
		t.Fatal(err)
	}
	held, err := top.Folder("one")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := top.RenameFolder("one", held, "two"); err != nil {
		t.Fatal(err)
	}
	if err := top.MakeFolder("one"); err != nil {
		t.Fatal(err)
	}
	if err := top.RenameFolder("one", held, "three"); !errors.Is(err, localfs.ErrNotFolder) {
		t.Errorf("RenameFolder of another folder = %v, want ErrNotFolder", err)
	}
	if err := top.RenameFolder("two", held, "one"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("RenameFolder onto existing folder = %v, want ErrExist", err)
	}
	entries, err := top.Entries()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if want := []string{"one", "two"}; !slices.Equal(names, want) {
		t.Errorf("the folder holds %q, want %q", names, want)
	}
}

// TestAFolderAndItsLinkAreToldApart verifies that folder and non-folder removal
// and rename calls never cross entry kinds. On Windows the link is a junction.
func TestAFolderAndItsLinkAreToldApart(t *testing.T) {
	path := t.TempDir()
	top := openFolder(t, path)
	if err := errors.Join(top.MakeFolder("a"), os.WriteFile(filepath.Join(path, "file"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, filepath.Join(path, "a"), filepath.Join(path, "link"))
	held, err := top.Folder("a")
	if err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{"link", "file"} {
		if err := top.RenameFolder("a", held, to); !errors.Is(err, fs.ErrExist) {
			t.Errorf("RenameFolder to %s = %v, want ErrExist", to, err)
		}
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"link", "file"} {
		if err := top.RemoveEmptyFolder(name); !errors.Is(err, localfs.ErrNotFolder) {
			t.Errorf("RemoveEmptyFolder of %s = %v, want ErrNotFolder", name, err)
		}
	}
	if err := top.Remove("a"); err == nil {
		t.Error("Remove of a folder = nil")
	}
	wantNames(t, path, "a", "file", "link")
	if err := top.Remove("link"); err != nil {
		t.Error(err)
	}
	wantNames(t, path, "a", "file")
	if err := top.RemoveEmptyFolder("a"); err != nil {
		t.Error(err)
	}
	wantNames(t, path, "file")
}

// TestOpenUnlinkedFolderFollowsNoLink opens a real folder path and refuses
// paths containing links or files.
func TestOpenUnlinkedFolderFollowsNoLink(t *testing.T) {
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(top, "real", "in"), 0o700); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, filepath.Join(top, "real"), filepath.Join(top, "link"))
	if err := os.WriteFile(filepath.Join(top, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	folder, err := localfs.OpenUnlinkedFolder(t.Context(), filepath.Join(top, "real", "in"))
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	for _, name := range []string{"link", "link/in", "file"} {
		if _, err := localfs.OpenUnlinkedFolder(t.Context(), filepath.Join(top, filepath.FromSlash(name))); !errors.Is(err, localfs.ErrNotFolder) {
			t.Errorf("OpenUnlinkedFolder of %s = %v, want ErrNotFolder", name, err)
		}
	}
	if _, err := localfs.OpenUnlinkedFolder(t.Context(), filepath.Join(top, "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("OpenUnlinkedFolder of nothing = %v, want fs.ErrNotExist", err)
	}
}

// TestCreatePathOverwritesNothing creates intermediate folders, reuses existing
// ones, and refuses existing files or links.
func TestCreatePathOverwritesNothing(t *testing.T) {
	path, elsewhere := t.TempDir(), t.TempDir()
	folder := openFolder(t, path)
	for _, name := range []string{"a/b/one", "a/b/two", "three"} {
		file, err := folder.CreatePath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	testtemp.DirectoryLink(t, elsewhere, filepath.Join(path, "link"))
	for name, want := range map[string]error{"a/b/one": fs.ErrExist, "three/x": localfs.ErrNotFolder, "link/x": localfs.ErrNotFolder} {
		if _, err := folder.CreatePath(name); !errors.Is(err, want) {
			t.Errorf("CreatePath %s = %v, want %v", name, err, want)
		}
	}
	if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 0 {
		t.Errorf("where the link leads there are %v, %v, want nothing", entries, err)
	}
}

// TestOpenRootStaysBoundAfterRename verifies OpenRoot stays anchored to the
// held folder after its path is renamed and replaced by a symlink, across all
// root-backed constructors.
func TestOpenRootStaysBoundAfterRename(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	moved := filepath.Join(base, "home-moved")
	decoy := filepath.Join(base, "decoy")
	for _, dir := range []string{home, decoy} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "marker"), []byte("real"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(decoy, "marker"), []byte("decoy"), 0o600); err != nil {
		t.Fatal(err)
	}

	resolved, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	fromOpen, err := localfs.OpenFolder(home)
	if err != nil {
		t.Fatal(err)
	}
	defer fromOpen.Close()
	fromUnlinked, err := localfs.OpenUnlinkedFolder(t.Context(), resolved)
	if err != nil {
		t.Fatal(err)
	}
	defer fromUnlinked.Close()
	rawRoot, err := os.OpenRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	fromRoot, err := localfs.FolderOf(rawRoot)
	_ = rawRoot.Close()
	if err != nil {
		t.Fatal(err)
	}
	defer fromRoot.Close()

	if err := os.Rename(home, moved); err != nil {
		t.Fatalf("rename held folder (must succeed with FILE_SHARE_DELETE on Windows): %v", err)
	}
	testtemp.DirectoryLink(t, decoy, home)

	for name, folder := range map[string]*localfs.Folder{
		"OpenFolder":         fromOpen,
		"OpenUnlinkedFolder": fromUnlinked,
		"FolderOf":           fromRoot,
	} {
		t.Run(name, func(t *testing.T) {
			if !folder.HasRoot() {
				t.Fatalf("HasRoot() = false, want true")
			}
			root, err := folder.OpenRoot()
			if err != nil {
				t.Fatalf("OpenRoot: %v", err)
			}
			defer root.Close()
			got, err := root.ReadFile("marker")
			if err != nil || string(got) != "real" {
				t.Fatalf("marker = %q, %v; want %q", got, err, "real")
			}
		})
	}

	// Child folders opened via Folder have no backing os.Root and report ErrNoRoot.
	if err := fromOpen.MakeFolder("sub"); err != nil {
		t.Fatal(err)
	}
	sub, err := fromOpen.Folder("sub")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if sub.HasRoot() {
		t.Fatalf("child Folder.HasRoot() = true, want false")
	}
	if _, err := sub.OpenRoot(); !errors.Is(err, localfs.ErrNoRoot) || errors.Is(err, localfs.ErrNotFolder) {
		t.Fatalf("child Folder.OpenRoot() = %v, want ErrNoRoot (not ErrNotFolder)", err)
	}
}
