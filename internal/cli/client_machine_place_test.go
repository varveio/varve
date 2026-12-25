// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// TestVarveMachineThatNamesTheServersMachine checks that machine edit without
// MACHINE renames the server's own machine, as without the variable.
func TestVarveMachineThatNamesTheServersMachine(t *testing.T) {
	_, listener := newMachineRecord(t)
	if run := runAgainst(t, listener, "machine", "edit", "--slug", "server"); run.exit != 0 {
		t.Fatalf("machine edit --slug server = %+v", run)
	}

	t.Setenv(machineVariable, "server")
	renamed := decoded[apiv1.Machine](t, runAgainst(t, listener, "machine", "edit", "--slug", "renamed", "-o", "json"))
	if renamed.Slug != "renamed" {
		t.Errorf("machine edit --slug renamed = %+v, want the server's machine renamed", renamed)
	}
}

// herePlaced is the storage and path a local target was placed in, as show -o
// json prints the registration.
func herePlaced(t *testing.T, run commandRun) (storageID, path string) {
	t.Helper()
	var shown struct {
		StorageID string `json:"storage_id"`
		Path      string `json:"path"`
	}
	if run.exit != 0 {
		t.Fatalf("run = %+v, want exit 0", run)
	}
	if err := json.Unmarshal([]byte(run.stdout), &shown); err != nil {
		t.Fatalf("run = %+v: %v", run, err)
	}
	return shown.StorageID, shown.Path
}

// TestVarveMachinePlacesAPathOfThisComputer places a path without a marker on
// its disk: as typed, as a file:// URI, and in the spelling of a disk that
// ignores case. A path no Filesystem holds gets the step that adds its disk. A
// marker that names another machine's Filesystem is refused.
func TestVarveMachinePlacesAPathOfThisComputer(t *testing.T) {
	disks, listener := newMachineRecord(t)
	t.Setenv("VARVE_PATH_MAP", "")
	atlas := filepath.Join(disks[0], "atlas")
	if err := os.Mkdir(atlas, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "ghost")
	if unknown := runAgainst(t, listener, "show", atlas); unknown.exit != 1 || !strings.Contains(unknown.stderr, atlas+" is not in a Filesystem of this record") {
		t.Errorf("show of a path of a machine not recorded = %+v", unknown)
	}

	t.Setenv(machineVariable, "devbox")
	if run := runAgainst(t, listener, "machine", "edit", "--slug", "devbox"); run.exit != 0 {
		t.Fatalf("machine edit = %+v", run)
	}
	added := runAgainst(t, listener, "storage", "add", disks[0], "--slug", "work", "-o", "json")
	if added.exit != 0 {
		t.Fatalf("storage add = %+v", added)
	}
	var work apiv1.CreateStorageResult
	if err := json.Unmarshal([]byte(added.stdout), &work); err != nil {
		t.Fatal(err)
	}

	if run := runAgainst(t, listener, "register", atlas, "--no-refresh"); run.exit != 0 {
		t.Fatalf("register %s = %+v", atlas, run)
	}
	for _, typed := range []string{atlas, "file://" + filepath.ToSlash(atlas)} {
		storageID, path := herePlaced(t, runAgainst(t, listener, "show", typed, "-o", "json"))
		if storageID != string(work.Storage.ID) || path != "atlas" {
			t.Errorf("show %s placed %s:%s, want work:atlas", typed, storageID, path)
		}
	}

	t.Chdir(atlas)
	if status := runAgainst(t, listener, "status"); !strings.Contains(status.stdout, "Here:     work:atlas\n") {
		t.Errorf("status in %s = %+v, want it placed in work:atlas", atlas, status)
	}
	t.Chdir(t.TempDir())
	if status := runAgainst(t, listener, "status"); status.exit != 0 || !strings.Contains(status.stdout, "Here:     not in a recorded Filesystem\n") {
		t.Errorf("status in a folder outside devbox's disks = %+v", status)
	}

	lowercase := disksHost(disks)
	var spelledIn string
	lowercase.spellTop = func(_ context.Context, root string, _ func(storage.TopMarker) bool, path string) string {
		spelledIn = root
		return strings.ToLower(path)
	}
	if storageID, path := herePlaced(t, runAgainstOn(t, lowercase, listener, "show", filepath.Join(disks[0], "ATLAS"), "-o", "json")); storageID != string(work.Storage.ID) || path != "atlas" || spelledIn != disks[0] {
		t.Errorf("show ATLAS placed %s:%s spelled in %q, want work:atlas spelled in %s", storageID, path, spelledIn, disks[0])
	}

	outside := testtemp.ResolvedDir(t)
	notHeld := runAgainst(t, listener, "show", outside)
	if notHeld.exit != 1 || !strings.Contains(notHeld.stderr, outside+" is not in a Filesystem of this record") ||
		!strings.Contains(notHeld.stderr, "varve storage add "+outside) {
		t.Errorf("show of a path no Filesystem of devbox holds = %+v", notHeld)
	}

	if run := runAgainst(t, listener, "machine", "add", "far"); run.exit != 0 {
		t.Fatalf("machine add far = %+v", run)
	}
	if run := runAgainst(t, listener, "storage", "add", disks[1], "--machine", "far", "--slug", "remote", "--write-marker"); run.exit != 0 {
		t.Fatalf("storage add --machine far = %+v", run)
	}
	conflict := runAgainst(t, listener, "show", disks[1])
	if conflict.exit != 1 || !strings.Contains(conflict.stderr, "names the Filesystem remote of the machine far, not of this machine, devbox") {
		t.Errorf("show of a disk whose marker names another machine's Filesystem = %+v", conflict)
	}
}

// TestVarveMachineThatCannotBeReadPlacesNothing checks that a command fails
// when the machine VARVE_MACHINE names cannot be read, and sends nothing
// after. The server's machine has a Filesystem at the same path, which the
// command must not use.
func TestVarveMachineThatCannotBeReadPlacesNothing(t *testing.T) {
	disks, listener := newMachineRecord(t)
	t.Setenv("VARVE_PATH_MAP", "")
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"machine", "edit", "--slug", "server"},
		{"storage", "add", disks[0], "--slug", "servers"},
	} {
		if run := runAgainst(t, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	t.Setenv(machineVariable, "devbox")
	if run := runAgainst(t, listener, "storage", "add", disks[0], "--slug", "work"); run.exit != 0 {
		t.Fatalf("storage add for devbox = %+v", run)
	}

	// A disk that ignores case spells LAB as lab, which only a reader of
	// devbox's disk knows.
	h := disksHost(disks)
	h.spellTop = func(_ context.Context, _ string, _ func(storage.TopMarker) bool, path string) string {
		return strings.ToLower(path)
	}

	for _, args := range [][]string{
		{"register", "file://" + filepath.ToSlash(lab), "--no-refresh"},
		{"show", "file://" + filepath.ToSlash(lab)},
		{"register", "devbox:" + filepath.ToSlash(lab), "--no-refresh"},
		{"register", "work:LAB", "--no-refresh"},
		{"status"},
	} {
		front, log := proxied(t, listener, failOnce("/api/v1/machines/devbox"))
		t.Chdir(lab)
		run := runAgainstOn(t, h, front, args...)
		sent := log.take()
		lookups := 0
		for _, line := range sent {
			if line == "GET /api/v1/machines/devbox" {
				lookups++
			}
		}
		if run.exit != 1 || !strings.Contains(run.stderr, "try again") || len(sent) == 0 || sent[len(sent)-1] != "GET /api/v1/machines/devbox" || lookups != 1 {
			t.Errorf("%v while devbox cannot be read = %+v, sent %v, want the failure and nothing more sent", args, run, sent)
		}
	}
	for _, path := range []string{"servers:lab", "work:lab", "work:LAB"} {
		if shown := runAgainstOn(t, h, listener, "show", path); shown.exit != 1 {
			t.Errorf("show %s = %+v, want nothing registered", path, shown)
		}
	}
}

// TestVarveMachineMarkerConflictNamesTheFilesystem checks the details of
// MARKER_CONFLICT for a path on a disk whose marker names another machine's
// Filesystem. They are the ones addStorage gives.
func TestVarveMachineMarkerConflictNamesTheFilesystem(t *testing.T) {
	disks, listener := newMachineRecord(t)
	for _, args := range [][]string{
		{"machine", "add", "far"},
		{"storage", "add", disks[1], "--machine", "far", "--slug", "remote", "--write-marker"},
	} {
		if run := runAgainst(t, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	t.Setenv(machineVariable, "devbox")
	if run := runAgainst(t, listener, "machine", "edit", "--slug", "devbox"); run.exit != 0 {
		t.Fatalf("machine edit = %+v", run)
	}
	conflict := runAgainst(t, listener, "show", disks[1], "-o", "json")
	var answer struct {
		Error apiv1.ErrorBody `json:"error"`
	}
	if err := json.Unmarshal([]byte(conflict.stderr), &answer); err != nil {
		t.Fatalf("show = %+v: %v", conflict, err)
	}
	details := answer.Error.Details
	if answer.Error.Code != apiv1.ErrorCodeMARKERCONFLICT || details["reason"] != "other_machine" || details["slug"] != "remote" ||
		details["found_path"] != disks[1] || details["recorded_path"] != disks[1] || details["marker_id"] == nil {
		t.Errorf("show of a disk with another machine's marker = %+v", answer.Error)
	}
}

// TestVarveMachineScopesByTheMarker checks that find, search --in and status
// --under place a path as show does. A marker that names another machine's
// Filesystem is refused. A disk mounted at another path than recorded is the
// Filesystem its marker names.
func TestVarveMachineScopesByTheMarker(t *testing.T) {
	disks, listener := newMachineRecord(t)
	moved := testtemp.ResolvedDir(t)
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		for index, disk := range []string{disks[0], disks[1], moved} {
			relative, err := filepath.Rel(disk, directory)
			if err != nil || strings.HasPrefix(relative, "..") {
				continue
			}
			return mounts.Location{Point: disk, Path: strings.Trim(filepath.ToSlash(relative), "."), Mount: "disk" + string(rune('0'+index))}, nil
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
	}))
	for _, args := range [][]string{
		{"machine", "add", "far"},
		{"storage", "add", disks[1], "--machine", "far", "--slug", "remote", "--write-marker"},
	} {
		if run := runAgainst(t, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	t.Setenv(machineVariable, "devbox")
	if run := runAgainst(t, listener, "storage", "add", disks[0], "--slug", "work", "--write-marker"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}
	if run := runAgainst(t, listener, "register", "work:atlas", "--no-refresh"); run.exit != 0 {
		t.Fatalf("register work:atlas = %+v", run)
	}

	foreign := filepath.Join(disks[1], "x")
	for _, args := range [][]string{
		{"find", foreign},
		{"search", "atlas", "--in", foreign},
		{"status", "--under", foreign},
	} {
		run := runAgainst(t, listener, args...)
		if run.exit != 1 || !strings.Contains(run.stderr, "names the Filesystem remote of the machine far, not of this machine, devbox") {
			t.Errorf("%v on a disk with another machine's marker = %+v", args, run)
		}
	}

	if err := os.Rename(filepath.Join(disks[0], localfs.MarkerName), filepath.Join(moved, localfs.MarkerName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(moved, "atlas"), 0o755); err != nil {
		t.Fatal(err)
	}
	found := runAgainst(t, listener, "find", moved, "-o", "json")
	if found.exit != 0 || !strings.Contains(found.stdout, `"path": "atlas"`) {
		t.Errorf("find of the disk of work mounted at %s = %+v, want work:atlas", moved, found)
	}
}

// TestVarveMachineAmongMachinesAndMounts places a path in the deepest
// Filesystem of the machine named, never in another machine's at the same
// path. Storage add of a folder on a disk mounted inside another adds the
// inner disk. The variable may hold the machine's ID.
func TestVarveMachineAmongMachinesAndMounts(t *testing.T) {
	disks, listener := newMachineRecord(t)
	t.Setenv("VARVE_PATH_MAP", "")
	inner := filepath.Join(disks[0], "inner")
	for _, folder := range []string{filepath.Join(disks[0], "lab"), filepath.Join(inner, "deep")} {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		for _, mount := range []struct{ point, id string }{{inner, "inner"}, {disks[0], "disk0"}, {disks[1], "disk1"}} {
			relative, err := filepath.Rel(mount.point, directory)
			if err != nil || strings.HasPrefix(relative, "..") {
				continue
			}
			return mounts.Location{Point: mount.point, Path: strings.Trim(filepath.ToSlash(relative), "."), Mount: mount.id}, nil
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
	}))
	for _, args := range [][]string{
		{"machine", "edit", "--slug", "server"},
		{"storage", "add", disks[0], "--slug", "servers"},
	} {
		if run := runAgainst(t, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	t.Setenv(machineVariable, "devbox")
	devbox := decoded[apiv1.Machine](t, runAgainst(t, listener, "machine", "edit", "--slug", "devbox", "-o", "json"))
	t.Setenv(machineVariable, string(devbox.ID))
	work := decoded[apiv1.CreateStorageResult](t, runAgainst(t, listener, "storage", "add", disks[0], "--slug", "work", "-o", "json"))
	nested := decoded[apiv1.CreateStorageResult](t, runAgainst(t, listener, "storage", "add", filepath.Join(inner, "deep"), "--slug", "nested", "-o", "json"))
	settings := nested.Storage.Filesystem
	if settings == nil {
		t.Fatalf("storage add answered %+v, want a Filesystem", nested.Storage)
	}
	if settings.Path != inner || settings.MachineID != devbox.ID || nested.RegistrationResult == nil || nested.RegistrationResult.Registration.Path != "deep" {
		t.Errorf("storage add of a folder on the inner disk added %s for %s and registered %+v, want %s for devbox and deep", settings.Path, settings.MachineID, nested.RegistrationResult, inner)
	}

	if run := runAgainst(t, listener, "register", filepath.Join(disks[0], "lab"), "--no-refresh"); run.exit != 0 {
		t.Fatalf("register lab = %+v", run)
	}
	for typed, want := range map[string][2]string{
		filepath.Join(disks[0], "lab"):                               {string(work.Storage.ID), "lab"},
		"file://" + filepath.ToSlash(filepath.Join(disks[0], "lab")): {string(work.Storage.ID), "lab"},
		filepath.Join(inner, "deep"):                                 {string(nested.Storage.ID), "deep"},
	} {
		storageID, path := herePlaced(t, runAgainst(t, listener, "show", typed, "-o", "json"))
		if storageID != want[0] || path != want[1] {
			t.Errorf("show %s placed %s:%s, want %s:%s", typed, storageID, path, want[0], want[1])
		}
	}
	if shown := decoded[apiv1.Machine](t, runAgainst(t, listener, "machine", "show", "-o", "json")); shown.ID != devbox.ID {
		t.Errorf("machine show with VARVE_MACHINE=%s = %+v, want devbox", devbox.ID, shown)
	}
}
