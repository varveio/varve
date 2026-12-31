// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// TestACommitIsHeldUntilItIsReleased asks whether a commit is carried before,
// while and after a process holds it, as a server that shares the home does,
// and once the file of one that stopped is swept.
func TestACommitIsHeldUntilItIsReleased(t *testing.T) {
	home := testDir(t)
	holds, others := NewListingInbox(home, "inventories", nil), NewListingInbox(home, "inventories", nil)
	storageID, err := extid.ParseStorageID(receiveStorage)
	if err != nil {
		t.Fatal(err)
	}
	id, at := extid.Payload{7}, time.Unix(1_800_000_000, 0)
	wantHeld := func(when string, id extid.Payload, want bool) {
		t.Helper()
		if held, err := others.CommitHeld(t.Context(), storageID, id, at); err != nil || held != want {
			t.Errorf("%s the commit is held: %v, %v, want %v", when, held, err, want)
		}
	}

	wantHeld("before anything is there,", id, false)
	release, err := holds.HoldCommit(t.Context(), storageID, id, at)
	if err != nil {
		t.Fatal(err)
	}
	wantHeld("while it runs,", id, true)
	wantHeld("while another runs,", extid.Payload{8}, false)
	if err := release(); err != nil {
		t.Fatal(err)
	}
	wantHeld("after its release,", id, false)
	folder := filepath.Join(home, "inventories", receiveStorage)
	if left := testTree(t, folder); len(left) != 0 {
		t.Errorf("the release left %q", left)
	}

	// A process that was killed leaves the file, which nobody holds.
	writeTestFile(t, filepath.Join(folder, commitHoldName(id, at)), "")
	wantHeld("after its process was killed,", id, false)
	if err := SweepAbandonedStaging(home, "inventories", receiveStorage, at.Add(2*AbandonedStagingAge)); err != nil {
		t.Fatal(err)
	}
	if left := testTree(t, folder); len(left) != 0 {
		t.Errorf("the sweep left %q", left)
	}
}
