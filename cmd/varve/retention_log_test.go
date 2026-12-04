// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// TestADirectRetentionFailureLogsNothing lists a Filesystem three times
// through the binary's own in-process connection, with the folder of the
// first inventory made read-only after it is written: settling the third
// drops the first, whose files cannot then be removed. The command
// succeeds, logs nothing, and with -o json its stdout is exactly one JSON
// document and its stderr is empty.
func TestADirectRetentionFailureLogsNothing(t *testing.T) {
	if testtemp.IsRoot() {
		t.Skip("root can remove files from a read-only folder")
	}
	scratch := t.TempDir()
	home := filepath.Join(scratch, "home")
	work := filepath.Join(scratch, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("atlas\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) (string, string) {
		t.Helper()
		process := varveProcess(t, home, args)
		var stdout, stderr bytes.Buffer
		process.Stdout, process.Stderr = &stdout, &stderr
		if err := process.Run(); err != nil {
			logs, _ := filepath.Glob(filepath.Join(home, "inventories", "*", "*.log"))
			for _, name := range logs {
				data, _ := os.ReadFile(name)
				t.Logf("%s:\n%s", name, data)
			}
			t.Fatalf("%v: %v\nstdout: %s\nstderr: %s", args, err, &stdout, &stderr)
		}
		return stdout.String(), stderr.String()
	}
	create := func() (inventory struct {
		Status   string `json:"status"`
		Location string `json:"location"`
		InUse    bool   `json:"in_use"`
	}, stdout, stderr string) {
		t.Helper()
		stdout, stderr = run("inventory", "create", "work", "-o", "json")
		var result struct {
			Inventory json.RawMessage `json:"inventory"`
		}
		decoder := json.NewDecoder(bytes.NewReader([]byte(stdout)))
		if err := decoder.Decode(&result); err != nil {
			t.Fatalf("stdout is not one JSON document: %v\n%s", err, stdout)
		}
		if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			t.Fatalf("stdout holds more than one JSON document (%v):\n%s", err, stdout)
		}
		if err := json.Unmarshal(result.Inventory, &inventory); err != nil {
			t.Fatal(err)
		}
		return inventory, stdout, stderr
	}

	run("storage", "add", work, "--slug", "work")
	first, _, _ := create()
	if first.Location == "" {
		t.Fatalf("the first inventory has no folder: %+v", first)
	}
	holdRetentionFiles(t, first.Location)
	create()

	third, stdout, stderr := create()
	if third.Status != "completed" || !third.InUse {
		t.Fatalf("the third inventory = %+v\n%s", third, stdout)
	}
	if _, err := os.Stat(first.Location); err != nil {
		t.Fatalf("the dropped inventory's folder was removed, so nothing failed: %v", err)
	}
	if stderr != "" {
		t.Fatalf("direct mode logged:\n%s", stderr)
	}
}
