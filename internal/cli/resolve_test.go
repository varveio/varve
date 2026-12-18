// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// TestWindowsFilesystemRefusesMachinePath checks refusals for Windows paths after a Filesystem slug.
func TestWindowsFilesystemRefusesMachinePath(t *testing.T) {
	slug := "work"
	work := filesystemFixture(`D:\`, &slug)
	routes := filesystemRoutes(work)
	routes["GET /api/v1/storage/work"] = []standInAnswer{fixtureAnswer(http.StatusOK, work)}
	routes["GET /api/v1/storage/"+work.ID+"/path"] = []standInAnswer{refusal(http.StatusNotFound, "PATH_NOT_REGISTERED", "{}")}
	listener, _ := serveRoutes(t, routes)

	for tail, hint := range map[string]string{
		`D:\lab\atlas`:       `D:\lab\atlas`,
		`\lab\atlas`:         "D:\\lab\\atlas",
		`\\host\share\atlas`: `\\host\share\atlas`,
		"D:atlas":            "",
	} {
		t.Run(tail, func(t *testing.T) {
			word := "work:" + tail
			want := "error: " + word + " is not a path in work: after a Filesystem's slug the path is relative\n"
			if hint != "" {
				want += "  if you meant the machine's path: devbox:" + hint + "\n"
			}
			runAgainst(t, listener, "show", word).check(t, commandRun{exit: 1, stderr: want})
		})
	}
}

func TestRemoteNativeTargetRequiresAMapOrMarker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX mount")
	}
	disk := testtemp.NewDisk(t)
	root := disk.Path
	atlas := filepath.Join(root, "atlas")
	if err := os.Mkdir(atlas, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		relative, err := filepath.Rel(root, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: root, Path: relative, Mount: "test"}, err
	}))

	backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(t.TempDir()), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	slug := "work"
	created, err := backend.Service.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: root, Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)

	added := runAgainst(t, listener, "register", "work:atlas", "--no-refresh")
	if added.exit != 0 {
		t.Fatalf("register work:atlas = %+v", added)
	}
	explicit := runAgainst(t, listener, "show", "work:atlas")
	if explicit.exit != 0 || explicit.stdout == "" || explicit.stderr != "" {
		t.Fatalf("show work:atlas = %+v", explicit)
	}

	t.Setenv("VARVE_PATH_MAP", "")
	refused := commandRun{
		exit: 1,
		stderr: "error: " + atlas + " is a path on this machine, and nothing here says which Filesystem of the record it is in\n" +
			"  to name it in the record: SLUG:path\n" +
			"  to map it: VARVE_PATH_MAP=" + atlas + "=SLUG:path\n",
	}
	runAgainst(t, listener, "show", atlas).check(t, refused)
	operand := "file://" + disk.Address.Path
	runAgainst(t, listener, "show", operand+"/atlas").check(t, explicit)

	t.Setenv("VARVE_PATH_MAP", root+"=work:")
	runAgainst(t, listener, "show", atlas).check(t, explicit)

	t.Setenv("VARVE_PATH_MAP", "")
	marker := filepath.Join(root, localfs.MarkerName)
	content := []byte(created.Resource.ID().String() + "\n")
	decoy := filepath.Join(root, "decoy")
	if err := os.WriteFile(decoy, content, 0o644); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, decoy, marker)
	runAgainst(t, listener, "show", atlas).check(t, refused)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, content, 0o644); err != nil {
		t.Fatal(err)
	}
	runAgainst(t, listener, "show", atlas).check(t, explicit)
}

// TestShowPrintsKeyWithAtSign checks that the trace and error retain an @
// in the Bucket key.
func TestShowPrintsKeyWithAtSign(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	routes := lsRedactRoutes(nil, nil)
	routes["GET /api/v1/storage/"+id+"/path"] = []standInAnswer{refusal(http.StatusNotFound, "PATH_NOT_REGISTERED",
		`{"storage_id": "`+id+`", "path": "DEMO_TOKEN@part", "nearest_registered_path": ""}`)}
	server, stand := serveRoutes(t, routes)

	got := runAgainst(t, server, "-v", "show", "s3://fixture-bucket/DEMO_TOKEN@part")
	for _, line := range []string{
		"verbose: target s3://fixture-bucket/DEMO_TOKEN@part is sample:DEMO_TOKEN@part (" + id + ")\n",
		"verbose: GET /api/v1/storage/" + id + "/path?path=DEMO_TOKEN%40part\n",
		"error: sample:DEMO_TOKEN@part is not registered\n",
	} {
		if !strings.Contains(got.stderr, line) {
			t.Errorf("stderr = %q, want it to hold %q", got.stderr, line)
		}
	}
	if got.exit != 1 {
		t.Errorf("show = %+v, want exit 1", got)
	}
	// The key is not registered, so show asks whether it is an automatic
	// registration, whether its folder is registered, and for the root
	// that the refusal names.
	if sent := stand.queries("GET /api/v1/storage/" + id + "/path"); !slices.Equal(sent, []string{"path=DEMO_TOKEN%40part", "include_automatic=true&path=DEMO_TOKEN%40part", "path=DEMO_TOKEN%40part%2F", "path="}) {
		t.Errorf("sent queries %q, want the key exactly, as an automatic registration, its folder, then the root", sent)
	}
}

func TestFindFirmlinkRows(t *testing.T) {
	usePOSIXTargetGrammar(t)

	const (
		dataID  = "fs_d6jc2s8fctc5g3p2m7g0"
		mounted = "fs_d6jc2s8fctc5g3p2m7h0"
		word    = "file:///usr/local/a"
	)
	data := `{"id": "` + dataID + `", "slug": "data", "kind": "filesystem", "settings": {"path": "/System/Volumes/Data", "machine_id": "mch_d6jc2rofctc5g3p2m7f0",
		"boot_volume_group": {"firmlinks": [{"machine_path": "/usr/local", "filesystem_path": "usr/local"}]}}}`
	disk := `{"id": "` + mounted + `", "slug": "disk", "kind": "filesystem", "settings": {"path": "/System/Volumes/Data/usr/local", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	rows := `{"items": [{"storage_id": "` + mounted + `", "path": "a/why?\tnot", "registered_at": "2026-11-24T03:10:00.000000000Z"},
		{"storage_id": "` + dataID + `", "path": "usr/local/a/b", "registered_at": "2026-11-24T03:10:00.000000000Z"}], "total": 2, "next_cursor": null, "groups": {}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":             {ok(`{"own_machine": ` + standInMachine + `}`)},
		"GET /api/v1/storage":            {ok(`{"items": [` + data + `, ` + disk + `], "total": 2, "next_cursor": null}`)},
		"GET /api/v1/storage/" + mounted: {ok(disk)},
		"GET /api/v1/storage/" + dataID:  {ok(data)},
		"POST /api/v1/paths/query":       {ok(rows)},
	})

	for _, format := range []string{"table", "wide"} {
		got := runAgainst(t, server, "find", word, "-o", format)
		if got.exit != 0 {
			t.Errorf("find %s: exit %d, stderr %q", format, got.exit, got.stderr)
		}
		const diskPath = `disk:a/why?\u{9}not `
		if !strings.Contains(got.stdout, "\n"+diskPath) || !strings.Contains(got.stdout, "\ndata:usr/local/a/b ") {
			t.Errorf("find %s stdout = %q, want rows for %q and data:usr/local/a/b", format, got.stdout, diskPath)
		}
		const typeAs = `$'disk:a/why?\tnot'`
		if format == "wide" && formsToType && !strings.Contains(got.stdout, typeAs) {
			t.Errorf("find wide stdout = %q, want TYPE AS %q", got.stdout, typeAs)
		}
	}

	asJSON := runAgainst(t, server, "find", word, "-o", "json")
	if asJSON.exit != 0 || !strings.Contains(asJSON.stdout, `"path": "a/why?\tnot"`) {
		t.Errorf("find JSON: exit %d, stdout %q, want the exact stored path", asJSON.exit, asJSON.stdout)
	}
}

// TestTraceKeepsTypedWord checks that the trace prints the original
// spelling and the resolved address.
func TestTraceKeepsTypedWord(t *testing.T) {
	usePOSIXTargetGrammar(t)

	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	work := `{"id": "` + id + `", "slug": "work", "kind": "filesystem", "settings": {"path": "/work", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":  {ok(`{"own_machine": ` + standInMachine + `}`)},
		"GET /api/v1/storage": {ok(`{"items": [` + work + `], "total": 1, "next_cursor": null}`)},
		"GET /api/v1/storage/" + id + "/path": {refusal(http.StatusNotFound, "PATH_NOT_REGISTERED",
			`{"storage_id": "`+id+`", "path": "a", "nearest_registered_path": null}`)},
	})

	got := runAgainst(t, server, "-v", "show", "file:///work/p work:a/b?secret/../../../../work/a")
	line := "verbose: target file:///work/p work:a/b?secret/../../../../work/a is work:a (" + id + ")\n"
	if got.exit != 1 || !strings.Contains(got.stderr, line) {
		t.Errorf("show = %+v, want exit 1 and stderr holding %q", got, line)
	}
	if sent := stand.queries("GET /api/v1/storage/" + id + "/path"); len(sent) != 1 || sent[0] != "path=a" {
		t.Errorf("sent queries %q, want the placed path exactly", sent)
	}
}

// TestPlaceByPOSIXDepth: a file:// path read by this machine's POSIX
// grammar is placed in the Filesystem whose path holds it deepest by
// POSIX components, /\srv/share under /\srv, whichever is listed first.
func TestPlaceByPOSIXDepth(t *testing.T) {
	usePOSIXTargetGrammar(t)

	const parentID, id = "fs_d6jc2s8fctc5g3p2m7f8", "fs_d6jc2s8fctc5g3p2m7g0"
	parent := `{"id": "` + parentID + `", "slug": "parent", "kind": "filesystem", "settings": {"path": "/\\srv", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	work := `{"id": "` + id + `", "slug": "work", "kind": "filesystem", "settings": {"path": "/\\srv/share", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	const sent = `public/a/long_public_looking_component\..`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":  {ok(`{"own_machine": ` + standInMachine + `}`)},
		"GET /api/v1/storage": {ok(`{"items": [` + parent + `, ` + work + `], "total": 2, "next_cursor": null}`)},
		"GET /api/v1/storage/" + id + "/path": {refusal(http.StatusNotFound, "PATH_NOT_REGISTERED",
			`{"storage_id": "`+id+`", "path": `+strconv.Quote(sent)+`, "nearest_registered_path": null}`)},
	})

	got := runAgainst(t, server, "-v", "show", `file:///\srv/share/public/a/long_public_looking_component\..`)
	trace := "verbose: target file:///\\srv/share/public/a/long_public_looking_component\\.. is work:public/a/long_public_looking_component\\.. (" + id + ")\n"
	if got.exit != 1 || !strings.Contains(got.stderr, trace) {
		t.Errorf("show = %+v, want exit 1, the trace %q", got, trace)
	}
	if queries := stand.queries("GET /api/v1/storage/" + id + "/path"); len(queries) != 1 || queries[0] != (url.Values{"path": {sent}}).Encode() {
		t.Errorf("sent queries %q, want the path in work exactly", queries)
	}
}

// TestPlacePlainPathByHostGrammar: a plain path on this machine read by
// the POSIX grammar keeps a \ as part of a name when it is placed, under
// a Filesystem whose path has the shape of a Windows share.
func TestPlacePlainPathByHostGrammar(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	work := `{"id": "` + id + `", "slug": "work", "kind": "filesystem", "settings": {"path": "/\\srv/share", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":  {ok(`{"own_machine": ` + standInMachine + `}`)},
		"GET /api/v1/storage": {ok(`{"items": [` + work + `], "total": 1, "next_cursor": null}`)},
	})
	client, err := apiclient.Remote(server.URL+"/api/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := session{app: &app{}, command: commandAt(t, "show", nil), client: client,
		storages: map[string]apiv1.Storage{}, machines: map[string]apiv1.Machine{}}

	typed, err := grammar{}.read(`/\srv/share/public/a\b`)
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.resolve(t.Context(), typed)
	if err != nil || string(target.storage.ID) != id || target.path != `public/a\b` {
		t.Errorf("resolve = %+v, %v; want %s and the path public/a\\b", target, err, id)
	}
}
