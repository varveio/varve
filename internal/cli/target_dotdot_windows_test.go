// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/fileuri"
)

func TestWriteDotDotAfterUninspectableWindowsComponent(t *testing.T) {
	root := t.TempDir()
	pick := filepath.Join(root, "pick")
	if err := os.Mkdir(pick, 0o700); err != nil {
		t.Fatal(err)
	}

	// Inject the exact Lstat refusal so the assertion is independent of
	// the account's ACLs and Windows' fallback calls for file attributes.
	locked := filepath.Join(root, "locked")
	lstat := func(path string) (os.FileInfo, error) {
		if path != locked {
			t.Fatalf("inspected %q, want %q", path, locked)
		}
		return nil, &os.PathError{Op: "Lstat", Path: path, Err: windows.ERROR_ACCESS_DENIED}
	}

	const word = `.\locked\..\pick`
	err := rejectDotDotAfterLink(word, root, pick, fileuri.WindowsComponents(word), lstat)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath ||
		failure.Details()["reason"] != "dotdot_across_link" || failure.Details()["path"] != word {
		t.Errorf("write path guard = %v, want INVALID_PATH/dotdot_across_link", err)
	}

	absent := `.\absent\..\pick`
	if err := rejectDotDotAfterLink(absent, root, pick, fileuri.WindowsComponents(absent), os.Lstat); err != nil {
		t.Errorf("write path guard rejected an absent component: %v", err)
	}
}
