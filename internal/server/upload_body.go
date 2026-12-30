// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"time"

	"github.com/varveio/varve/internal/apierr"
)

// streamedBody is the form of a request body that its operation reads as it
// arrives, outside requestBodies.
type streamedBody struct {
	media string
}

// streamedRoutes holds, by route pattern, each operation whose body is a
// streamedBody.
var streamedRoutes = map[string]streamedBody{
	"PUT /api/v1/storage/{storage}/drop-offs/{handle}/files": {media: "application/octet-stream"},
}

// uploadLimits bound the drop-off file uploads a handler receives.
// sendAllowance is how long one file may take to arrive whole. A host may
// lower it (HandlerLimits).
type uploadLimits struct {
	sendAllowance time.Duration
}

// defaultUploadLimits are the limits of the contract
// (api/v1/spec/api/uploadDropOffFile.md#the-body).
var defaultUploadLimits = uploadLimits{sendAllowance: 30 * time.Minute}

// uploadReadAllowance is how long the server waits for the next bytes of a
// file being uploaded. It takes the place of the server's read timeout for
// the whole request, which a large file takes longer than.
const uploadReadAllowance = time.Minute

// deadlineUpdateInterval throttles SetReadDeadline syscalls on fast streams so
// large uploads do not issue a syscall on every Read call.
const deadlineUpdateInterval = time.Second

// errSendTimedOut is the cause of a send's context ended by its allowance
// (uploadLimits.sendAllowance).
var errSendTimedOut = errors.New("the file did not arrive in time")

// timedOut refuses with status 408 a body that did not arrive within the
// time that message, a format, names.
func timedOut(message string, within time.Duration) error {
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(message, within), nil).WithHTTPStatus(http.StatusRequestTimeout)
}

// accept returns r, a request of a streamed route, with a body to be read
// as it arrives, each read within uploadReadAllowance. The request's context,
// and its last read, end limits.sendAllowance from now; the caller calls done
// when the request ends. It refuses, writing to w, a body of another media
// type, and then returns a nil request.
func (limits uploadLimits) accept(w, server http.ResponseWriter, r *http.Request, streamed streamedBody) (accepted *http.Request, done func()) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != streamed.media {
		invalidRequest(w, r, errors.New("expected Content-Type "+streamed.media))
		return nil, func() {}
	}

	deadline := time.Now().Add(limits.sendAllowance)
	ctx, cancel := context.WithDeadlineCause(r.Context(), deadline, errSendTimedOut)
	controller := http.NewResponseController(server)
	// The answer is written once the body is read and stored, which can take
	// longer than a server's write timeout.
	_ = controller.SetWriteDeadline(time.Time{})
	accepted = r.WithContext(ctx)
	accepted.Body = &uploadReader{body: r.Body, controller: controller, deadline: deadline}
	return accepted, cancel
}

// uploadReader is the body of an upload request, advancing the connection's
// read deadline uploadReadAllowance ahead (throttled to at most once per
// second), never past deadline.
type uploadReader struct {
	body         io.ReadCloser
	controller   *http.ResponseController
	deadline     time.Time
	lastDeadline time.Time
}

func (reader *uploadReader) Read(p []byte) (int, error) {
	now := time.Now()
	if reader.lastDeadline.IsZero() || now.Sub(reader.lastDeadline) >= deadlineUpdateInterval {
		next := now.Add(uploadReadAllowance)
		if next.After(reader.deadline) {
			next = reader.deadline
		}
		// An in-process transport has no connection to set a deadline on.
		_ = reader.controller.SetReadDeadline(next)
		reader.lastDeadline = now
	}
	n, err := reader.body.Read(p)
	if err != nil && err != io.EOF {
		// A read that waited until the send's deadline ended at its
		// allowance, whether or not the context's timer has fired yet.
		if errors.Is(err, os.ErrDeadlineExceeded) && !time.Now().Before(reader.deadline) {
			err = fmt.Errorf("%w: %w", errSendTimedOut, err)
		}
		err = uploadReadError{err}
	}
	return n, err
}

func (reader *uploadReader) Close() error {
	return reader.body.Close()
}

// uploadReadError is a failure reading an uploaded body, distinguishing a
// broken or timed-out client stream from a downstream failure.
type uploadReadError struct {
	err error
}

func (failure uploadReadError) Error() string { return failure.err.Error() }

func (failure uploadReadError) Unwrap() error { return failure.err }

// uploadTimedOut reports whether err is a read of an upload body that passed
// its read or total deadline.
func uploadTimedOut(err error) bool {
	var read uploadReadError
	return errors.As(err, &read) && errors.Is(read.err, os.ErrDeadlineExceeded)
}

// fileRefusal is the answer to err, the failure of an upload. It is 408 when
// the body or its next bytes did not arrive in time, and 499 CANCELED when
// the client stream broke off mid-upload.
func (limits uploadLimits) fileRefusal(ctx context.Context, err error, storageParam string) error {
	var broken uploadReadError
	switch {
	case errors.Is(err, errSendTimedOut), isContextError(err) && errors.Is(context.Cause(ctx), errSendTimedOut):
		return timedOut("the file did not arrive within %s", limits.sendAllowance)
	case uploadTimedOut(err):
		return timedOut("no bytes of the file arrived for %s", uploadReadAllowance)
	case errors.As(err, &broken):
		return canceled(err)
	}
	return domainError(err, storageParam)
}
