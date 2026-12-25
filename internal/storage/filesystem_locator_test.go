// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"strings"
	"testing"
)

func TestDriveQualifiedFilesystemLocator(t *testing.T) {
	for _, test := range []struct {
		path    string
		locator string
	}{
		{`C:\work\a #b%`, "file:///C:/work/a%20%23b%25"},
		{"c:/", "file:///C:/"},
	} {
		if got := fileLocator(test.path); got != test.locator {
			t.Errorf("fileLocator(%q) = %q, want %q", test.path, got, test.locator)
		}
	}

	const unixPath = "/C:/work/a #b%\\name"
	const unixLocator = "file:///C%3A/work/a%20%23b%25%5Cname"
	if got := fileLocator(unixPath); got != unixLocator {
		t.Errorf("fileLocator(%q) = %q, want %q", unixPath, got, unixLocator)
	}
}

func TestLowercaseDriveRootRegistrationLocator(t *testing.T) {
	// The request still has its original spelling. Windows EvalSymlinks
	// returns the uppercase drive used to build the inspected locator.
	const requestedRoot = `c:\`
	const resolvedRoot = `C:\`
	requestedLocator := fileLocator(strings.ReplaceAll(requestedRoot, `\`, "/"))
	inspectedLocator := FormatFilesystemLocator(resolvedRoot)
	if requestedLocator != inspectedLocator {
		t.Fatalf("registration of %q compares %q with resolved locator %q", requestedRoot, requestedLocator, inspectedLocator)
	}
}
