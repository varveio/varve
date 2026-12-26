// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testtemp_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// TestUnreadableTreeTakesEffectOnCI holds that the CI runner's Windows obeys
// the deny rules of UnreadableTree. The fixture skips its caller where it
// does not, which a run without -v does not show, so on GitHub Actions that
// is a failure here: a green run there means the tests of a denied file ran.
// Elsewhere the fixture's skip stands.
func TestUnreadableTreeTakesEffectOnCI(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "folder")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	requireFixtureOnCI(t, "deny", "UnreadableTree did not deny on the CI runner: the tests of a denied file did not run", func(t *testing.T) {
		testtemp.UnreadableTree(t, folder, file)
	})
}

// TestSymlinkTakesEffectOnCI holds that the CI runner's Windows can create
// file and directory symbolic links through Symlink and junctions through
// DirectoryLink. Each fixture skips its caller when the runner lacks symlink
// privilege or junction support, which a run without -v does not show, so on
// GitHub Actions a skip is a failure here. Elsewhere the fixture's skip stands.
func TestSymlinkTakesEffectOnCI(t *testing.T) {
	for _, test := range []struct {
		name        string
		consequence string
		create      func(t *testing.T, base, file, folder string)
	}{
		{
			name:        "file symlink",
			consequence: "Symlink skipped creating a file symbolic link on the CI runner: Windows symbolic-link tests did not run",
			create: func(t *testing.T, base, file, _ string) {
				link := filepath.Join(base, "file-link")
				testtemp.Symlink(t, file, link)
				info, err := os.Lstat(link)
				if err != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Fatalf("Lstat(%q) = %v, %v; want symbolic link", link, info, err)
				}
			},
		},
		{
			name:        "directory symlink",
			consequence: "Symlink skipped creating a directory symbolic link on the CI runner: Windows symbolic-link tests did not run",
			create: func(t *testing.T, base, _, folder string) {
				link := filepath.Join(base, "dir-link")
				testtemp.Symlink(t, folder, link)
				info, err := os.Lstat(link)
				if err != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Fatalf("Lstat(%q) = %v, %v; want symbolic link", link, info, err)
				}
			},
		},
		{
			name:        "directory link",
			consequence: "DirectoryLink skipped creating a junction on the CI runner: Windows directory-link tests did not run",
			create: func(t *testing.T, base, _, folder string) {
				link := filepath.Join(base, "junction")
				testtemp.DirectoryLink(t, folder, link)
				info, err := os.Stat(link)
				if err != nil || !info.IsDir() {
					t.Fatalf("Stat(%q) = %v, %v; want directory target", link, info, err)
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			base := t.TempDir()
			folder := filepath.Join(base, "folder")
			if err := os.Mkdir(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(folder, "file")
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				t.Fatal(err)
			}

			requireFixtureOnCI(t, "create", test.consequence, func(t *testing.T) {
				test.create(t, base, file, folder)
			})
		})
	}
}

func requireFixtureOnCI(t *testing.T, subtest, failure string, run func(*testing.T)) {
	t.Helper()

	// The fixture ends a test it skips, so it runs in one of its own.
	ran := false
	t.Run(subtest, func(t *testing.T) {
		run(t)
		ran = true
	})
	if !ran && !t.Failed() && os.Getenv("GITHUB_ACTIONS") == "true" {
		t.Fatal(failure)
	}
}
