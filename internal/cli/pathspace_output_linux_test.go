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
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

// TestDuTableTellsAnEndSpace checks du's fixed table of a path in which a
// space ends a component (api/v1/spec/cli/output-names.md#the-form-to-type, *The form to type*):
// table counts the path that cannot be typed as printed, and wide gives
// its form to type.
func TestDuTableTellsAnEndSpace(t *testing.T) {
	_, run, _, _ := duRunner(t)
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	lab := testtemp.ResolvedDir(t)
	writeDuFile(t, filepath.Join(lab, "x ", "a"), "a")
	run(t, io.Discard, "storage", "add", lab, "--slug", "lab")
	run(t, io.Discard, "refresh", "lab:")

	var table bytes.Buffer
	stderr := run(t, &table, "du", "lab:x ")
	if !strings.Contains(table.String(), `lab:x\u{20}`) {
		t.Fatalf("want the row lab:x\\u{20}:\n%s", table.String())
	}
	if !strings.Contains(stderr, "note: 1 path cannot be typed as printed; -o wide has the form to type") {
		t.Errorf("want the note of one path that cannot be typed, stderr:\n%s", stderr)
	}

	var wide bytes.Buffer
	run(t, &wide, "du", "lab:x ", "-o", "wide")
	if !strings.Contains(wide.String(), "TYPE AS") || !strings.Contains(wide.String(), "'lab:x '") {
		t.Errorf("want a TYPE AS column with 'lab:x ':\n%s", wide.String())
	}
}

// TestDuTableTellsAnEscapedPath checks du's fixed table of a path that
// holds a tab and no space at an end of a component
// (api/v1/spec/cli/output-names.md#the-form-to-type, *The form to type*): table counts the path
// that cannot be typed as printed, and wide gives its $'…' form to type.
func TestDuTableTellsAnEscapedPath(t *testing.T) {
	_, run, _, _ := duRunner(t)
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	lab := testtemp.ResolvedDir(t)
	writeDuFile(t, filepath.Join(lab, "x\t", "a"), "a")
	run(t, io.Discard, "storage", "add", lab, "--slug", "lab")
	run(t, io.Discard, "refresh", "lab:")

	var table bytes.Buffer
	stderr := run(t, &table, "du", "lab:x\t")
	if !strings.Contains(table.String(), `lab:x\u{9}`) {
		t.Fatalf("want the row lab:x\\u{9}:\n%s", table.String())
	}
	if want := "note: 1 path cannot be typed as printed; -o wide has the form to type\n"; stderr != want {
		t.Errorf("stderr %q, want only %q", stderr, want)
	}

	var wide bytes.Buffer
	run(t, &wide, "du", "lab:x\t", "-o", "wide")
	lines := strings.Split(strings.TrimSuffix(wide.String(), "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[1], "PATH ") || !strings.HasPrefix(lines[2], `lab:x\u{9} `) {
		t.Fatalf("want an inventory line, the header and the row lab:x\\u{9}:\n%s", wide.String())
	}

	header, row := lines[1], lines[2]
	if !strings.HasSuffix(header, "  TYPE AS") {
		t.Fatalf("want TYPE AS as the header's final cell:\n%s", wide.String())
	}
	at := len(header) - len("TYPE AS")
	if len(row) <= at || !strings.HasSuffix(row[:at], "  ") || row[at:] != `$'lab:x\t'` {
		t.Errorf("want $'lab:x\\t' as the row's final cell, under TYPE AS:\n%s", wide.String())
	}
}

// TestStatusTellsAnEndSpace checks status's Record line of a record whose
// folder name ends in a space.
func TestStatusTellsAnEndSpace(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("NO_COLOR", "1")
	t.Chdir(t.TempDir())
	home := service.Home(filepath.Join(t.TempDir(), "record "))

	stdout, stderr, status := noteSession(t, home)("status")
	want := "Record:   " + strings.TrimSuffix(string(home), " ") + `\u{20}` + "\n"
	if status != 0 || !strings.HasPrefix(stdout, want) {
		t.Fatalf("exit %d, stderr %q, stdout %q, want it to begin %q", status, stderr, stdout, want)
	}
}

// TestNotInAFilesystemTellsAnEndSpace checks the error of a machine path
// that no Filesystem holds: its sentence prints the space that ends a
// component as \u{20}, and JSON keeps the path as it is.
func TestNotInAFilesystemTellsAnEndSpace(t *testing.T) {
	home, _, _, _ := duRunner(t)
	dir := filepath.Join(t.TempDir(), "x ")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	run := noteSession(t, home)
	_, stderr, status := run("show", dir)
	want := "error: " + strings.TrimSuffix(dir, " ") + `\u{20}` + " is not in a Filesystem of this record\n"
	if status != 1 || !strings.HasPrefix(stderr, want) {
		t.Fatalf("exit %d, stderr %q, want it to begin %q", status, stderr, want)
	}

	_, stderr, _ = run("show", dir, "-o", "json")
	if !strings.Contains(stderr, `"storage": "`+dir+`"`) || strings.Contains(stderr, `\\u{20}`) {
		t.Errorf("want the path as it is in JSON:\n%s", stderr)
	}
}

// TestNoBucketTellsAnEndSpace checks the error of a Bucket URI the record
// has no Bucket for: its sentence prints the space that ends a component
// as \u{20}, also under -o tsv.
func TestNoBucketTellsAnEndSpace(t *testing.T) {
	home, _, _, _ := duRunner(t)

	_, stderr, status := noteSession(t, home)("ls", "-o", "tsv", "s3://unrecorded-example/x ")
	want := `error: s3://unrecorded-example/x\u{20} names no Bucket of this record` + "\n"
	if status != 1 || !strings.HasPrefix(stderr, want) {
		t.Fatalf("exit %d, stderr %q, want it to begin %q", status, stderr, want)
	}
}
