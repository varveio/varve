// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
)

// failingBody is a body whose every read fails with err.
type failingBody struct{ err error }

func (body failingBody) Read([]byte) (int, error) { return 0, body.err }
func (body failingBody) Close() error             { return nil }

// TestUploadReadRefusals checks uploadReader error classification: read
// deadline at or before the send's deadline becomes 408, mid-stream disconnect
// becomes 499 CANCELED, and io.EOF is passed through cleanly.
func TestUploadReadRefusals(t *testing.T) {
	limits := uploadLimits{sendAllowance: time.Second}
	disconnect := errors.New("connection reset by peer")
	for _, test := range []struct {
		name     string
		err      error
		deadline time.Time
		status   int
		code     apierr.Code
		message  string
	}{
		{"read deadline at the send's", os.ErrDeadlineExceeded, time.Now().Add(-time.Millisecond), http.StatusRequestTimeout, apierr.CodeInvalidRequest, "within 1s"},
		{"read deadline before the send's", os.ErrDeadlineExceeded, time.Now().Add(time.Hour), http.StatusRequestTimeout, apierr.CodeInvalidRequest, "no bytes of the file arrived"},
		{"mid-stream disconnect", disconnect, time.Now().Add(time.Hour), 499, apierr.CodeCanceled, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := &uploadReader{body: failingBody{test.err}, controller: http.NewResponseController(httptest.NewRecorder()), deadline: test.deadline}
			_, err := reader.Read(make([]byte, 1))
			if !errors.Is(err, test.err) {
				t.Fatalf("read = %v, want %v", err, test.err)
			}
			refusal := limits.fileRefusal(t.Context(), err, "scratch")
			var answer *apierr.Error
			if !errors.As(refusal, &answer) {
				t.Fatalf("refusal = %v, want *apierr.Error", refusal)
			}
			if answer.HTTPStatus() != test.status || answer.Code() != test.code || !strings.Contains(answer.Message(), test.message) {
				t.Errorf("refusal = %d %s %q, want %d %s %q", answer.HTTPStatus(), answer.Code(), answer.Message(), test.status, test.code, test.message)
			}
		})
	}
	reader := &uploadReader{body: failingBody{io.EOF}, controller: http.NewResponseController(httptest.NewRecorder()), deadline: time.Now().Add(time.Hour)}
	if _, err := reader.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("io.EOF read = %v, want io.EOF", err)
	}
}

// deadlineRecorder counts SetReadDeadline calls through http.ResponseController.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	calls int
}

func (rec *deadlineRecorder) SetReadDeadline(time.Time) error {
	rec.calls++
	return nil
}

// TestUploadReaderThrottlesReadDeadlines verifies that rapid consecutive Read
// calls update SetReadDeadline once per deadlineUpdateInterval rather than on
// every Read.
func TestUploadReaderThrottlesReadDeadlines(t *testing.T) {
	rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	reader := &uploadReader{
		body:       io.NopCloser(strings.NewReader("abcdefghij")),
		controller: http.NewResponseController(rec),
		deadline:   time.Now().Add(time.Hour),
	}
	buf := make([]byte, 1)
	for range 10 {
		if _, err := reader.Read(buf); err != nil {
			t.Fatalf("Read = %v", err)
		}
	}
	if rec.calls != 1 {
		t.Errorf("SetReadDeadline calls for 10 immediate reads = %d, want 1", rec.calls)
	}
}

// TestDetachedErrorPreservesHTTPStatusAndSurvivesCanceledRequest verifies that
// detachedError preserves custom HTTP statuses (such as 408 and 413), logs
// internal and record failures with their deadline cause, and prevents
// operationError from rewriting a detached failure to 499 CANCELED even when
// the HTTP request's context is canceled.
func TestDetachedErrorPreservesHTTPStatusAndSurvivesCanceledRequest(t *testing.T) {
	for _, test := range []struct {
		name     string
		err      error
		status   int
		code     apierr.Code
		wantLogs bool
	}{
		{"408 timeout wrapping deadline", apierr.Wrap(apierr.CodeInvalidRequest, "commit timed out", nil, context.DeadlineExceeded).WithHTTPStatus(http.StatusRequestTimeout), http.StatusRequestTimeout, apierr.CodeInvalidRequest, false},
		{"413 too large wrapping deadline", apierr.Wrap(apierr.CodeInvalidRequest, "too large", nil, context.DeadlineExceeded).WithHTTPStatus(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge, apierr.CodeInvalidRequest, false},
		{"unclassified deadline becomes 500", context.DeadlineExceeded, http.StatusInternalServerError, apierr.CodeInternal, true},
		{"classified INTERNAL wrapping deadline stays 500", apierr.Wrap(apierr.CodeInternal, "the record did not answer", nil, context.DeadlineExceeded), http.StatusInternalServerError, apierr.CodeInternal, true},
		{"classified CANCELED becomes 500", apierr.Wrap(apierr.CodeCanceled, "canceled", nil, context.Canceled), http.StatusInternalServerError, apierr.CodeInternal, false},
		{"UNAVAILABLE wrapping deadline stays 503", apierr.Wrap(apierr.CodeUnavailable, "busy", nil, apierr.RecordFailure(context.DeadlineExceeded)), http.StatusServiceUnavailable, apierr.CodeUnavailable, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			detached := detachedError(test.err, "scratch")
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logBuf, nil))
			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), loggerKey{}, logger))
			cancel()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/storage/scratch/inventories/commit", nil).WithContext(ctx)
			rec := httptest.NewRecorder()
			operationError(rec, req, detached)
			if rec.Code != test.status {
				t.Errorf("operationError status = %d (body %s), want %d", rec.Code, rec.Body.String(), test.status)
			}
			if !strings.Contains(rec.Body.String(), string(test.code)) {
				t.Errorf("operationError body = %s, want code %s", rec.Body.String(), test.code)
			}
			if test.wantLogs && !strings.Contains(logBuf.String(), context.DeadlineExceeded.Error()) {
				t.Errorf("log = %q, want %q", logBuf.String(), context.DeadlineExceeded.Error())
			}
		})
	}
}
