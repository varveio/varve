// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"net/http/httptest"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
)

// TestMachineMountsNamesDiskToAdd checks the step machine mounts writes
// after its table: the storage add of the first mount that says add, with
// --slug SLUG when its path gives no slug, a path with control characters
// as one $'…' word that bash reads back as the path, and nothing without
// such a mount or under -o json and -o tsv.
func TestMachineMountsNamesDiskToAdd(t *testing.T) {
	backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(t.TempDir()), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })

	var entries []mounts.Entry
	backend.Mounts = func(context.Context) ([]mounts.Entry, error) { return entries, nil }
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)
	t.Setenv("VARVE_OUTPUT", "")

	mount := func(point string, suggestion mounts.Suggestion) mounts.Entry {
		return mounts.Entry{Mount: mounts.Mount{Point: point, Source: "/dev/sda1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: suggestion}
	}
	skipped := mount("/srv/skipped", mounts.Unticked)

	spacedPath, root := "/media/Dana Lee/data", "/"
	wantWord := "'/media/Dana Lee/data'"
	wantRoot := "/"
	if runtime.GOOS == "windows" {
		spacedPath, root = `D:\media\Dana Lee\data`, `D:\`
		wantWord = `"D:\media\Dana Lee\data"`
		wantRoot = `D:\`
	}

	entries = []mounts.Entry{skipped, mount(spacedPath, mounts.Ticked), mount(root, mounts.Ticked)}
	if got := runAgainst(t, listener, "machine", "mounts"); got.exit != 0 || got.stderr != "note: 2 disks marked add are not in the record yet\n  to add a disk: varve storage add "+wantWord+"\n" {
		t.Errorf("two to add: %+v", got)
	}
	for _, format := range []string{"json", "tsv"} {
		if got := runAgainst(t, listener, "machine", "mounts", "-o", format); got.exit != 0 || got.stderr != "" {
			t.Errorf("-o %s: %+v", format, got)
		}
	}

	entries = []mounts.Entry{skipped, mount(root, mounts.Ticked)}
	if got := runAgainst(t, listener, "machine", "mounts"); got.exit != 0 || got.stderr != "note: 1 disk marked add is not in the record yet\n  to add a disk: varve storage add "+wantRoot+"\n" {
		t.Errorf("root to add: %+v", got)
	}

	const hostilePath = "/media/Dana\tLee\x1b/data"
	const wantPOSIXWord = `$'/media/Dana\tLee\033/data'`
	if word, ok := typedWord(hostilePath, false); !ok || word != wantPOSIXWord {
		t.Fatalf("POSIX control characters = (%q, %v), want %q", word, ok, wantPOSIXWord)
	}

	entries = []mounts.Entry{skipped, mount(hostilePath, mounts.Ticked)}
	got := runAgainst(t, listener, "machine", "mounts")
	if runtime.GOOS == "windows" {
		const want = "note: 1 disk marked add is not in the record yet\n  to add a disk: no command can be printed, since it holds a character that cannot be typed here; -o json has it exactly\n"
		if got.exit != 0 || got.stderr != want {
			t.Errorf("control characters: %+v", got)
		}
	} else {
		word, found := strings.CutPrefix(got.stderr, "note: 1 disk marked add is not in the record yet\n  to add a disk: varve storage add ")
		if got.exit != 0 || !found || word != wantPOSIXWord+"\n" {
			t.Errorf("control characters: %+v", got)
		}
		if bash, err := exec.LookPath("bash"); err == nil {
			out, err := exec.Command(bash, "-c", "printf %s "+word).Output()
			if err != nil || string(out) != hostilePath {
				t.Errorf("bash reads %q back as %q (%v)", word, out, err)
			}
		}
	}

	entries = []mounts.Entry{skipped}
	if got := runAgainst(t, listener, "machine", "mounts"); got.exit != 0 || got.stderr != "" || got.stdout == "" {
		t.Errorf("none to add: %+v", got)
	}
}
