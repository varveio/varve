// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

// seedHome makes a varve home whose record has one Filesystem, work, at a
// folder holding lab/atlas/README.md and lab/atlas/runs/42/result.txt, as
// record.txtar has them, and returns the home and the folder.
func seedHome(t *testing.T) (service.Home, string) {
	t.Helper()
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	root := t.TempDir()
	for name, content := range map[string]string{
		"lab/atlas/README.md":          "Atlas experiments.\n",
		"lab/atlas/runs/42/result.txt": "recall 0.71\n",
	} {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	backend, closeRecord, err := service.OpenBackendWith(t.Context(), home, version, testServiceOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := closeRecord(); err != nil {
			t.Fatal(err)
		}
	}()
	client, err := apiclient.Local(service.NewAPIHandler(backend))
	if err != nil {
		t.Fatal(err)
	}
	slug := apiv1.Slug("work")
	body := apiv1.CreateStorageRequest{Slug: &slug, Filesystem: &apiv1.NewFilesystem{Path: root}}
	added, err := client.AddStorageWithResponse(t.Context(), body)
	if err != nil {
		t.Fatal(err)
	}
	if added.JSON201 == nil {
		t.Fatalf("add work = %d %s", added.StatusCode(), added.Body)
	}

	return home, root
}

// run is one command line's outcome.
type run struct {
	status int
	stdout string
	stderr string
}

func execute(ctx context.Context, connect cli.Connect, args ...string) run {
	var stdout, stderr bytes.Buffer
	status := cli.Run(ctx, cli.NewWith(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{}, cli.Options{MountLocator: everyFolderIsAMount}), args)
	return run{status: status, stdout: stdout.String(), stderr: stderr.String()}
}

// connectTo serves the home's record through handler, in process or over
// a real HTTP listener.
func connectTo(t *testing.T, home service.Home, remote bool) cli.Connect {
	t.Helper()
	backend, closeRecord, err := service.OpenBackendWith(t.Context(), home, version, testServiceOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	handler := server.NewHandler(backend)

	var client *apiv1.ClientWithResponses
	if remote {
		listener := httptest.NewServer(handler)
		t.Cleanup(listener.Close)
		client, err = apiclient.Remote(listener.URL+"/api/v1", listener.Client())
	} else {
		client, err = apiclient.Local(handler)
	}
	if err != nil {
		t.Fatal(err)
	}

	return func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		return client, func() error { return nil }, nil
	}
}

// TestRecordLines runs register and show as record.txtar does, through the
// binary's own in-process connection and through an HTTP client,
// and checks the lines the scenario reads.
func TestRecordLines(t *testing.T) {
	for _, name := range []string{"binary", "http"} {
		t.Run(name, func(t *testing.T) {
			home, _ := seedHome(t)
			connect := connectLocalWith(testServiceOptions())
			switch name {
			case "binary":
				t.Setenv("VARVE_HOME", string(home))
			case "http":
				connect = connectTo(t, home, true)
			}
			ctx := t.Context()

			missing := execute(ctx, connect, "show", "work:lab/atlas")
			expect(t, missing, 1, `^$`, `(^|\s)work:lab/atlas is not registered`)
			missing = execute(ctx, connect, "show", "work:lab/atlas", "-o", "json")
			expect(t, missing, 1, `^$`, `"code": ?"PATH_NOT_REGISTERED"`)

			registered := execute(ctx, connect, "register", "work:lab/atlas", "--description", "Atlas experiments", "--tag", "project=atlas", "--attr", "git.commit=a1b2c3d")
			expect(t, registered, 0, `(?m)^Registered work:lab/atlas \(2 files, `, `^$`)

			shown := execute(ctx, connect, "show", "work:lab/atlas")
			expect(t, shown, 0, `(?m)^Path: +work:lab/atlas$`, `^$`)
			for _, line := range []string{`(?m)^Description: +Atlas experiments$`, `project=atlas`, `git\.commit=a1b2c3d`, `(?m)^Kind: +directory$`, `(?m)^Files: +2$`} {
				expect(t, shown, 0, line, `^$`)
			}

			repeat := execute(ctx, connect, "register", "work:lab/atlas")
			expect(t, repeat, 0, `(^|\s)work:lab/atlas is already registered`, `^$`)
			repeat = execute(ctx, connect, "register", "work:lab/atlas", "-o", "json")
			expect(t, repeat, 0, `"created": false`, `^$`)
			expect(t, repeat, 0, `"outcome": "skipped"`, `^$`)

			drafts := execute(ctx, connect, "register", "work:lab/atlas/drafts", "--no-refresh", "--description", "to be written", "-o", "json")
			expect(t, drafts, 0, `"created": true`, `^$`)
			expect(t, drafts, 0, `"observation": null`, `^$`)

			failed := execute(ctx, connect, "show", "wrok:lab/atlas")
			expect(t, failed, 1, `^$`, `no machine, Filesystem or Bucket is called "wrok"`)
			usage := execute(ctx, connect, "show", "")
			expect(t, usage, 2, `^$`, `"" is not a TARGET`)
		})
	}
}

func expect(t *testing.T, got run, status int, stdout, stderr string) {
	t.Helper()
	if got.status != status || !regexp.MustCompile(stdout).MatchString(got.stdout) || !regexp.MustCompile(stderr).MatchString(got.stderr) {
		t.Fatalf("exit %d, want %d\nstdout:\n%s\nwant %s\nstderr:\n%s\nwant %s", got.status, status, got.stdout, stdout, got.stderr, stderr)
	}
}

// TestFirstReadingThatFails registers paths whose live reading is tried and
// gives nothing, through the binary's own connection: the receipt says it
// failed and why, and the path stays registered.
func TestFirstReadingThatFails(t *testing.T) {
	home, root := seedHome(t)
	t.Setenv("VARVE_HOME", string(home))
	ctx := t.Context()
	connect := connectLocalWith(testServiceOptions())
	testtemp.DirectoryLink(t, "atlas", filepath.Join(root, "lab", "link"))

	linked := execute(ctx, connect, "register", "work:lab/link/runs", "-o", "json")
	expect(t, linked, 1, `^$`, `"code": "INVALID_PATH"`)
	unregistered := execute(ctx, connect, "show", "work:lab/link/runs")
	expect(t, unregistered, 1, `^$`, `(^|\s)work:lab/link/runs is not registered`)

	if !testtemp.IsRoot() {
		t.Run("unreadable descendant", func(t *testing.T) {
			closed := filepath.Join(root, "lab", "atlas", "runs")
			testtemp.UnreadableTree(t, closed, filepath.Join(closed, "42"))
			unreadable := execute(ctx, connect, "register", "work:lab/atlas/runs/42", "-o", "json")
			expect(t, unreadable, 0, `"outcome": "failed"`, `^$`)
		})
	}

	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	gone := execute(ctx, connect, "register", "work:lab/atlas", "-o", "json")
	expect(t, gone, 0, `"code": "STORAGE_UNREACHABLE"`, `^$`)
	expect(t, gone, 0, `"reason": "not_a_mount"`, `^$`)
	shown := execute(ctx, connect, "show", "work:lab/atlas")
	expect(t, shown, 0, `(?m)^Path measured: +never$`, `^$`)
}

// TestShowEscapesFormatCharacters shows a description and a path holding a
// direction override: the text view and the error line write it escaped,
// the JSON as it is stored.
func TestShowEscapesFormatCharacters(t *testing.T) {
	home, _ := seedHome(t)
	t.Setenv("VARVE_HOME", string(home))
	ctx := t.Context()
	connect := connectLocalWith(testServiceOptions())

	registered := execute(ctx, connect, "register", "work:lab/atlas", "--no-refresh", "--description", "safe\u202etxt.exe")
	expect(t, registered, 0, `^Registered`, `^$`)
	shown := execute(ctx, connect, "show", "work:lab/atlas")
	expect(t, shown, 0, `(?m)^Description: +safe\\u\{202E\}txt\.exe$`, `^$`)
	shown = execute(ctx, connect, "show", "work:lab/atlas", "-o", "json")
	expect(t, shown, 0, `"description": "safe\x{202e}txt\.exe"`, `^$`)
	missing := execute(ctx, connect, "show", "work:lab/\u202eatlas")
	expect(t, missing, 1, `^$`, `(^|\s)work:lab/\\u\{202E\}atlas is not registered`)
}

// TestReadOnAnEmptyHomeCreatesNothing runs the binary's show and register
// with VARVE_HOME naming a folder that does not exist. show answers that
// the storage is unknown and leaves no folder behind, here or in the
// temporary folder; register creates the record.
func TestReadOnAnEmptyHomeCreatesNothing(t *testing.T) {
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	t.Setenv("VARVE_HOME", string(home))
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	binary := func(args ...string) run {
		var stdout, stderr bytes.Buffer
		status := cli.Run(t.Context(), newRoot(&stdout, &stderr, func() {}), args)
		return run{status: status, stdout: stdout.String(), stderr: stderr.String()}
	}

	shown := binary("show", "xy:", "-o", "json")
	expect(t, shown, 1, `^$`, `"code": ?"STORAGE_NOT_FOUND"`)
	if _, err := os.Lstat(string(home)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the home after show: %v", err)
	}
	if left, err := os.ReadDir(temporary); err != nil || len(left) != 0 {
		t.Fatalf("the temporary folder after show = (%v, %v)", left, err)
	}

	registered := binary("register", "xy:atlas", "-o", "json")
	expect(t, registered, 1, `^$`, `"code": ?"STORAGE_NOT_FOUND"`)
	if _, err := os.Stat(home.DatabasePath()); err != nil {
		t.Fatalf("the record after register: %v", err)
	}
}

// TestDryRunOnAnEmptyHomeCreatesNothing runs register -f --dry-run with
// VARVE_HOME naming a folder that does not exist: a dry run reads, so it
// answers that the storage is unknown and creates no record.
func TestDryRunOnAnEmptyHomeCreatesNothing(t *testing.T) {
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	t.Setenv("VARVE_HOME", string(home))
	file := filepath.Join(t.TempDir(), "paths.json")
	if err := os.WriteFile(file, []byte(`{"items": [{"path": "child"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	status := cli.Run(t.Context(), newRoot(&stdout, &stderr, func() {}), []string{"register", "xy:", "-f", file, "--dry-run", "-o", "json"})
	expect(t, run{status: status, stdout: stdout.String(), stderr: stderr.String()}, 1, `^$`, `"code": ?"STORAGE_NOT_FOUND"`)

	if _, err := os.Lstat(string(home)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the home after a dry run: %v", err)
	}
}

// TestStatusNamesTheBuildVersionPrints runs the binary's status and
// version in one process: the record a command reads in process names, as
// its server, the build version prints.
func TestStatusNamesTheBuildVersionPrints(t *testing.T) {
	t.Setenv("VARVE_HOME", filepath.Join(t.TempDir(), "home"))
	binary := func(target any, args ...string) {
		var stdout, stderr bytes.Buffer
		if status := cli.Run(t.Context(), newRoot(&stdout, &stderr, func() {}), args); status != 0 {
			t.Fatalf("%v = %d, %s", args, status, stderr.String())
		}
		if err := json.Unmarshal(stdout.Bytes(), target); err != nil {
			t.Fatalf("%v printed %q: %v", args, stdout.String(), err)
		}
	}

	type build struct {
		Version string `json:"version"`
		BuiltAt string `json:"built_at"`
	}
	var printed build
	binary(&printed, "version", "-o", "json")
	var record struct{ Server build }
	binary(&record, "status", "-o", "json")

	if printed.Version != version || record.Server != printed {
		t.Fatalf("status names the server %+v, version prints %+v", record.Server, printed)
	}
}

func TestVersionCreatesNothing(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	out, err := varveProcess(t, home, []string{"version"}).Output()
	if err != nil || !bytes.Contains(out, []byte("varve "+version)) {
		t.Fatalf("version = %q, %v", out, err)
	}
	if _, err := os.Stat(home); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("version home: %v", err)
	}
}

func TestNewLocalStartupErrorEscapesCause(t *testing.T) {
	cause := errors.New("filesystem path merge conflicts:\npath 'runs\\draft\x1b' differs")
	err := newLocalStartupError("open local database", cause)

	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeUnavailable || portable.Message() != "open local database" {
		t.Fatalf("startup error does not retain portable error: %v", err)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("startup error does not retain cause: %v", err)
	}
	if strings.ContainsRune(err.Error(), '\x1b') {
		t.Fatalf("startup error contains a raw terminal escape: %q", err.Error())
	}
}

// TestStorageAddConflictStep repeats a storage add with a setting that
// differs, through the binary's own connection: the step names the edit
// that changes it, and for a dual-region's location the Bucket recorded is
// read to print why no edit runs.
func TestStorageAddConflictStep(t *testing.T) {
	t.Setenv("VARVE_HOME", filepath.Join(t.TempDir(), "home"))
	ctx := t.Context()

	added := execute(ctx, connectLocal, "storage", "add", "gs://results", "--gcs-location", "us", "--gcs-location-type", "dual-region", "--gcs-data-location", "us-central1", "--gcs-data-location", "us-east1")
	expect(t, added, 0,
		`\AAdded Bucket results\n`+
			`Address:              results:\n`+
			`Slug:                 results\n`+
			`ID:                   bk_[0-9a-v]{19}[0g]\n`+
			`Kind:                 bucket\n`+
			`Protocol:             gcs\n`+
			`URI:                  gs://results\n`+
			`Live listing:         on\n`+
			`Inventory retention:  two\n`+
			`Inventory:            none\n`+
			`Cloud account:        none\n`+
			`Reader:               server\n`+
			`Location:             us \(dual-region\) us-central1 \+ us-east1\n`+
			`Added:                [0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2} UTC\n`+
			`Updated:              [0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2} UTC\n\z`,
		`\Anote: no paths registered yet\n`+
			`  to list this folder live: varve ls results: --live\n`+
			`  to register a path: varve register <results:PATH>\n\z`)

	slug := execute(ctx, connectLocal, "storage", "add", "gs://results", "--slug", "second")
	expect(t, slug, 1, `^$`, `(?m)^  to change it: varve storage edit results --slug second$`)

	regional := execute(ctx, connectLocal, "storage", "add", "gs://results", "--gcs-location", "us-central1", "--gcs-location-type", "region")
	expect(t, regional, 1, `^$`, `(?m)^  results is recorded with two data locations, which only a dual-region has: forget its location first \(--remove-gcs-location\), then state the new one\n\z`)
}
