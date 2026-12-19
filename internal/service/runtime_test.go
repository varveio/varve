// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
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
