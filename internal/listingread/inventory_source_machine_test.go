// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// TestAListingIsOfADiskAsItsMachineSpellsIt compares the root a listing
// names with the disk's, by the rules of the disk's machine, on whatever
// system the server runs.
func TestAListingIsOfADiskAsItsMachineSpellsIt(t *testing.T) {
	for _, test := range []struct {
		name, locator, root, listed string
		same                        bool
	}{
		{"another machine's drive, once typed in lower case", "file:///d:/data", `D:\data`, `D:\data`, true},
		{"the POSIX root", "file:///", "/", "/", true},
		{"a POSIX path", "file:///mnt/work", "/mnt/work", "/mnt/work", true},
		{"a POSIX path with a trailing slash", "file:///mnt/work", "/mnt/work", "/mnt/work/", true},
		{"a POSIX path in another case", "file:///mnt/work", "/mnt/work", "/mnt/Work", false},
		{"a POSIX folder named as a drive", "file:///C%3A/x", "/C:/x", "/C:/x", true},
		{"a POSIX folder, the drive listed", "file:///C%3A/x", "/C:/x", `C:\x`, false},
		{"a drive", "file:///D:", `D:\`, `D:\`, true},
		{"a drive in lower case", "file:///D:/data", `D:\data`, `d:\data`, true},
		{"a drive with slashes", "file:///D:/data", `D:\data`, "d:/data/", true},
		{"a folder in another case", "file:///D:/data", `D:\data`, `D:\Data`, false},
		{"a folder below the disk", "file:///D:/data", `D:\data`, `D:\data\x`, false},
		{"another drive", "file:///D:/data", `D:\data`, `E:\data`, false},
		{"a drive, the POSIX folder listed", "file:///D:/data", `D:\data`, "/D:/data", false},
		{"a share in another case", "file://nas/lab/data", `\\nas\lab\data`, `\\NAS\Lab\data`, true},
		{"a share's root", "file://nas/lab", `\\nas\lab`, `\\nas\lab\`, true},
		{"another share", "file://nas/lab", `\\nas\lab`, `\\nas\lab2`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			source, err := filesystemInventorySource(test.locator, false)
			if err != nil || source.root != test.root {
				t.Fatalf("the source's root = %q, %v, want %q", source.root, err, test.root)
			}
			if err := source.acceptSource(reader.Metadata{Source: &reader.SourceInfo{Kind: new("local"), URI: &test.listed}}); (err == nil) != test.same {
				t.Fatalf("a listing of %q: %v, want accepted %v", test.listed, err, test.same)
			}
		})
	}
}

// TestAListingOfTheServersOwnDriveNamedFolder lists a Filesystem of the
// record's own machine whose locator could be read as a Windows drive: on a
// POSIX server it is the folder /C:, and on Windows the drive.
func TestAListingOfTheServersOwnDriveNamedFolder(t *testing.T) {
	root, other := "/C:/x", `C:\x`
	if storagepath.NativeWindows {
		root, other = other, root
	}
	binding, err := storage.NewFilesystemRefreshBinding("file:///C:/x")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name          string
		binding       storage.RefreshBinding
		root, refused string
	}{
		{"the server's own", binding, root, other},
		{"another machine's", binding.OnAnotherMachine(), `C:\x`, "/C:/x"},
	} {
		source, err := bindingInventorySource(test.binding)
		if err != nil || source.root != test.root {
			t.Errorf("%s: root = %q, %v, want %q", test.name, source.root, err, test.root)
		}
		if err := source.acceptSource(reader.Metadata{Source: &reader.SourceInfo{Kind: new("local"), URI: &test.root}}); err != nil {
			t.Errorf("%s: a listing of %q: %v", test.name, test.root, err)
		}
		if err := source.acceptSource(reader.Metadata{Source: &reader.SourceInfo{Kind: new("local"), URI: &test.refused}}); err == nil {
			t.Errorf("%s: a listing of %q was accepted", test.name, test.refused)
		}
	}
}
