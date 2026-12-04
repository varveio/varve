// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/service"
)

func TestBatchInvalidItemEscapesNUL(t *testing.T) {
	const typed = "s3://example-archive/key"

	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	run := noteSession(t, home)
	if _, stderr, status := run("storage", "add", "s3://example-archive", "--slug", "archive", "--s3-region", "us-east-1", "--live-listing=false"); status != 0 {
		t.Fatalf("storage add: %d %s", status, stderr)
	}

	dir := t.TempDir()
	invalid := filepath.Join(dir, "invalid.json")
	if err := os.WriteFile(invalid, []byte(`{"items": [{"path": "x\u0000y"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	const want = `invalid archive:keyx\u{0}y: "keyx\u{0}y" is not a valid path for this storage` + "\n"
	args := []string{"register", typed, "--file", invalid}
	for _, args := range [][]string{args, append(args, "--dry-run")} {
		stdout, stderr, exit := run(args...)
		if exit != 1 || stdout != want || stderr != "" {
			t.Errorf("dry-run=%v: exit %d, stdout %q, stderr %q; want exit 1, stdout %q and empty stderr", len(args) == 5, exit, stdout, stderr, want)
		}
	}
}
