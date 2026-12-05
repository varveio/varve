// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

// TestNotInAFilesystemStepRunsAsPrinted checks the step under the error of
// a path of this machine that no Filesystem holds (cli.yaml, errors,
// STORAGE_NOT_FOUND): storage add only for a path that command takes, an
// existing folder that no symbolic link leads to, with no --slug whatever
// its mount point is called, a step that names no
// command where the mount cannot be looked up, and machine mounts for
// every other path. The read commands can retry after the disk is added.
func TestNotInAFilesystemStepRunsAsPrinted(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(root, "disk")
	folder := filepath.Join(disk, "folder")
	if err := os.MkdirAll(filepath.Join(folder, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	testtemp.Symlink(t, folder, link)

	// The mount point is disk, or the one a case
	// names; a case names "" for a platform with no mount lookup.
	point := disk
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		if point == "" {
			return mounts.Location{}, mounts.ErrNoLookup
		}
		relative, err := filepath.Rel(point, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: point, Path: filepath.ToSlash(relative), Mount: "test"}, err
	}))

	const disks = "  to see this machine's disks: varve machine mounts\n"
	const retry = "  to read it live: retry your command\n  optional, for faster repeat or offline reads: varve inventory create SLUG\n"
	cases := []struct {
		name    string
		command string
		point   string
		path    string
		step    string
	}{
		{"an existing folder", "show", disk, folder, "  to add its disk: varve storage add " + folder + "\n"},
		{"an existing folder on a mount whose name is no slug", "show", filepath.VolumeName(folder) + string(filepath.Separator), folder, "  to add its disk: varve storage add " + folder + "\n"},
		{"an existing folder on a mount whose name has a backslash", "show", filepath.Join(root, `stage\disk`), folder, "  to add its disk: varve storage add " + folder + "\n"},
		{"an existing folder on a mount whose name is a reserved slug", "show", filepath.Join(root, "s3"), folder, "  to add its disk: varve storage add " + folder + "\n"},
		{"an existing folder where the mount cannot be looked up", "show", "", folder, "  storage add cannot add its disk: the mount it is on cannot be looked up on this machine\n"},
		{"a path that does not exist", "show", disk, filepath.Join(root, "absent"), disks},
		{"a file", "show", disk, file, disks},
		{"a symbolic link to a folder", "show", disk, link, disks},
		{"a folder through a symbolic link", "show", disk, filepath.Join(link, "inside"), disks},
		{"summary of a path that does not exist", "summary", disk, filepath.Join(root, "absent"), disks},
		{"summary of an existing folder", "summary", disk, folder, "  to add its disk: varve storage add " + folder + "\n" + retry},
		{"du of an existing folder", "du", disk, folder, "  to add its disk: varve storage add " + folder + "\n" + retry},
	}

	run := noteSession(t, service.Home(filepath.Join(t.TempDir(), "home")))
	for _, c := range cases {
		point = c.point
		stdout, stderr, status := run(c.command, c.path)
		want := "error: " + c.path + " is not in a Filesystem of this record\n" + c.step
		if status != 1 || stdout != "" || stderr != want {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want exit 1 and stderr %q", c.name, status, stdout, stderr, want)
		}
	}

	for _, cmd := range []string{"du", "summary", "ls"} {
		stdout, stderr, status := run(cmd, "s3://1000genomes")
		want := "error: s3://1000genomes names no Bucket of this record\n" +
			"  to add it: varve storage add s3://1000genomes --s3-region REGION\n" +
			retry + "  to read a public Bucket once: varve " + cmd + " --anonymous s3://1000genomes\n"
		if status != 1 || stdout != "" || stderr != want {
			t.Errorf("%s s3 URI: exit %d, stdout %q, stderr %q, want exit 1 and stderr %q", cmd, status, stdout, stderr, want)
		}
	}
	for _, tc := range []struct {
		args []string
		line string
	}{
		{[]string{"ls", folder, "--refresh", "--max-duration", "1s"}, "  to read it live: retry your command with --live in place of --refresh\n"},
		{[]string{"du", "s3://data--use1-az4--x-s3"}, "  to use a listing made elsewhere: varve inventory import --help\n"},
	} {
		_, stderr, status := run(tc.args...)
		if status != 1 || !strings.Contains(stderr, tc.line) {
			t.Errorf("%v: exit %d, stderr %q, want %q", tc.args, status, stderr, tc.line)
		}
	}
}
