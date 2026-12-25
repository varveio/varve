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

// heldFolder creates folder one in a temporary directory and holds both open.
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

// wantKinds checks each entry in path against expected file contents, "folder",
// or "link".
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

// TestFolderRefusesLinksFilesAndPipes verifies that Folder and CreatePath
// refuse symlinks, regular files, and FIFOs without blocking.
func TestFolderRefusesLinksFilesAndPipes(t *testing.T) {
	for _, test := range []struct {
		name string
		put  func(at string) error
	}{
		{"a link to another folder", func(at string) error { return os.Symlink("other", at) }},
		{"a link to nothing", func(at string) error { return os.Symlink("none", at) }},
		{"a file", func(at string) error { return os.WriteFile(at, nil, 0o600) }},
		{"a named pipe", func(at string) error { return unix.Mkfifo(at, 0o600) }},
	} {
		for method, open := range map[string]func(top *Folder) error{
			"Folder": func(top *Folder) error {
				opened, err := top.Folder("target")
				if err == nil {
					_ = opened.Close()
				}
				return err
			},
			"CreatePath": func(top *Folder) error {
				made, err := top.CreatePath("target/f")
				if err == nil {
					_ = made.Close()
				}
				return err
			},
		} {
			t.Run(method+" of "+test.name, func(t *testing.T) {
				path, top, _ := heldFolder(t)
				must(t, os.Mkdir(filepath.Join(path, "other"), 0o700))
				must(t, test.put(filepath.Join(path, "target")))
				if err := open(top); !errors.Is(err, ErrNotFolder) {
					t.Errorf("%s = %v, want ErrNotFolder", method, err)
				}
				wantKinds(t, filepath.Join(path, "other"), map[string]string{})
			})
		}
	}
}

// TestRemoveAllFollowsNoLink removes a tree containing a symlink without
// touching the symlink target.
func TestRemoveAllFollowsNoLink(t *testing.T) {
	path, top, _ := heldFolder(t)
	must(t, os.MkdirAll(filepath.Join(path, "one", "a", "b"), 0o700), os.Mkdir(filepath.Join(path, "other"), 0o700), writeName(path, "other/kept"),
		writeName(path, "one/a/f"), writeName(path, "one/a/b/f"), os.Symlink("../../other", filepath.Join(path, "one", "a", "link")))
	must(t, top.RemoveAll("one"), top.RemoveAll("one"))
	wantKinds(t, path, map[string]string{"other": "folder"})
	wantKinds(t, filepath.Join(path, "other"), map[string]string{"kept": "other/kept"})
}

// TestLookTellsWhatLstatDoes verifies Look and Entries match os.Lstat across
// files, directories, symlinks, and FIFOs.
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

// TestRenameOntoNew exercises the fallback folder rename path used on
// filesystems without non-replacing rename.
func TestRenameOntoNew(t *testing.T) {
	const making, renaming = "make the folder to rename onto: ", "rename onto the folder made for it: "
	nothing := func(string) error { return nil }
	for _, test := range []struct {
		name  string
		make  func(path string) error
		from  string
		want  []error
		step  string
		holds map[string]string
	}{
		{"a new name", nothing, "one", nil, "", map[string]string{"two": "folder"}},
		{"a file's name", func(path string) error { return writeName(path, "two") }, "one",
			[]error{fs.ErrExist}, making, map[string]string{"one": "folder", "two": "two"}},
		{"an empty folder's name", func(path string) error { return os.Mkdir(filepath.Join(path, "two"), 0o700) }, "one",
			[]error{fs.ErrExist}, making, map[string]string{"one": "folder", "two": "folder"}},
		{"a file", func(path string) error { return writeName(path, "file") }, "file",
			[]error{unix.EISDIR}, renaming, map[string]string{"one": "folder", "file": "file"}},
		{"a missing source", moveAway, "one",
			[]error{fs.ErrNotExist}, renaming, map[string]string{"away": "folder"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			path, top, _ := heldFolder(t)
			must(t, test.make(path))
			err := top.withHandle("", func(handle int) error { return renameOntoNew(handle, test.from, "two") })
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

// TestOpenChildRootRefusesLinksAndPipes verifies OpenChildRoot refuses
// symlinks inside the parent root, dangling links, regular files, and FIFOs
// without blocking.
func TestOpenChildRootRefusesLinksAndPipes(t *testing.T) {
	path := t.TempDir()
	must(t, os.Mkdir(filepath.Join(path, "real"), 0o700))
	must(t, os.Mkdir(filepath.Join(path, "other"), 0o700))
	must(t, os.WriteFile(filepath.Join(path, "file"), []byte("x"), 0o600))
	must(t, os.Symlink("other", filepath.Join(path, "link-in-root")))
	must(t, os.Symlink("missing", filepath.Join(path, "link-dangling")))
	must(t, unix.Mkfifo(filepath.Join(path, "pipe"), 0o600))

	parent, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()

	child, err := OpenChildRoot(parent, "real")
	if err != nil {
		t.Fatalf("OpenChildRoot(real): %v", err)
	}
	_ = child.Close()

	if _, err := OpenChildRoot(parent, "absent"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("OpenChildRoot(absent) = %v, want fs.ErrNotExist", err)
	}
	for _, name := range []string{"link-in-root", "link-dangling", "file", "pipe"} {
		done := make(chan error, 1)
		go func() {
			opened, err := OpenChildRoot(parent, name)
			if opened != nil {
				_ = opened.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if !errors.Is(err, ErrNotFolder) {
				t.Errorf("OpenChildRoot(%q) = %v, want ErrNotFolder", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("OpenChildRoot(%q) blocked", name)
		}
	}
}

// TestOpenFileReadWriteRefusesLinksAndPipes verifies OpenFileReadWrite opens
// regular files for reading and writing while refusing symlinks, directories,
// and FIFOs without blocking.
func TestOpenFileReadWriteRefusesLinksAndPipes(t *testing.T) {
	path, top, _ := heldFolder(t)
	must(t, os.WriteFile(filepath.Join(path, "reg"), []byte("hi"), 0o600))
	must(t, os.Symlink("reg", filepath.Join(path, "link")))
	must(t, unix.Mkfifo(filepath.Join(path, "pipe"), 0o600))

	f, err := top.OpenFileReadWrite("reg")
	if err != nil {
		t.Fatalf("OpenFileReadWrite(reg): %v", err)
	}
	if _, err := f.WriteAt([]byte("!"), 2); err != nil {
		_ = f.Close()
		t.Fatalf("WriteAt: %v", err)
	}
	_ = f.Close()
	if got, err := os.ReadFile(filepath.Join(path, "reg")); err != nil || string(got) != "hi!" {
		t.Fatalf("reg = %q, %v; want %q", got, err, "hi!")
	}

	if _, err := top.OpenFileReadWrite("missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("OpenFileReadWrite(missing) = %v, want fs.ErrNotExist", err)
	}
	for _, name := range []string{"link", "one", "pipe"} {
		done := make(chan error, 1)
		go func() {
			opened, err := top.OpenFileReadWrite(name)
			if opened != nil {
				_ = opened.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("OpenFileReadWrite(%q) succeeded, want refusal", name)
			}
			if name == "pipe" && !errors.Is(err, ErrNotRegularFile) {
				t.Errorf("OpenFileReadWrite(pipe) = %v, want ErrNotRegularFile", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("OpenFileReadWrite(%q) blocked", name)
		}
	}
}
