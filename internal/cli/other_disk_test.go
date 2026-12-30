// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestPathBelowAnotherDisk refuses du, patterns and ls of a path below a
// folder on another disk, live and from the inventory in use: the sentence
// names the folder at the top of that disk, and the step adds it, or reads
// the path in the Filesystem of the record that holds it. Of a disk mounted
// inside that one, which the listing did not reach, both name its own top.
func TestPathBelowAnotherDisk(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	top := nativeFixturePath("/mnt/work")
	work := strings.TrimSuffix(standInWorkAt(top), "}") + `,"live_listing":true,"inventory_id":"` + standInInventoryID + `"}`
	other := fmt.Sprintf(`{"id":"fs_d6jc2s8fctc5g3p2m7h0","slug":"scratch","kind":"filesystem","filesystem":{"machine_id":"mch_d6jc2rofctc5g3p2m7f0","path":%q}}`, nativeFixturePath("/mnt/work/mnt/disk"))
	mounted := func(points ...string) string {
		var mounts []string
		for _, point := range points {
			mounts = append(mounts, fmt.Sprintf(`{"path":%q}`, nativeFixturePath(point)))
		}
		return `{"machine_id":"mch_d6jc2rofctc5g3p2m7f0","mounts":[` + strings.Join(mounts, ",") + `]}`
	}

	onAnother := func(path string) standInAnswer {
		return standInAnswer{http.StatusBadRequest, fmt.Sprintf(`{"error":{"code":"INVALID_PATH","message":"the path is on another filesystem","details":{"path":%q,"reason":"nested_mount"},"request_id":null}}`, path)}
	}
	routes := func(filesystems, mounts string) map[string][]standInAnswer {
		return map[string][]standInAnswer{
			"GET /api/v1/record":        {ok(`{"own_machine":` + standInMachine + `}`)},
			"GET /api/v1/storage":       {ok(`{"items":[` + filesystems + `],"next_cursor":null}`)},
			"GET /api/v1/storage/work":  {ok(work)},
			"GET /api/v1/storage/" + id: {ok(work)},

			"GET /api/v1/machines/-/mounts": {ok(mounts)},
		}
	}
	// answer is the server of a Filesystem with another disk at mnt/disk.
	answer := func(w http.ResponseWriter, r *http.Request) bool {
		read, ofWork := strings.CutPrefix(r.URL.Path, "/api/v1/storage/"+id+"/")
		if !ofWork {
			return false
		}
		path, live := r.URL.Query().Get("path"), r.URL.Query().Get("source") == "live"
		inventory := `"` + standInInventoryID + `"`
		if live {
			inventory = "null"
		}
		zero := `{"file_count":0,"size_bytes":0,"allocated_bytes":0}`
		usage := func(facts string) standInAnswer {
			return ok(fmt.Sprintf(`{"storage_id":%q,"inventory_id":%s,"path":%q,"coverage":"full","observed_at":"2026-11-29T09:00:00.000000000Z","subtree":%s,%s}`, id, inventory, path, zero, facts))
		}
		var got standInAnswer
		switch below := strings.HasPrefix(path, "mnt/disk/"); {
		case read == "usage" && path == "mnt/disk":
			got = usage(`"kind":"directory","issue":"nested_mount"`)
		case live && (below || path == "mnt/disk"):
			got = onAnother(path)
		case read == "usage" && below:
			got = usage(`"kind":null`)
		case read == "usage":
			got = usage(`"kind":"directory"`)
		case read == "entries":
			got = standInAnswer{http.StatusBadRequest, fmt.Sprintf(`{"error":{"code":"INVALID_PATH","message":"not there","details":{"path":%q,"reason":"not_in_inventory"},"request_id":null}}`, path)}
		default:
			got = ok(fmt.Sprintf(`{"storage_id":%q,"inventory_id":%s,"path":%q,"observed_at":"2026-11-29T09:00:00.000000000Z","coverage":"full","subtree":%[4]s,"direct":%[4]s,"covered":%[4]s,"outside":%[4]s,"descriptors":%[4]s,"caps":[],"rows":[],"algorithm_version":"sample-frozen-22","abstained":true}`, id, inventory, path, zero))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(got.status)
		fmt.Fprint(w, got.body)
		return true
	}

	adds := func(top string) func(string) string {
		return func(string) string {
			return "  to add that disk: varve storage add " + nativeFixturePath(top) + " --mount-only\n"
		}
	}
	outer := mounted("/", "/mnt/work", "/mnt/work/mnt/disk")
	// The listing stops at mnt/disk. in is another disk inside it, and inner a
	// third whose name only begins as in's does.
	nested := mounted("/", "/mnt/work", "/mnt/work/mnt/disk", "/mnt/work/mnt/disk/in", "/mnt/work/mnt/disk/inner/most")
	for _, tc := range []struct {
		target, filesystems, mounts, sentence string
		// step is the step of a command and its flags.
		step func(command string) string
	}{
		{"work:mnt/disk/a/b", work, outer, "work:mnt/disk/a/b is on another disk, mounted at work:mnt/disk, which is not recorded", adds("/mnt/work/mnt/disk")},
		{"work:mnt/disk/a/b", work + "," + other, outer, "work:mnt/disk/a/b is on another disk, mounted at work:mnt/disk",
			func(command string) string {
				return "  to read it on that disk: varve " + command + " scratch:a/b\n"
			}},
		{"work:mnt/disk/in/a", work, nested, "work:mnt/disk/in/a is on another disk, mounted at work:mnt/disk/in, which is not recorded", adds("/mnt/work/mnt/disk/in")},
		{"work:mnt/disk/in", work, nested, "work:mnt/disk/in is on another disk, which is not recorded", adds("/mnt/work/mnt/disk/in")},
		{"work:mnt/disk/inner/a", work, nested, "work:mnt/disk/inner/a is on another disk, mounted at work:mnt/disk, which is not recorded", adds("/mnt/work/mnt/disk")},
		// The Filesystem recorded at mnt/disk does not hold the disk inside it.
		{"work:mnt/disk/in/a", work + "," + other, nested, "work:mnt/disk/in/a is on another disk, mounted at work:mnt/disk/in, which is not recorded", adds("/mnt/work/mnt/disk/in")},
		// The disks were unmounted after the inventory was made.
		{"work:mnt/disk/a/b", work, mounted("/", "/mnt/work"), "work:mnt/disk/a/b is on another disk, mounted at work:mnt/disk, which is not recorded", adds("/mnt/work/mnt/disk")},
	} {
		for _, command := range []string{"du", "patterns", "ls", "du --live", "patterns --live", "ls --live"} {
			t.Run(command+" "+tc.sentence, func(t *testing.T) {
				server, _ := serveRoutes(t, routes(tc.filesystems, tc.mounts))
				stand := server.Config.Handler
				front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if !answer(w, r) {
						stand.ServeHTTP(w, r)
					}
				}))
				defer front.Close()

				got := runAgainst(t, front, append(strings.Fields(command), tc.target)...)
				if command == "du" {
					// du prints the source of its answer before it reads the refusal.
					got.stdout = ""
				}
				got.check(t, commandRun{exit: 1, stderr: "error: " + tc.sentence + "\n" + tc.step(command)})
			})
		}
	}
}
