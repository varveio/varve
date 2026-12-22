// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// statusUnderProject is the status view of a record with a Filesystem work,
// as a read under work:project with --tag kind=report answers it from
// work:project/child: the nearest registered path, its effective tags,
// the counts and one example.
const statusUnderProject = `{"home_path": "/record", "own_machine": {"id": "mch_d6jc2rofctc5g3p2m7f0", "slug": "devbox"},
	"server": {"features": [], "read_only": false},
	"status": {
		"activity": {"running_inventory_count": 0, "interrupted_inventory_count": 0},
		"conventions": {"items": [{"description": "Reports", "description_truncated": false, "reason": "under",
			"tag_values": {"kind": "report", "project": "a"}, "tags_truncated": false,
			"target": {"path": "project/reports", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0"}}],
			"more": false, "scope": "under", "tags": {"kind": ["report"]},
			"under": {"path": "project", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0"}},
		"counts": {"bucket_count": 1, "filesystem_count": 1, "registered_path_count": 7},
		"here": {"nearest": {"effective_tags": {"project": {"inherited": false, "inherited_from": null, "value": "a"}},
			"target": {"path": "project", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0"}},
			"state": "registered_ancestor", "storage_slug": "work",
			"target": {"path": "project/child", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0"}},
		"measurements": {"example_storage_id": null, "never_refreshed_path_count": 7, "newer_observation_storage_count": 0}}}`

// TestStatusOutput prints the status view the server answered: the
// record and the server it was read through, the machine, where the
// working folder is, the counts, what needs attention and the placement
// examples, escaped where a value holds a control character; a record
// with no machine yet ends with the command to run first. JSON is the
// server's answer. @URL@ in a want is the stand-in server's address.
func TestStatusOutput(t *testing.T) {
	t.Chdir(t.TempDir())
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const fresh = `{
  "home_path": "/record",
  "own_machine": null,
  "default_machine_slug": null,
  "server": {
    "features": [
      "future-capability"
    ]
  }
}` + "\n"
	const recorded = `{"home_path": "/record", "own_machine": ` + standInMachine + `}`
	const older = `{"home_path":"/record","own_machine":` + standInMachine + `,
		"status":{"here":{"state":"registered_ancestor",
			"target":{"storage_id":"` + id + `","path":"atlas/runs"},
			"nearest":{"target":{"storage_id":"` + id + `","path":"atlas"},"effective_tags":{}}}}}`
	const unslugged = `{"home_path":"/record","own_machine":` + standInMachine + `,
		"status":{"here":{"state":"exact","storage_slug":null,"address":"devbox:/srv/work",
			"target":{"storage_id":"` + id + `","path":"srv/work"}}}}`
	const counted = `{"home_path":"/record","server":{"features":[]},"status":{"here":{"state":"unavailable"},"counts":{"filesystem_count":11,"bucket_count":4,"registered_path_count":20}}}`
	const escaped = `{"own_machine": {"slug": "workstation"}, "home_path": "/record", "server": {"features": []},
		"status": {"conventions": {"scope": "nearest", "under": null, "tags": {"kind":["report"], "project":["a","b"]},
			"items": [{"target": {"storage_id": "fs_ck000000041061050o3g", "path": "reports\n\u001b"},
				"description": "a\tline\n\u001b", "reason": "nearest", "tag_values": {"kind":"report"},
				"description_truncated": true, "tags_truncated": false}],
			"more": true}}}`
	const plain = `{"home_path":"/record","own_machine":null,"status":{"here":{"state":"unavailable"}}}`
	const failed = `{"home_path":"/record","own_machine":null,"status":{"here":{"state":"unavailable"},"conventions_error":{"code":"INTERNAL","message":"store is busy"}}}`
	const empty = `{"home_path":"/record","own_machine":null,"status":{"here":{"state":"unavailable"},"conventions":{"scope":"none","tags":{},"items":[],"more":false}}}`
	const placeless = "Record:   /record at @URL@\n" +
		"Machine:  none yet\n" +
		"Here:     not in a recorded Filesystem\n" +
		"Record contains 0 Filesystems, 0 Buckets, 0 registered paths\n"

	for _, tc := range []struct {
		name   string
		answer string
		args   []string
		stdout string
		stderr string
	}{
		{"a fresh record", fresh, nil, "Record:   /record at @URL@\n" +
			"Machine:  none yet\n" +
			"Here:     not in a recorded Filesystem\n" +
			"To see this machine's disks, run varve machine mounts.\n", ""},
		{"a fresh record through a typed endpoint", fresh, []string{"--endpoint", "@URL@"}, "Record:   /record at @URL@\n" +
			"Machine:  none yet\n" +
			"Here:     not in a recorded Filesystem\n" +
			"To see this machine's disks, run varve --endpoint @URL@ machine mounts.\n", ""},
		{"a fresh record as JSON", fresh, []string{"-o", "json"}, fresh, ""},
		{"a recorded machine", recorded, nil, "Record:   /record at @URL@\n" +
			"Machine:  devbox (the server's machine)\n" +
			"Here:     not in a recorded Filesystem\n", ""},
		{"a server that sends only identities", older, nil, "Record:   /record at @URL@\n" +
			"Machine:  devbox (the server's machine)\n" +
			"Here:     " + id + ":atlas/runs\n" +
			"ID:       " + id + "\n" +
			"Nearest registered path:  " + id + ":atlas\n" +
			"Record contains 0 Filesystems, 0 Buckets, 0 registered paths\n", ""},
		{"a Filesystem without a slug", unslugged, nil, "Record:   /record at @URL@\n" +
			"Machine:  devbox (the server's machine)\n" +
			"Here:     devbox:/srv/work\n" +
			"ID:       " + id + "\n" +
			"Record contains 0 Filesystems, 0 Buckets, 0 registered paths\n", ""},
		{"counts", counted, []string{"--include", "conventions"}, "Record:   /record at @URL@\n" +
			"Machine:  none yet\n" +
			"Here:     not in a recorded Filesystem\n" +
			"Record contains 11 Filesystems, 4 Buckets, 20 registered paths\n" +
			"To see this machine's disks, run varve machine mounts.\n", ""},
		{"examples under a scope", statusUnderProject, []string{"--under", "work:project", "--tag", "kind=report"}, "Record:   /record at @URL@\n" +
			"Machine:  devbox (the server's machine)\n" +
			"Here:     work:project/child\n" +
			"ID:       " + id + "\n" +
			"Nearest registered path:  work:project\n" +
			"Effective tags:           project=a\n" +
			"Record contains 1 Filesystem, 1 Bucket, 7 registered paths\n" +
			"Measurements:  7 never-refreshed registered paths (see varve find --refresh-status never)\n" +
			"Scope:  under " + id + ":project\n" +
			"Tags:   kind=report\n" +
			id + ":project/reports (under) Reports\n", ""},
		{"escaped examples, more not shown", escaped, []string{"--tag", "project=a", "--tag", "project=b", "--tag", "kind=report"}, "Record:   /record at @URL@\n" +
			"Machine:  workstation (the server's machine)\n" +
			"Here:     not in a recorded Filesystem\n" +
			"Record contains 0 Filesystems, 0 Buckets, 0 registered paths\n" +
			"Scope:  nearest\n" +
			"Tags:   kind=report, project=a, project=b\n" +
			`fs_ck000000041061050o3g:reports\u{A}\u{1B} (nearest) a\u{9}line\u{A}\u{1B}` + "\n" +
			"more suitable examples not shown\n", ""},
		{"no examples asked", plain, nil, placeless + "To see this machine's disks, run varve machine mounts.\n", ""},
		{"examples that could not be read", failed, []string{"--include", "conventions"}, placeless + "To see this machine's disks, run varve machine mounts.\n", "warning: the examples could not be read: store is busy\n"},
		{"no suitable example", empty, []string{"--include", "conventions"}, placeless +
			"Scope:  none\n" +
			"Tags:   \n" +
			"no suitable example shown\n" +
			"To see this machine's disks, run varve machine mounts.\n", ""},
		{"examples that could not be read as JSON", failed, []string{"--include", "conventions", "-o", "json"}, `{
  "home_path": "/record",
  "own_machine": null,
  "status": {
    "here": {
      "state": "unavailable"
    },
    "conventions_error": {
      "code": "INTERNAL",
      "message": "store is busy"
    }
  }
}` + "\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := filesystemRoutes(t, filesystemFixture("/srv/work", new("work")))
			routes["GET /api/v1/storage/work"] = routes["GET /api/v1/storage/"+fixtureFilesystemID]
			routes["GET /api/v1/record"] = []standInAnswer{ok(tc.answer)}
			server, _ := serveRoutes(t, routes)
			fill := func(s string) string { return strings.ReplaceAll(s, "@URL@", server.URL) }
			var args []string
			for _, arg := range tc.args {
				args = append(args, fill(arg))
			}

			runAgainst(t, server, append([]string{"status"}, args...)...).check(t, commandRun{stdout: fill(tc.stdout), stderr: tc.stderr})
		})
	}
}

// TestStatusRequest checks the one getRecord, view=status, that status
// sends, after a plain getRecord for the record's own machine where
// VARVE_PATH_MAP maps the working folder, and its parameters: the working
// folder as the location (a mapped one on its machine, one on the local
// client's own machine as -),
// the --under scope resolved to exact identities, --include and each --tag
// as typed, and no other read where it names nothing to look up. A scope
// that names nothing is refused before any read.
func TestStatusRequest(t *testing.T) {
	cwd := testtemp.ResolvedDir(t)
	t.Chdir(cwd)
	t.Setenv("VARVE_PATH_MAP", "")
	machinePath := filepath.ToSlash(cwd)
	if filepath.VolumeName(cwd) != "" {
		machinePath = "/" + machinePath
	}
	here := `{"id":"-","path":"` + machinePath + `"}`
	outside := `{"unplaced":"outside_recorded_filesystem"}`
	underWork := `{"path":"project","storage_id":"` + fixtureFilesystemID + `"}`

	work := filesystemFixture("/srv/work", new("work"))
	routes := filesystemRoutes(t, work)
	routes["GET /api/v1/record"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, apiv1.Record{})}
	routes["GET /api/v1/storage/work"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, work)}
	routes["GET /api/v1/storage/pc"] = []standInAnswer{refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage": "pc"}`)}
	routes["GET /api/v1/machines/pc"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, apiv1.Machine{ID: fixtureMachineID, Slug: "pc"})}
	routes["GET /api/v1/machines/-/mounts"] = []standInAnswer{ok(`{"machine_id": "` + fixtureMachineID + `", "mounts": []}`)}
	routes["GET /api/v1/storage/nowhere"] = []standInAnswer{refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage": "nowhere"}`)}
	routes["GET /api/v1/machines/nowhere"] = []standInAnswer{refusal(http.StatusNotFound, "MACHINE_NOT_FOUND", `{"machine": "nowhere"}`)}

	for _, tc := range []struct {
		name    string
		local   bool   // through the local client, not an endpoint
		pathMap string // VARVE_PATH_MAP for the working folder
		args    []string
		want    url.Values // nil for no read
		stderr  string
	}{
		{"through a server", false, "", nil, url.Values{"view": {"status"}, "location": {outside}}, ""},
		{"on the local client", true, "", nil, url.Values{"view": {"status"}, "location": {here}}, ""},
		{"--include", false, "", []string{"--include", "conventions"}, url.Values{"view": {"status"}, "location": {outside}, "include": {"conventions"}}, ""},
		{"each --tag in order", false, "", []string{"--tag", "project=a", "--tag", "project=b", "--tag", "kind=report"}, url.Values{"view": {"status"}, "location": {outside}, "tag": {"project=a", "project=b", "kind=report"}}, ""},
		{"--under a folder here", true, "", []string{"--under", "."}, url.Values{"view": {"status"}, "location": {here}, "under": {`{"id":"` + fixtureMachineID + `","path":"` + machinePath + `"}`}}, ""},
		{"--under a storage path", false, "", []string{"--under", "work:project"}, url.Values{"view": {"status"}, "location": {outside}, "under": {underWork}}, ""},
		{"--under and --tag", false, "", []string{"--under", "work:project", "--tag", "kind=report"}, url.Values{"view": {"status"}, "location": {outside}, "under": {underWork}, "tag": {"kind=report"}}, ""},
		{"a mapped drive", false, cwd + `=pc:D:\work`, nil, url.Values{"view": {"status"}, "location": {`{"id":"` + fixtureMachineID + `","path":"/D:/work"}`}}, ""},
		{"a mapped share", false, cwd + `=pc:\\Server\Share\Work`, nil, url.Values{"view": {"status"}, "location": {`{"id":"` + fixtureMachineID + `","path":"/server/share/Work"}`}}, ""},
		{"a mapped Linux folder", false, cwd + "=pc:/srv/work", nil, url.Values{"view": {"status"}, "location": {`{"id":"` + fixtureMachineID + `","path":"/srv/work"}`}}, ""},
		{"a mapped Mac volume", false, cwd + "=pc:/Volumes/Work", nil, url.Values{"view": {"status"}, "location": {`{"id":"` + fixtureMachineID + `","path":"/Volumes/Work"}`}}, ""},
		{"--under a storage that is not there", false, "", []string{"--under", "nowhere:atlas"}, nil, "error: no machine, Filesystem or Bucket is called \"nowhere\"\n  to see what is recorded: varve storage list\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VARVE_PATH_MAP", tc.pathMap)
			server, stand := serveRoutes(t, routes)
			args := append([]string{"status"}, tc.args...)
			var got commandRun
			if tc.local {
				t.Setenv("VARVE_ENDPOINT", "")
				connect := connectHandler(t, server.Config.Handler)
				got = runConnected(t, "", connect, connect, args...)
			} else {
				got = runAgainst(t, server, args...)
			}

			exit := 0
			if tc.want == nil {
				exit = 1
			}
			if got.exit != exit || got.stderr != tc.stderr {
				t.Errorf("exit %d, stderr %q; want exit %d and %q", got.exit, got.stderr, exit, tc.stderr)
			}
			var reads []url.Values
			for _, query := range stand.queries("GET /api/v1/record") {
				params, err := url.ParseQuery(query)
				if err != nil {
					t.Fatal(err)
				}
				reads = append(reads, params)
			}
			var want []url.Values
			if tc.pathMap != "" {
				want = append(want, url.Values{}) // its own machine, which the map names
			}
			if tc.want != nil {
				want = append(want, tc.want)
			}
			if !reflect.DeepEqual(reads, want) {
				t.Errorf("getRecord sent %v, want %v", reads, want)
			}
			stand.mu.Lock()
			sent := len(stand.sent)
			stand.mu.Unlock()
			if lookups := tc.pathMap != "" || slices.Contains(tc.args, "--under"); !lookups && sent != len(reads) {
				t.Errorf("sent %d requests, want the status view read alone", sent)
			}
			for _, request := range stand.sent {
				if strings.HasPrefix(request.route, "GET /api/v1/record/") {
					t.Errorf("status sent %s, which is no route: the status is a view of getRecord", request.route)
				}
			}
		})
	}
}

// TestStatusExamplesFromTheRecord checks the server's answer through the
// local client: where the working folder is placed in a Filesystem with
// and without a slug, the counts, and which placement examples the
// status view selects for the nearest registered path, an --under scope
// and --tag filters on effective tags. It belongs in internal/server,
// whose tests do not hold the selection of examples, and is not moved.
func TestStatusExamplesFromTheRecord(t *testing.T) {
	root := testtemp.ResolvedDir(t)
	t.Chdir(root)
	machinePath := filepath.ToSlash(root)
	if filepath.VolumeName(root) != "" {
		machinePath = "/" + machinePath
	}
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	backend := openRecord(t)
	connect := connectHandler(t, service.NewAPIHandler(backend))
	must := func(args ...string) string {
		t.Helper()
		return runConnected(t, "", connect, connect, args...).succeeds(t, args...)
	}
	status := func(t *testing.T, args ...string) *apiv1.RecordStatus {
		t.Helper()
		var record apiv1.Record
		out := must(append([]string{"status", "-o", "json"}, args...)...)
		if err := json.Unmarshal([]byte(out), &record); err != nil || record.Status == nil {
			t.Fatalf("status %v printed %q: %v", args, out, err)
		}
		return record.Status
	}

	var receipt struct {
		Storage apiv1.Storage `json:"storage"`
	}
	if err := json.Unmarshal([]byte(must("storage", "add", root, "--no-refresh", "-o", "json")), &receipt); err != nil {
		t.Fatal(err)
	}
	work := receipt.Storage
	filesystem, err := work.Settings.AsFilesystemSettings()
	if err != nil || work.Kind != apiv1.StorageKindFilesystem {
		t.Fatalf("storage add did not return Filesystem settings: %v", err)
	}

	t.Run("a Filesystem without a slug", func(t *testing.T) {
		machine, err := backend.Store.GetRecordMachine(t.Context())
		if err != nil || machine == nil {
			t.Fatalf("record machine = %v, error %v", machine, err)
		}
		here := status(t).Here
		if here.Address == nil || *here.Address != machine.Name+":"+machinePath || here.Target == nil || here.Target.StorageID != work.ID {
			t.Errorf("here = %+v, want the address %s:%s in %s", here, machine.Name, machinePath, work.ID)
		}
	})

	must("storage", "edit", work.ID, "--slug", "work")
	t.Run("an unmarked Filesystem", func(t *testing.T) {
		path := placedIn(t, filesystem, root)
		here := status(t).Here
		if here.State != apiv1.RecordStatusHereStateExact || here.Target == nil || here.Target.StorageID != work.ID || here.Target.Path != path {
			t.Errorf("here = %+v with target %+v, want the registered path %s:%s", here, here.Target, work.ID, path)
		}
	})

	now := time.Now()
	if _, _, err := recordStore(t, backend).AddBucket(t.Context(), storage.BucketAddition{
		Record: storage.BucketRecord{
			ID: extid.Payload{1}, Slug: "archive", Provider: storage.BucketProviderGCS,
			Namespace: "gcs", Name: "status-archive", CreatedAt: now, UpdatedAt: now,
		},
		Repeat: func(storage.Resource) error { return nil },
		Admit:  func() error { return nil },
	}); err != nil {
		t.Fatal(err)
	}
	for _, seed := range [][]string{
		{"project", "--tag", "project=a"},
		{"project/reports", "--tag", "kind=report", "--description", "Reports"},
		{"other", "--tag", "project=b", "--tag", "kind=report", "--description", "Other reports"},
		{"excluded", "--tag", "project=c", "--tag", "kind=report", "--description", "Excluded"},
	} {
		must(append([]string{"register", "work:" + seed[0], "--no-refresh"}, seed[1:]...)...)
	}
	t.Setenv("VARVE_PATH_MAP", root+"=work:project/child")

	examples := func(got *apiv1.RecordStatus) []string {
		var paths []string
		if got.Conventions != nil {
			for _, item := range got.Conventions.Items {
				paths = append(paths, item.Target.Path)
			}
		}
		slices.Sort(paths)
		return paths
	}

	t.Run("counts", func(t *testing.T) {
		got := status(t)
		if got.Counts.FilesystemCount != 1 || got.Counts.BucketCount != 1 || got.Counts.RegisteredPathCount != 7 || got.Conventions != nil {
			t.Errorf("plain status: %+v", got)
		}
	})
	t.Run("the nearest registered path", func(t *testing.T) {
		got := status(t, "--include", "conventions")
		if got.Here.State != apiv1.RecordStatusHereStateRegisteredAncestor ||
			got.Here.Nearest == nil || got.Here.Nearest.Target.Path != "project" ||
			got.Here.Nearest.EffectiveTags["project"].Value != "a" ||
			got.Conventions == nil || got.Conventions.Scope != apiv1.RecordStatusConventionsScopeNearest ||
			!slices.Equal(examples(got), []string{"project/reports"}) || got.Conventions.More {
			t.Errorf("examples of the nearest registered path: %+v, %+v", got.Here, got.Conventions)
		}
	})
	t.Run("--tag filters on effective tags", func(t *testing.T) {
		got := status(t, "--tag", "project=a", "--tag", "project=b", "--tag", "kind=report")
		if !slices.Equal(examples(got), []string{"other", "project/reports"}) ||
			!reflect.DeepEqual(got.Conventions.Tags, apiv1.TagFilter{"project": {"a", "b"}, "kind": {"report"}}) {
			t.Errorf("tag-filtered examples %v, filters %+v", examples(got), got.Conventions)
		}
	})
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"--under", []string{"--under", "work:project"}, []string{"project/reports"}},
		{"--under and --tag", []string{"--under", "work:project", "--tag", "kind=report"}, []string{"project/reports"}},
		{"--under and a --tag nothing there has", []string{"--under", "work:project", "--tag", "project=b"}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := status(t, tc.args...)
			if got.Conventions == nil || got.Conventions.Scope != apiv1.RecordStatusConventionsScopeUnder ||
				got.Conventions.Items == nil || !slices.Equal(examples(got), tc.want) || got.Counts.RegisteredPathCount != 7 {
				t.Errorf("examples = %v in %+v, want %v under work:project", examples(got), got.Conventions, tc.want)
			}
		})
	}
}

// placedIn is the path inside filesystem of the folder, as
// api/v1/spec/api/schemas/FilesystemSettings.md places a machine's path: after the Filesystem's path, or on a Mac's boot
// disk after the deepest firmlink whose machine path holds it (on a Mac the
// temporary folder is under /private, a firmlink, and not under the Data
// volume's mount point).
func placedIn(t *testing.T, filesystem apiv1.FilesystemSettings, folder string) string {
	t.Helper()
	depth := func(path string) int {
		return len(strings.FieldsFunc(filepath.ToSlash(path), func(r rune) bool { return r == '/' }))
	}

	placed, deepest := "", -1
	if relative, err := filepath.Rel(filesystem.Path, folder); err == nil && relative != ".." &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		placed, deepest = filepath.ToSlash(relative), depth(filesystem.Path)
		if placed == "." {
			placed = ""
		}
	}
	if group := filesystem.BootVolumeGroup; group != nil {
		slashed := filepath.ToSlash(folder)
		for _, firmlink := range group.Firmlinks {
			rest, under := strings.CutPrefix(slashed, firmlink.MachinePath)
			if !under || (rest != "" && !strings.HasPrefix(rest, "/")) || depth(firmlink.MachinePath) <= deepest {
				continue
			}
			placed, deepest = strings.TrimPrefix(firmlink.FilesystemPath+rest, "/"), depth(firmlink.MachinePath)
		}
	}
	if deepest < 0 {
		t.Fatalf("no part of Filesystem %+v holds %s", filesystem, folder)
	}
	return placed
}
