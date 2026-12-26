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

// TestOpenMemberDirectoryRefusesRegularFileWithoutExecute verifies that
// OpenMemberDirectory reports ERROR_DIRECTORY (not ERROR_ACCESS_DENIED) when
// a regular file stands where a directory is expected, even when its DACL
// grants read without FILE_EXECUTE.
func TestOpenMemberDirectoryRefusesRegularFileWithoutExecute(t *testing.T) {
	parent := t.TempDir()
	file := filepath.Join(parent, "data")
	if err := os.WriteFile(file, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	readOnly, err := windows.SecurityDescriptorFromString("D:P(A;;FR;;;" + user.User.Sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := readOnly.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(file, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		full, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
		if err != nil {
			return
		}
		if fullDACL, _, err := full.DACL(); err == nil {
			_ = windows.SetNamedSecurityInfo(file, windows.SE_FILE_OBJECT,
				windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, fullDACL, nil)
		}
	})

	dir, err := OpenDirectory(t.Context(), parent)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()

	opened, err := OpenMemberDirectory(t.Context(), dir, "data")
	if opened != nil {
		opened.Close()
	}
	if !errors.Is(err, windows.ERROR_DIRECTORY) || RefusedAsLink(dir, "data", err) {
		t.Fatalf("OpenMemberDirectory(data) = %v (RefusedAsLink=%t), want ERROR_DIRECTORY and not a link", err, RefusedAsLink(dir, "data", err))
	}
}
