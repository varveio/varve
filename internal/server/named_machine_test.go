// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

// TestAddFilesystemOfTheServersOwnMachineByIDWritesItsMarker adds a mount
// with the ID of the server's own machine and write_marker: the server
// reads the disk and writes the marker as without the ID, and the
// Filesystem then requires it.
func TestAddFilesystemOfTheServersOwnMachineByIDWritesItsMarker(t *testing.T) {
	record := newDiskRecord(t, "one", "two")
	one, two := filepath.Join(record.dir, "one"), filepath.Join(record.dir, "two")
	first := storageOf(record.add(t, body(`"slug": "first", `+folder(one)), http.StatusCreated))
	machine := first["filesystem"].(map[string]any)["machine_id"].(string)

	added := record.add(t, body(`"slug": "second", `+folder(two, `"write_marker": true`, `"machine_id": "`+machine+`"`)), http.StatusCreated)
	settings := storageOf(added)["filesystem"].(map[string]any)
	wantJSON(t, []any{settings["machine_id"], settings["marker_required"]}, `["`+machine+`", true]`)
	marker := filepath.Join(two, ".varveio-fs")
	wantJSON(t, added["marker"], `{"outcome": "written", "path": `+quote(marker)+`, "error": null}`)
	if content, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(content)) != storageOf(added)["id"] {
		t.Errorf("marker = %q, %v; want %s", content, err, storageOf(added)["id"])
	}
}

// TestAddMachineConflictSaysWhatDiffers words MACHINE_CONFLICT, which the
// command line prints as the server sends it, with the machine's slug and
// the member that differs.
func TestAddMachineConflictSaysWhatDiffers(t *testing.T) {
	client := localClient(t, newMachineRecord(t).backend)
	addMachine(t, client, `{"slug": "sandbox", "description": "The build sandbox"}`)

	_, err := client.AddMachineWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(`{"slug": "sandbox", "description": "Another"}`))
	failure := wantFailure(t, err, apierr.CodeMachineConflict, http.StatusConflict)
	if want := "the machine sandbox is recorded already, and its description is not the one given"; failure.Message() != want {
		t.Errorf("message = %q, want %q", failure.Message(), want)
	}
}
