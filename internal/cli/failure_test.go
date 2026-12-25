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
	"syscall"
	"testing"

	"github.com/varveio/varve/internal/apierr"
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
		{"to add it", thisHost().commandLine("varve storage add", "/mnt/a b\x07")},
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

// TestUnwritableRecordFolder opens a record in a folder that permissions
// or a read-only mount keep from being written, and checks that the message
// names the folder and ends with the step api/v1/spec/cli/errors.md gives
// (The unwritable record step). It opens a record to hold the wiring: the
// step depends on the store's error keeping the system's.
func TestUnwritableRecordFolder(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		unixOnly bool
		folder   func(parent string) string
		open     func(ctx context.Context, path string) (*sqlite.Store, error)
	}{
		{
			// An empty file is a record at schema version 0, the oldest.
			name:   "a record that needs its schema upgraded",
			args:   []string{"status"},
			folder: func(parent string) string { return parent },
			open: func(ctx context.Context, path string) (*sqlite.Store, error) {
				store, _, err := sqlite.OpenRead(ctx, path)
				return store, err
			},
		},
		{
			// No test mounts a filesystem here: this is the store's
			// refusal of a folder on a read-only mount. EROFS is an
			// error of Unix.
			name:     "a folder on a read-only mount",
			args:     []string{"status"},
			unixOnly: true,
			folder:   func(parent string) string { return parent },
			open: func(_ context.Context, path string) (*sqlite.Store, error) {
				folder := filepath.Dir(path)
				cause := &fs.PathError{Op: "write", Path: folder, Err: syscall.EROFS}
				return nil, apierr.Wrap(apierr.CodeUnavailable, "check that the record folder "+folder+" is accessible and writable", nil, apierr.RecordFailure(cause))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unixOnly && runtime.GOOS == "windows" {
				t.Skip("EROFS is an error of Unix")
			}

			parent := t.TempDir()
			folder := tc.folder(parent)
			path := filepath.Join(folder, "varve.db")
			if folder == parent {
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chmod(parent, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
			connect := func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
				store, err := tc.open(ctx, path)
				if err == nil {
					_ = store.Close()
					t.Skip("process can write under mode 0555")
				}
				return nil, nil, err
			}

			t.Setenv("VARVE_ENDPOINT", "")
			var stdout, stderr bytes.Buffer
			root := New(connect, connect, &stdout, &stderr, BuildInfo{}, Runners{})
			exit := Run(t.Context(), root, tc.args)
			message := stderr.String()
			if exit != 1 || stdout.Len() != 0 || !strings.Contains(message, folder) ||
				!strings.HasSuffix(message, "\n  to use another record folder: set VARVE_HOME to a writable directory\n") ||
				strings.Contains(message, "fault in varve") {
				t.Fatalf("exit %d, stdout %q, stderr %q", exit, stdout.String(), message)
			}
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
