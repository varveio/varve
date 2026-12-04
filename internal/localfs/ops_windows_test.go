// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/testtemp"
)

func TestWindowsRootedOpenRefusesEscapeAndLink(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "data")
	outside := filepath.Join(parent, "outside")
	for _, path := range []string{root, outside, filepath.Join(root, "inside")} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	opened, err := nativeOperations{}.openRoot(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()

	inside, err := openSearchAt(int(opened.Fd()), "inside")
	if err != nil {
		t.Fatal(err)
	}
	inside.Close()
	for _, name := range []string{`..\outside`, outside} {
		if directory, err := openSearchAt(int(opened.Fd()), name); err == nil {
			directory.Close()
			t.Errorf("opened %q outside the root", name)
		}
	}

	t.Run("link within root", func(t *testing.T) {
		testtemp.Symlink(t, filepath.Join(root, "inside"), filepath.Join(root, "link"))
		if directory, err := openSearchAt(int(opened.Fd()), "link"); err == nil {
			directory.Close()
			t.Fatal("followed a selected link inside the root")
		}
	})
}

// A WebDAV UNC path is refused before Swath opens anything: every error
// Swath's opens return is its own *os.PathError, and this one is bare.
func TestOpenDirectoryRefusesAWebDAVAnchorBeforeOpening(t *testing.T) {
	path := `\\varve.invalid@SSL\share\data`
	for name, open := range map[string]func(context.Context, string) (*os.File, error){
		"read":   OpenDirectory,
		"search": OpenSearchDirectory,
	} {
		opened, err := open(t.Context(), path)
		if opened != nil {
			opened.Close()
		}
		var pathErr *os.PathError
		if !errors.Is(err, windows.ERROR_INVALID_NAME) || errors.As(err, &pathErr) {
			t.Errorf("%s open of %s = %v, want ERROR_INVALID_NAME before any open", name, path, err)
		}
	}
}
