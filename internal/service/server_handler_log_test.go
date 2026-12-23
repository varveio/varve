// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// TestAServerLogsARecordFailure adds a Filesystem, through a server's
// handler, to a record that cannot be written: the default logger, where
// varve serve's lines go, has the one record-failure line.
func TestAServerLogsARecordFailure(t *testing.T) {
	if testtemp.IsRoot() {
		t.Skip("root can write a read-only record")
	}
	home := Home(filepath.Join(t.TempDir(), "home"))
	created, err := OpenServer(t.Context(), home, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := created.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home.DatabasePath(), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home.DatabasePath(), 0o600) })
	selected, err := OpenServer(t.Context(), home, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = selected.Close() })

	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	client, err := apiclient.Local(selected.Handler())
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.AddStorageWithResponse(t.Context(), apiv1.CreateStorageRequest{Kind: apiv1.StorageKindFilesystem, Settings: swathtest.NewStorageSettings(apiv1.NewFilesystem{Path: t.TempDir()})})

	var failure *apierr.Error
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || len(lines) != 1 ||
		!strings.Contains(lines[0], "level=ERROR") || !strings.Contains(lines[0], `msg="record failure"`) {
		t.Fatalf("error %v, log %q", err, log.String())
	}
}
