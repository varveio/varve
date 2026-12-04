// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func denyMarkerCreation(t *testing.T, record diskRecord, directory string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		record.creates.fail = syscall.EROFS
		return
	}

	// Deny FILE_ADD_FILE on this scratch root while retaining traversal,
	// so the real marker adapter reaches the attempted write.
	run := func(args ...string) {
		t.Helper()
		if output, err := exec.Command("icacls", args...).CombinedOutput(); err != nil {
			t.Fatalf("icacls: %v: %s", err, output)
		}
	}
	const everyone = "*S-1-1-0"
	run(directory, "/deny", everyone+":(WD)")
	t.Cleanup(func() { run(directory, "/remove:d", everyone) })

	probe, err := os.OpenFile(filepath.Join(directory, "write-probe"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		probe.Close()
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("creating a file in the denied directory = %v, want permission denied", err)
	}
}
