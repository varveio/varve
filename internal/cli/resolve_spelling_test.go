// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
)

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
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		relative, err := filepath.Rel(root, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: root, Path: filepath.ToSlash(relative), Mount: "test"}, err
	}))

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	// A session keeps the flags of its last command, so the fixture is
	// made by sessions of its own.
	for _, slug := range []string{"archive", "taken"} {
		if _, stderr, status := noteSession(t, home)("storage", "add", "s3://example-"+slug, "--slug", slug, "--s3-region", "eu-west-1"); status != 0 {
			t.Fatalf("storage add %s: exit %d, stderr %q", slug, status, stderr)
		}
	}
	stdout, _, _ := noteSession(t, home)("storage", "list", "-o", "tsv", "--no-header")
	var archiveID string
	for _, row := range strings.Split(stdout, "\n") {
		if fields := strings.Split(row, "\t"); len(fields) > 4 && fields[0] == "archive" {
			archiveID = fields[4]
		}
	}
	if !strings.HasPrefix(archiveID, "bk_") {
		t.Fatalf("storage list did not give the ID of archive: %q", stdout)
	}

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
		stdout, stderr, status := noteSession(t, home)(c.args...)
		if status != 1 || stdout != "" || stderr != c.want {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want exit 1 and stderr %q", c.name, status, stdout, stderr, c.want)
		}
	}

	backend, closeRecord, err := service.OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)
	t.Setenv("VARVE_ENDPOINT", listener.URL)

	unplaced := func(word string) string {
		path := filepath.Join(root, word)
		return "error: " + path + " is a path on this machine, and nothing here says which Filesystem of the record it is in\n" +
			"  to name it in the record: SLUG:path\n" +
			"  to map it: VARVE_PATH_MAP=" + path + "=SLUG:path\n"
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
		stdout, stderr, status := noteSession(t, home)(c.args...)
		if status != 1 || stdout != "" || stderr != c.want {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want exit 1 and stderr %q", c.name, status, stdout, stderr, c.want)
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
	t.Setenv("VARVE_ENDPOINT", "")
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
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		relative, err := filepath.Rel(root, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: root, Path: filepath.ToSlash(relative), Mount: "test"}, err
	}))

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	fixture := [][]string{
		{"storage", "add", root, "--slug", "work", "--no-refresh"},
		{"storage", "add", "s3://example-audit", "--slug", "audit", "--s3-region", "eu-west-1"},
		{"storage", "add", "s3://example-taken", "--slug", "taken", "--s3-region", "eu-west-1"},
	}
	for _, args := range fixture {
		if _, stderr, status := noteSession(t, home)(args...); status != 0 {
			t.Fatalf("%v: exit %d, stderr %q", args, status, stderr)
		}
	}

	notRegistered := func(word string) string {
		return "error: work:" + word + " is not registered\n" +
			"  nearest registered path: work:\n" +
			"  to register it: varve register work:" + word + "\n"
	}
	const missingFolder = "error: no such path on disk: work:audit\n  to see what is there: varve ls work:\n"
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"a bare slug the operation answers as not registered", []string{"show", "audit"},
			notRegistered("audit") + "  to read the storage audit: varve show audit:\n"},
		{"a missing folder in a live Filesystem, flags kept", []string{"du", "audit", "-d", "1"},
			missingFolder + "  to read the storage audit: varve du --depth 1 audit:\n"},
		{"ls names the missing path and its parent", []string{"ls", "./missing"},
			"error: no such path on disk: work:missing\n  to see what is there: varve ls work:\n"},
		{"summary names the missing path and its parent", []string{"summary", "./missing"},
			"error: no such path on disk: work:missing\n  to see what is there: varve ls work:\n"},
		{"the same bare slug twice would change the relink source", []string{"relink", "audit", "audit"},
			notRegistered("audit")},
		{"a placed bare slug as the relink source", []string{"relink", "work", "work:moved"},
			notRegistered("work")},
		{"a bare slug placed before a target that is refused: no step for it", []string{"relink", "audit", "nosuch:x"},
			"error: no machine, Filesystem or Bucket is called \"nosuch\"\n  to see what is recorded: varve storage list\n"},

		{"a bare slug that names a folder here: the path wins, and nothing is added", []string{"show", "taken"},
			notRegistered("taken")},
		{"a bare word that is no storage", []string{"show", "nosuch"},
			notRegistered("nosuch")},
		{"a path with a slash", []string{"show", "./audit"},
			notRegistered("audit")},
	}
	for _, c := range cases {
		stdout, stderr, status := noteSession(t, home)(c.args...)
		if status != 1 || stderr != c.want || stdout != "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want exit 1 and stderr %q", c.name, status, stdout, stderr, c.want)
		}
	}

	backend, closeRecord, err := service.OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)
	t.Setenv("VARVE_ENDPOINT", listener.URL)
	for _, c := range []struct {
		mapping string
		word    string
		want    string
	}{
		{"work:", "audit", notRegistered("audit") + "  to read the storage audit: varve show audit:\n"},
		{"taken:", "audit", "error: taken:audit is not registered\n  nearest registered path: taken:\n  to register it: varve register taken:audit\n"},
		{"nostorage:", "audit", "error: no machine, Filesystem or Bucket is called \"nostorage\"\n  to see what is recorded: varve storage list\n  to read the storage audit: varve show audit:\n"},
		{"nostorage:", "taken", "error: no machine, Filesystem or Bucket is called \"nostorage\"\n  to see what is recorded: varve storage list\n"},
	} {
		t.Setenv("VARVE_PATH_MAP", root+"="+c.mapping)
		stdout, stderr, status := noteSession(t, home)("show", c.word)
		if status != 1 || stdout != "" || stderr != c.want {
			t.Errorf("show %s mapped to %q: exit %d, stdout %q, stderr %q, want exit 1 and stderr %q", c.word, c.mapping, status, stdout, stderr, c.want)
		}
	}
}
