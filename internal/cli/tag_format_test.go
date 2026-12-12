// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"path/filepath"
	"regexp"
	"testing"

	"github.com/varveio/varve/internal/service"
)

// TestTagWriteFormatFromEnvironment checks that tag prints a table receipt
// for VARVE_OUTPUT=wide and rejects an explicit -o wide.
func TestTagWriteFormatFromEnvironment(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	run := func(args ...string) (string, string, int) {
		return noteSession(t, home)(args...)
	}
	if _, stderr, status := run("storage", "add", "s3://example-archive", "--slug", "archive", "--s3-region", "us-east-1", "--live-listing=false"); status != 0 {
		t.Fatalf("storage add exited %d: %s", status, stderr)
	}

	stdout, stderr, status := run("tag", "archive:sample", "project=test", "-o", "wide", "--no-refresh")
	if status != 2 || stdout != "" || stderr != "error: varve tag has no -o wide\n  see: varve tag --help\n" {
		t.Errorf("tag -o wide: exit %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	t.Setenv("VARVE_OUTPUT", "wide")
	stdout, stderr, status = run("tag", "archive:sample", "project=test", "--no-refresh")
	const want = "Registered archive:sample\n" +
		"Path:           archive:sample\n" +
		"Registered:     TIME\n" +
		"Tags:           project=test\n" +
		"Path measured:  never\n"
	// Nothing says whether the key is there, so the receipt says how a
	// folder is written.
	if status != 0 || receiptRegistrationTime.ReplaceAllString(stdout, "Registered:     TIME") != want || stderr != "note: a folder of a Bucket ends in /: archive:sample/\n" {
		t.Errorf("tag with VARVE_OUTPUT=wide: exit %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

// receiptRegistrationTime matches the variable timestamp on a registration line.
var receiptRegistrationTime = regexp.MustCompile(`(?m)^Registered:     [0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2} UTC$`)
