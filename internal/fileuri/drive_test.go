// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package fileuri

import (
	"net/url"
	"testing"
)

func TestWindowsDrivePath(t *testing.T) {
	u, err := url.Parse("file:///C:/record%20folder/varve%20%231.db")
	if err != nil {
		t.Fatal(err)
	}
	want := `C:\record folder\varve #1.db`
	if got, ok := WindowsDrivePath(u); !ok || got != want {
		t.Errorf("WindowsDrivePath(%s) = (%q, %t), want (%q, true)", u, got, ok, want)
	}
}

func TestWindowsDrivePathRejectsEscapedSeparator(t *testing.T) {
	u, err := url.Parse("file:///C:/record%2Ffolder/varve.db")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := WindowsDrivePath(u); ok {
		t.Errorf("WindowsDrivePath accepted an escaped separator as %q", got)
	}
}

func TestFromPOSIXPath(t *testing.T) {
	for path, want := range map[string]string{
		"/":          "file:///",
		"/mnt/work":  "file:///mnt/work",
		"/C:":        "file:///C%3A",
		"/C:/x":      "file:///C%3A/x",
		"/c:/a b":    "file:///c%3A/a%20b",
		"/C:x":       "file:///C:x",
		"/a/C:/x":    "file:///a/C:/x",
		"/mnt/a%20b": "file:///mnt/a%2520b",
	} {
		if got := FromPOSIXPath(path); got != want {
			t.Errorf("FromPOSIXPath(%q) = %q, want %q", path, got, want)
		}
	}
}
