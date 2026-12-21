// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

//go:generate go run ./boundgen ../apiv1/api.gen.go bound_operations.gen.go

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
)

// NewBoundHandler mounts the v1 operations under /api/v1 once and serves
// each request over the Backend bind gives it, for a server that holds
// many records and acts on one in each request: its routes are built once
// rather than a handler for each request. bind runs before the request is
// routed. An *apierr.Error from bind is the request's answer, as it is;
// any other error answers it as an internal error, logged to logger, or
// to the default logger when logger is nil. The
// handler keeps no answers: RecordVersion of a Backend bind gives is not
// read. Cursors hold across requests whose Services were given one cursor
// secret, and a cursor names no record: a composer that must refuse one
// record's cursor on another gives each record's Service its own secret.
// A record failure bind answers with is logged. A Backend the handler cannot serve as it asks is refused, never
// served otherwise (errBoundReadOnly, errBoundWithoutService).
func NewBoundHandler(bind func(*http.Request) (Backend, error), logger *slog.Logger) http.Handler {
	return newHandler(Backend{}, boundOperations{}, func(r *http.Request) (*operations, error) {
		backend, err := bind(r)
		if err != nil {
			return nil, err
		}
		if backend.ReadOnly {
			return nil, errBoundReadOnly
		}
		if backend.Service == nil {
			return nil, errBoundWithoutService
		}
		backend.RecordVersion = nil
		return newOperations(backend), nil
	}, logger)
}

// errBoundReadOnly refuses a read-only Backend from NewBoundHandler's
// bind: the handler's routes are built once, without the read-only
// refusals, so serving it would let it write.
var errBoundReadOnly = errors.New("NewBoundHandler cannot serve a read-only Backend")

// errBoundWithoutService refuses a Backend without a Service from
// NewBoundHandler's bind: a cursor the handler issues is sealed under a
// key derived from the Service's cursor secret, and without one each
// request would seal under a key of its own and refuse the cursor the
// last one gave.
var errBoundWithoutService = errors.New("NewBoundHandler cannot serve a Backend without a Service")

type boundOpsKey struct{}

// boundOps is the operations NewBoundHandler bound to ctx's request.
func boundOps(ctx context.Context) *operations {
	return ctx.Value(boundOpsKey{}).(*operations)
}
