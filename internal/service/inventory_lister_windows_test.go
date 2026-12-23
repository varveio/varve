// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/testtemp"
)

// TestTheListingRefusesAReplacedWorkspaceOnWindows swaps a home junction
// because Windows can deny moving the workspace with its locks open.
func TestTheListingRefusesAReplacedWorkspaceOnWindows(t *testing.T) {
	t.Setenv(endLineVariable, "unexpected listing output")
	t.Setenv(endReportVariable, "unexpected listing report")

	home := t.TempDir()
	elsewhere := t.TempDir()
	link := filepath.Join(t.TempDir(), "home")
	testtemp.DirectoryLink(t, home, link)
	replacement := filepath.Join(elsewhere, "inventories", "storage")
	if err := os.MkdirAll(replacement, 0o700); err != nil {
		t.Fatal(err)
	}

	workspace, err := swathlist.OpenWorkspace(link, "inventories", "storage")
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()
	files := workspace.Files("inventory")
	ownership, err := workspace.CreateOwnership(files)
	if err != nil {
		t.Fatal(err)
	}
	defer ownership.Abandon()

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, elsewhere, link)

	executable, err := thisExecutable()
	if err != nil {
		t.Fatal(err)
	}
	child := swathlist.Command{Path: executable, Args: []string{swathlist.ChildArgument}, Env: os.Environ()}
	started, startErr := workspace.StartInventory(files, 1, swathlist.Listing{Source: home}, child, ownership, time.Second)
	if started != nil {
		// The fixture writes its report before emitting its one output line.
		_, _ = started.End()
	}
	if entries, err := os.ReadDir(replacement); err != nil || len(entries) != 0 {
		t.Errorf("the replacement workspace holds %v (%v), want it empty", entries, err)
	}
	if started != nil || startErr == nil || !strings.Contains(startErr.Error(), "prepare the listing child: the listing child's working directory does not match the held workspace") {
		t.Fatalf("StartInventory returned child=%t, err=%v, want a working directory mismatch during preparation", started != nil, startErr)
	}
}
