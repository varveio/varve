// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"log/slog"
	"net/http"
)

// NewLimitedHandler is NewHandler with limits, for a test.
func NewLimitedHandler(backend Backend, limits HandlerLimits) http.Handler {
	return newLoggedHandler(backend, slog.Default(), limits)
}
