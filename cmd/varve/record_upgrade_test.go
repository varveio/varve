// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

// TestV04RecordRefused runs commands on a legacy v0.4 record (Varve
// application_id with user_version 0). With -o json, stderr holds one JSON
// error document; with text output, Varve refuses the legacy record cleanly
// without modifying it (user_version stays 0).
func TestV04RecordRefused(t *testing.T) {
	ctx := t.Context()

	home := v04LegacyHome(t)
	t.Setenv("VARVE_HOME", string(home))
	failed := execute(ctx, connectLocal, "show", "work:missing", "-o", "json")
	decoder := json.NewDecoder(bytes.NewReader([]byte(failed.stderr)))
	if err := decoder.Decode(&struct{}{}); err != nil {
		t.Fatalf("stderr is not one JSON document: %v\n%s", err, failed.stderr)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		t.Fatalf("stderr holds more than one JSON document (%v):\n%s", err, failed.stderr)
	}
	if failed.status != 1 || failed.stdout != "" {
		t.Fatalf("exit %d, stdout %q", failed.status, failed.stdout)
	}
	if version := recordUserVersion(t, home); version != 0 {
		t.Fatalf("user_version = %d after JSON refusal, want 0", version)
	}

	home = v04LegacyHome(t)
	t.Setenv("VARVE_HOME", string(home))
	text := execute(ctx, connectLocal, "status")
	if text.status != 1 || text.stdout != "" || !strings.Contains(text.stderr, "a Varve 0.4 release candidate wrote this record") {
		t.Fatalf("status on v0.4 record: exit %d, stdout %q, stderr %q; want exit 1 naming a 0.4 release candidate", text.status, text.stdout, text.stderr)
	}
	if version := recordUserVersion(t, home); version != 0 {
		t.Fatalf("user_version = %d after text refusal, want 0", version)
	}
}

// TestARefusedStartLeavesAnOlderRecordAsItWas starts serve and ui on a
// legacy v0.4 record where each refuses to start for what it can check
// without the record: a socket folder other accounts can open, or a listen
// address already taken. Each exits 1, and the record keeps user_version 0.
func TestARefusedStartLeavesAnOlderRecordAsItWas(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	address := taken.Addr().String()

	for _, tc := range []struct {
		name       string
		unixSocket bool
		args       func(t *testing.T) []string
	}{
		{"serve, socket folder open to others", true, func(t *testing.T) []string {
			folder := testtemp.SocketDirectory(t)
			if err := os.Chmod(folder, 0o755); err != nil {
				t.Fatal(err)
			}
			return []string{"serve", "--socket", filepath.Join(folder, "s")}
		}},
		{"serve, listen address taken", true, func(t *testing.T) []string {
			return []string{"serve", "--socket", filepath.Join(testtemp.SocketDirectory(t), "s"), "--listen", address}
		}},
		{"ui, listen address taken", false, func(*testing.T) []string {
			return []string{"ui", "--no-open", "--listen", address}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unixSocket {
				skipUnixSocket(t)
			}
			isolateEndpointEnvironment(t)
			home := v04LegacyHome(t)
			t.Setenv("VARVE_HOME", string(home))

			var stderr bytes.Buffer
			status := cli.Run(t.Context(), newRoot(io.Discard, &stderr, func() {}), tc.args(t))
			if status != 1 || strings.Contains(stderr.String(), "upgraded") {
				t.Fatalf("exit %d, stderr %q; want a refusal and no upgrade", status, stderr.String())
			}
			if version := recordUserVersion(t, home); version != 0 {
				t.Errorf("record user_version = %d after the refusal, want 0", version)
			}
		})
	}
}

// recordUserVersion returns PRAGMA user_version of home's record.
func recordUserVersion(t *testing.T, home service.Home) int64 {
	t.Helper()

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(home.DatabasePath()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int64
	if err := db.QueryRowContext(t.Context(), `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	return version
}

// v04LegacyHome creates a home whose SQLite database carries Varve's
// application_id and user_version 0 (the pre-v0.5 format epoch).
func v04LegacyHome(t *testing.T) service.Home {
	t.Helper()

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	database := home.DatabasePath()
	if err := os.MkdirAll(filepath.Dir(database), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(database)+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`PRAGMA application_id = 1448236593`,
		`PRAGMA user_version = 0`,
		`CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))`,
		`INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1), (12, 1)`,
	} {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return home
}
