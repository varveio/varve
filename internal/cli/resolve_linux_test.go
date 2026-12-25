// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

// TestTargetNotUTF8IsAMistake checks that a TARGET with a byte that is
// not UTF-8 is a mistake of the command line, before any request: a
// request carries a path as JSON text, which reads such a byte as U+FFFD,
// and so as another path. This holds for the word, the working directory
// a relative word is read from, and what cleaning or the path map makes
// of either. status still reads the record from such a working
// directory, and asks for the place the path map makes of it. Only Linux
// names a folder with such a byte.
func TestTargetNotUTF8IsAMistake(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	lab := t.TempDir()
	for _, name := range []string{"\xff", "good"} {
		if err := os.Mkdir(filepath.Join(lab, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(word string) string {
		return "error: " + strconv.Quote(word) + " is not a TARGET: its path is not UTF-8\n  see: varve register --help\n"
	}

	for _, c := range []struct {
		word, from, pathMap string
	}{
		{word: "lab:\xff", from: lab},
		{word: filepath.Join(lab, "\xff"), from: lab},
		{word: "./\xff/../good", from: lab},
		{word: ".", from: filepath.Join(lab, "\xff"), pathMap: filepath.Join(lab, "\xff") + "=lab:good"},
	} {
		t.Chdir(c.from)
		t.Setenv("VARVE_PATH_MAP", c.pathMap)
		server, stand := serveRoutes(t, nil)
		runLocal(t, thisHost(), server, "register", c.word, "-t", "review=wrong-row").check(t, commandRun{exit: 2, stderr: refused(c.word)})
		if len(stand.sent) != 0 {
			t.Errorf("register %q sent %d requests, want none", c.word, len(stand.sent))
		}
	}

	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/lab": {ok(`{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "lab", "kind": "filesystem", "filesystem": {"path": "/srv/lab", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`)},
		"GET /api/v1/record": {ok(`{"home_path": "/srv/record", "own_machine": null, "server": {"read_only": false},
			"status": {"here": {"state": "outside_recorded_filesystem"}, "counts": {"filesystem_count": 0, "bucket_count": 0, "registered_path_count": 0}}}`)},
	})
	runLocal(t, thisHost(), server, "status").check(t, commandRun{stdout: "Record:   /srv/record\nMachine:  none yet\nHere:     not in a recorded Filesystem\n" +
		"Record contains 0 Filesystems, 0 Buckets, 0 registered paths\nTo see this machine's disks, run varve machine mounts.\n"})
	const location = `view=status&location=%7B%22path%22%3A%22good%22%2C%22storage_id%22%3A%22fs_d6jc2s8fctc5g3p2m7g0%22%7D`
	if sent := stand.queries("GET /api/v1/record"); !slices.Contains(sent, location) {
		t.Errorf("status asked %q, want the place the map gives, lab:good (%s)", sent, location)
	}
}
