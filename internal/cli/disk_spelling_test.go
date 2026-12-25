// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
)

// ignoringCase spells a path under root as a disk that ignores case
// would: each component that exists takes the name its folder holds for
// it, a symbolic link is spelled and not entered, and the rest after a
// missing component stays as given. It stands for such a disk on one that
// minds case.
func ignoringCase(_ context.Context, root, _, path string) string {
	parts := strings.Split(path, "/")
	folder := root
	for index, part := range parts {
		entries, err := os.ReadDir(folder)
		if err != nil {
			break
		}
		found := ""
		for _, entry := range entries {
			if entry.Name() == part || (found == "" && strings.EqualFold(entry.Name(), part)) {
				found = entry.Name()
			}
		}
		if found == "" {
			break
		}
		parts[index] = found
		info, err := os.Lstat(filepath.Join(folder, found))
		if err != nil || !info.IsDir() {
			break
		}
		folder = filepath.Join(folder, found)
	}

	return strings.Join(parts, "/")
}

// TestTargetFollowsTheDiskSpelling checks that a path typed in another case
// than its folder's name is read, shown, registered and measured as the
// disk spells it where the disk ignores case
// (api/v1/spec/cli/targets-local.md#follow-the-disks-spelling): no second
// registration is made, and the output prints the disk's spelling. A
// registration of the path as typed wins over the disk's spelling: after a
// folder is renamed in case alone, its old registration is still the one
// shown, unregistered and relinked, never the folder's new registration.
// The disk's spelling is followed only by the local client, which reads
// this machine's disk (diskSpelling), so the test runs over a record on
// this machine.
func TestTargetFollowsTheDiskSpelling(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"lab/Data", "old", "prev"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "lab", "Data", "a.txt"), []byte("alpha\n"), 0o644); err != nil {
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
	h := thisHost()
	run := func(args ...string) (string, string, int) {
		return recordSessionOn(t, h, home)(args...)
	}
	if _, stderr, status := run("storage", "add", root, "--slug", "work", "--no-refresh"); status != 0 {
		t.Fatalf("storage add: exit %d, stderr %q", status, stderr)
	}
	// old and prev are registered, then renamed in case alone, as a disk
	// that ignores case allows: the disk now spells them Old and Prev.
	for _, name := range []string{"old", "prev"} {
		if _, stderr, status := run("register", name, "--no-refresh"); status != 0 {
			t.Fatalf("register %s: exit %d, stderr %q", name, status, stderr)
		}
		renamed := strings.ToUpper(name[:1]) + name[1:]
		if err := os.Rename(filepath.Join(root, name), filepath.Join(root, renamed)); err != nil {
			t.Fatal(err)
		}
	}
	h.spellPath = ignoringCase

	for _, c := range []struct {
		name   string
		args   []string
		stdout string
		stderr string
	}{
		{"register in another case", []string{"register", "LAB/data", "--no-refresh", "-d", "the data"}, "Registered work:lab/Data\n", ""},
		{"register again in a third case", []string{"register", "lab/DATA", "--no-refresh"}, "work:lab/Data", ""},
		{"show in another case", []string{"show", "lab/data"}, "work:lab/Data", ""},
		{"show by slug in another case", []string{"show", "work:LAB/DATA"}, "work:lab/Data", ""},
		{"ls live in another case", []string{"ls", "lab/data", "--live"}, "a.txt", ""},
		{"du live in another case", []string{"du", "LAB/DATA", "--live", "-d", "0"}, "work:lab/Data", ""},
		{"find under another case", []string{"find", "work:lab/data", "-o", "tsv"}, "lab/Data", ""},
		{"status under another case", []string{"status", "--under", "work:LAB/data"}, "lab/Data (under) the data", ""},
		{"show the registration as typed", []string{"show", "old"}, "work:old\n", ""},
		{"register the folder as the disk spells it", []string{"register", "Old", "--no-refresh"}, "Registered work:Old\n", ""},
		{"unregister the registration as typed", []string{"unregister", "old", "--force"}, "Unregistered work:old\n", ""},
		{"relink the registration as typed", []string{"relink", "prev", "Prev"}, "Relinked work:prev to work:Prev\n", ""},
	} {
		stdout, stderr, status := run(c.args...)
		if status != 0 || !strings.Contains(stdout, c.stdout) || !strings.Contains(stderr, c.stderr) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want exit 0, %q and %q", c.name, status, stdout, stderr, c.stdout, c.stderr)
		}
	}

	stdout, stderr, status := run("paths", "work:", "-o", "tsv")
	var paths []string
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n")[1:] {
		paths = append(paths, strings.Split(line, "\t")[1])
	}
	if want := []string{"", "Old", "Prev", "lab/Data"}; status != 0 || strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Errorf("paths: exit %d, paths %q, stderr %q; want %q", status, paths, stderr, want)
	}

	if stdout, stderr, status := run("show", "lab/gone"); status == 0 || !strings.Contains(stderr, "work:lab/gone") {
		t.Errorf("show of a missing path: exit %d, stdout %q, stderr %q; want a refusal naming work:lab/gone", status, stdout, stderr)
	}
}
