// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/testtemp"
)

// TestRegisterRefusesTargetNotUTF8 checks that a TARGET with a byte that
// is not UTF-8 is a mistake of the command line, never
// the registered path whose name holds U+FFFD in its place, which keeps
// its tags; nor one that cleaning or the path map would make another
// path, from the word or from the working directory. status, which sends
// no path, still reads the record there.
func TestRegisterRefusesTargetNotUTF8(t *testing.T) {
	home, run, _, _ := duRunner(t)
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	lab := testtemp.ResolvedDir(t)
	for _, name := range []string{"�", "\xff", "good"} {
		if err := os.Mkdir(filepath.Join(lab, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run(t, io.Discard, "storage", "add", lab, "--slug", "lab")
	run(t, io.Discard, "register", "lab:�", "-t", "owner=replacement")

	session := noteSession(t, home)
	refused := func(target string) {
		t.Helper()
		stdout, stderr, status := session("register", target, "-t", "review=wrong-row")
		if status != 2 || stdout != "" || !strings.Contains(stderr, `is not a TARGET: its path is not UTF-8`) {
			t.Errorf("register %q: exit %d, stdout %q, stderr %q, want the usage refusal", target, status, stdout, stderr)
		}
	}
	t.Chdir(lab)
	for _, target := range []string{"lab:\xff", filepath.Join(lab, "\xff"), "./\xff/../good"} {
		refused(target)
	}
	t.Chdir(filepath.Join(lab, "\xff"))
	t.Setenv("VARVE_PATH_MAP", filepath.Join(lab, "\xff")+"=lab:good")
	refused(".")

	stdout, stderr, status := session("status", "-o", "json")
	if status != 0 || !strings.Contains(stdout, `"home_path"`) {
		t.Errorf("status in %q: exit %d, stdout %q, stderr %q, want the record", lab+"/\xff", status, stdout, stderr)
	}
	stdout, stderr, status = session("show", "lab:�", "-o", "json")
	if status != 0 || !strings.Contains(stdout, `"owner"`) || strings.Contains(stdout, "review") {
		t.Errorf("show lab:�: exit %d, stdout %q, stderr %q, want its own tag alone", status, stdout, stderr)
	}
	if _, stderr, status := session("show", "lab:good", "-o", "json"); status != 1 || !strings.Contains(stderr, "PATH_NOT_REGISTERED") {
		t.Errorf("show lab:good: exit %d, stderr %q, want it not registered", status, stderr)
	}
}
