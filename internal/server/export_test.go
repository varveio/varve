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

// NewPlanTable is the PlanUses a handler keeps for its life, keeping at
// most max used plans, for a test.
func NewPlanTable(max int) PlanUses {
	return newPlanTable(max)
}
