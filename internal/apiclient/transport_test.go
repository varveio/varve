// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiclient

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

func TestVarveDoesNotDependOnHTTPTest(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "./cmd/varve")
	cmd.Dir = "../.."
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("list varve dependencies: %v\n%s", err, output)
	}

	for dependency := range strings.Lines(string(output)) {
		if strings.TrimSpace(dependency) == "net/http/httptest" {
			t.Fatal("varve depends on net/http/httptest")
		}
	}
}

func TestTransportDiscardsWriteAfterNoContent(t *testing.T) {
	transport := Transport{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
		if n, err := w.Write([]byte("payload")); n != 0 || err != http.ErrBodyNotAllowed {
			t.Fatalf("Write returned (%d, %v), want (0, ErrBodyNotAllowed)", n, err)
		}
	})}

	resp, err := transport.RoundTrip(httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != 0 {
		t.Fatalf("204 body = %q, want empty", body)
	}
}
