// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package winhandle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func openHandle(t *testing.T, path string) windows.Handle {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return windows.Handle(file.Fd())
}

func TestFinalPathGrowsPastFirstGuess(t *testing.T) {
	deep := t.TempDir()
	for len(deep) <= windows.MAX_PATH {
		deep = filepath.Join(deep, strings.Repeat("d", 40))
	}
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	handle := openHandle(t, deep)

	whole, err := FinalPath(handle, VolumeNameDOS, StripPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if len(whole) <= windows.MAX_PATH || !strings.HasSuffix(whole, filepath.Base(deep)) {
		t.Fatalf("FinalPath = %q, want a path over %d characters ending in %q", whole, windows.MAX_PATH, filepath.Base(deep))
	}
	for _, size := range []int{0, 1, 2} {
		if got, err := finalPath(handle, VolumeNameDOS, StripPrefix, size); err != nil || got != whole {
			t.Errorf("finalPath from %d code units = (%q, %v), want %q", size, got, err, whole)
		}
	}
}

func TestFinalPathKeepsOrStripsPrefix(t *testing.T) {
	handle := openHandle(t, t.TempDir())

	kept, err := FinalPath(handle, VolumeNameDOS, KeepPrefix)
	if err != nil {
		t.Fatal(err)
	}
	stripped, err := FinalPath(handle, VolumeNameDOS, StripPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(kept, `\\?\`) || stripped != strings.TrimPrefix(kept, `\\?\`) {
		t.Errorf("kept %q and stripped %q, want the same path with and without \\\\?\\", kept, stripped)
	}

	guid, err := FinalPath(handle, VolumeNameGUID, StripPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := SplitVolumeGUIDPath(guid); !ok {
		t.Errorf("FinalPath with VolumeNameGUID = %q, want a volume GUID path", guid)
	}
}

func TestStripPrefix(t *testing.T) {
	for path, want := range map[string]string{
		`\\?\C:\work\data`:          `C:\work\data`,
		`\\?\d:\`:                   `d:\`,
		`\\?\UNC\server\share\work`: `\\server\share\work`,
		`\\?\Volume{1234}\work`:     `\\?\Volume{1234}\work`,
		`\\?\1:\work`:               `\\?\1:\work`,
		`C:\work`:                   `C:\work`,
	} {
		if got := stripPrefix(path); got != want {
			t.Errorf("stripPrefix(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestSplitVolumeGUIDPath(t *testing.T) {
	const root = `\\?\Volume{0b6f1a2c-3d4e-4f50-8a9b-0c1d2e3f4a5b}\`
	for path, rest := range map[string]string{
		root:                       "",
		root + `work\data`:         `work\data`,
		`\??\` + root[4:]:          "",
		`\??\` + root[4:] + `work`: `work`,
	} {
		volume, got, ok := SplitVolumeGUIDPath(path)
		if !ok || volume != root || got != rest {
			t.Errorf("SplitVolumeGUIDPath(%q) = (%q, %q, %t), want (%q, %q, true)", path, volume, got, ok, root, rest)
		}
	}

	for _, path := range []string{
		``,
		`C:\work`,
		`\\?\C:\work`,
		`\\?\UNC\server\share`,
		`\\?\Volume{}\`,
		`\\?\Volume{1234}`,
		`\\?\Volume{12\34}\`,
		`\\?\Volume{12{34}\`,
		`\\?\Volume{0b6f1a2c-3d4e-4f50-8a9b-0c1d2e3f4a5}\`,
		`\\?\Volume{0b6f1a2c-3d4e-4f50-8a9b-0c1d2e3f4a5g}\`,
		`\\?\Volume{0b6f1a2c-3d4e-4f50-8a9b0-c1d2e3f4a5b}\`,
		`\\?\volume{1234}\`,
		`Volume{1234}\`,
		`\\.\Volume{1234}\`,
	} {
		if volume, rest, ok := SplitVolumeGUIDPath(path); ok {
			t.Errorf("SplitVolumeGUIDPath(%q) = (%q, %q, true), want refusal", path, volume, rest)
		}
	}
}
