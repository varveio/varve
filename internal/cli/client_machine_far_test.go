// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/localfs"
)

// TestVarveMachineGivesNoStepForAThirdMachinesDisk checks refusals about a
// Filesystem of far, a third machine, on devbox. Storage add run here would
// act on devbox's disk, so no refusal prints it, and each says the step is
// far's. Nothing is written on devbox's disk.
func TestVarveMachineGivesNoStepForAThirdMachinesDisk(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	if err := os.Mkdir(filepath.Join(disks[1], "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"machine", "edit", "--slug", "server"},
		{"machine", "add", "far"},
		{"storage", "add", disks[1], "--machine", "far", "--slug", "archive", "--write-marker"},
		{"inventory", "create", "archive"},
	} {
		if run := runAgainstOn(t, h, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	// What is at far's path on devbox is another disk, with no marker.
	marker := filepath.Join(disks[1], localfs.MarkerName)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	nested := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if !strings.HasSuffix(r.URL.Path, "/usage") {
			forward.ServeHTTP(w, r)
			return
		}
		forwardEdited(w, r, forward, func(body []byte) []byte {
			var usage map[string]any
			if err := json.Unmarshal(body, &usage); err != nil {
				return body
			}
			usage["issue"] = "nested_mount"
			edited, _ := json.Marshal(usage)
			return edited
		})
	}
	front, _ := proxied(t, listener, nested)

	t.Setenv(machineVariable, "devbox")
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"inventory", "create", "archive"}, "  only far, the machine that has it, can write its marker\n  to run it on far: varve inventory create archive\n"},
		{[]string{"refresh", "archive:"}, "  only far, the machine that has it, can write its marker\n  to run it on far: varve refresh archive:\n"},
		{[]string{"du", "archive:data"}, "  to add that disk: only far, the machine that has it, can add it\n"},
	} {
		run := runAgainstOn(t, h, front, test.args...)
		if run.exit != 1 || strings.Contains(run.stderr, "storage add") || !strings.HasSuffix(run.stderr, test.want) {
			t.Errorf("%s with VARVE_MACHINE=devbox = %+v, want no command that adds far's disk, and %q", strings.Join(test.args, " "), run, test.want)
		}
	}
	// Nothing says which machine this is, so no step is about the marker.
	for _, named := range []string{"", "server"} {
		t.Setenv(machineVariable, named)
		for args, want := range map[string]string{
			"inventory create archive": "not of the one this record is on\n  to run it on far: varve inventory create archive\n",
			"refresh archive:":         "not of the one this record is on\n  to run it on far: varve refresh archive:\n",
			"refresh archive:data":     "\n  to run it on far: varve refresh archive:data\n",
			"du archive:data":          "\n  to add that disk: only far, the machine that has it, can add it\n",
		} {
			run := runAgainstOn(t, h, front, strings.Fields(args)...)
			if run.exit != 1 || strings.Contains(run.stderr, "marker") || strings.Contains(run.stderr, "storage add") || !strings.HasSuffix(run.stderr, want) {
				t.Errorf("%s with VARVE_MACHINE=%q = %+v, want no step that adds or marks a disk here, and %q", args, named, run, want)
			}
		}
	}
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Errorf("a marker is at %s on devbox's disk: %v", marker, err)
	}
	if filesystems := filesystemsListed(t, listener); len(filesystems) != 1 {
		t.Errorf("the record holds %d Filesystems, want archive alone", len(filesystems))
	}
}

// TestNestedMountStepOnlyForAPathThisMachineReads checks that du prints no
// storage add of a path this machine's grammar does not read as absolute. On
// Windows storage add would read a POSIX path as another.
func TestNestedMountStepOnlyForAPathThisMachineReads(t *testing.T) {
	disks, listener := newMachineRecord(t)
	t.Setenv("TMPDIR", t.TempDir())
	if err := os.Mkdir(filepath.Join(disks[1], "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"storage", "add", disks[1], "--mount-only", "--slug", "servers"},
		{"inventory", "create", "servers"},
	} {
		if run := runAgainst(t, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	nested := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if !strings.HasSuffix(r.URL.Path, "/usage") {
			forward.ServeHTTP(w, r)
			return
		}
		forwardEdited(w, r, forward, func(body []byte) []byte {
			var usage map[string]any
			if err := json.Unmarshal(body, &usage); err != nil {
				return body
			}
			usage["issue"] = "nested_mount"
			edited, _ := json.Marshal(usage)
			return edited
		})
	}
	front, _ := proxied(t, listener, nested)
	windows := disksHost(disks)
	windows.windows = true
	if run := runAgainstOn(t, windows, front, "du", "servers:data"); run.exit != 1 || strings.Contains(run.stderr, "storage add") {
		t.Errorf("du servers:data on another disk, on Windows = %+v, want no storage add of a POSIX path", run)
	}
}
