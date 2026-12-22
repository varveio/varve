// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/sqlite"
)

// TestStepsAreEscaped checks that a step's label and text are escaped
// where a message is written, and that a command's shell quoting is kept.
func TestStepsAreEscaped(t *testing.T) {
	var out bytes.Buffer
	writeMessage(&out, "error", "x", []step{
		{"a path \x1b[31m", "work:\x1b[2Jatlas"},
		{"to add it", commandLine("varve storage add", "/mnt/a b\x07")},
	})

	want := "error: x\n  a path \\u{1B}[31m: work:\\u{1B}[2Jatlas\n  to add it: varve storage add $'/mnt/a b\\007'\n"
	if runtime.GOOS == "windows" {
		want = "error: x\n  a path \\u{1B}[31m: work:\\u{1B}[2Jatlas\n  to add it: " + untypable + "\n"
	}
	if out.String() != want {
		t.Errorf("wrote %q, want %q", out.String(), want)
	}
}

// TestRecordThatCannotBeOpened runs register through the local client
// against a record that cannot be opened: a record folder that cannot be
// made, and a home folder that cannot be inspected, which fails before
// SQLite opens. Each exits 1 with what failed and the step to use another
// record folder, never a fault in varve.
func TestRecordThatCannotBeOpened(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	const step = "  to use another record folder: set VARVE_HOME to a writable directory\n"
	for _, tc := range []struct {
		name string
		// open gives the folder register is given and the connection's failure.
		open func(t *testing.T) (folder string, failure error)
		want string // %s is the folder
	}{
		{"an unwritable record folder", func(t *testing.T) (string, error) {
			parent := t.TempDir()
			if err := os.Chmod(parent, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
			folder := filepath.Join(parent, ".varveio", "db")
			store, err := sqlite.Open(t.Context(), filepath.Join(folder, "varve.db"))
			if err == nil {
				_ = store.Close()
				t.Skip("process can write under mode 0555")
			}
			if !errors.Is(err, fs.ErrPermission) {
				t.Fatal(err)
			}
			return folder, err
		}, "error: check that the record folder %s is accessible and writable\n" + step},
		{"a home folder that cannot be inspected", func(t *testing.T) (string, error) {
			folder := filepath.Join(t.TempDir(), ".varveio")
			return folder, &fs.PathError{Op: "stat", Path: folder, Err: fs.ErrPermission}
		}, "error: stat %s: permission denied\n" + step},
	} {
		t.Run(tc.name, func(t *testing.T) {
			folder, failure := tc.open(t)
			connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
				return nil, nil, failure
			}
			var stdout, stderr bytes.Buffer
			exit := Run(t.Context(), New(connect, connect, &stdout, &stderr, BuildInfo{}, Runners{}), []string{"register", folder})
			commandRun{stdout.String(), stderr.String(), exit}.check(t, commandRun{stderr: strings.ReplaceAll(tc.want, "%s", folder), exit: exitFailure})
		})
	}
}

// TestConnectNoteIsANote checks that a sentence the connection notes, such
// as an upgrade of the record, is written as a note in a human format and
// left out of JSON.
func TestConnectNoteIsANote(t *testing.T) {
	connect := func(_ context.Context, note func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		note("record upgraded from schema 1 to 2")
		return nil, nil, errors.New("connection refused")
	}

	t.Setenv("VARVE_ENDPOINT", "")
	for _, c := range []struct {
		args []string
		note bool
	}{
		{[]string{"status"}, true},
		{[]string{"status", "-o", "json"}, false},
	} {
		var stdout, stderr bytes.Buffer
		Run(t.Context(), New(connect, connect, &stdout, &stderr, BuildInfo{}, Runners{}), c.args)
		if got := strings.HasPrefix(stderr.String(), "note: record upgraded from schema 1 to 2\n"); got != c.note {
			t.Errorf("%q: stderr %q, want the note %t", c.args, stderr.String(), c.note)
		}
	}
}

// TestEmptyRecordTemporaryFolderPermission reports a read of a home with
// no record, whose empty record cannot be made under TMPDIR, by naming
// TMPDIR and without the step to set VARVE_HOME, which cannot fix it.
func TestEmptyRecordTemporaryFolderPermission(t *testing.T) {
	work := t.TempDir()
	temporary := filepath.Join(work, "tmp")
	if err := os.Mkdir(temporary, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(temporary, 0o700) })
	home := service.Home(filepath.Join(work, "fresh"))
	connect := func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		_, closeRecord, err := service.OpenReadBackend(ctx, home, "")
		if err == nil {
			_ = closeRecord()
			t.Skip("process can write under mode 0500")
		}
		if !errors.Is(err, fs.ErrPermission) {
			t.Fatal(err)
		}
		return nil, nil, err
	}

	t.Setenv("TMPDIR", temporary)
	t.Setenv("VARVE_ENDPOINT", "")
	var stdout, stderr bytes.Buffer
	root := New(connect, connect, &stdout, &stderr, BuildInfo{}, Runners{})
	exit := Run(t.Context(), root, []string{"ls"})
	message := stderr.String()
	if exit != 1 || stdout.Len() != 0 || !strings.Contains(message, "TMPDIR") ||
		strings.Contains(message, "VARVE_HOME") || strings.Contains(message, "fault in varve") {
		t.Fatalf("exit %d, stdout %q, stderr %q", exit, stdout.String(), message)
	}
}
