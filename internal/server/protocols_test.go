// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// TestListProtocolsAnswersTheCommittedList finds listProtocols answering
// what api/v1/protocols.json holds, on a read-only server too. The file is
// stale when this fails: run go generate ./internal/server and read what
// changed, which is a change of the contract.
func TestListProtocolsAnswersTheCommittedList(t *testing.T) {
	committed, err := os.ReadFile(filepath.Join("..", "..", "api", "v1", "protocols.json"))
	if err != nil {
		t.Fatal(err)
	}
	backend := newTestRecord(t).backend
	for _, readOnly := range []bool{false, true} {
		backend.ReadOnly = readOnly
		status, answer := serveJSON(t, NewHandler(backend), http.MethodGet, "/api/v1/protocols", "")
		if status != http.StatusOK {
			t.Fatalf("read-only %t: %d %v", readOnly, status, answer)
		}
		wantJSON(t, answer, string(committed))
	}
}
