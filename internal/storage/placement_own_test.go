// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
)

// TestPlacementCheckReadsAMachinesOwnPaths checks a locator beside another
// that is the same Windows drive in the letter's other case: they are one
// place on a Windows machine, and two folders on a POSIX server's own. The
// check has no exported way in without a disk mounted at /C:.
func TestPlacementCheckReadsAMachinesOwnPaths(t *testing.T) {
	others := []FilesystemPlace{{ID: extid.Payload{1}, Locator: "file:///c:/x"}}
	for _, own := range []bool{false, true} {
		err := placementCheck("file:///C:/x", nil, own)(others)
		if !own || storagepath.NativeWindows {
			var refused *apierr.Error
			if !errors.As(err, &refused) || refused.Code() != apierr.CodeFilesystemConflict {
				t.Errorf("one drive twice = %v, want FILESYSTEM_CONFLICT", err)
			}
		} else if err != nil {
			t.Errorf("two folders of a POSIX server = %v, want no conflict", err)
		}
	}
}
