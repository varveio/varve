// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/varveio/varve/internal/service"
)

// TestUpgradeNote runs commands on a record that release 0.3.0 left, at
// schema version 2. With -o json, the run that upgrades it writes nothing
// on standard error but its JSON error. In table output, the run that
// upgrades it writes the note once, saying earlier releases can no longer
// open the record, and a later run, which finds nothing to upgrade,
// writes none.
func TestUpgradeNote(t *testing.T) {
	ctx := t.Context()
	note := regexp.MustCompile(`(?m)^note: record upgraded from schema 2 to \d+; earlier releases of Varve can no longer open it$`)

	t.Setenv("VARVE_HOME", string(versionTwoHome(t)))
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
	if later := execute(ctx, connectLocal, "status"); later.status != 0 || note.MatchString(later.stderr) {
		t.Fatalf("after the JSON run: exit %d, stderr %q, want no note", later.status, later.stderr)
	}

	t.Setenv("VARVE_HOME", string(versionTwoHome(t)))
	first := execute(ctx, connectLocal, "status")
	if got := note.FindAllString(first.stderr, -1); first.status != 0 || len(got) != 1 {
		t.Fatalf("exit %d, stderr %q, want the note once", first.status, first.stderr)
	}
	if second := execute(ctx, connectLocal, "status"); second.status != 0 || note.MatchString(second.stderr) {
		t.Fatalf("second run: exit %d, stderr %q, want no note", second.status, second.stderr)
	}
}

// versionTwoHome makes a home whose record is at schema version 2, as
// release 0.3.0 leaves it, by applying the record's migrations up to it.
func versionTwoHome(t *testing.T) service.Home {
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
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, os.DirFS(filepath.Join("..", "..", "internal", "sqlite", "migrations")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return home
}
