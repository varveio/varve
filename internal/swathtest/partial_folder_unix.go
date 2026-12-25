// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathtest

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Get is the answer to a GET of route, which must be 200.
func (record Lister) Get(t *testing.T, route string) map[string]any {
	t.Helper()
	status, body := record.Serve(http.MethodGet, route, "")
	if status != http.StatusOK {
		t.Fatalf("%s: %d %v", route, status, body)
	}
	return body
}

// Observation is the observation of path in work, nil when it has none.
func (record Lister) Observation(t *testing.T, path string) map[string]any {
	t.Helper()
	observation, _ := record.Get(t, "/api/v1/storage/work/path?path="+path)["observation"].(map[string]any)
	return observation
}

// PartialFolder is a Filesystem work whose inventory, Inventory, was
// listed with the folder Locked, data/sub/locked, readable, or not when
// it was locked first; Locked is unreadable afterwards either way. data,
// data/sub/open and data/sub/locked/inner are registered.
type PartialFolder struct {
	Inventory string
	Locked    string
}

// ListPartialFolder writes work's files, opens its record with Varve's
// home at home, a folder of work, so that the listing leaves out its own
// output folder there, or outside work when home is "" (open), registers
// its folders and lists it, with data/sub/locked unreadable before the
// listing when lockedFirst.
func ListPartialFolder(t *testing.T, lockedFirst bool, home string, open func(home, work string) Lister) (Lister, PartialFolder) {
	t.Helper()
	work := t.TempDir()
	for name, size := range map[string]int{"data/top.txt": 3, "data/sub/h.txt": 5, "data/sub/open/f.bin": 700, "data/sub/locked/inner/g.bin": 9000} {
		file := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	homeAt := filepath.Join(t.TempDir(), "home")
	if home != "" {
		homeAt = filepath.Join(work, filepath.FromSlash(home))
	}
	record := open(homeAt, work)
	for _, path := range []string{"data", "data/sub/open", "data/sub/locked/inner"} {
		if status, body := record.Serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"`+path+`","refresh":false}`); status != http.StatusCreated {
			t.Fatalf("register %s: %d %v", path, status, body)
		}
	}
	locked := filepath.Join(work, "data", "sub", "locked")
	if lockedFirst {
		DenyCoverageRead(t, locked)
	}
	listed := record.ListOnce(t)
	if lockedFirst {
		AssertUnreadCoverage(t, listed["result"].(map[string]any), "truncated", 1)
	} else {
		AssertUnreadCoverage(t, listed["result"].(map[string]any), "full", 0)
		DenyCoverageRead(t, locked)
	}
	return record, PartialFolder{Inventory: listed["id"].(string), Locked: locked}
}

// OwnOutput is the path, in work, of the folder of the inventory of a
// partial folder listed with Varve's home at top/home (ListPartialFolder),
// which Varve registers, once Varve has measured it after the listing.
func (record Lister) OwnOutput(t *testing.T, inventory string) string {
	t.Helper()
	_, storage := record.Serve(http.MethodGet, "/api/v1/storage/work", "")
	ownOutput := "top/home/inventories/" + storage["id"].(string) + "/" + inventory
	for deadline := time.Now().Add(10 * time.Second); record.Observation(t, ownOutput) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the inventory's folder %s has no figure", ownOutput)
		}
	}
	return ownOutput
}

// PartialFolderRecord is a ListerRecord whose Filesystem work holds data/sub,
// a folder that is not registered, with data/sub/locked kept unreadable after
// listing (or before when lockedFirst is set). data, data/sub/open and
// data/sub/locked/inner are registered.
type PartialFolderRecord struct {
	*ListerRecord
	Inventory string
	Locked    string
}

// NewPartialFolderHome builds a PartialFolderRecord with Varve's home at home
// inside the listed tree, or outside it when home is "".
func NewPartialFolderHome(t *testing.T, lockedFirst bool, home string, open OpenBackend) PartialFolderRecord {
	t.Helper()
	var record *ListerRecord
	_, listed := ListPartialFolder(t, lockedFirst, home, func(homeAt, work string) Lister {
		record = OpenListerRecord(t, homeAt, work, open)
		return record.Lister
	})
	return PartialFolderRecord{ListerRecord: record, Inventory: listed.Inventory, Locked: listed.Locked}
}

// OwnFolder is a PartialFolderRecord whose Varve home is top/home, inside the
// listed tree, so that its listing leaves out its own output folder, whose
// path is OwnOutput.
type OwnFolder struct {
	PartialFolderRecord
	OwnOutput string
}

// NewOwnFolder builds an OwnFolder listed with Varve's home at top/home.
func NewOwnFolder(t *testing.T, open OpenBackend) OwnFolder {
	t.Helper()
	folder := NewPartialFolderHome(t, false, "top/home", open)
	return OwnFolder{PartialFolderRecord: folder, OwnOutput: folder.ListerRecord.OwnOutput(t, folder.Inventory)}
}
