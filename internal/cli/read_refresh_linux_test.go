// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
)

// localRefreshDisk is a Filesystem on the disk, data/sub a folder with a
// file in it and data/sibling a file, answered by the stand-in server as
// readRefreshRoutes answers work, with the disk's root as its path. The
// command line reaches the stand-in in process, as the local client
// reaches the record, so it checks a folder before --refresh on the disk
// itself.
func localRefreshDisk(t *testing.T) (string, map[string][]standInAnswer) {
	t.Helper()
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("NO_COLOR", "1")

	root := t.TempDir()
	t.Cleanup(localfs.UseMountLocator(func(context.Context, string) (mounts.Location, error) {
		return mounts.Location{Point: root}, nil
	}))
	if err := os.MkdirAll(filepath.Join(root, "data", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(root, "data", "sub", "old"), filepath.Join(root, "data", "sibling")} {
		if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	routes := readRefreshRoutes()
	disk := strings.Replace(routes["GET /api/v1/storage/work"][0].body, `"/mnt/work"`, `"`+root+`"`, 1)
	routes["GET /api/v1/storage/work"] = []standInAnswer{ok(disk)}
	routes["GET "+readRefreshDisk] = []standInAnswer{ok(disk)}
	return root, routes
}

// replaceWithFile puts a file where the folder path is.
func replaceWithFile(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestReadRefreshLocalFolder checks that du --refresh through the local
// client looks at the disk before it refreshes: a file, a symbolic link
// or a path below a file is refused before anything is written, with the
// step to list the folder above live; a missing folder is left to the
// refresh, which records it.
func TestReadRefreshLocalFolder(t *testing.T) {
	const refresh = "POST " + readRefreshDisk + "/path/refresh"
	for _, test := range []struct {
		name   string
		change func(t *testing.T, root string)
		sent   bool
		stderr string
	}{
		{
			name:   "a file",
			change: func(t *testing.T, root string) { replaceWithFile(t, filepath.Join(root, "data", "sub")) },
			stderr: "error: --refresh needs a folder on this Filesystem\n  to list the parent folder live: varve ls --live work:data\n",
		},
		{
			name: "a symbolic link",
			change: func(t *testing.T, root string) {
				path := filepath.Join(root, "data", "sub")
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("sibling", path); err != nil {
					t.Fatal(err)
				}
			},
			stderr: "error: \"data/sub\" is a symbolic link, which is never registered or followed\n  to list the parent folder live: varve ls --live work:data\n",
		},
		{
			name:   "below a file",
			change: func(t *testing.T, root string) { replaceWithFile(t, filepath.Join(root, "data")) },
			stderr: "error: --refresh needs a folder on this Filesystem\n  to list the parent folder live: varve ls --live work:\n",
		},
		{
			name: "a missing folder",
			change: func(t *testing.T, root string) {
				if err := os.RemoveAll(filepath.Join(root, "data", "sub")); err != nil {
					t.Fatal(err)
				}
			},
			sent:   true,
			stderr: "error: the server's own words\n  to read it live: varve du --live work:data/sub\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, routes := localRefreshDisk(t)
			routes[refresh] = []standInAnswer{refusal(http.StatusUnprocessableEntity, "INCOMPLETE_COVERAGE", `{"truncated_count":1,"not_reached_count":0}`)}
			test.change(t, root)
			server, stand := serveRoutes(t, routes)
			connect := connectHandler(t, server.Config.Handler)

			runConnected(t, "", connect, connect, "du", "work:data/sub", "--refresh").check(t, commandRun{stderr: test.stderr, exit: 1})
			var writes []string
			if test.sent {
				writes = append(writes, refresh+`?path=data%2Fsub {"require_full":true}`)
			}
			sameWrites(t, stand, writes...)
		})
	}
}

// TestInventoryAgeKeepsNonFolderRecovery reads through the local client a
// listing at least seven days old of what is now a file on the disk: the
// note offers a new inventory, not a refresh, which needs a folder.
func TestInventoryAgeKeepsNonFolderRecovery(t *testing.T) {
	root, routes := localRefreshDisk(t)
	replaceWithFile(t, filepath.Join(root, "data", "sub"))
	listed := time.Date(2026, 12, 1, 9, 4, 0, 0, time.UTC)
	routes["GET "+readRefreshDisk+"/entries"] = []standInAnswer{ok(`{"items":[{"display_name":"old","kind":"file","entry":{"size_bytes":3,"allocated_bytes":4096}}],` +
		`"listing":{"source":"inventory","inventory_id":"` + standInInventoryID + `","observed_at":"2026-12-01T09:04:00.000000000Z","coverage":"full"},"warnings":[]}`)}
	server, _ := serveRoutes(t, routes)

	runAged(t, thisHost(), connectHandler(t, server.Config.Handler), "", listed.Add(8*24*time.Hour), true, "ls", "work:data/sub").check(t, commandRun{
		stdout: "Inventory as of 2026-12-01 09:04 UTC · 8d ago\nNAME  KIND  FILES  ON DISK  MODIFIED  REGISTERED\nold   file      1  4.0 KiB  —         \n",
		stderr: "note: the inventory is at least 7 days old\n  to take an inventory: varve inventory create work\n",
	})
}
