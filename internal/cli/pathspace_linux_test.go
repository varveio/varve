// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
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

// TestLsLiveTellsAnEndSpace checks that live ls distinguishes x from "x ",
// counts the escaped path as untypable in table output, and supplies its
// single-quoted spelling in wide output.
func TestLsLiveTellsAnEndSpace(t *testing.T) {
	_, run, _, _ := duRunner(t)
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	lab := testtemp.ResolvedDir(t)
	writeDuFile(t, filepath.Join(lab, "x"), "a")
	writeDuFile(t, filepath.Join(lab, "x "), "bb")
	run(t, io.Discard, "storage", "add", lab, "--slug", "lab")

	var table bytes.Buffer
	stderr := run(t, &table, "ls", "lab:", "--live")
	if !hasRow(table.String(), `x\u{20}`) || !hasRow(table.String(), "x") {
		t.Fatalf("want a row x and a row x\\u{20}:\n%s", table.String())
	}
	if !strings.Contains(stderr, "note: 1 path cannot be typed as printed; -o wide has the form to type") {
		t.Fatalf("want the note of one path that cannot be typed, stderr:\n%s", stderr)
	}

	var wide bytes.Buffer
	run(t, &wide, "ls", "lab:", "--live", "-o", "wide")
	if !strings.Contains(wide.String(), "TYPE AS") || !strings.Contains(wide.String(), "'lab:x '") {
		t.Fatalf("want a TYPE AS column with 'lab:x ':\n%s", wide.String())
	}
}

// TestRegisterTellsAnEndSpace checks a path in a message: the receipt of a
// register prints the space that begins or ends a component as \u{20},
// and a space inside a component as it is.
func TestRegisterTellsAnEndSpace(t *testing.T) {
	_, run, _, _ := duRunner(t)
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	lab := testtemp.ResolvedDir(t)
	if err := os.MkdirAll(filepath.Join(lab, " my runs", "x "), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, io.Discard, "storage", "add", lab, "--slug", "lab")

	var out bytes.Buffer
	run(t, &out, "register", "lab: my runs/x ")
	want := `Registered lab:\u{20}my runs/x\u{20}`
	if !strings.HasPrefix(out.String(), want) {
		t.Fatalf("receipt = %q, want it to begin %q", out.String(), want)
	}
}

// TestErrorTellsAnEndSpace checks a path in an error the server answered:
// its sentence and the nearest registered path print the space that ends a
// component as \u{20}, and the command of the step keeps it literal inside
// its quoted word.
func TestErrorTellsAnEndSpace(t *testing.T) {
	home, run, _, _ := duRunner(t)
	lab := testtemp.ResolvedDir(t)
	if err := os.Mkdir(filepath.Join(lab, "x "), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, io.Discard, "storage", "add", lab, "--slug", "lab")
	run(t, io.Discard, "register", "lab:x ")

	stdout, stderr, status := noteSession(t, home)("show", "lab:x /y ")
	want := "error: lab:x\\u{20}/y\\u{20} is not registered\n" +
		"  nearest registered path: lab:x\\u{20}\n" +
		"  to register it: varve register 'lab:x /y '\n"
	if status != 1 || stdout != "" || stderr != want {
		t.Fatalf("exit %d, stdout %q, stderr %q, want stderr %q", status, stdout, stderr, want)
	}
}

// hasRow reports whether a table has a row whose first cell is name.
func hasRow(table, name string) bool {
	for _, line := range strings.Split(table, "\n") {
		if first, _, _ := strings.Cut(line, "  "); first == name {
			return true
		}
	}

	return false
}
