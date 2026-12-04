// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import "testing"

func TestValidMachinePath(t *testing.T) {
	for _, value := range []string{"/", "/a", "/a/b", "/Data/50%", "/C:", "/space here/é"} {
		if !ValidMachinePath(value) {
			t.Errorf("%q was refused", value)
		}
	}
	for _, value := range []string{"", "a", "//", "/a/", "/a//b", "/a/./b", "/a/../b", "/.", "/a\x00b", string([]byte{'/', 0xff})} {
		if ValidMachinePath(value) {
			t.Errorf("%q was accepted", value)
		}
	}
}

func TestMachineRelativeComparesWholeComponentsExactly(t *testing.T) {
	cases := []struct {
		base, path, relative string
		within               bool
	}{
		{"/", "/", "", true},
		{"/", "/a/b", "a/b", true},
		{"/a/b", "/a/b", "", true},
		{"/a/b", "/a/b/c", "c", true},
		{"/a/b", "/a/bc", "", false},
		{"/a/b", "/A/b/c", "", false},
		{"/a/50%", "/a/50%/x", "x", true},
		{"/a/50%", "/a/50%25/x", "", false},
	}
	for _, test := range cases {
		relative, within := MachineRelative(test.base, test.path)
		if relative != test.relative || within != test.within {
			t.Errorf("MachineRelative(%q, %q) = (%q, %v), want (%q, %v)", test.base, test.path, relative, within, test.relative, test.within)
		}
	}
}

func TestLocatorMachinePathDecodesOnce(t *testing.T) {
	cases := map[string]string{
		"file:///":            "/",
		"file:///data/work/":  "/data/work",
		"file:///Data/50%25":  "/Data/50%",
		"file:///a%252Fb":     "/a%2Fb",
		"file:///caf%C3%A9/x": "/café/x",
	}
	for locator, want := range cases {
		if got, ok := LocatorMachinePath(locator); !ok || got != want {
			t.Errorf("LocatorMachinePath(%q) = (%q, %v), want %q", locator, got, ok, want)
		}
	}
	if got, ok := LocatorMachinePath("file:///data/%FF"); !ok || got != "/data/\xff" {
		t.Errorf("a locator whose name is not UTF-8 = (%q, %v), want its bytes", got, ok)
	}
	for _, locator := range []string{"s3://bucket", "file://host/", "file://user@host/share", "file:relative", "file:///a/../b"} {
		if got, ok := LocatorMachinePath(locator); ok {
			t.Errorf("LocatorMachinePath(%q) = %q, want refused", locator, got)
		}
	}
}

func TestPOSIXHostedLocatorRefused(t *testing.T) {
	if path, ok := locatorMachinePath("file://Server/SHARE/", false); path != "" || ok {
		t.Fatalf("POSIX locator = (%q, %v), want empty refusal", path, ok)
	}
}

func TestWindowsHostedLocatorAccepted(t *testing.T) {
	if path, ok := locatorMachinePath("file://Server/SHARE/", true); path != "/server/share" || !ok {
		t.Fatalf("Windows locator = (%q, %v), want machine path /server/share", path, ok)
	}
}

func TestWindowsShareScopeMatchesLocator(t *testing.T) {
	filesystem := MachineFilesystemFromLocator("file://Server/SHARE/", true, false, nil)
	if filesystem.Root == "" {
		t.Fatal("UNC locator has no machine path")
	}
	machine := NewMachine([]MachineFilesystem{filesystem})
	index, path, ok := machine.Resolve("/server/share/Work")
	if !ok || index != 0 || path != "Work" {
		t.Fatalf("UNC scope resolved to (%d, %q, %v), want (0, Work, true)", index, path, ok)
	}
	if _, _, ok := machine.Resolve("/server/other/Work"); ok {
		t.Fatal("UNC scope matched a different share")
	}
}

func TestUNCLocatorRejectsEmptyQueryForScopeAndDisplay(t *testing.T) {
	const locator = "file://server/share?"
	if path, ok := locatorMachinePath(locator, true); ok {
		t.Errorf("scope accepted %q as %q", locator, path)
	}
	if path, ok := LocatorNativePath(locator); ok {
		t.Errorf("display accepted %q as %q", locator, path)
	}
}
