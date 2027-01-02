// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/swathtest"
)

// sendRecord is a record served over HTTP with the Filesystem scratch of
// the machine sandbox at disk, a folder the server does not read.
type sendRecord struct {
	url     string
	home    service.Home
	disk    string
	id      string
	backend server.Backend
}

// limited is record served by another handler, with limits.
func (record sendRecord) limited(t *testing.T, limits server.HandlerLimits) sendRecord {
	t.Helper()
	api := httptest.NewServer(responsecheck.Handler(t, server.NewLimitedHandler(record.backend, limits)))
	t.Cleanup(api.Close)
	record.url = api.URL + "/api/v1"
	return record
}

func newSendRecord(t testing.TB) sendRecord {
	t.Helper()
	return newLoggedSendRecord(t, nil)
}

// newLoggedSendRecord is newSendRecord whose server logs to logger, or as
// NewAPIHandler does when it is nil.
func newLoggedSendRecord(t testing.TB, logger *slog.Logger) sendRecord {
	t.Helper()
	return openSendRecord(t, logger, nil)
}

// openSendRecord is newLoggedSendRecord over the backend that shape, when
// not nil, makes of the record's.
func openSendRecord(t testing.TB, logger *slog.Logger, shape func(*server.Backend)) sendRecord {
	t.Helper()
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	backend, closeRecord, err := service.OpenBackendWith(t.Context(), home, "test", testServiceOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	if shape != nil {
		shape(&backend)
	}
	if drops, ok := backend.DropOffs.(*dropoff.DropOffs); ok { // those of shape are not closed with the record
		t.Cleanup(drops.Close)
	}
	handler := service.NewAPIHandler(backend)
	if logger != nil {
		handler = server.NewLoggedHandler(backend, logger)
	}
	api := httptest.NewServer(responsecheck.Handler(t, handler))
	t.Cleanup(api.Close)

	record := sendRecord{url: api.URL + "/api/v1", home: home, disk: t.TempDir(), backend: backend}
	if err := os.WriteFile(filepath.Join(record.disk, "f"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, machine := record.post(t, "/machines", "application/json", `{"slug": "sandbox"}`)
	machineID := machine["machine"].(map[string]any)["id"].(string)
	status, added := record.post(t, "/storage", "application/json", `{"slug": "scratch", "filesystem": {"path": `+swathtest.JSONFilesystemPath(record.disk)+`, "machine_id": "`+machineID+`"}}`)
	if status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, added)
	}
	record.id = added["storage"].(map[string]any)["id"].(string)
	return record
}

// post sends body to route and decodes the answer.
func (record sendRecord) post(t testing.TB, route, media, body string) (int, map[string]any) {
	t.Helper()
	return record.send(t, http.MethodPost, route, media, body)
}

// send is post with another method.
func (record sendRecord) send(t testing.TB, method, route, media, body string) (int, map[string]any) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, record.url+route, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", media)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var answer map[string]any
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		t.Fatalf("%s %s: %d: %v", method, route, response.StatusCode, err)
	}
	return response.StatusCode, answer
}

func httpGet(t *testing.T, url string) (int, map[string]any) {
	t.Helper()
	response, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var answer map[string]any
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, answer
}
