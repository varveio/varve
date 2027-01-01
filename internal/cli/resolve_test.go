// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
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
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/testtemp"
)

// TestWindowsFilesystemRefusesMachinePath checks refusals for Windows paths after a Filesystem slug.
func TestWindowsFilesystemRefusesMachinePath(t *testing.T) {
	slug := "work"
	work := filesystemFixture(`D:\`, &slug)
	routes := filesystemRoutes(t, work)
	routes["GET /api/v1/storage/work"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, work)}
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

// TestRemoteNativeTargetRequiresAMapOrMarker checks how a path on this
// machine is placed through an endpoint, whose server's disk is not this
// machine's (api/v1/spec/cli/targets-local.md): only by the path map, or
// by the marker at the top of its mount on this disk that names a
// Filesystem of the record, never by a marker that is a symbolic link.
// A file:// URI names the path on the record's own machine and is placed
// among its Filesystems.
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
	h := thisHost()
	h.locateMount = func(_ context.Context, directory string) (mounts.Location, error) {
		relative, err := filepath.Rel(root, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: root, Path: relative, Mount: "test"}, err
	}

	slug := "work"
	work := filesystemFixture(root, &slug)
	routes := filesystemRoutes(t, work)
	routes["GET /api/v1/storage/work"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, work)}
	routes["GET /api/v1/storage/"+work.ID+"/path"] = []standInAnswer{ok(`{"storage_id": "` + work.ID + `", "path": "atlas", "registered_at": "2026-11-24T03:10:00.000000000Z"}`)}
	listener, _ := serveRoutes(t, routes)

	explicit := commandRun{stdout: "Path:           work:atlas\nRegistered:     2026-11-24 03:10 UTC\nPath measured:  never\n"}
	runAgainstOn(t, h, listener, "show", "work:atlas").check(t, explicit)

	t.Setenv("VARVE_PATH_MAP", "")
	refused := commandRun{
		exit: 1,
		stderr: "error: " + atlas + " is a path on this machine, and nothing here says which Filesystem of the record it is in\n" +
			"  to name it in the record: SLUG:path\n" +
			"  to map it: VARVE_PATH_MAP=" + atlas + "=SLUG:path\n" +
			"  to name the machine this command runs on: VARVE_MACHINE=SLUG\n",
	}
	runAgainstOn(t, h, listener, "show", atlas).check(t, refused)
	runAgainstOn(t, h, listener, "show", "file://"+disk.Address.Path+"/atlas").check(t, explicit)

	t.Setenv("VARVE_PATH_MAP", root+"=work:")
	runAgainstOn(t, h, listener, "show", atlas).check(t, explicit)

	t.Setenv("VARVE_PATH_MAP", "")
	marker := filepath.Join(root, localfs.MarkerName)
	content := []byte(work.ID + "\n")
	decoy := filepath.Join(root, "decoy")
	if err := os.WriteFile(decoy, content, 0o644); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, decoy, marker)
	runAgainstOn(t, h, listener, "show", atlas).check(t, refused)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, content, 0o644); err != nil {
		t.Fatal(err)
	}
	runAgainstOn(t, h, listener, "show", atlas).check(t, explicit)
}

// TestTraceNamesTheTypedWord checks the trace of a TARGET under -v: the
// word as an error prints it, then the target it resolves to and its storage's
// ID, and that the path in that storage, or the address, is asked for exactly.
// A file:// path is placed in the Filesystem that holds it deepest by POSIX
// components on this machine's POSIX grammar, whichever is listed first, and a
// Bucket key keeps an @.
func TestTraceNamesTheTypedWord(t *testing.T) {
	filesystem := func(id, slug, path string) string {
		return `{"id": "` + id + `", "slug": "` + slug + `", "kind": "filesystem", "filesystem": {"path": ` + strconv.Quote(path) + `, "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	}
	filesystems := func(items ...string) map[string][]standInAnswer {
		return map[string][]standInAnswer{
			"GET /api/v1/record":  {ok(`{"own_machine": ` + standInMachine + `}`)},
			"GET /api/v1/storage": {ok(`{"items": [` + strings.Join(items, ", ") + `], "total": ` + strconv.Itoa(len(items)) + `, "next_cursor": null}`)},
		}
	}
	notRegistered := func(id, path, nearest string) []standInAnswer {
		return []standInAnswer{refusal(http.StatusNotFound, "PATH_NOT_REGISTERED", `{"storage_id": "`+id+`", "path": `+strconv.Quote(path)+`, "nearest_registered_path": `+nearest+`}`)}
	}
	const (
		workID   = "fs_d6jc2s8fctc5g3p2m7g0"
		parentID = "fs_d6jc2s8fctc5g3p2m7f8"
		bucketID = "bk_d6jc2u0fctc5g3p2m7hg"
		inShare  = `public/a/long_public_looking_component\..`
	)
	withPath := func(routes map[string][]standInAnswer, route string, answers []standInAnswer) map[string][]standInAnswer {
		routes[route] = answers
		return routes
	}

	for _, c := range []struct {
		name   string
		routes map[string][]standInAnswer
		args   []string // show when empty
		word   string
		// lines are lines stderr holds: the trace, the request and the
		// refusal. None holds PRIVATE.
		lines []string
		// route and queries are the path the command asked for.
		route   string
		queries []string
	}{
		{name: "a file URI with a word that looks like a path",
			routes: withPath(filesystems(filesystem(workID, "work", "/work")), "GET /api/v1/storage/"+workID+"/path", notRegistered(workID, "a", "null")),
			word:   "file:///work/p work:a/b?secret/../../../../work/a",
			lines:  []string{"verbose: target file:///work/p work:a/b?secret/../../../../work/a is work:a (" + workID + ")\n"},
			route:  "GET /api/v1/storage/" + workID + "/path", queries: []string{"path=a"}},
		{name: "placed by POSIX depth",
			routes: withPath(filesystems(filesystem(parentID, "parent", `/\srv`), filesystem(workID, "work", `/\srv/share`)), "GET /api/v1/storage/"+workID+"/path", notRegistered(workID, inShare, "null")),
			word:   `file:///\srv/share/` + inShare,
			lines:  []string{`verbose: target file:///\srv/share/` + inShare + ` is work:` + inShare + ` (` + workID + ")\n"},
			route:  "GET /api/v1/storage/" + workID + "/path", queries: []string{(url.Values{"path": {inShare}}).Encode()}},
		{name: "a Bucket key with an @",
			routes: withPath(lsRedactRoutes(nil, nil), "GET /api/v1/storage/"+bucketID+"/path", notRegistered(bucketID, "DEMO_TOKEN@part", `""`)),
			word:   "s3://fixture-bucket/DEMO_TOKEN@part",
			lines: []string{
				"verbose: target s3://fixture-bucket/DEMO_TOKEN@part is sample:DEMO_TOKEN@part (" + bucketID + ")\n",
				"verbose: GET /api/v1/storage/" + bucketID + "/path?path=DEMO_TOKEN%40part\n",
				"error: sample:DEMO_TOKEN@part is not registered\n",
			},
			// The key is not registered, so show asks whether it is an
			// automatic registration, whether its folder is registered,
			// and for the root that the refusal names.
			route:   "GET /api/v1/storage/" + bucketID + "/path",
			queries: []string{"path=DEMO_TOKEN%40part", "include_automatic=true&path=DEMO_TOKEN%40part", "path=DEMO_TOKEN%40part%2F", "path="}},
		{name: "a public Bucket's address that may hold a credential",
			routes: withPath(filesystems(), "GET /api/v1/public-bucket/usage", []standInAnswer{refusal(http.StatusBadRequest, "INVALID_REQUEST", `{"field": "uri"}`)}),
			args:   []string{"du", "--anonymous"},
			word:   "s3:///KEY:PRIVATE@bucket/a",
			lines: []string{
				"verbose: target s3:///[redacted]@bucket/a is s3:///[redacted]@bucket/a\n",
				"verbose: GET /api/v1/public-bucket/usage?uri=s3%3A%2F%2F%2F[redacted]%40bucket%2Fa&depth=1\n",
			},
			route: "GET /api/v1/public-bucket/usage", queries: []string{"uri=s3%3A%2F%2F%2FKEY%3APRIVATE%40bucket%2Fa&depth=1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, stand := serveRoutes(t, c.routes)
			args := c.args
			if args == nil {
				args = []string{"show"}
			}
			got := runAgainstOn(t, posixHost(), server, append(args, "-v", c.word)...)
			if got.exit != 1 || strings.Contains(got.stderr, "PRIVATE") {
				t.Errorf("%q = %+v, want exit 1 and no PRIVATE", args, got)
			}
			for _, line := range c.lines {
				if !strings.Contains(got.stderr, line) {
					t.Errorf("stderr = %q, want it to hold %q", got.stderr, line)
				}
			}
			if sent := stand.queries(c.route); !slices.Equal(sent, c.queries) {
				t.Errorf("sent queries %q, want %q", sent, c.queries)
			}
		})
	}
}

func TestFindFirmlinkRows(t *testing.T) {
	const (
		dataID  = "fs_d6jc2s8fctc5g3p2m7g0"
		mounted = "fs_d6jc2s8fctc5g3p2m7h0"
		word    = "file:///usr/local/a"
	)
	data := `{"id": "` + dataID + `", "slug": "data", "kind": "filesystem", "filesystem": {"path": "/System/Volumes/Data", "machine_id": "mch_d6jc2rofctc5g3p2m7f0",
		"boot_volume_group": {"firmlinks": [{"machine_path": "/usr/local", "filesystem_path": "usr/local"}]}}}`
	disk := `{"id": "` + mounted + `", "slug": "disk", "kind": "filesystem", "filesystem": {"path": "/System/Volumes/Data/usr/local", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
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
		got := runAgainstOn(t, posixHost(), server, "find", word, "-o", format)
		if got.exit != 0 {
			t.Errorf("find %s: exit %d, stderr %q", format, got.exit, got.stderr)
		}
		const diskPath = `disk:a/why?\u{9}not `
		if !strings.Contains(got.stdout, "\n"+diskPath) || !strings.Contains(got.stdout, "\ndata:usr/local/a/b ") {
			t.Errorf("find %s stdout = %q, want rows for %q and data:usr/local/a/b", format, got.stdout, diskPath)
		}
		const typeAs = `$'disk:a/why?\tnot'`
		if format == "wide" && !strings.Contains(got.stdout, typeAs) {
			t.Errorf("find wide stdout = %q, want TYPE AS %q", got.stdout, typeAs)
		}
	}

	asJSON := runAgainstOn(t, posixHost(), server, "find", word, "-o", "json")
	if asJSON.exit != 0 || !strings.Contains(asJSON.stdout, `"path": "a/why?\tnot"`) {
		t.Errorf("find JSON: exit %d, stdout %q, want the exact stored path", asJSON.exit, asJSON.stdout)
	}
}

// TestPlacePlainPathByHostGrammar: a plain path on this machine read by
// the POSIX grammar keeps a \ as part of a name when it is placed, under
// a Filesystem whose path has the shape of a Windows share.
func TestPlacePlainPathByHostGrammar(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	work := `{"id": "` + id + `", "slug": "work", "kind": "filesystem", "filesystem": {"path": "/\\srv/share", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":  {ok(`{"own_machine": ` + standInMachine + `}`)},
		"GET /api/v1/storage": {ok(`{"items": [` + work + `], "total": 1, "next_cursor": null}`)},
	})
	client, err := apiclient.Remote(server.URL+"/api/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := session{app: &app{host: thisHost()}, command: commandAt(t, "show", nil), client: client,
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

// TestUnderWindowsMachine checks containment of a machine's paths as
// placing does it, from any host: the path of a target spelled as
// cleanMachinePath leaves it, then compared with a mount as that mount's
// machine spells paths. On Windows the volume is compared without case,
// the rest by whole components, and what follows is joined by "/"; a ..
// never leaves the share.
func TestUnderWindowsMachine(t *testing.T) {
	for _, c := range []struct{ base, path, rest string }{
		{`C:\work`, `c:\work\a\b`, "a/b"},
		{`C:\`, `C:\a`, "a"},
		{`\\Server\Share`, `\\server\share\x\y`, "x/y"},
		{`\\Server\Share\`, "//server/share/child", "child"},
		{"/mnt/work", "/mnt/work/a", "a"},
		{"/mnt/work", "//mnt/work/a", "a"},
		{`\\Server\Share\`, "//server/share/../other/child", "other/child"},
	} {
		if rest, ok := placeUnder(c.base, cleanMachinePath(c.path)); !ok || rest != c.rest {
			t.Errorf("placeUnder(%q, %q) = %q, %v; want %q", c.base, c.path, rest, ok, c.rest)
		}
	}
	for _, c := range [][2]string{{`C:\work`, `C:\workshop`}, {`C:\work`, `D:\work\a`}, {`\\a\b`, `\\a\c\d`}, {"/mnt", `C:\mnt`}, {"/", `C:\x`}, {`\\a\b`, "//a"}, {`\\Server\Other\`, "//server/share/../other/child"}} {
		if rest, ok := placeUnder(c[0], cleanMachinePath(c[1])); ok {
			t.Errorf("placeUnder(%q, %q) = %q, want not under", c[0], c[1], rest)
		}
	}
}

// TestRefusedTargetNamesItsOtherSpelling checks the step a refused TARGET
// gets where its word could have meant something else
// (api/v1/spec/cli/targets-forms.md#suggest-the-other-spelling-after-a-refusal):
// the command with the colon for a bare word that is a storage's slug or ID and names nothing here, without a
// server and through one, and the command with ./ for HEAD:REST whose
// HEAD names nothing while an entry here has the whole word as its name.
// The sentence, the steps before it and the exit code are those of the
// refusal without the step.
func TestRefusedTargetNamesItsOtherSpelling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture names a folder with a colon")
	}
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"taken", "run:1", "run:1/nested"} {
		if err := os.Mkdir(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	h := thisHost()
	h.locateMount = func(_ context.Context, directory string) (mounts.Location, error) {
		relative, err := filepath.Rel(root, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: root, Path: filepath.ToSlash(relative), Mount: "test"}, err
	}

	const archiveID = "bk_d6jc2u0fctc5g3p2m7hg"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":               {ok(`{"own_machine": null}`)},
		"GET /api/v1/storage":              {ok(`{"items": [], "total": 0, "next_cursor": null}`)},
		"GET /api/v1/storage/archive":      {ok(standInArchive)},
		"GET /api/v1/storage/" + archiveID: {ok(standInArchive)},
		"GET /api/v1/storage/taken":        {ok(`{"id": "bk_d6jc2u0fctc5g3p2m7j0", "slug": "taken", "kind": "bucket", "reader": "server"}`)},
		"GET /api/v1/storage/run":          {refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage": "run"}`)},
		"GET /api/v1/storage/nosuch":       {refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage": "nosuch"}`)},
		"GET /api/v1/storage/nope":         {refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage": "nope"}`)},
		"GET /api/v1/machines/run":         {refusal(http.StatusNotFound, "MACHINE_NOT_FOUND", `{"machine": "run"}`)},
		"GET /api/v1/machines/nope":        {refusal(http.StatusNotFound, "MACHINE_NOT_FOUND", `{"machine": "nope"}`)},
	})

	const disks = "  to see this machine's disks: varve machine mounts\n"
	const recorded = "  to see what is recorded: varve storage list\n"
	notInFilesystem := func(word string) string {
		return "error: " + filepath.Join(root, word) + " is not in a Filesystem of this record\n"
	}
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"a bare slug", []string{"du", "archive"},
			notInFilesystem("archive") + disks + "  to read the storage archive: varve du archive:\n"},
		{"a bare slug with flags, kept by their long names", []string{"edit", "archive", "-d", "two words", "--tag", "a=b", "--no-refresh"},
			notInFilesystem("archive") + disks + "  to read the storage archive: varve edit --description 'two words' --no-refresh --tag a=b archive:\n"},
		{"a bare ID", []string{"show", archiveID},
			notInFilesystem(archiveID) + disks + "  to read the storage " + archiveID + ": varve show " + archiveID + ":\n"},
		{"a bare word that is no storage", []string{"show", "nosuch"},
			notInFilesystem("nosuch") + disks},
		{"a bare slug that names a folder here: the path wins, and nothing is added", []string{"show", "taken"},
			notInFilesystem("taken") + "  to add its disk: varve storage add " + filepath.Join(root, "taken") + "\n"},
		{"an unplaced bare slug as the relink source", []string{"relink", "archive", "archive:moved"},
			notInFilesystem("archive") + disks},
		{"an unplaced bare slug as the relink destination", []string{"relink", "archive:old", "archive"},
			notInFilesystem("archive") + disks},
		{"a bare slug with a flag value that prints redacted: no command is repeated",
			[]string{"edit", "archive", "-d", "s3://user:SECRET@example-archive/x", "--no-refresh"},
			notInFilesystem("archive") + disks},
		{"a name with a colon that is here", []string{"show", "run:1"},
			"error: no machine, Filesystem or Bucket is called \"run\"\n" + recorded + "  to name the file here: varve show ./run:1\n"},
		{"a nested entry under a name with a colon", []string{"show", "run:1/nested"},
			"error: no machine, Filesystem or Bucket is called \"run\"\n" + recorded + "  to name the file here: varve show ./run:1/nested\n"},
		{"a missing entry under a name with a colon", []string{"show", "run:1/missing"},
			"error: no machine, Filesystem or Bucket is called \"run\"\n" + recorded},
		{"a name with a colon that is not here", []string{"show", "nope:1"},
			"error: no machine, Filesystem or Bucket is called \"nope\"\n" + recorded},
	}
	for _, c := range cases {
		got := runLocal(t, h, server, c.args...)
		if got.exit != 1 || got.stdout != "" || got.stderr != c.want {
			t.Errorf("%s: %+v, want exit 1 and stderr %q", c.name, got, c.want)
		}
	}

	unplaced := func(word string) string {
		path := filepath.Join(root, word)
		return "error: " + path + " is a path on this machine, and nothing here says which Filesystem of the record it is in\n" +
			"  to name it in the record: SLUG:path\n" +
			"  to map it: VARVE_PATH_MAP=" + path + "=SLUG:path\n" +
			"  to name the machine this command runs on: VARVE_MACHINE=SLUG\n"
	}
	served := []struct {
		name string
		args []string
		want string
	}{
		{"a bare slug through a server", []string{"du", "archive", "-d", "1"},
			unplaced("archive") + "  to read the storage archive: varve du --depth 1 archive:\n"},
		{"a bare word that is no storage through a server", []string{"du", "nosuch"},
			unplaced("nosuch")},
		{"a bare slug that names a folder here through a server", []string{"du", "taken"},
			unplaced("taken")},
	}
	for _, c := range served {
		got := runAgainstOn(t, h, server, c.args...)
		if got.exit != 1 || got.stdout != "" || got.stderr != c.want {
			t.Errorf("%s: %+v, want exit 1 and stderr %q", c.name, got, c.want)
		}
	}
}

// TestRefusalAfterPlacingNamesTheStorage checks the step with the colon
// where the working directory is inside a Filesystem of the record, so
// that a bare word is placed in it and the refusal is of the path, by
// the command's operation or by the command line after it
// (api/v1/spec/cli/targets-forms.md#suggest-the-other-spelling-after-a-refusal):
// the refusal keeps its sentence, its steps and its exit code, and has the step after them, without a
// server and through one.
func TestRefusalAfterPlacingNamesTheStorage(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "taken"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	h := thisHost()
	h.locateMount = func(_ context.Context, directory string) (mounts.Location, error) {
		relative, err := filepath.Rel(root, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: root, Path: filepath.ToSlash(relative), Mount: "test"}, err
	}

	// The record holds the Filesystem work, the working directory, and
	// the Buckets audit and taken, each with its root registered.
	const takenID = "bk_d6jc2u0fctc5g3p2m7j0"
	slug := "work"
	work := filesystemFixture(root, &slug)
	audit := `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "audit", "kind": "bucket", "reader": "server"}`
	taken := `{"id": "` + takenID + `", "slug": "taken", "kind": "bucket", "reader": "server"}`
	notRegisteredIn := func(id, path string) standInAnswer {
		return refusal(http.StatusNotFound, "PATH_NOT_REGISTERED", `{"storage_id": "`+id+`", "path": "`+path+`", "nearest_registered_path": ""}`)
	}
	rootOf := func(id string) standInAnswer {
		return ok(`{"storage_id": "` + id + `", "path": "", "registered_at": "2026-11-24T03:10:00.000000000Z"}`)
	}
	missing := refusal(http.StatusBadRequest, "INVALID_PATH", `{"path": "missing"}`)
	missing.body = strings.Replace(missing.body, "the server's own words", "selected path is missing from the Filesystem", 1)
	serve := func(answers map[string][]standInAnswer) *httptest.Server {
		routes := filesystemRoutes(t, work)
		routes["GET /api/v1/storage/work"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, work)}
		routes["GET /api/v1/storage/audit"] = []standInAnswer{ok(audit)}
		routes["GET /api/v1/storage/taken"] = []standInAnswer{ok(taken)}
		routes["GET /api/v1/storage/"+takenID] = []standInAnswer{ok(taken)}
		for _, name := range []string{"nosuch", "nostorage"} {
			routes["GET /api/v1/storage/"+name] = []standInAnswer{refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage": "`+name+`"}`)}
			routes["GET /api/v1/machines/"+name] = []standInAnswer{refusal(http.StatusNotFound, "MACHINE_NOT_FOUND", `{"machine": "`+name+`"}`)}
		}
		for route, answer := range answers {
			routes[route] = answer
		}
		server, _ := serveRoutes(t, routes)
		return server
	}
	workPath := "GET /api/v1/storage/" + work.ID + "/path"
	notInWork := func(path string) map[string][]standInAnswer {
		return map[string][]standInAnswer{workPath: {notRegisteredIn(work.ID, path), rootOf(work.ID)}}
	}

	notRegistered := func(word string) string {
		return "error: work:" + word + " is not registered\n" +
			"  nearest registered path: work:\n" +
			"  to register it: varve register work:" + word + "\n"
	}
	const missingFolder = "error: no such path on disk: work:audit\n  to see what is there: varve ls work:\n"
	cases := []struct {
		name    string
		args    []string
		answers map[string][]standInAnswer
		want    string
	}{
		{"a bare slug the operation answers as not registered", []string{"show", "audit"}, notInWork("audit"),
			notRegistered("audit") + "  to read the storage audit: varve show audit:\n"},
		{"a missing folder in a live Filesystem, flags kept", []string{"du", "audit", "-d", "1"},
			map[string][]standInAnswer{"GET /api/v1/storage/" + work.ID + "/usage": {ok(`{"storage_id": "` + work.ID + `", "path": "audit", "kind": null, "inventory_id": null,
				"observed_at": "2026-11-24T03:10:00.000000000Z", "coverage": "full", "subtree": {"file_count": 0, "size_bytes": 0, "allocated_bytes": 0}, "children": [], "classes": [], "registered": []}`)}},
			missingFolder + "  to read the storage audit: varve du --depth 1 audit:\n"},
		{"ls names the missing path and its parent", []string{"ls", "./missing"},
			map[string][]standInAnswer{"GET /api/v1/storage/" + work.ID + "/entries": {missing}},
			"error: no such path on disk: work:missing\n  to see what is there: varve ls work:\n"},
		{"ls --live lists the parent live too", []string{"ls", "./missing", "--live"},
			map[string][]standInAnswer{"GET /api/v1/storage/" + work.ID + "/entries": {missing}},
			"error: no such path on disk: work:missing\n  to see what is there: varve ls --live work:\n"},
		{"summary names the missing path and its parent", []string{"patterns", "./missing"},
			map[string][]standInAnswer{"GET /api/v1/storage/" + work.ID + "/path-patterns": {missing}},
			"error: no such path on disk: work:missing\n  to see what is there: varve ls work:\n"},
		{"the same bare slug twice would change the relink source", []string{"relink", "audit", "audit"},
			map[string][]standInAnswer{"POST /api/v1/storage/" + work.ID + "/path/relink": {notRegisteredIn(work.ID, "audit")}, workPath: {rootOf(work.ID)}},
			notRegistered("audit")},
		{"a placed bare slug as the relink source", []string{"relink", "work", "work:moved"},
			map[string][]standInAnswer{"POST /api/v1/storage/" + work.ID + "/path/relink": {notRegisteredIn(work.ID, "work")}, workPath: {rootOf(work.ID)}},
			notRegistered("work")},
		{"a bare slug placed before a target that is refused: no step for it", []string{"relink", "audit", "nosuch:x"}, nil,
			"error: no machine, Filesystem or Bucket is called \"nosuch\"\n  to see what is recorded: varve storage list\n"},
		{"a bare slug that names a folder here: the path wins, and nothing is added", []string{"show", "taken"}, notInWork("taken"),
			notRegistered("taken")},
		{"a bare word that is no storage", []string{"show", "nosuch"}, notInWork("nosuch"),
			notRegistered("nosuch")},
		{"a path with a slash", []string{"show", "./audit"}, notInWork("audit"),
			notRegistered("audit")},
	}
	for _, c := range cases {
		got := runLocal(t, h, serve(c.answers), c.args...)
		if got.exit != 1 || got.stdout != "" || got.stderr != c.want {
			t.Errorf("%s: %+v, want exit 1 and stderr %q", c.name, got, c.want)
		}
	}

	for _, c := range []struct {
		mapping string
		word    string
		answers map[string][]standInAnswer
		want    string
	}{
		{"work:", "audit", notInWork("audit"), notRegistered("audit") + "  to read the storage audit: varve show audit:\n"},
		{"taken:", "audit", map[string][]standInAnswer{"GET /api/v1/storage/" + takenID + "/path": {notRegisteredIn(takenID, "audit"), notRegisteredIn(takenID, "audit/"), rootOf(takenID)}},
			"error: taken:audit is not registered\n  nearest registered path: taken:\n  to register it: varve register taken:audit\n"},
		{"nostorage:", "audit", nil, "error: no machine, Filesystem or Bucket is called \"nostorage\"\n  to see what is recorded: varve storage list\n  to read the storage audit: varve show audit:\n"},
		{"nostorage:", "taken", nil, "error: no machine, Filesystem or Bucket is called \"nostorage\"\n  to see what is recorded: varve storage list\n"},
	} {
		t.Setenv("VARVE_PATH_MAP", root+"="+c.mapping)
		got := runAgainstOn(t, h, serve(c.answers), "show", c.word)
		if got.exit != 1 || got.stdout != "" || got.stderr != c.want {
			t.Errorf("show %s mapped to %q: %+v, want exit 1 and stderr %q", c.word, c.mapping, got, c.want)
		}
	}
}

// TestPendingAliasNeverMatchesUnrelatedEndpoint proves that a pending alias URI
// (r2://logs or bare b2://logs) never wildcard-matches an unrelated recorded
// S3-compatible Bucket (such as MinIO at https://minio.example) for either
// normal commands or --anonymous reads, and only matches a recorded Bucket
// whose endpoint equals the alias's verified resolved endpoint.
func TestPendingAliasNeverMatchesUnrelatedEndpoint(t *testing.T) {
	const (
		accountID  = "0123456789abcdef0123456789abcdef"
		r2Endpoint = "https://" + accountID + ".r2.cloudflarestorage.com"
		minioID    = "bk_d6jc2u0fctc5g3p2m7hg"
		r2ID       = "bk_d6jc2u0fctc5g3p2m7j0"
		minioBkt   = `{"id":"` + minioID + `","slug":"minio-logs","kind":"bucket","reader":"server","protocol":"s3","uri":"s3://logs","live_listing":true,"options":{"endpoint_url":"https://minio.example","region":"us-east-1","path_style":true}}`
		r2Bkt      = `{"id":"` + r2ID + `","slug":"r2-logs","kind":"bucket","reader":"server","protocol":"s3","uri":"s3://logs","live_listing":true,"options":{"endpoint_url":"` + r2Endpoint + `","region":"auto","path_style":true}}`
	)

	t.Run("recorded MinIO only", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			env      map[string]string
			args     []string
			wantCode apierr.Code
		}{
			{"du r2 anonymous", nil, []string{"du", "r2://logs", "--anonymous"}, apierr.CodeInvalidRequest},
			{"du r2 anonymous even with account id", map[string]string{"CLOUDFLARE_ACCOUNT_ID": accountID}, []string{"du", "r2://logs", "--anonymous"}, apierr.CodeInvalidRequest},
			{"du bare b2 anonymous", nil, []string{"du", "b2://logs", "--anonymous"}, apierr.CodeInvalidRequest},
			{"du r2 without env", nil, []string{"du", "r2://logs"}, apierr.CodeInvalidRequest},
			{"du r2 with account id mismatching MinIO", map[string]string{"CLOUDFLARE_ACCOUNT_ID": accountID}, []string{"du", "r2://logs"}, apierr.CodeStorageNotFound},
			{"refresh r2 without env", nil, []string{"refresh", "r2://logs"}, apierr.CodeInvalidRequest},
			{"refresh r2 with account id mismatching MinIO", map[string]string{"CLOUDFLARE_ACCOUNT_ID": accountID}, []string{"refresh", "r2://logs"}, apierr.CodeStorageNotFound},
			{"du bare b2 without credentials", nil, []string{"du", "b2://logs"}, apierr.CodeStorageUnreachable},
		} {
			t.Run(tc.name, func(t *testing.T) {
				isolateAliasDiscoveryEnv(t, tc.env)
				server, requests := serveRoutes(t, map[string][]standInAnswer{
					"GET /api/v1/storage": {ok(`{"items":[` + minioBkt + `],"next_cursor":null,"total":1}`)},
				})
				got := runAgainst(t, server, append(tc.args, "-o", "json")...)
				if got.exit != exitFailure {
					t.Fatalf("%v exit = %d, want %d; stdout=%q stderr=%q", tc.args, got.exit, exitFailure, got.stdout, got.stderr)
				}
				var envelope struct {
					Error struct {
						Code apierr.Code `json:"code"`
					} `json:"error"`
				}
				if err := json.Unmarshal([]byte(got.stderr), &envelope); err != nil || envelope.Error.Code != tc.wantCode {
					t.Fatalf("%v error = %q (parse %v), want code %q", tc.args, got.stderr, err, tc.wantCode)
				}
				requests.mu.Lock()
				defer requests.mu.Unlock()
				for _, sent := range requests.sent {
					if strings.Contains(sent.route, minioID) {
						t.Fatalf("%v matched unrelated MinIO bucket %s via %s", tc.args, minioID, sent.route)
					}
				}
			})
		}
	})

	t.Run("r2 matches only the recorded R2 bucket at its verified endpoint", func(t *testing.T) {
		isolateAliasDiscoveryEnv(t, map[string]string{"CLOUDFLARE_ACCOUNT_ID": accountID})
		server, requests := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage":                   {ok(`{"items":[` + minioBkt + `,` + r2Bkt + `],"next_cursor":null,"total":2}`)},
			"GET /api/v1/storage/" + r2ID + "/path": {ok(`{"storage_id":"` + r2ID + `","path":"logs/","registration_method":"manual","registered_at":"2026-11-24T03:10:00Z","updated_at":"2026-11-24T03:10:00Z","tags":{},"effective_tags":{},"attributes":{}}`)},
		})
		got := runAgainst(t, server, "show", "r2://logs/logs/")
		if got.exit != 0 {
			t.Fatalf("show r2://logs/logs/ failed: exit %d, stdout=%q, stderr=%q", got.exit, got.stdout, got.stderr)
		}
		requests.mu.Lock()
		defer requests.mu.Unlock()
		for _, sent := range requests.sent {
			if strings.Contains(sent.route, minioID) {
				t.Fatalf("r2://logs matched unrelated MinIO bucket %s", minioID)
			}
		}
	})

	t.Run("recorded b2 region mismatch reports recorded region specifically", func(t *testing.T) {
		const b2ID = "bk_d6jc2u0fctc5g3p2m7k0"
		const b2Bkt = `{"id":"` + b2ID + `","slug":"b2-logs","kind":"bucket","reader":"server","protocol":"s3","uri":"s3://logs","live_listing":true,"options":{"endpoint_url":"https://s3.us-east-005.backblazeb2.com","region":"auto","path_style":true}}`
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage": {ok(`{"items":[` + b2Bkt + `],"next_cursor":null,"total":1}`)},
		})
		got := runAgainst(t, server, "du", "b2://logs", "--anonymous", "--s3-region", "us-east-005")
		if got.exit != exitUsage || !strings.Contains(got.stderr, `--s3-region "us-east-005" does not match the recorded Bucket's region "auto"`) {
			t.Fatalf("recorded b2 region mismatch = exit %d stderr %q", got.exit, got.stderr)
		}
	})
}

// TestLegacyAliasSlugTargetStillResolves verifies api/v1/spec/cli/stability.md:
// reserving alias schemes for new slugs does not prevent an existing storage
// whose slug is "r2" from resolving via r2: or r2:prefix/.
func TestLegacyAliasSlugTargetStillResolves(t *testing.T) {
	const legacyID = "bk_d6jc2u0fctc5g3p2m7hg"
	const legacy = `{"id":"` + legacyID + `","slug":"r2","kind":"bucket","reader":"server","protocol":"s3","uri":"s3://legacy-bucket","options":{"region":"us-east-1"}}`

	for _, tc := range []struct {
		target   string
		wantPath string
	}{
		{"r2:", ""},
		{"r2:prefix/", "prefix/"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			server, requests := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/r2":                    {ok(legacy)},
				"GET /api/v1/storage/" + legacyID + "/path": {ok(`{"storage_id":"` + legacyID + `","path":"` + tc.wantPath + `","registration_method":"manual","registered_at":"2026-11-24T03:10:00Z","updated_at":"2026-11-24T03:10:00Z","tags":{},"effective_tags":{},"attributes":{}}`)},
			})
			got := runAgainst(t, server, "show", tc.target)
			if got.exit != 0 {
				t.Fatalf("show %s: exit %d, stdout=%q, stderr=%q", tc.target, got.exit, got.stdout, got.stderr)
			}
			if queries := requests.queries("GET /api/v1/storage/" + legacyID + "/path"); len(queries) != 1 || queries[0] != "path="+strings.ReplaceAll(tc.wantPath, "/", "%2F") {
				t.Fatalf("path queries for %s = %q", tc.target, queries)
			}
		})
	}
}
