// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// TestAServerLogsARetentionFailure lists work three times through a
// server's record, with the folder of the first inventory made read-only
// after it is written: settling the third drops the first, whose files
// cannot then be removed, and the default logger, where varve serve's
// lines go, has the one line saying so, naming the third.
func TestAServerLogsARetentionFailure(t *testing.T) {
	if testtemp.IsRoot() {
		t.Skip("root can remove files from a read-only folder")
	}
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("atlas\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	home := Home(filepath.Join(work, "home"))
	selected, err := OpenServer(t.Context(), home, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = selected.Close() })
	record := &listerRecord{backend: selected.backend, store: selected.store, serve: wiredServer(t, selected.backend), home: home, work: work}
	record.Lister = swathtest.Lister{Served: record}
	if status, added := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "work", "kind": "filesystem", "settings": {"path": `+swathtest.JSONFilesystemPath(work)+`}}`); status != http.StatusCreated {
		t.Fatalf("add work: %d %v", status, added)
	}

	_, firstFolder := record.CompletedListing(t)
	holdRetentionFiles(t, firstFolder)
	record.CompletedListing(t)
	third, _ := record.CompletedListing(t)
	record.closeLister(t)

	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "level=ERROR") ||
		!strings.Contains(lines[0], `msg="listing files not all removed after retention"`) || !strings.Contains(lines[0], "inventory_id="+third) {
		t.Fatalf("log %q", log.String())
	}
}
