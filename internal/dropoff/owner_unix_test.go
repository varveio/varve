// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package dropoff

import (
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/varveio/varve/internal/localfs"
)

type syntheticDirInfo struct {
	isDir bool
	sys   any
}

func (s syntheticDirInfo) Name() string { return "drop-offs" }
func (s syntheticDirInfo) Size() int64  { return 0 }
func (s syntheticDirInfo) Mode() fs.FileMode {
	if s.isDir {
		return fs.ModeDir | 0o700
	}
	return 0o600
}
func (s syntheticDirInfo) ModTime() time.Time { return time.Time{} }
func (s syntheticDirInfo) IsDir() bool        { return s.isDir }
func (s syntheticDirInfo) Sys() any           { return s.sys }

func TestCheckOwnerInfo(t *testing.T) {
	dir, err := localfs.OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()

	info, err := dir.Stat()
	if err != nil {
		t.Fatal(err)
	}
	euid := os.Geteuid()

	if err := checkOwnerInfo(info, euid); err != nil {
		t.Fatalf("checkOwnerInfo(matching uid) = %v, want nil", err)
	}
	if err := checkOwnerInfo(info, euid+1); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("checkOwnerInfo(foreign uid) = %v, want ErrNotOwned", err)
	}
	if err := checkOwnerInfo(syntheticDirInfo{isDir: true, sys: nil}, euid); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("checkOwnerInfo(unknown sys) = %v, want ErrNotOwned", err)
	}
	if err := checkOwnerInfo(syntheticDirInfo{isDir: false, sys: info.Sys()}, euid); !errors.Is(err, localfs.ErrNotFolder) {
		t.Fatalf("checkOwnerInfo(non-dir) = %v, want ErrNotFolder", err)
	}
}
