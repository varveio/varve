// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/testtemp"
)

func TestDefaultSocketPathUsesRuntimeDirectoryAndFallback(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux path contract")
	}
	runtimeDirectory := filepath.Join(t.TempDir(), "runtime")
	if err := os.Mkdir(runtimeDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", runtimeDirectory)
	got := SocketPath()
	if want := filepath.Join(runtimeDirectory, "varveio", "varve.sock"); got != want {
		t.Errorf("SocketPath() = %q, want %q", got, want)
	}

	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(t.TempDir(), "missing"))
	got = SocketPath()
	if want := filepath.Join(os.TempDir(), fmt.Sprintf("varveio-%d", os.Getuid()), "varve.sock"); got != want {
		t.Errorf("fallback SocketPath() = %q, want %q", got, want)
	}
}

func TestResolveHomeDefaultsToHomeDirectory(t *testing.T) {
	home := t.TempDir()
	testtemp.Home(t, home, "")

	got, err := ResolveHome()
	if want := Home(filepath.Join(home, ".varveio")); err != nil || got != want {
		t.Fatalf("ResolveHome() = (%q, %v), want %q", got, err, want)
	}
	if want := filepath.Join(home, ".varveio", "db", "varve.db"); got.DatabasePath() != want {
		t.Fatalf("DatabasePath() = %q, want %q", got.DatabasePath(), want)
	}
	if want := filepath.Join(home, ".varveio", "inventories"); got.InventoriesDirectory() != want {
		t.Fatalf("InventoriesDirectory() = %q, want %q", got.InventoriesDirectory(), want)
	}
}

func TestResolveHomeWithoutUserHome(t *testing.T) {
	testtemp.Home(t, "", "")
	_, err := ResolveHome()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || !strings.Contains(failure.Message(), "set VARVE_HOME") {
		t.Fatalf("ResolveHome() error = %v, want UNAVAILABLE with record folder guidance", err)
	}
}

func TestResolveHomeUsesVarveHome(t *testing.T) {
	directory := t.TempDir()
	t.Chdir(directory)
	t.Setenv("VARVE_HOME", "experiment")

	got, err := ResolveHome()
	if want := Home(filepath.Join(directory, "experiment")); err != nil || got != want {
		t.Fatalf("ResolveHome() = (%q, %v), want %q", got, err, want)
	}
}

// TestResolveHomeRefusesFlatLayout refuses a home that holds varve.db
// directly and no db/varve.db, for VARVE_HOME and the default home alike,
// and moves nothing. The refusal is UNAVAILABLE, not a fault of varve.
func TestResolveHomeRefusesFlatLayout(t *testing.T) {
	user := t.TempDir()
	explicit := t.TempDir()

	for _, test := range []struct {
		setting string
		home    string
	}{
		{setting: explicit, home: explicit},
		{setting: "", home: filepath.Join(user, ".varveio")},
	} {
		testtemp.Home(t, user, test.setting)
		flat := filepath.Join(test.home, "varve.db")
		writeDatabaseFile(t, flat)

		got, err := ResolveHome()
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable {
			t.Fatalf("ResolveHome() = (%q, %v), want the flat layout refused as UNAVAILABLE", got, err)
		}
		for _, want := range []string{flat, filepath.Join(test.home, "db", "varve.db")} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q does not name %q", err, want)
			}
		}
		if _, err := os.Stat(flat); err != nil {
			t.Fatalf("flat database after the refusal: %v", err)
		}

		writeDatabaseFile(t, filepath.Join(test.home, "db", "varve.db"))
		if got, err := ResolveHome(); err != nil || got != Home(test.home) {
			t.Fatalf("ResolveHome() with db/varve.db = (%q, %v), want %q", got, err, test.home)
		}
	}
}

// TestResolveHomeRefusesAFolderThatIsNotVarves refuses a home whose db
// folder holds something other than a varve database, and accepts an empty
// one.
func TestResolveHomeRefusesAFolderThatIsNotVarves(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VARVE_HOME", home)
	databaseDirectory := filepath.Join(home, "db")
	if err := os.Mkdir(databaseDirectory, 0o755); err != nil {
		t.Fatal(err)
	}

	if got, err := ResolveHome(); err != nil || got != Home(home) {
		t.Fatalf("ResolveHome() with an empty db folder = (%q, %v), want %q", got, err, home)
	}

	if err := os.WriteFile(filepath.Join(databaseDirectory, "schema.sql"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(databaseDirectory)
	if err != nil {
		t.Fatal(err)
	}

	got, err := ResolveHome()
	if err == nil || !strings.Contains(err.Error(), databaseDirectory) || !strings.Contains(err.Error(), "VARVE_HOME") {
		t.Fatalf("ResolveHome() with a project's db folder = (%q, %v), want a refusal naming %s", got, err, databaseDirectory)
	}
	info, err := os.Stat(databaseDirectory)
	if err != nil || info.Mode() != before.Mode() || !os.SameFile(info, before) ||
		(runtime.GOOS != "windows" && info.Mode().Perm() != 0o755) {
		t.Fatalf("db folder after the refusal = (%v, %v), want it unchanged", info, err)
	}
}

// TestResolveHomeRefusesALinkedDatabaseFolder covers a db entry that is a
// symbolic link with no database behind it: it is refused, not followed.
func TestResolveHomeRefusesALinkedDatabaseFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VARVE_HOME", home)
	databaseDirectory := filepath.Join(home, "db")
	testtemp.DirectoryLink(t, t.TempDir(), databaseDirectory)

	got, err := ResolveHome()
	if err == nil || !strings.Contains(err.Error(), databaseDirectory) || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("ResolveHome() with a linked db folder = (%q, %v), want a refusal naming %s", got, err, databaseDirectory)
	}
}

// TestResolveHomeIgnoresDotVarve covers first use beside another tool's record.
func TestResolveHomeIgnoresDotVarve(t *testing.T) {
	home := t.TempDir()
	testtemp.Home(t, home, "")
	writeDatabaseFile(t, filepath.Join(home, ".varve", "varve.db"))

	want := Home(filepath.Join(home, ".varveio"))
	if err := os.Mkdir(string(want), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveHome()
	if err != nil || got != want {
		t.Fatalf("ResolveHome() = (%q, %v), want (%q, nil)", got, err, want)
	}
}

func writeDatabaseFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestServerDoesNotCapSynchronousResponseWrites(t *testing.T) {
	if server := newServer(nil); server.WriteTimeout != 0 {
		t.Fatalf("WriteTimeout = %v, want 0", server.WriteTimeout)
	}
}

// largeAnswer is an API that answers each request with far more than a
// connection holds unread, and says on written how its write ended.
type largeAnswer struct {
	readOnly bool
	written  chan error
}

func (api largeAnswer) ReadOnly() bool { return api.readOnly }

func (api largeAnswer) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	chunk := make([]byte, 1<<20)
	for range 256 {
		if _, err := w.Write(chunk); err != nil {
			api.written <- err
			return
		}
	}
	api.written <- nil
}

// TestReadOnlySocketEndsAnAnswerNotTaken serves a read-only API whose
// answer is far larger than a connection holds, to a client that sends its
// request and reads nothing: the write ends at ReadOnlyWriteTimeout, and
// the answer is not held after it.
func TestReadOnlySocketEndsAnAnswerNotTaken(t *testing.T) {
	previous := server.ReadOnlyWriteTimeout
	server.ReadOnlyWriteTimeout = 200 * time.Millisecond
	t.Cleanup(func() { server.ReadOnlyWriteTimeout = previous })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	api := largeAnswer{readOnly: true, written: make(chan error, 1)}
	ctx, stop := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- serveSocket(ctx, listener, api) }()
	t.Cleanup(func() {
		stop()
		<-served
	})

	client, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	if _, err := io.WriteString(client, "GET / HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-api.written:
		if err == nil {
			t.Error("the whole answer was written to a client that read none of it")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the answer is still being written to a client that takes none of it")
	}
}

// TestOnlyAReadOnlyListenerEndsItsWrites gives a listener of a read-only
// API ReadOnlyWriteTimeout, and of any other API no write timeout.
func TestOnlyAReadOnlyListenerEndsItsWrites(t *testing.T) {
	if got := newServer(largeAnswer{readOnly: true}).WriteTimeout; got != server.ReadOnlyWriteTimeout {
		t.Errorf("read-only write timeout = %v, want %v", got, server.ReadOnlyWriteTimeout)
	}
	if got := newServer(largeAnswer{}).WriteTimeout; got != 0 {
		t.Errorf("write timeout = %v, want none", got)
	}
}
