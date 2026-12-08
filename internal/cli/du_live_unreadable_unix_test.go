// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cli_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
)

// TestDuLiveMarksAnUnreadableFolder reads a folder that holds a child the
// user cannot read (issue #14): its row says it is unreadable, never 0 B.
func TestDuLiveMarksAnUnreadableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder of mode 000")
	}
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"data/open", "data/locked"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"data/open/a.txt", "data/locked/b.txt"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("alpha\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	locked := filepath.Join(root, "data", "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		relative, err := filepath.Rel(root, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: root, Path: filepath.ToSlash(relative), Mount: "test"}, err
	}))

	run := noteSession(t, service.Home(filepath.Join(t.TempDir(), "home")))
	if _, stderr, status := run("storage", "add", root, "--slug", "work", "--no-refresh"); status != 0 {
		t.Fatalf("storage add: exit %d, stderr %q", status, stderr)
	}

	stdout, stderr, status := run("du", "work:data", "--live", "-o", "json")
	var answer apiv1.PathUsage
	if status != 0 || json.Unmarshal([]byte(stdout), &answer) != nil {
		t.Fatalf("du -o json: exit %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	issues := map[string]string{}
	for _, child := range answer.Children {
		issue := "none"
		if child.Issue != nil {
			issue = string(*child.Issue)
		}
		issues[*child.Path] = issue
	}
	if issues["data/locked"] != string(apiv1.EntryIssuePermissionDenied) || issues["data/open"] != "none" {
		t.Errorf("child issues = %v; want data/locked permission_denied and data/open none", issues)
	}
	if answer.Coverage != apiv1.CoverageTruncated || answer.UnreadEntriesOnly == nil || *answer.UnreadEntriesOnly != 1 {
		t.Errorf("coverage = %s, unread_entries_only = %v; want truncated with 1", answer.Coverage, answer.UnreadEntriesOnly)
	}

	stdout, stderr, status = run("du", "work:data", "--live", "-o", "wide")
	var row string
	for line := range strings.SplitSeq(stdout, "\n") {
		if strings.HasPrefix(line, "locked") {
			row = line
		}
	}
	if status != 0 || !strings.Contains(row, "unreadable") || strings.Contains(row, "0 B") {
		t.Errorf("du -o wide: exit %d, locked row %q, stdout %q, stderr %q; want unreadable in place of 0 B", status, row, stdout, stderr)
	}
	if !strings.Contains(stderr, "note: 1 entry could not be read") {
		t.Errorf("du -o wide stderr = %q; want the unread-entries note", stderr)
	}
}
