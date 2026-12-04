// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
)

// TestAPanickingOperationAnswersInternal makes listMachineMounts panic
// once over HTTP: the answer is the v1 error envelope with code INTERNAL,
// the panic value is logged and not in the answer, and the next request is
// served.
func TestAPanickingOperationAnswersInternal(t *testing.T) {
	backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(filepath.Join(t.TempDir(), "home")), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })

	const secret = "untrusted-name"
	panicked := false
	backend.Mounts = func(context.Context) ([]mounts.Entry, error) {
		if !panicked {
			panicked = true
			panic(secret)
		}
		return nil, nil
	}
	var log bytes.Buffer
	httpServer := httptest.NewServer(server.NewLoggedHandler(backend, slog.New(slog.NewTextHandler(&log, nil))))
	t.Cleanup(httpServer.Close)

	status, body := getBody(t, httpServer.URL+"/api/v1/machines/-/mounts")
	var answer apiv1.Error
	if err := json.Unmarshal(body, &answer); err != nil || status != http.StatusInternalServerError ||
		answer.Error.Code != apiv1.ErrorCodeINTERNAL || answer.Error.RequestID == nil || strings.Contains(string(body), secret) {
		t.Fatalf("status %d, body %q, decode error %v", status, body, err)
	}
	if !strings.Contains(log.String(), secret) || !strings.Contains(log.String(), *answer.Error.RequestID) {
		t.Fatalf("log %q", log.String())
	}

	if status, body := getBody(t, httpServer.URL+"/api/v1/machines/-/mounts"); status != http.StatusOK {
		t.Fatalf("next request: status %d, body %q", status, body)
	}
}

// TestAPanicAfterARefusedBodyAborts makes the write of a refused body's
// error panic after its status is written: the answer is aborted, with no
// second status and no INTERNAL envelope after the first.
func TestAPanicAfterARefusedBodyAborts(t *testing.T) {
	handler := server.NewLoggedHandler(server.Backend{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/paths/query", strings.NewReader("{"))
	request.Header.Set("Content-Type", "application/json")
	w := &panickingWriter{ResponseRecorder: httptest.NewRecorder()}

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		handler.ServeHTTP(w, request)
	}()

	if recovered != http.ErrAbortHandler {
		t.Fatalf("recovered %v, want http.ErrAbortHandler", recovered)
	}
	if w.headers != 1 || w.Code != http.StatusBadRequest || w.Body.Len() != 0 {
		t.Fatalf("%d statuses, status %d, body %q", w.headers, w.Code, w.Body)
	}
}

// panickingWriter records an answer and panics on its first write of a
// body.
type panickingWriter struct {
	*httptest.ResponseRecorder
	headers  int
	panicked bool
}

func (w *panickingWriter) WriteHeader(status int) {
	w.headers++
	w.ResponseRecorder.WriteHeader(status)
}

func (w *panickingWriter) Write(data []byte) (int, error) {
	if !w.panicked {
		w.panicked = true
		panic("body write")
	}
	return w.ResponseRecorder.Write(data)
}

func getBody(t *testing.T, url string) (int, []byte) {
	t.Helper()
	response, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}

	return response.StatusCode, body
}
