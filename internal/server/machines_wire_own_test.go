// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// TestMarkerReportShowsAPathOfTheServersOwn reports a Filesystem of the
// server's machine recorded at a folder named as a drive: it is that folder
// on a POSIX server. No mount of a test host is at /C:.
func TestMarkerReportShowsAPathOfTheServersOwn(t *testing.T) {
	want := "/C:/x"
	if storagepath.NativeWindows {
		want = `C:\x`
	}
	check, err := filesystemMarkerCheck("mch_d6jc2v8fctc5g3p2m7k0", storage.MachineMarkerReport{
		Eligible:  1,
		Unchecked: []storage.UncheckedFilesystem{{Locator: "file:///C:/x"}},
	})
	if err != nil || len(check.Unchecked) != 1 || check.Unchecked[0].Path != want {
		t.Errorf("the report = %+v, %v, want the path %q", check, err, want)
	}
}
