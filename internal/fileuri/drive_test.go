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
