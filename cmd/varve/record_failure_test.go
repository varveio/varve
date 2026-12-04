// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// TestADirectRecordFailureLogsNothing tags a path through the binary's own
// in-process connection while the record cannot be written: the command
// fails with the one error it reports, and no log line is written, so with
// -o json stderr is exactly one JSON error document.
func TestADirectRecordFailureLogsNothing(t *testing.T) {
	if testtemp.IsRoot() {
		t.Skip("root can write a read-only record")
	}
	home, _ := seedHome(t)
	t.Setenv("VARVE_HOME", string(home))
	ctx := t.Context()

	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	database := home.DatabasePath()
	if err := os.Chmod(database, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(database, 0o600) })

	text := execute(ctx, connectLocal, "tag", "work:lab/atlas", "project=atlas")
	expect(t, text, 1, `^$`, `^error: the record cannot be written`)

	failed := execute(ctx, connectLocal, "tag", "work:lab/atlas", "project=atlas", "-o", "json")
	var document struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(failed.stderr)))
	if err := decoder.Decode(&document); err != nil {
		t.Fatalf("stderr is not one JSON document: %v\n%s", err, failed.stderr)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		t.Fatalf("stderr holds more than one JSON document (%v):\n%s", err, failed.stderr)
	}
	if failed.status != 1 || failed.stdout != "" || document.Error.Code != "UNAVAILABLE" {
		t.Fatalf("exit %d, stdout %q, code %q", failed.status, failed.stdout, document.Error.Code)
	}

	if log.Len() != 0 {
		t.Fatalf("direct mode logged:\n%s", log.String())
	}
}
