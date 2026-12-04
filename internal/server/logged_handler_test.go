// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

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
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

// TestALoggedHandlerLogsARecordFailureToItsLogger adds a Filesystem to a
// record that cannot be written, through a handler given its own logger:
// that logger has the one record-failure line, and the default logger has
// nothing.
func TestALoggedHandlerLogsARecordFailureToItsLogger(t *testing.T) {
	if testtemp.IsRoot() {
		t.Skip("root can write a read-only record")
	}
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	_, closeRecord, err := service.OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := closeRecord(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home.DatabasePath(), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home.DatabasePath(), 0o600) })
	backend, closeRecord, err := service.OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })

	var fallback bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&fallback, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	var log bytes.Buffer
	client, err := apiclient.Local(server.NewLoggedHandler(backend, slog.New(slog.NewTextHandler(&log, nil))))
	if err != nil {
		t.Fatal(err)
	}

	var settings apiv1.NewStorageSettings
	if err := settings.FromNewFilesystem(apiv1.NewFilesystem{Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	_, err = client.AddStorageWithResponse(t.Context(), apiv1.CreateStorageRequest{Kind: apiv1.StorageKindFilesystem, Settings: settings})

	var failure *apierr.Error
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || len(lines) != 1 ||
		!strings.Contains(lines[0], "level=ERROR") || !strings.Contains(lines[0], `msg="record failure"`) {
		t.Fatalf("error %v, log %q", err, log.String())
	}
	if fallback.Len() != 0 {
		t.Fatalf("default logger has %q", fallback.String())
	}
}
