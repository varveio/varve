// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import (
	"testing"

	"github.com/varveio/varve/internal/fileuri"
)

// FuzzLocatorRoot decodes any locator and encodes any path. A
// locator is refused or names a path of the machine grammar, which encodes
// to a locator naming it again; every path of that grammar, UTF-8 or not,
// comes back from the locator the registration writes for it.
func FuzzLocatorRoot(f *testing.F) {
	for _, locator := range []string{
		"file:///", "file:///data/work/", "file:///Data/50%25", "file:///a%252Fb", "file:///caf%C3%A9/x",
		"file:///data/%FF", "s3://bucket", "file://host/x", "file://my%20Host/x/y", "file:///c:/x", "file:relative", "file:///a/../b",
	} {
		f.Add(locator, "/")
	}
	for _, path := range []string{
		"/", "/a", "/a/b", "/Data/50%", "/C:", "/c:/x", "/space here/é", "", "a", "//", "/a/", "/a//b", "/a/./b",
		"/a/../b", "/.", "/a\x00b", "/\xff", "/a?b#c", "/a%2Fb",
	} {
		f.Add("file:///", path)
	}

	f.Fuzz(func(t *testing.T, locator, path string) {
		if got, ok := locatorRoot(locator); ok {
			if !validMachineBytes(got) {
				t.Fatalf("locatorRoot(%q) = %q, which is no machine path", locator, got)
			}
			if again, ok := locatorRoot(fileLocator(got)); !ok || again != got {
				t.Fatalf("locatorRoot(%q) = %q, whose locator %q reads as (%q, %v)", locator, got, fileLocator(got), again, ok)
			}
		}

		if !validMachineBytes(path) {
			return
		}
		if got, ok := locatorRoot(fileLocator(path)); !ok || got != path {
			t.Fatalf("the locator %q of %q reads as (%q, %v)", fileLocator(path), path, got, ok)
		}
	})
}

// fileLocator is the locator a registration writes for an absolute path
// (localfs, InspectFilesystem).
func fileLocator(path string) string {
	return fileuri.FromPOSIXPath(path)
}

// locatorRoot is the place of a Filesystem at locator, as a machine scope
// spells it.
func locatorRoot(locator string) (string, bool) {
	root := MachineFilesystemFromLocator(locator, false, false, nil).Root
	return root, root != ""
}
