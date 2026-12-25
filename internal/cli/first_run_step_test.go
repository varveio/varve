// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"os"
	"path/filepath"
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
// The step is the local client's alone (notInFilesystem): through a
// server the CLI cannot add a disk of this machine, so the test runs over a
// record on this machine.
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
	notIn := func(path string) string { return "error: " + path + " is not in a Filesystem of this record\n" }
	addIt := notIn(folder) + "  to add its disk: varve storage add " + folder + "\n"
	noBucket := func(command string) string {
		return "error: s3://1000genomes names no Bucket of this record\n" +
			"  to add it: varve storage add s3://1000genomes --s3-region REGION\n" + retry +
			"  to read a public Bucket once: varve " + command + " --anonymous s3://1000genomes\n"
	}

	run := recordSession(t, service.Home(filepath.Join(t.TempDir(), "home")))
	for _, c := range []struct {
		name   string
		point  string
		args   []string
		stderr string
	}{
		{"an existing folder", disk, []string{"show", folder}, addIt},
		{"an existing folder on a mount whose name is no slug", filepath.VolumeName(folder) + string(filepath.Separator), []string{"show", folder}, addIt},
		{"an existing folder on a mount whose name has a backslash", filepath.Join(root, `stage\disk`), []string{"show", folder}, addIt},
		{"an existing folder on a mount whose name is a reserved slug", filepath.Join(root, "s3"), []string{"show", folder}, addIt},
		{"an existing folder where the mount cannot be looked up", "", []string{"show", folder}, notIn(folder) + "  storage add cannot add its disk: the mount it is on cannot be looked up on this machine\n"},
		{"a path that does not exist", disk, []string{"show", filepath.Join(root, "absent")}, notIn(filepath.Join(root, "absent")) + disks},
		{"a file", disk, []string{"show", file}, notIn(file) + disks},
		{"a symbolic link to a folder", disk, []string{"show", link}, notIn(link) + disks},
		{"a folder through a symbolic link", disk, []string{"show", filepath.Join(link, "inside")}, notIn(filepath.Join(link, "inside")) + disks},
		{"summary of a path that does not exist", disk, []string{"summary", filepath.Join(root, "absent")}, notIn(filepath.Join(root, "absent")) + disks},
		{"summary of an existing folder", disk, []string{"summary", folder}, addIt + retry},
		{"du of an existing folder", disk, []string{"du", folder}, addIt + retry},
		{"du of an S3 URI", disk, []string{"du", "s3://1000genomes"}, noBucket("du")},
		{"summary of an S3 URI", disk, []string{"summary", "s3://1000genomes"}, noBucket("summary")},
		{"ls of an S3 URI", disk, []string{"ls", "s3://1000genomes"}, noBucket("ls")},
		{"ls of a Vercel Blob store, which has no public reads", disk, []string{"ls", "vercel://store_a1B2c3D4"}, "error: vercel://store_a1B2c3D4 names no Bucket of this record\n" +
			"  to add it: varve storage add vercel://store_a1B2c3D4\n" + retry},
		{"du of an S3 directory bucket", disk, []string{"du", "s3://data--use1-az4--x-s3"}, "error: s3://data--use1-az4--x-s3 names no Bucket of this record\n" +
			"  to add it: varve storage add s3://data--use1-az4--x-s3 --s3-region REGION\n" +
			"  to use a listing made elsewhere: varve inventory import --help\n"},
		// A session keeps a flag once typed: ls --refresh comes last.
		{"ls --refresh of an existing folder", disk, []string{"ls", folder, "--refresh", "--max-duration", "1s"}, addIt +
			"  to read it live: retry your command with --live in place of --refresh\n  optional, for faster repeat or offline reads: varve inventory create SLUG\n"},
	} {
		point = c.point
		stdout, stderr, status := run(c.args...)
		if status != 1 || stdout != "" || stderr != c.stderr {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want exit 1 and stderr %q", c.name, status, stdout, stderr, c.stderr)
		}
	}
}
