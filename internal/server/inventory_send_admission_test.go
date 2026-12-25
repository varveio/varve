// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
)

func uploadRead(t *testing.T, err error) error {
	t.Helper()
	reader := &uploadReader{body: failingBody{err}, controller: http.NewResponseController(httptest.NewRecorder()), deadline: time.Now().Add(time.Hour)}
	_, got := reader.Read(make([]byte, 1))
	return got
}

// TestOnlyAnUploadThatDidNotArriveIsATimeout answers the failures of an upload.
// A read of the upload body past its deadline or allowance is 408; a downstream
// store timeout is 500 INTERNAL.
func TestOnlyAnUploadThatDidNotArriveIsATimeout(t *testing.T) {
	ended, cancel := context.WithCancelCause(t.Context())
	cancel(errSendTimedOut)
	readPastDeadline := fmt.Errorf("read upload: %w", uploadRead(t, os.ErrDeadlineExceeded))
	storeTimeout := fmt.Errorf("read the record: %w", os.ErrDeadlineExceeded)
	for _, test := range []struct {
		name   string
		ctx    context.Context
		err    error
		status int
		code   apierr.Code
	}{
		{"a read past its deadline", t.Context(), readPastDeadline, http.StatusRequestTimeout, apierr.CodeInvalidRequest},
		{"a read past its deadline once the allowance ended", ended, readPastDeadline, http.StatusRequestTimeout, apierr.CodeInvalidRequest},
		{"the allowance's end", ended, fmt.Errorf("read the record: %w", context.DeadlineExceeded), http.StatusRequestTimeout, apierr.CodeInvalidRequest},
		{"the store's network timeout", t.Context(), storeTimeout, http.StatusInternalServerError, apierr.CodeInternal},
		{"the store's network timeout once the allowance ended", ended, storeTimeout, http.StatusInternalServerError, apierr.CodeInternal},
	} {
		err := defaultUploadLimits.fileRefusal(test.ctx, test.err, "scratch")
		var answer *apierr.Error
		if !errors.As(err, &answer) || answer.HTTPStatus() != test.status || answer.Code() != test.code {
			t.Errorf("%s: %v, want %d %s", test.name, err, test.status, test.code)
		}
	}
}
