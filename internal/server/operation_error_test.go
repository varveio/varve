// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
)

func TestOperationErrorLog(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelError})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	cause := errors.New("cannot read /private/mount-table")
	record := newTestRecord(t)
	record.backend.Mounts = func(context.Context) ([]mounts.Entry, error) {
		return nil, cause
	}
	handler := NewHandler(record.backend)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/machines/-/mounts", nil))

	var body apiv1.Error
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusInternalServerError || body.Error.Code != apiv1.ErrorCode(apierr.CodeInternal) ||
		body.Error.Message != "internal error" || strings.Contains(w.Body.String(), cause.Error()) {
		t.Fatalf("unexpected response: HTTP %d %s", w.Code, w.Body)
	}

	logs := json.NewDecoder(&output)
	var entry struct {
		Level     string `json:"level"`
		RequestID string `json:"request_id"`
		Error     string `json:"error"`
	}
	if err := logs.Decode(&entry); err != nil {
		t.Fatalf("expected an error log record: %v", err)
	}
	if body.Error.RequestID == nil || *body.Error.RequestID == "" ||
		entry.RequestID != *body.Error.RequestID || entry.Level != "ERROR" || entry.Error != cause.Error() {
		t.Fatalf("unexpected log record %+v for response %s", entry, w.Body)
	}
	if err := logs.Decode(&entry); err != io.EOF {
		t.Fatalf("expected only one log record, got %v after the first", err)
	}

	record.backend.Mounts = func(context.Context) ([]mounts.Entry, error) {
		return nil, errors.ErrUnsupported
	}
	w = httptest.NewRecorder()
	NewHandler(record.backend).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/machines/-/mounts", nil))
	if w.Code != http.StatusNotImplemented || output.Len() != 0 {
		t.Fatalf("expected a refusal without an error log, got HTTP %d and log %q", w.Code, &output)
	}
}

// A code of the domain that the contract names otherwise reaches a client
// under the contract's name, with the domain's message and details.
func TestDomainErrorRenamesAFilesystemOnAnotherMachine(t *testing.T) {
	details := map[string]any{"machine_id": "mch_d6jc2s8fctc5g3p2m7g0"}
	mapped := domainError(apierr.New(apierr.CodeFilesystemOnOtherMachine, "the Filesystem is on another machine", details), "work")

	var failure *apierr.Error
	if !errors.As(mapped, &failure) {
		t.Fatalf("mapped to %v, want an API error", mapped)
	}
	if failure.Code() != apierr.CodeOnOtherMachine || failure.Message() != "the Filesystem is on another machine" || failure.Details()["machine_id"] != details["machine_id"] {
		t.Errorf("mapped to %s %q %v, want %s with the domain's message and details", failure.Code(), failure.Message(), failure.Details(), apierr.CodeOnOtherMachine)
	}
}
