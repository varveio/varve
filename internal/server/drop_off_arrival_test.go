// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

// TestAFileThatDoesNotArrive answers the failures of an upload's body. It
// names fileRefusal, since the minute without a byte is too long to wait.
func TestAFileThatDoesNotArrive(t *testing.T) {
	ended, cancel := context.WithCancelCause(t.Context())
	cancel(errSendTimedOut)
	for _, test := range []struct {
		name   string
		ctx    context.Context
		err    error
		status int
		code   apierr.Code
	}{
		{"a minute without a byte", t.Context(), uploadRead(t, os.ErrDeadlineExceeded), http.StatusRequestTimeout, apierr.CodeInvalidRequest},
		{"the whole time", ended, errSendTimedOut, http.StatusRequestTimeout, apierr.CodeInvalidRequest},
		{"a body that broke off", t.Context(), uploadRead(t, io.ErrUnexpectedEOF), 499, apierr.CodeCanceled},
		{"the disk's own timeout", t.Context(), os.ErrDeadlineExceeded, http.StatusInternalServerError, apierr.CodeInternal},
	} {
		err := defaultUploadLimits.fileRefusal(test.ctx, test.err, "scratch")
		var answer *apierr.Error
		if !errors.As(err, &answer) || answer.HTTPStatus() != test.status || answer.Code() != test.code || len(answer.Details()) != 0 {
			t.Errorf("%s: %v, want %d %s", test.name, err, test.status, test.code)
		}
	}
}
