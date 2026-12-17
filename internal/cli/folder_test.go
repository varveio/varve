// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
)

// TestBucketPathWithoutItsFinalSlash checks a Bucket path typed without
// its final slash against an inventory in use
// (api/v1/spec/cli/targets-forms.md#a-bucket-path-without-its-final-slash).
// The inventory has keys under ia/, keep/ and mixed/ and the objects
// top.txt and tiny, but no object ia, keep or mixed: each of those is its
// folder, for the commands that read the storage and for those that add
// to a registration. A key that is there, a registration of the key, and
// --exact keep the path as typed; a key that is not there is registered
// as typed with a note. A command that removes takes the key as typed,
// and names the folder in a step.
func TestBucketPathWithoutItsFinalSlash(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	run := func(args ...string) (string, string, int) {
		return noteSession(t, home)(args...)
	}
	stdout, stderr, status := run("storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "-o", "json")
	if status != 0 {
		t.Fatalf("storage add: exit %d, %s", status, stderr)
	}
	var added apiv1.CreateStorageResult
	if err := json.Unmarshal([]byte(stdout), &added); err != nil {
		t.Fatal(err)
	}
	id, err := extid.Parse(added.Storage.ID)
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := filepath.Abs("../service/testdata/s3-classes")
	if err != nil {
		t.Fatal(err)
	}
	if err := useFixture(t.Context(), home, extid.StorageID{ID: id}, fixture); err != nil {
		t.Fatal(err)
	}

	same := func(args ...string) {
		t.Helper()
		typed, typedErr, typedStatus := run(args...)
		args[1] += "/"
		folder, folderErr, folderStatus := run(args...)
		if typedStatus != 0 || typed != folder || typedErr != folderErr || folderStatus != 0 {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want exit 0 and what the folder gives, %q and %q", args, typedStatus, typed, typedErr, folder, folderErr)
		}
	}
	same("ls", "archive:ia")
	same("ls", "archive:keep")
	same("summary", "archive:ia")

	// --refresh takes a Bucket prefix alone, so the folder is chosen before
	// the refresh: archive:ia is refused as archive:ia/ is, here for an
	// inventory that was imported, not one Varve manages.
	typed, typedErr, typedStatus := run("du", "archive:ia", "--refresh")
	folder, folderErr, folderStatus := run("du", "archive:ia/", "--refresh")
	if typedStatus != folderStatus || typed != folder || typedErr != folderErr {
		t.Errorf("du --refresh archive:ia: exit %d, stdout %q, stderr %q; want what archive:ia/ gives, exit %d, %q and %q", typedStatus, typed, typedErr, folderStatus, folder, folderErr)
	}

	stdout, stderr, status = run("ls", "archive:missing")
	if status != 1 || stdout != "" || !strings.HasPrefix(stderr, "error: no such path in the inventory in use: archive:missing\n") {
		t.Errorf("ls of a key and folder both absent: exit %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	const note = "note: a folder of a Bucket ends in /: archive:missing/\n"
	for _, c := range []struct {
		name   string
		args   []string
		first  string
		stderr string
		status int
	}{
		{"register a folder", []string{"register", "archive:ia", "--no-refresh"}, "Registered archive:ia/\n", "", 0},
		{"show it", []string{"show", "archive:ia"}, "Path:           archive:ia/\n", "", 0},
		{"register a key and folder both absent", []string{"register", "archive:missing", "--no-refresh"}, "Registered archive:missing\n", note, 0},
		{"register an object", []string{"register", "archive:top.txt", "--no-refresh"}, "Registered archive:top.txt\n", "", 0},
		{"register the key exactly", []string{"register", "archive:keep", "--exact", "--no-refresh"}, "Registered archive:keep\n", "", 0},
		{"tag the key registered", []string{"tag", "archive:keep", "owner=dana", "--no-refresh"}, "Updated archive:keep\n", "", 0},
		{"tag a folder", []string{"tag", "archive:mixed", "owner=dana", "--no-refresh"}, "Registered archive:mixed/\n", "", 0},
		{"refresh the key exactly", []string{"refresh", "archive:mixed", "--exact"}, "", "error: archive:mixed is not registered\n", 1},
		{"untag the key", []string{"untag", "archive:mixed", "owner"}, "", "note: archive:mixed is not registered; nothing to remove\n  to name the folder: varve untag archive:mixed/ owner\n", 0},
		{"untag the folder", []string{"untag", "archive:mixed/", "owner"}, "Updated archive:mixed/\n", "", 0},
		{"edit the key, removals alone", []string{"edit", "archive:mixed", "--remove-description"}, "", "note: archive:mixed is not registered; nothing to remove\n  to name the folder: varve edit --remove-description archive:mixed/\n", 0},
		{"unregister the key", []string{"unregister", "archive:ia"}, "", "error: archive:ia is not registered\n  to name the folder: varve unregister archive:ia/\n", 1},
		{"unregister the folder", []string{"unregister", "archive:ia/"}, "Unregistered archive:ia/\n", "", 0},
		{"unregister the key registered", []string{"unregister", "archive:keep", "--force"}, "Unregistered archive:keep\n", "", 0},
		{"unregister a key whose folder is not registered", []string{"unregister", "archive:keep"}, "", "error: archive:keep is not registered\n  to name the folder: varve unregister archive:keep/\n", 1},
	} {
		stdout, stderr, status := run(c.args...)
		if status != c.status || !strings.HasPrefix(stdout, c.first) || !strings.HasPrefix(stderr, c.stderr) || c.stderr == "" && stderr != "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want exit %d, stdout beginning %q and stderr %q", c.name, status, stdout, stderr, c.status, c.first, c.stderr)
		}
	}

	// Through a server the CLI reads the target the same way, and JSON
	// has the path with its slash.
	backend, closeRecord, err := service.OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)
	t.Setenv("VARVE_ENDPOINT", listener.URL)
	stdout, stderr, status = run("register", "archive:ia", "--no-refresh", "-o", "json")
	var registered apiv1.PathWriteResult
	if err := json.Unmarshal([]byte(stdout), &registered); status != 0 || err != nil || registered.Registration == nil || registered.Registration.Path != "ia/" {
		t.Errorf("register through a server -o json: exit %d, stdout %q, stderr %q, %v; want the path ia/", status, stdout, stderr, err)
	}
}
