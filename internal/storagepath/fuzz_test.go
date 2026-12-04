// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import (
	"net/url"
	"testing"
)

// FuzzLocatorMachinePath decodes any locator and encodes any path. A
// locator is refused or names a path of the machine grammar, which encodes
// to a locator naming it again; every path of that grammar, UTF-8 or not,
// comes back from the locator the registration writes for it.
func FuzzLocatorMachinePath(f *testing.F) {
	for _, locator := range []string{
		"file:///", "file:///data/work/", "file:///Data/50%25", "file:///a%252Fb", "file:///caf%C3%A9/x",
		"file:///data/%FF", "s3://bucket", "file://host/x", "file:relative", "file:///a/../b",
	} {
		f.Add(locator, "/")
	}
	for _, path := range []string{
		"/", "/a", "/a/b", "/Data/50%", "/C:", "/space here/é", "", "a", "//", "/a/", "/a//b", "/a/./b",
		"/a/../b", "/.", "/a\x00b", "/\xff", "/a?b#c", "/a%2Fb",
	} {
		f.Add("file:///", path)
	}

	f.Fuzz(func(t *testing.T, locator, path string) {
		if got, ok := LocatorMachinePath(locator); ok {
			if !validMachineBytes(got) {
				t.Fatalf("LocatorMachinePath(%q) = %q, which is no machine path", locator, got)
			}
			if again, ok := LocatorMachinePath(fileLocator(got)); !ok || again != got {
				t.Fatalf("LocatorMachinePath(%q) = %q, whose locator %q reads as (%q, %v)", locator, got, fileLocator(got), again, ok)
			}
		}

		if !validMachineBytes(path) {
			return
		}
		if got, ok := LocatorMachinePath(fileLocator(path)); !ok || got != path {
			t.Fatalf("the locator %q of %q reads as (%q, %v)", fileLocator(path), path, got, ok)
		}
	})
}

// fileLocator is the locator a registration writes for an absolute path
// (localfs, InspectFilesystem).
func fileLocator(path string) string {
	return (&url.URL{Scheme: "file", Path: path}).String()
}
