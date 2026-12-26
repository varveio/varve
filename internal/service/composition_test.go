// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
)

// These tests pin what compose and useThisMachine give the service that
// OpenBackend serves: each answer here depends on one wired dependency.

// TestOpenBackendReportsAMachineMarkerMissing registers a marked
// Filesystem, removes its marker and asks for the marker report: the
// production composition reads the mount table and the marker.
func TestOpenBackendReportsAMachineMarkerMissing(t *testing.T) {
	ctx := t.Context()
	backend := openCompositionBackend(t)
	machine := "fixture-machine"
	if _, err := backend.Service.UpdateRecordMachine(ctx, storage.MachineUpdate{Slug: &machine}); err != nil {
		t.Fatal(err)
	}

	added, err := backend.Service.AddFilesystem(ctx, storage.NewFilesystem{Folder: t.TempDir(), WriteMarker: true})
	if err != nil {
		t.Fatal(err)
	}
	if added.Marker == nil || added.Marker.Outcome != storage.MarkerWritten {
		t.Fatalf("marker = %+v, want written", added.Marker)
	}
	if err := os.Remove(added.Marker.Path); err != nil {
		t.Fatal(err)
	}

	report, err := backend.Service.MachineMarkers(ctx)
	if err != nil {
		t.Fatalf("MachineMarkers() error = %v", err)
	}

	id := added.Resource.ID().String()
	if len(report.NotReachable) != 1 || report.NotReachable[0].Filesystem.ID != id || report.NotReachable[0].Reason != storage.UnreachableMarkerMissing {
		t.Fatalf("not reachable = %+v, want %s with reason missing", report.NotReachable, id)
	}
}

// TestOpenBackendNamesTheOwnMachineFromTheHostName adds the first
// Filesystem, which creates the record's own machine named from the host
// name as the data model gives it.
func TestOpenBackendNamesTheOwnMachineFromTheHostName(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Skipf("no host name: %v", err)
	}
	want := strings.Trim(regexp.MustCompile(`[^a-z0-9._-]+`).ReplaceAllString(strings.ToLower(host), "-"), "._-")
	if !storage.ValidSlug(want) || storage.ReservedSlug(want) {
		t.Skipf("host name %q gives no usable machine name", host)
	}
	backend := openCompositionBackend(t)
	slug := "fixture-filesystem"
	if want == slug {
		slug = "fixture-filesystem-2"
	}

	directory := filepath.Join(t.TempDir(), "données partagées")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	added, err := backend.Service.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: directory, Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}

	if got := added.Resource.Filesystem.Machine.Name; got != want {
		t.Fatalf("own machine name = %q, want %q from host name %q", got, want, host)
	}
}

// openCompositionBackend opens the production backend over a new home in
// a temporary folder of its own.
func openCompositionBackend(t *testing.T) server.Backend {
	t.Helper()
	backend, closeRecord, err := OpenBackendWith(t.Context(), Home(filepath.Join(t.TempDir(), "home")), "test", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })

	return backend
}
