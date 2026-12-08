// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package loopback

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/localfs"
)

// TestAListenersOwnTokenFile makes a listener with a token of its own in
// a folder: the file is in that folder with the owner-only DACL the home's
// token has, and holds the token the listener accepts. Removing it once
// something else has removed it succeeds.
func TestAListenersOwnTokenFile(t *testing.T) {
	config, err := NewConfig(context.Background(), "127.0.0.1:0", nil)
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	listener, err := config.ListenWithNewToken(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.listener.Close()

	path := listener.TokenPath()
	if filepath.Dir(path) != folder {
		t.Errorf("token file %s, want it in %s", path, folder)
	}
	directory, user, err := openTokenHome(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	file, err := openRegularWindowsToken(directory, path, filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	ownerOnly := localfs.CheckWindowsOwnerOnly(file, user, "token file", true)
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if ownerOnly != nil {
		t.Errorf("token file: %v", ownerOnly)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !listener.secret.matches(strings.TrimSpace(string(content))) {
		t.Error("the listener does not accept the token in its file")
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := listener.RemoveTokenFile(); err != nil {
		t.Errorf("removing a token file already gone = %v, want nil", err)
	}
}
