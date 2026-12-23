// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testtemp_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// TestUnreadableTreeTakesEffectOnCI holds that the CI runner's Windows obeys
// the deny rules of UnreadableTree. The fixture skips its caller where it
// does not, which a run without -v does not show, so on GitHub Actions that
// is a failure here: a green run there means the tests of a denied file ran.
// Elsewhere the fixture's skip stands.
func TestUnreadableTreeTakesEffectOnCI(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "folder")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// The fixture ends a test it skips, so it runs in one of its own.
	denied := false
	t.Run("deny", func(t *testing.T) {
		testtemp.UnreadableTree(t, folder, file)
		denied = true
	})
	if !denied && os.Getenv("GITHUB_ACTIONS") == "true" {
		t.Fatal("UnreadableTree did not deny on the CI runner: the tests of a denied file did not run")
	}
}
