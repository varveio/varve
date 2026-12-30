// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package quantity

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSwathReadsTheSameQuantities compares the table of sizes, durations and
// times with the copy that the pinned Swath module checks its own parsers
// against. Varve passes a report format's size or time on as typed, so the two
// must read one grammar. Swath compares its copy with Varve's too; this fails
// when either file changes without the other.
func TestSwathReadsTheSameQuantities(t *testing.T) {
	command := exec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Dir}}", "github.com/varveio/swath")
	command.Dir = "../.."
	var problems bytes.Buffer
	command.Stderr = &problems
	module, err := command.Output()
	if err != nil {
		t.Fatalf("find the Swath module: %v\n%s", err, &problems)
	}
	theirs, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(module)), "internal", "units", "testdata", "quantities.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	ours, err := os.ReadFile("../../api/v1/spec/quantities.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ours, theirs) {
		t.Error("api/v1/spec/quantities.golden.json differs from the pinned Swath's internal/units/testdata/quantities.golden.json: change both files, then the pin")
	}
}
