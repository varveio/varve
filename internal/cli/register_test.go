// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/testtemp"
)

const receiptStorage = "fs_d6jc2s8fctc5g3p2m7g0"

const receiptPath = `{"storage_id":"` + receiptStorage + `","path":"runs","registered_at":"2026-08-24T12:00:00Z","description":"Benchmark outputs","tags":{"owner":"platform","lifecycle":"active"},"effective_tags":{"owner":{"value":"platform"},"lifecycle":{"value":"active"}},"attributes":{},"observation":{"kind":"directory","coverage":"full","observed_at":"2026-08-24T12:00:00Z","source":"live"}}`

const receiptFields = "Path:           work:runs\n" +
	"Description:    Benchmark outputs\n" +
	"Registered:     2026-08-24 12:00 UTC\n" +
	"Tags:           lifecycle=active\n" +
	"                owner=platform\n" +
	"Path measured:  2026-08-24 12:00 UTC, live\n" +
	"Kind:           directory\n" +
	"Coverage:       full\n"

// TestPathWriteReceipt checks the receipt of a write of one path (cli.yaml,
// register's and edit's `prints`): a line that says what the write did,
// then the path's fields from the answer as show prints them; a removed
// description leaves its line out. A write the server refuses prints the
// refusal and nothing else.
func TestPathWriteReceipt(t *testing.T) {
	const (
		registerRoute = "POST /api/v1/storage/" + receiptStorage + "/paths"
		updateRoute   = "PATCH /api/v1/storage/" + receiptStorage + "/path"
	)
	withoutDescription := strings.Replace(receiptPath, `"description":"Benchmark outputs"`, `"description":null`, 1)
	fieldsWithoutDescription := strings.Replace(receiptFields, "Description:    Benchmark outputs\n", "", 1)
	updated := ok(`{"changed":true,"registration":` + receiptPath + `,"refresh":{"outcome":"skipped"}}`)

	for _, tc := range []struct {
		name   string
		args   []string
		route  string
		answer standInAnswer
		want   commandRun
	}{
		{"register", []string{"register", "work:runs"}, registerRoute,
			standInAnswer{http.StatusCreated, `{"created":true,"changed":true,"registration":` + receiptPath + `,"refresh":{"outcome":"succeeded","source":"live"}}`},
			commandRun{stdout: "Registered work:runs\n" + receiptFields}},
		{"register again", []string{"register", "work:runs"}, registerRoute,
			ok(`{"created":false,"changed":false,"registration":` + receiptPath + `,"refresh":{"outcome":"skipped"}}`),
			commandRun{stdout: "work:runs is already registered\n" + receiptFields}},
		{"tag", []string{"tag", "work:runs", "owner=platform"}, updateRoute, updated, commandRun{stdout: "Updated work:runs\n" + receiptFields}},
		{"edit --remove-attr", []string{"edit", "work:runs", "--remove-attr", "stage"}, updateRoute, updated, commandRun{stdout: "Updated work:runs\n" + receiptFields}},
		{"untag", []string{"untag", "work:runs", "project"}, updateRoute, updated, commandRun{stdout: "Updated work:runs\n" + receiptFields}},
		{"edit --remove-description", []string{"edit", "work:runs", "--remove-description"}, updateRoute,
			ok(`{"changed":true,"registration":` + withoutDescription + `,"refresh":{"outcome":"skipped"}}`),
			commandRun{stdout: "Updated work:runs\n" + fieldsWithoutDescription}},
		{"register refused", []string{"register", "work:runs"}, registerRoute,
			refusal(http.StatusBadRequest, "INVALID_PATH", `{"path": "runs"}`),
			commandRun{stderr: "error: the server's own words\n", exit: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInStorage)},
				tc.route:                   {tc.answer},
			})
			runAgainst(t, server, tc.args...).check(t, tc.want)
		})
	}
}

// TestRegisterBody checks the body register sends: the path, and only the
// members its flags give: refresh false for --no-refresh, an attribute from
// --attr as text and one from --attr-json as its JSON value.
func TestRegisterBody(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, `{"path":"runs"}`},
		{[]string{"--no-refresh"}, `{"path":"runs","refresh":false}`},
		{[]string{"--description", "café 茶\uFFFD"}, `{"path":"runs","description":"café 茶\uFFFD"}`},
		{[]string{"--tag", "team=core"}, `{"path":"runs","tags":{"team":"core"}}`},
		{[]string{"--attr", "run=7"}, `{"path":"runs","attributes":{"run":"7"}}`},
		{[]string{"--attr-json", "run=7"}, `{"path":"runs","attributes":{"run":7}}`},
		{[]string{"--attr", "stage=raw", "--attr-json", "final=true", "--tag", "team=core"}, `{"path":"runs","tags":{"team":"core"},"attributes":{"stage":"raw","final":true}}`},
	} {
		const route = "POST /api/v1/storage/" + receiptStorage + "/paths"
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/work": {ok(standInStorage)},
			route:                      {{http.StatusCreated, `{"created":true,"changed":true,"registration":` + receiptPath + `,"refresh":{"outcome":"skipped"}}`}},
		})
		if got := runAgainst(t, server, append([]string{"register", "work:runs"}, tc.args...)...); got.exit != exitDone {
			t.Fatalf("%q: exit %d: %s", tc.args, got.exit, got.stderr)
		}

		sent := stand.writes()
		if len(sent) != 1 || !sameJSON(t, strings.TrimPrefix(sent[0], route+" "), tc.want) {
			t.Errorf("%q: sent %q, want one %s with %s", tc.args, sent, route, tc.want)
		}
	}
}

// TestRegisterInterrupted checks register interrupted after the server
// took the write, as while it waits for the first measurement: it reads
// back the path exactly as it wrote it, so a key is never read as its
// folder, and where that path is registered says so and how to see it;
// where it is not, it says nothing more. It ends as interrupted.
func TestRegisterInterrupted(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	registered := func(path string) string {
		return `{"storage_id": "` + id + `", "path": "` + path + `", "registered_at": "2026-11-24T03:10:00Z", "registration_method": "manual"}`
	}
	unregistered := func(path string) string {
		return `{"error": {"code": "PATH_NOT_REGISTERED", "message": "` + path + ` is not registered", "details": {"storage_id": "` + id + `", "path": "` + path + `", "nearest_registered_path": ""}, "request_id": null}}`
	}

	for _, tc := range []struct {
		name string
		args []string
		// exact and inexact answer getPath with exact=true and without.
		exact, inexact standInAnswer
		// shown is the path the failure says is registered, if any.
		shown string
	}{
		{"registered", []string{"archive:new/"}, ok(registered("new/")), ok(registered("new/")), "archive:new/"},
		{"not registered", []string{"archive:new/"}, standInAnswer{http.StatusNotFound, unregistered("new/")}, standInAnswer{http.StatusNotFound, unregistered("new/")}, ""},
		{"a key whose folder is registered", []string{"archive:runs", "--exact"}, standInAnswer{http.StatusNotFound, unregistered("runs")}, ok(registered("runs/")), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				answer := refusal(http.StatusNotFound, "NOT_FOUND", `{}`)
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/storage/archive":
					answer = ok(standInArchive)
				case "POST /api/v1/storage/" + id + "/paths":
					// The write is committed; the interrupt comes as the
					// first measurement is made. A server sees the client
					// go once it has read the body.
					_, _ = io.Copy(io.Discard, r.Body)
					cancel()
					select {
					case <-r.Context().Done():
					case <-time.After(streamDeadline):
						t.Error("the request was not canceled")
					}
					return
				case "GET /api/v1/storage/" + id + "/path":
					answer = tc.inexact
					if r.URL.Query().Get("exact") == "true" {
						answer = tc.exact
					}
				}
				w.WriteHeader(answer.status)
				_, _ = io.WriteString(w, answer.body)
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})
			exit := Run(ctx, root, append([]string{"register", "--endpoint", server.URL}, tc.args...))

			want := ""
			if tc.shown != "" {
				want = "error: canceled; " + tc.shown + " is registered\n  to see it: varve --endpoint " + server.URL + " show " + tc.shown + "\n"
			}
			commandRun{stdout.String(), stderr.String(), exit}.check(t, commandRun{stderr: want, exit: exitInterrupted})
		})
	}
}

// TestRegisterNotesNothingThere checks the note under the receipt of
// register, tag and edit when they register a path typed as a path on
// this machine where nothing is (cli.yaml, register's `prints`): the path
// is registered, the exit code is 0, and the note names no path. Only the
// local client places such a path without VARVE_PATH_MAP; a path the map
// places is typed as a path on this machine too, through the local client
// and through a server. A path that is there, one registered already, and
// one typed by its slug get no note.
func TestRegisterNotesNothingThere(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("NO_COLOR", "1")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		relative, err := filepath.Rel(root, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: root, Path: filepath.ToSlash(relative), Mount: "test"}, err
	}))

	const (
		note     = "note: nothing is at that path now\n"
		register = "POST /api/v1/storage/" + fixtureFilesystemID + "/paths"
		update   = "PATCH /api/v1/storage/" + fixtureFilesystemID + "/path"
	)
	// written is the answer to a write of path, which created says it
	// registered.
	written := func(path string, created bool) standInAnswer {
		return ok(`{"changed": true, "created": ` + strconv.FormatBool(created) + `, "refresh": {"outcome": "skipped"}, "registration": ` +
			`{"storage_id": "` + fixtureFilesystemID + `", "path": "` + path + `", "registered_at": "2026-11-24T03:10:00Z", "registration_method": "manual", "observation": null}}`)
	}
	// receipt is what the write of work:path prints first, then its fields.
	receipt := func(first, path string) string {
		return first + "\nPath:           work:" + path + "\nRegistered:     2026-11-24 03:10 UTC\nPath measured:  never\n"
	}

	for _, tc := range []struct {
		name    string
		pathMap string
		// served runs the command through a server rather than the local
		// client.
		served bool
		args   []string
		route  string
		answer standInAnswer
		want   commandRun
	}{
		{"tag on a typo", "", false, []string{"tag", "typo", "owner=dana"}, update, written("typo", true),
			commandRun{stdout: receipt("Registered work:typo", "typo"), stderr: note}},
		{"tag on the path registered", "", false, []string{"tag", "typo", "owner=lee"}, update, written("typo", false),
			commandRun{stdout: receipt("Updated work:typo", "typo")}},
		{"register an absent path", "", false, []string{"register", "gone"}, register, written("gone", true),
			commandRun{stdout: receipt("Registered work:gone", "gone"), stderr: note}},
		{"edit an absent path", "", false, []string{"edit", "./lost", "-d", "kept"}, update, written("lost", true),
			commandRun{stdout: receipt("Registered work:lost", "lost"), stderr: note}},
		{"register a folder that is there", "", false, []string{"register", "runs"}, register, written("runs", true),
			commandRun{stdout: receipt("Registered work:runs", "runs")}},
		{"register an absent path by its slug", "", false, []string{"register", "work:later"}, register, written("later", true),
			commandRun{stdout: receipt("Registered work:later", "later")}},
		{"register an absent path placed by VARVE_PATH_MAP", root + "=work:", false, []string{"register", "ghost"}, register, written("ghost", true),
			commandRun{stdout: receipt("Registered work:ghost", "ghost"), stderr: note}},
		{"tag an absent path placed by VARVE_PATH_MAP", root + "=work:", false, []string{"tag", "./shade", "owner=dana"}, update, written("shade", true),
			commandRun{stdout: receipt("Registered work:shade", "shade"), stderr: note}},
		{"register an absent path placed by VARVE_PATH_MAP, served", root + "=work:", true, []string{"register", "ghost"}, register, written("ghost", true),
			commandRun{stdout: receipt("Registered work:ghost", "ghost"), stderr: note}},
		{"tag an absent path placed by VARVE_PATH_MAP, served", root + "=work:", true, []string{"tag", "./shade", "owner=dana"}, update, written("shade", true),
			commandRun{stdout: receipt("Registered work:shade", "shade"), stderr: note}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VARVE_PATH_MAP", tc.pathMap)
			slug := "work"
			work := filesystemFixture(root, &slug)
			routes := filesystemRoutes(t, work)
			routes["GET /api/v1/storage/work"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, work)}
			routes[tc.route] = []standInAnswer{tc.answer}
			server, _ := serveRoutes(t, routes)

			if tc.served {
				runAgainst(t, server, tc.args...).check(t, tc.want)
				return
			}
			t.Setenv("VARVE_ENDPOINT", "")
			local := connectHandler(t, server.Config.Handler)
			runConnected(t, "", local, local, tc.args...).check(t, tc.want)
		})
	}
}

// TestObservationSummaryDirectory checks the summary of a folder's first
// reading in a receipt: its count and size, after "at least" where the
// coverage is truncated (api/v1/spec/cli/output-human.md#lower-bounds).
func TestObservationSummaryDirectory(t *testing.T) {
	size := int64(4194304)
	for _, tc := range []struct {
		coverage apiv1.Coverage
		want     string
	}{
		{apiv1.CoverageTruncated, "at least 2 files, 4.0 MiB"},
		{apiv1.CoverageFull, "2 files, 4.0 MiB"},
	} {
		t.Run(string(tc.coverage), func(t *testing.T) {
			observation := &apiv1.Observation{
				Kind:     apiv1.ObservedKindDirectory,
				Coverage: tc.coverage,
				Subtree:  &apiv1.SubtreeFacts{FileCount: 2, SizeBytes: &size},
			}

			if got := observationSummary(observation, false); got != tc.want {
				t.Errorf("observationSummary() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRecordKeepsUTF8Description checks the server's answer through the
// local client: a description of any UTF-8 text, U+FFFD included, is kept
// and shown as typed. It belongs in the tests of the server or the SQLite
// adapter, which have no case of it.
func TestRecordKeepsUTF8Description(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	const description = "café 茶�"
	record := newTestRecord(t)
	record.must(t, "storage", "add", testtemp.ResolvedDir(t), "--slug", "lab", "--no-refresh")
	record.must(t, "register", "lab:a", "-d", description, "--no-refresh")

	var shown struct{ Description string }
	if err := json.Unmarshal([]byte(record.must(t, "show", "lab:a", "-o", "json")), &shown); err != nil {
		t.Fatal(err)
	}
	if shown.Description != description {
		t.Errorf("description %q, want %q", shown.Description, description)
	}
}

// register and tag interrupted during a first measurement on the client say
// the path is registered, as an interrupt during the write's own measurement
// does.
func TestRegisterInterruptedWhileItMeasuresHere(t *testing.T) {
	_, served, _ := bucketHereRecord(t)
	for _, args := range [][]string{{"register", "lake:new/"}, {"tag", "lake:other/", "team=a"}} {
		ctx, cancel := context.WithCancel(t.Context())
		interrupted, _ := proxied(t, served, before(func(r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/path/refresh/begin") {
				cancel()
				<-r.Context().Done()
			}
		}))
		var stdout, stderr bytes.Buffer
		root := New(nil, nil, &stdout, &stderr, BuildInfo{}, clientRunners)
		exit := Run(ctx, root, append(args, "--endpoint", interrupted.URL))
		want := "error: canceled; " + args[1] + " is registered\n"
		if exit != exitInterrupted || !strings.HasPrefix(stderr.String(), want) {
			t.Errorf("%v: exit %d, stderr %q; want exit %d and stderr beginning %q", args, exit, stderr.String(), exitInterrupted, want)
		}
	}
}
