// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestAPrivateFolderOnWindows makes one in a folder that everyone can open:
// only this account can open it, and what is made in it.
func TestAPrivateFolderOnWindows(t *testing.T) {
	path := t.TempDir()
	everyone, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	access, _, err := everyone.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, access, nil); err != nil {
		t.Fatal(err)
	}
	top, err := OpenFolder(path)
	if err != nil {
		t.Fatal(err)
	}
	defer top.Close()
	private, err := top.MakePrivateFolder("a")
	if err != nil {
		t.Fatal(err)
	}
	defer private.Close()
	if err := private.MakeFolder("files"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "a", "files", "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	for name, protected := range map[string]bool{"a": true, `a\files`: false, `a\files\f`: false} {
		file, err := os.Open(filepath.Join(path, name))
		if err != nil {
			t.Fatal(err)
		}
		sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		entries, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		// An elevated process can own what it makes as Administrators, so
		// what is inside is held to its entries and not to its owner.
		var entry *windows.ACCESS_ALLOWED_ACE
		if entries == nil || entries.AceCount != 1 {
			t.Errorf("%s has not one entry: %v", name, sd)
		} else if err := windows.GetAce(entries, 0, &entry); err != nil || entry.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !sameAccount(entry, user.User.Sid) {
			t.Errorf("%s is open to another account: %v, %v", name, sd, err)
		}
		if protected {
			if err := CheckWindowsOwnerOnly(file, user.User.Sid, name, true); err != nil {
				t.Error(err)
			}
		}
		_ = file.Close()
	}
}

func sameAccount(entry *windows.ACCESS_ALLOWED_ACE, account *windows.SID) bool {
	return (*windows.SID)(unsafe.Pointer(&entry.SidStart)).Equals(account)
}

// TestANameThatIsBeingRemoved marks a file for removal through a handle, as
// a removal by another process does, and holds the handle. The name is
// absent to a look, and a removal of the folder it is in waits for it.
func TestANameThatIsBeingRemoved(t *testing.T) {
	path := t.TempDir()
	top, err := OpenFolder(path)
	if err != nil {
		t.Fatal(err)
	}
	defer top.Close()
	if err := top.MakeFolder("a"); err != nil {
		t.Fatal(err)
	}
	a, err := top.Folder("a")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := os.WriteFile(filepath.Join(path, "a", "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var marked windows.Handle
	err = a.withHandle("f", func(parent int) error {
		marked, err = openRelative(parent, "f", windows.DELETE, windows.FILE_OPEN, 0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := deleteHandle(marked); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Look("f"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Look = %v, want ErrNotExist", err)
	}
	if _, err := a.OpenFile("f"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("OpenFile = %v, want ErrNotExist", err)
	}

	// The other removal ends once this one was refused for it.
	refused := 0
	pause = func(time.Duration) {
		if refused++; refused == 1 {
			_ = windows.CloseHandle(marked)
		}
	}
	defer func() { pause = time.Sleep }()
	if err := top.RemoveAll("a"); err != nil {
		t.Errorf("RemoveAll beside another removal = %v", err)
	}
	if refused == 0 {
		_ = windows.CloseHandle(marked)
		t.Error("RemoveAll was not refused while the other removal ran")
	}
	if _, err := os.Lstat(filepath.Join(path, "a")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder is still there: %v", err)
	}
}

// TestAFolderRemovedWhileItIsHeld asks a folder that another handle removed:
// every name in it is absent, and no call waits for one. A folder that is
// there says so of itself.
func TestAFolderRemovedWhileItIsHeld(t *testing.T) {
	top, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer top.Close()
	if err := top.MakeFolder("a"); err != nil {
		t.Fatal(err)
	}
	a, err := top.Folder("a")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if entries, err := a.Entries(); err != nil || len(entries) != 0 || a.leaving("") {
		t.Fatalf("an empty folder has %v, %v, and is leaving: %t", entries, err, a.leaving(""))
	}
	if err := top.RemoveAll("a"); err != nil {
		t.Fatal(err)
	}

	// What Windows says of the folder, for a failure below.
	if dot, err := a.reopen(); err != nil {
		t.Logf("open the folder again: %v", err)
	} else {
		is, err := standardInfo(int(dot.Fd()))
		t.Logf("the folder is %+v, %v", is, err)
		_ = dot.Close()
	}
	waited := false
	pause = func(time.Duration) { waited = true }
	defer func() { pause = time.Sleep }()
	for _, test := range []struct {
		name string
		try  func() error
		want error
	}{
		{"Look", func() error { _, err := a.Look("f"); return err }, fs.ErrNotExist},
		{"Folder", func() error { _, err := a.Folder("f"); return err }, fs.ErrNotExist},
		{"Entries", func() error { _, err := a.Entries(); return err }, fs.ErrNotExist},
		{"OpenFile", func() error { _, err := a.OpenFile("f"); return err }, fs.ErrNotExist},
		{"Rename", func() error { return a.Rename("f", "g") }, fs.ErrNotExist},
		{"Remove", func() error { return a.Remove("f") }, fs.ErrNotExist},
		{"RemoveAll", func() error { return a.RemoveAll("f") }, nil},
		{"RemoveFolder", func() error { return top.RemoveFolder("a", a) }, fs.ErrNotExist},
	} {
		waited = false
		if err := test.try(); !errors.Is(err, test.want) {
			t.Errorf("%s in a folder removed = %v, want %v", test.name, err, test.want)
		}
		if waited {
			t.Errorf("%s in a folder removed waited", test.name)
		}
	}
}
