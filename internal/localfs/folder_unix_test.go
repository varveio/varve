// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// between runs the next of steps at each call, and fails a test that does not
// come to them all. A method of a folder calls it where it has checked a name
// and not yet used it. No exported identifier reaches that moment.
func between(t *testing.T, steps ...func()) func() {
	t.Helper()
	next := 0
	t.Cleanup(func() {
		if next < len(steps) {
			t.Errorf("the method came to %d of the %d steps", next, len(steps))
		}
	})
	return func() {
		if next < len(steps) {
			steps[next]()
		}
		next++
	}
}

// heldFolder makes the folder one in a new folder, and holds both.
func heldFolder(t *testing.T) (path string, top, held *Folder) {
	t.Helper()
	path = t.TempDir()
	top, err := OpenFolder(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = top.Close() })
	if err := top.MakeFolder("one"); err != nil {
		t.Fatal(err)
	}
	held, err = top.Folder("one")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	return path, top, held
}

// must runs a step of a fixture.
func must(t *testing.T, errs ...error) {
	t.Helper()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

func writeName(path, name string) error {
	return os.WriteFile(filepath.Join(path, name), []byte(name), 0o600)
}

func moveAway(path string) error {
	return os.Rename(filepath.Join(path, "one"), filepath.Join(path, "away"))
}

// wantKinds holds what is in the folder path: each name, and the content of a
// file, "folder" or "link".
func wantKinds(t *testing.T, path string, want map[string]string) {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		is := "folder"
		switch {
		case entry.Type() == fs.ModeSymlink:
			is = "link"
		case !entry.IsDir():
			content, err := os.ReadFile(filepath.Join(path, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			is = string(content)
		}
		if want[entry.Name()] != is {
			t.Errorf("%s is %q, want %q", entry.Name(), is, want[entry.Name()])
		}
	}
	if len(entries) != len(want) {
		t.Errorf("the folder holds %v, want %v", entries, want)
	}
}

// TestRenameFolderReplacesNothing puts something in the way of each of the
// two renames, once what they rename was checked.
func TestRenameFolderReplacesNothing(t *testing.T) {
	for _, test := range []struct {
		name  string
		steps func(t *testing.T, path string) []func()
		want  []error
		holds map[string]string
	}{
		{"a file has the new name", func(t *testing.T, path string) []func() {
			return []func(){func() { must(t, writeName(path, "two")) }}
		}, []error{fs.ErrExist}, map[string]string{"one": "folder", "two": "two"}},
		{"an empty folder has the new name", func(t *testing.T, path string) []func() {
			return []func(){func() { must(t, os.Mkdir(filepath.Join(path, "two"), 0o700)) }}
		}, []error{fs.ErrExist}, map[string]string{"one": "folder", "two": "folder"}},
		{"a file took the old name", func(t *testing.T, path string) []func() {
			return []func(){func() { must(t, moveAway(path), writeName(path, "one")) }}
		}, []error{ErrNotFolder}, map[string]string{"away": "folder", "one": "one"}},
		{"a file took the old name, and then another", func(t *testing.T, path string) []func() {
			return []func(){
				func() { must(t, moveAway(path), writeName(path, "one")) },
				func() { must(t, os.WriteFile(filepath.Join(path, "one"), []byte("another"), 0o600)) },
			}
		}, []error{ErrNotFolder, fs.ErrExist}, map[string]string{"away": "folder", "one": "another", "two": "one"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			path, top, held := heldFolder(t)
			err := top.renameFolder("one", held, "two", between(t, test.steps(t, path)...))
			for _, want := range test.want {
				if !errors.Is(err, want) {
					t.Errorf("RenameFolder = %v, want %v", err, want)
				}
			}
			wantKinds(t, path, test.holds)
		})
	}
}

// TestARemovalKeepsToItsKind removes a folder by a name that something else
// took once it was checked, and a file by the name of a folder.
func TestARemovalKeepsToItsKind(t *testing.T) {
	for _, test := range []struct {
		name string
		put  func(path string) error
		is   string
	}{
		{"a file", func(path string) error { return writeName(path, "one") }, "one"},
		{"a link to the folder", func(path string) error { return os.Symlink("away", filepath.Join(path, "one")) }, "link"},
	} {
		t.Run("RemoveFolder where there is "+test.name, func(t *testing.T) {
			path, top, held := heldFolder(t)
			swap := between(t, func() { must(t, moveAway(path), test.put(path)) })
			if err := top.removeFolder("one", held, swap, time.Sleep); !errors.Is(err, ErrNotFolder) {
				t.Errorf("RemoveFolder = %v, want ErrNotFolder", err)
			}
			if err := top.RemoveEmptyFolder("one"); !errors.Is(err, ErrNotFolder) {
				t.Errorf("RemoveEmptyFolder = %v, want ErrNotFolder", err)
			}
			wantKinds(t, path, map[string]string{"away": "folder", "one": test.is})
		})
	}
	t.Run("Remove where there is a folder", func(t *testing.T) {
		path, top, _ := heldFolder(t)
		if err := top.Remove("one"); err == nil {
			t.Error("Remove of a folder = nil")
		}
		wantKinds(t, path, map[string]string{"one": "folder"})
	})
}

// TestFolderOpensNoLinkPutThereMeanwhile puts something in the place of a
// folder right before it is opened, whatever was known of the name until then.
// A link is refused even when it leads to the folder that was there, and a
// named pipe is not waited for.
func TestFolderOpensNoLinkPutThereMeanwhile(t *testing.T) {
	for _, test := range []struct {
		name string
		put  func(at string) error
	}{
		{"a link to the folder that was there", func(at string) error { return os.Symlink("away", at) }},
		{"a link to another folder", func(at string) error { return os.Symlink("other", at) }},
		{"a link to nothing", func(at string) error { return os.Symlink("none", at) }},
		{"a file", func(at string) error { return os.WriteFile(at, nil, 0o600) }},
		{"a named pipe", func(at string) error { return unix.Mkfifo(at, 0o600) }},
	} {
		for method, open := range map[string]func(top *Folder, swap func()) error{
			"Folder": func(top *Folder, swap func()) error {
				swap()
				opened, err := top.Folder("one")
				if err == nil {
					_ = opened.Close()
				}
				return err
			},
			"CreatePath": func(top *Folder, swap func()) error {
				made, err := top.createPath("one/f", swap)
				if err == nil {
					_ = made.Close()
				}
				return err
			},
		} {
			t.Run(method+" of "+test.name, func(t *testing.T) {
				path, top, _ := heldFolder(t)
				must(t, os.Mkdir(filepath.Join(path, "other"), 0o700))
				swap := between(t, func() { must(t, moveAway(path), test.put(filepath.Join(path, "one"))) })
				if err := open(top, swap); !errors.Is(err, ErrNotFolder) {
					t.Errorf("%s = %v, want ErrNotFolder", method, err)
				}
				wantKinds(t, filepath.Join(path, "away"), map[string]string{})
				wantKinds(t, filepath.Join(path, "other"), map[string]string{})
			})
		}
	}
}

// TestAWalkFollowsNoLinkPutThereMeanwhile puts a link in the place of a folder
// that the walk has seen and not yet read. What the link leads to is not seen
// a second time.
func TestAWalkFollowsNoLinkPutThereMeanwhile(t *testing.T) {
	path, top, _ := heldFolder(t)
	must(t, os.MkdirAll(filepath.Join(path, "one", "in", "deep"), 0o700), os.Mkdir(filepath.Join(path, "other"), 0o700),
		writeName(path, "one/in/deep/lost"), writeName(path, "other/seen"))
	var files []string
	var refused error
	err := fs.WalkDir(top.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			refused = errors.Join(refused, err)
		case name == "one/in":
			must(t, moveAway(path), os.Mkdir(filepath.Join(path, "one"), 0o700), os.Symlink("../other", filepath.Join(path, "one", "in")))
		case !entry.IsDir():
			files = append(files, name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(files, []string{"other/seen"}) {
		t.Errorf("the walk saw the files %q, want other/seen alone", files)
	}
	if !errors.Is(refused, ErrNotFolder) {
		t.Errorf("the walk met %v, want ErrNotFolder", refused)
	}
	for name, want := range map[string]error{"one/in": nil, "one/in/seen": ErrNotFolder} {
		if info, err := fs.Stat(top.FS(), name); !errors.Is(err, want) || err == nil && info.Mode().Type() != fs.ModeSymlink {
			t.Errorf("Stat %s = %v, %v, want a link itself, or %v", name, info, err, want)
		}
	}
	if file, err := top.FS().Open("one/in/seen"); !errors.Is(err, ErrNotRegularFile) {
		t.Errorf("Open through the link = %v, %v, want ErrNotRegularFile", file, err)
	}
}

// TestRemoveAllFollowsNoLink removes a tree with a link in it, and one whose
// folder a link took the place of once it was seen to be a folder.
func TestRemoveAllFollowsNoLink(t *testing.T) {
	path, top, _ := heldFolder(t)
	must(t, os.MkdirAll(filepath.Join(path, "one", "a", "b"), 0o700), os.Mkdir(filepath.Join(path, "other"), 0o700), writeName(path, "other/kept"),
		writeName(path, "one/a/f"), writeName(path, "one/a/b/f"), os.Symlink("../../other", filepath.Join(path, "one", "a", "link")))
	must(t, top.RemoveAll("one"), top.RemoveAll("one"))
	wantKinds(t, path, map[string]string{"other": "folder"})
	wantKinds(t, filepath.Join(path, "other"), map[string]string{"kept": "other/kept"})

	must(t, top.MakeFolder("one"))
	swap := between(t, func() { must(t, moveAway(path), os.Symlink("other", filepath.Join(path, "one"))) })
	if err := top.removeTree("one", swap, time.Sleep); err == nil {
		t.Error("RemoveAll of a link put there meanwhile = nil")
	}
	wantKinds(t, path, map[string]string{"away": "folder", "one": "link", "other": "folder"})
	wantKinds(t, filepath.Join(path, "other"), map[string]string{"kept": "other/kept"})
}

// TestLookTellsWhatLstatDoes holds each kind of file to what the os package
// says of it by its path.
func TestLookTellsWhatLstatDoes(t *testing.T) {
	path, top, _ := heldFolder(t)
	must(t, writeName(path, "file"), os.Chmod(filepath.Join(path, "file"), 0o640|fs.ModeSetuid), os.Chmod(filepath.Join(path, "one"), 0o711|fs.ModeSticky),
		os.Symlink("file", filepath.Join(path, "link")), unix.Mkfifo(filepath.Join(path, "pipe"), 0o600),
		os.Chtimes(filepath.Join(path, "file"), time.Unix(1, 2000), time.Unix(3, 4000)))
	entries, err := top.Entries()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
		looked, lookErr := top.Look(entry.Name())
		listed, infoErr := entry.Info()
		want, err := os.Lstat(filepath.Join(path, entry.Name()))
		must(t, lookErr, infoErr, err)
		for _, is := range []fs.FileInfo{looked, listed} {
			if is.Name() != want.Name() || is.Mode() != want.Mode() || is.Size() != want.Size() || !is.ModTime().Equal(want.ModTime()) || is.IsDir() != want.IsDir() {
				t.Errorf("%s is %v, want %v", entry.Name(), fs.FormatFileInfo(is), fs.FormatFileInfo(want))
			}
		}
		if entry.Type() != want.Mode().Type() {
			t.Errorf("%s has the type %v, want %v", entry.Name(), entry.Type(), want.Mode().Type())
		}
	}
	if want := []string{"file", "link", "one", "pipe"}; !slices.Equal(names, want) {
		t.Errorf("Entries = %q, want %q", names, want)
	}
}

// TestRenameOntoNew is the rename of a folder on a filesystem without one that
// replaces nothing, which no exported identifier reaches on another. between
// runs once the folder to rename onto is made. When the rename then fails, that
// folder is removed, and one that took its name is not.
func TestRenameOntoNew(t *testing.T) {
	const making, renaming = "make the folder to rename onto: ", "rename onto the folder made for it: "
	nothing := func(string) error { return nil }
	swapped := func(path string) error {
		return errors.Join(os.Rename(filepath.Join(path, "two"), filepath.Join(path, "made")), os.Mkdir(filepath.Join(path, "two"), 0o700))
	}
	for _, test := range []struct {
		name    string
		make    func(path string) error
		from    string
		between func(path string) error
		want    []error
		step    string
		holds   map[string]string
	}{
		{"a new name", nothing, "one", nothing, nil, "", map[string]string{"two": "folder"}},
		{"a file's name", func(path string) error { return writeName(path, "two") }, "one", nil,
			[]error{fs.ErrExist}, making, map[string]string{"one": "folder", "two": "two"}},
		{"an empty folder's name", func(path string) error { return os.Mkdir(filepath.Join(path, "two"), 0o700) }, "one", nil,
			[]error{fs.ErrExist}, making, map[string]string{"one": "folder", "two": "folder"}},
		{"a file", func(path string) error { return writeName(path, "file") }, "file", nothing,
			[]error{unix.EISDIR}, renaming, map[string]string{"one": "folder", "file": "file"}},
		{"a folder that is gone meanwhile", nothing, "one", moveAway,
			[]error{fs.ErrNotExist}, renaming, map[string]string{"away": "folder"}},
		{"a folder that is gone meanwhile, and another has the new name", nothing, "one",
			func(path string) error { return errors.Join(moveAway(path), swapped(path)) },
			[]error{fs.ErrNotExist, fs.ErrExist}, renaming, map[string]string{"away": "folder", "made": "folder", "two": "folder"}},
		{"a file took the new name meanwhile", nothing, "one",
			func(path string) error {
				return errors.Join(os.Remove(filepath.Join(path, "two")), writeName(path, "two"))
			},
			[]error{unix.ENOTDIR, fs.ErrExist}, renaming, map[string]string{"one": "folder", "two": "two"}},
		{"the new folder is gone meanwhile, and so is the old", nothing, "one",
			func(path string) error { return errors.Join(moveAway(path), os.Remove(filepath.Join(path, "two"))) },
			[]error{fs.ErrNotExist}, renaming, map[string]string{"away": "folder"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			path, top, _ := heldFolder(t)
			must(t, test.make(path))
			step := noStep
			if test.between != nil {
				step = between(t, func() { must(t, test.between(path)) })
			}
			err := top.withHandle("", func(handle int) error { return renameOntoNew(handle, test.from, "two", step) })
			if (err == nil) != (test.want == nil) || err != nil && !strings.HasPrefix(err.Error(), test.step) {
				t.Errorf("renameOntoNew = %v, want %v, of the step %q", err, test.want, test.step)
			}
			for _, want := range test.want {
				if !errors.Is(err, want) {
					t.Errorf("renameOntoNew = %v, want %v", err, want)
				}
			}
			wantKinds(t, path, test.holds)
		})
	}
}
