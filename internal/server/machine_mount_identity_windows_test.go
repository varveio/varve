// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"strings"
	"testing"

	"github.com/varveio/varve/internal/mounts"
)

func TestListMachineMountsMatchesWindowsPathCasing(t *testing.T) {
	record := newMachineRecord(t)
	id, root := record.addFilesystem(t, "work")
	recorded := strings.ReplaceAll(root, "/", "\\")
	reported := strings.ToUpper(recorded)
	if recorded == reported {
		t.Fatalf("fixture path %q has no lowercase letters", recorded)
	}
	record.entries = []mounts.Entry{{
		Mount:      mounts.Mount{Point: reported},
		Kind:       mounts.KindLocal,
		Suggestion: mounts.Ticked,
	}}

	got, err := record.client(t).ListMachineMountsWithResponse(t.Context(), "-", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.JSON200 == nil || len(got.JSON200.Mounts) != 1 {
		t.Fatalf("mount report = %s, want one mount", got.Body)
	}
	mount := got.JSON200.Mounts[0]
	if mount.StorageID == nil || *mount.StorageID != id {
		t.Fatalf("mount %q storage_id = %v, want %s", mount.Path, mount.StorageID, id)
	}
	if mount.Path != reported {
		t.Fatalf("mount path = %q, want %q", mount.Path, reported)
	}
}
