// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
)

// anID is a machine's, a storage's or an inventory's ID in a logged request.
var anID = regexp.MustCompile(`\b(mch|fs|inv)_[0-9a-v]{20}\b`)

// exchanged logs each request, its method, path, query unescaped and body, and
// passes it on.
type exchanged struct{ requestLog }

func (log *exchanged) hook(w http.ResponseWriter, r *http.Request, forward http.Handler) {
	line := r.Method + " " + r.URL.Path
	if query, err := url.QueryUnescape(r.URL.RawQuery); err == nil && query != "" {
		line += "?" + query
	}
	if body := requestBody(r); len(body) > 0 {
		line += " " + string(body)
	}
	log.add(line)
	forward.ServeHTTP(w, r)
}

// sentAs is what log took, one request a line joined by " | ". Each ID of a
// machine or a storage is ID(SLUG), any other ID is ID, and each path of names
// is its key.
func sentAs(t *testing.T, server *httptest.Server, lines []string, names map[string]string) string {
	t.Helper()
	sent := anID.ReplaceAllStringFunc(strings.Join(lines, " | "), func(id string) string {
		route := "/api/v1/storage/"
		if strings.HasPrefix(id, "mch_") {
			route = "/api/v1/machines/"
		} else if !strings.HasPrefix(id, "fs_") {
			return "ID"
		}
		response, err := http.Get(server.URL + route + id)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var named struct {
			Slug *string `json:"slug"`
		}
		if err := json.NewDecoder(response.Body).Decode(&named); err != nil || named.Slug == nil {
			return "ID(?)"
		}
		return "ID(" + *named.Slug + ")"
	})
	for key, path := range names {
		sent = strings.ReplaceAll(sent, path, key)
	}
	return sent
}

// TestRequestsOfTheMachineACommandRunsOn checks the requests each command
// sends through a server. VARVE_MACHINE unset adds none. Naming the server's
// own machine adds one read of the machine and one of the record. When either
// read fails, or the value is malformed, nothing more is sent. Another
// recorded machine is read once.
func TestRequestsOfTheMachineACommandRunsOn(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	exchanges := &exchanged{}
	front, _ := proxied(t, listener, exchanges.hook)
	t.Setenv("VARVE_PATH_MAP", "")
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	labURI := "file://" + filepath.ToSlash(lab)
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{"DISK0": disks[0], "DISK1": disks[1], "CWD": working}
	const status = "GET /api/v1/record?view=status&location={\"unplaced\":\"outside_recorded_filesystem\"}"

	for _, step := range []struct {
		variable string
		args     []string
		exit     int
		want     string
	}{
		{"", []string{"machine", "show"}, 1, "GET /api/v1/record"},
		{"", []string{"machine", "edit", "--slug", "server"}, 0, `PATCH /api/v1/record/machine {"slug":"server"}`},
		{"", []string{"machine", "show"}, 0, "GET /api/v1/record"},
		{"", []string{"machine", "edit", "-d", "the server"}, 0, `PATCH /api/v1/record/machine {"description":"the server"}`},
		{"", []string{"status"}, 0, status},
		{"", []string{"machine", "mounts"}, 0, "GET /api/v1/machines/-/mounts"},
		{"", []string{"machine", "check"}, 0, "GET /api/v1/record | GET /api/v1/machines/ID(server)/filesystem-check"},
		{"", []string{"machine", "list"}, 0, "GET /api/v1/machines | GET /api/v1/record"},
		{"", []string{"show", lab}, 1, ""},
		{"", []string{"show", labURI}, 1, "GET /api/v1/record | GET /api/v1/storage?kind=filesystem"},
		{"", []string{"machine", "add", "far"}, 0, `POST /api/v1/machines {"slug":"far"}`},
		{"", []string{"storage", "add", disks[1], "--machine", "far", "--slug", "remote"}, 0,
			`GET /api/v1/machines/far | GET /api/v1/record | POST /api/v1/storage {"filesystem":{"machine_id":"ID(far)","path":"DISK1"},"slug":"remote"}`},
		{"", []string{"register", "remote:x", "--no-refresh"}, 0, `GET /api/v1/storage/remote | POST /api/v1/storage/ID(remote)/paths {"path":"x","refresh":false}`},
		{"", []string{"show", "remote:x"}, 0, "GET /api/v1/storage/remote | GET /api/v1/storage/ID(remote)/path?path=x"},
		{"", []string{"find", "remote:"}, 0, "GET /api/v1/storage/remote | GET /api/v1/paths?storage_ids=ID(remote)&under_path="},
		{"", []string{"status", "--under", "remote:"}, 0, "GET /api/v1/storage/remote | " + status + `&under={"path":"","storage_id":"ID(remote)"}`},
		{"", []string{"relink", "far:" + disks[1] + "/x", "far:" + disks[1] + "/y"}, 0,
			`GET /api/v1/storage/far | GET /api/v1/machines/far | GET /api/v1/record | GET /api/v1/storage?kind=filesystem | GET /api/v1/storage/far | GET /api/v1/machines/far | POST /api/v1/storage/ID(remote)/path/relink?path=x {"to_path":"y"}`},

		{"server", []string{"machine", "show"}, 0, "GET /api/v1/machines/server | GET /api/v1/record"},
		{"server", []string{"status"}, 0, "GET /api/v1/machines/server | GET /api/v1/record | " + status},
		{"server", []string{"machine", "mounts"}, 0, "GET /api/v1/machines/server | GET /api/v1/record | GET /api/v1/machines/-/mounts"},
		{"server", []string{"machine", "check"}, 0, "GET /api/v1/machines/server | GET /api/v1/record | GET /api/v1/machines/ID(server)/filesystem-check"},
		{"server", []string{"storage", "add", disks[0], "--slug", "servers"}, 0,
			`GET /api/v1/machines/server | GET /api/v1/record | POST /api/v1/storage {"filesystem":{"machine_id":"ID(server)","path":"DISK0"},"slug":"servers"}`},
		{"", []string{"inventory", "create", "servers", "--no-wait"}, 0, "GET /api/v1/storage/servers | GET /api/v1/record | POST /api/v1/storage/servers/inventories {}"},
		{"", []string{"refresh", "servers:", "--no-wait"}, 0, "GET /api/v1/storage/servers | GET /api/v1/record | POST /api/v1/storage/ID(servers)/path/refresh?path= {}"},
		{"server", []string{"inventory", "create", "servers", "--no-wait"}, 0,
			"GET /api/v1/storage/servers | GET /api/v1/record | GET /api/v1/machines/server | POST /api/v1/storage/servers/inventories {}"},
		{"server", []string{"refresh", "servers:", "--no-wait"}, 0,
			"GET /api/v1/storage/servers | GET /api/v1/record | GET /api/v1/machines/server | POST /api/v1/storage/ID(servers)/path/refresh?path= {}"},
		{"bad/name", []string{"inventory", "create", "servers", "--no-wait"}, 2, "GET /api/v1/storage/servers | GET /api/v1/record"},
		{"bad/name", []string{"refresh", "servers:", "--no-wait"}, 2, "GET /api/v1/storage/servers | GET /api/v1/record"},

		{"far", []string{"machine", "show"}, 0, "GET /api/v1/machines/far | GET /api/v1/record"},
		{"far", []string{"machine", "edit", "-d", "far away"}, 0, `GET /api/v1/machines/far | GET /api/v1/record | PATCH /api/v1/machines/ID(far) {"description":"far away"}`},
		{"far", []string{"status"}, 0, `GET /api/v1/machines/far | GET /api/v1/record | GET /api/v1/storage?kind=filesystem | GET /api/v1/record?view=status&location={"id":"ID(far)","path":"CWD"}`},
	} {
		t.Setenv(machineVariable, step.variable)
		run := runAgainstOn(t, h, front, step.args...)
		if got := sentAs(t, listener, exchanges.take(), names); run.exit != step.exit || got != step.want {
			t.Errorf("VARVE_MACHINE=%q %s = %+v, sent %s; want exit %d, sent %s", step.variable, strings.Join(step.args, " "), run, got, step.exit, step.want)
		}
	}

	// A path this machine cannot hold is on none of its disks, so the record is
	// not read to learn whose it is.
	windowsPath := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		forwardEdited(w, r, forward, func(body []byte) []byte {
			return bytes.ReplaceAll(body, []byte(`"`+disks[1]+`"`), []byte(`"D:\\remote"`))
		})
	}
	elsewhere, _ := proxied(t, listener, windowsPath)
	logged, _ := proxied(t, elsewhere, exchanges.hook)
	t.Setenv(machineVariable, "")
	run := runAgainstOn(t, h, logged, "inventory", "create", "remote", "--no-wait")
	if got := sentAs(t, listener, exchanges.take(), names); run.exit != 1 || got != "GET /api/v1/storage/remote | POST /api/v1/storage/remote/inventories {} | GET /api/v1/machines/ID(far)" {
		t.Errorf("inventory create of a Filesystem at a path this machine cannot hold = %+v, sent %s", run, got)
	}

	// After a failed read of the record or of the machine, the command must not
	// run on another machine.
	t.Setenv(machineVariable, "server")
	for _, failed := range []string{"/api/v1/record", "/api/v1/machines/server"} {
		for _, args := range [][]string{{"inventory", "create", "servers", "--no-wait"}, {"refresh", "servers:", "--no-wait"}} {
			failing, _ := proxied(t, listener, failOnce(failed))
			logged, _ := proxied(t, failing, exchanges.hook)
			run := runAgainstOn(t, h, logged, args...)
			got := sentAs(t, listener, exchanges.take(), names)
			if run.exit != 1 || !strings.Contains(run.stderr, "try again") || !strings.HasSuffix(got, "GET "+failed) {
				t.Errorf("VARVE_MACHINE=server %s when GET %s fails = %+v, sent %s; want it to fail with nothing sent after", strings.Join(args, " "), failed, run, got)
			}
		}
	}
}

// runLocally runs the command line on the machine h over the server's record, as
// a command without an endpoint does, and traces its requests (-v).
func runLocally(t *testing.T, h host, server *httptest.Server, args ...string) (commandRun, []string) {
	t.Helper()
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		client, err := apiclient.Local(server.Config.Handler)
		return client, func() error { return nil }, err
	}
	t.Setenv("VARVE_ENDPOINT", "")
	var stdout, stderr bytes.Buffer
	exit := Run(t.Context(), newRoot(h, connect, connect, &stdout, &stderr, BuildInfo{}, Runners{}), append([]string{"-v"}, args...))
	var sent []string
	for _, line := range strings.Split(stderr.String(), "\n") {
		if request, ok := strings.CutPrefix(line, "verbose: "); ok && strings.Contains(request, "/api/v1/") {
			request, _, _ = strings.Cut(request, "?")
			sent = append(sent, anID.ReplaceAllString(request, "ID"))
		}
	}
	return commandRun{stdout.String(), stderr.String(), exit}, sent
}

// TestVarveMachineIgnoredWithoutAnEndpoint checks that, without an endpoint,
// commands ignore VARVE_MACHINE even when its value is malformed. Only storage
// add of a PATH reads it there.
func TestVarveMachineIgnoredWithoutAnEndpoint(t *testing.T) {
	disks, listener := newMachineRecord(t)
	// The server's disk minds case, also where the temporary folder's does not,
	// as on macOS.
	h := disksHost(disks)
	h.spellPath = func(_ context.Context, _, _, path string) string { return path }
	t.Setenv("TMPDIR", t.TempDir())
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"machine", "edit", "--slug", "server"},
		{"storage", "add", disks[0], "--slug", "servers"},
		{"register", "servers:lab", "--no-refresh"},
		{"machine", "add", "far"},
		{"storage", "add", disks[1], "--machine", "far", "--slug", "remote", "--write-marker"},
	} {
		if run, _ := runLocally(t, h, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	t.Chdir(lab)
	for _, test := range []struct {
		args  []string
		exit  int
		error string
	}{
		{args: []string{"machine", "show"}},
		{args: []string{"machine", "edit", "-d", "the server"}},
		{args: []string{"machine", "edit", "--slug", "server"}},
		{args: []string{"machine", "check"}},
		{args: []string{"machine", "list"}},
		{args: []string{"status"}},
		{args: []string{"show", lab}},
		{args: []string{"show", "file://" + filepath.ToSlash(lab)}},
		// LAB is another path than lab.
		{args: []string{"show", "servers:LAB"}, exit: 1, error: "error: servers:LAB is not registered\n"},
		{args: []string{"find", "servers:"}},
		{args: []string{"ls", "servers:"}},
		{args: []string{"refresh", "servers:lab"}},
		{args: []string{"refresh", "remote:x"}, exit: 1, error: "error: remote:x is not registered\n"},
		{args: []string{"relink", "server:" + lab + "/none", "server:" + lab + "/other"}, exit: 1, error: "error: servers:lab/none is not registered\n"},
		{args: []string{"storage", "write-marker", "remote"}, exit: 1, error: "error: remote is a disk of the machine far, not of the one this record is on\n"},
	} {
		command := strings.Join(test.args, " ")
		t.Setenv(machineVariable, "")
		unset, _ := runLocally(t, h, listener, test.args...)
		t.Setenv(machineVariable, "bad/name")
		bad, _ := runLocally(t, h, listener, test.args...)
		for name, run := range map[string]commandRun{"unset": unset, "bad/name": bad} {
			if run.exit != test.exit || test.error != "" && !strings.Contains(run.stderr, test.error) || test.error == "" && strings.Contains(run.stderr, "error:") {
				t.Errorf("%s with VARVE_MACHINE %s without an endpoint = %+v, want exit %d and %q", command, name, run, test.exit, test.error)
			}
		}
		if bad != unset {
			t.Errorf("VARVE_MACHINE=bad/name %s without an endpoint = %+v; want as unset, with the same requests: %+v", command, bad, unset)
		}
	}
}

// TestVarveMachineReadAnewEachRun checks that a second run of one root reads
// VARVE_MACHINE again.
func TestVarveMachineReadAnewEachRun(t *testing.T) {
	disks, listener := newMachineRecord(t)
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		client, err := apiclient.Local(listener.Config.Handler)
		return client, func() error { return nil }, err
	}
	t.Setenv("VARVE_ENDPOINT", "")
	var stdout, stderr bytes.Buffer
	root := New(connect, connect, &stdout, &stderr, BuildInfo{}, Runners{})
	args := []string{"storage", "add", disks[0], "--slug", "servers"}
	t.Setenv(machineVariable, "bad/name")
	if exit := Run(t.Context(), root, args); exit != exitUsage {
		t.Fatalf("VARVE_MACHINE=bad/name storage add = %d %s, want the mistake", exit, stderr.String())
	}
	t.Setenv(machineVariable, "")
	stderr.Reset()
	if exit := Run(t.Context(), root, args); exit != 0 {
		t.Errorf("storage add in the same root without the variable = %d %s, want it added", exit, stderr.String())
	}
}
