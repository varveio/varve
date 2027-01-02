// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

//go:generate go run ./boundgen ../apiv1/api.gen.go bound_operations.gen.go

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// NewBoundHandler mounts the v1 operations under /api/v1 once and serves
// each request over the Backend bind gives it, for a server that holds
// many records and acts on one in each request: its routes are built once
// rather than a handler for each request. bind runs before the request is
// routed. An *apierr.Error from bind is the request's answer, as it is;
// any other error answers it as an internal error, logged to logger, or
// to the default logger when logger is nil. The handler keeps no answers:
// RecordVersion of a Backend bind gives is not read.
//
// A cursor holds across requests only where bind gives each the same
// cursor secret twice: to the Service (storage.New), whose key seals the
// anchor of a path cursor (storage.Service.PathAnchorKey), and to Explore
// (explore.New), whose keys authenticate the cursors of a listing of
// entries, a public Bucket's included. A cursor of a Bucket level read in
// name order from its inventory also carries a token of Explore's Bucket
// reader (explore.Readers.Buckets), and holds only where that reader
// accepts it. A cursor names no record: a composer that must refuse one
// record's cursor on another gives each record its own secret, to both.
//
// The handler checks, for each Backend bind gives, that its Service and
// Explore were given one secret (storage.CursorSecretID), and refuses one
// whose two differ. It cannot check what no single Backend shows: that
// the Backends it is given for one record across requests, or those that
// other processes serving the same record build, were given that
// record's secret. A composer whose record is served by several replicas
// configures each with the same secret.
//
// Refresh plans hold with the Service's secret too: a plan begun over one
// Backend is no plan of a Backend whose Service was given another secret.
// The Backends given no PlanUses share the handler's bound on used plans
// (maxUsedPlans). Past it, the completions of one can end the plans of
// another that expire first.
//
// A record failure bind answers with is logged. A Backend the handler
// cannot serve as it asks is refused, never served otherwise, as an
// internal error whose cause is logged (errBoundReadOnly,
// errBoundWithoutService, errServiceWithoutExplore,
// errCursorSecretsDiffer).
func NewBoundHandler(bind func(*http.Request) (Backend, error), logger *slog.Logger) http.Handler {
	return NewLimitedBoundHandler(bind, logger, HandlerLimits{})
}

// HandlerLimits are limits a host states for a handler, at most the
// contract's (api/v1/spec/api/uploadDropOffFile.md#the-body).
// A zero member keeps the contract's limit.
//
// SendAllowance is how long a file upload may take to arrive; a longer one is
// refused with 408.
type HandlerLimits struct {
	SendAllowance time.Duration

	// PlanSecret, when not empty, is what the key that signs the handler's
	// refresh plans is derived from. The open-source program never sets it.
	// Unset, each handler makes its own key in memory, and only the handler
	// that issued a plan accepts it, as the contract says
	// (api/v1/spec/api/beginPathRefresh.md).
	//
	// A host that sets it chooses otherwise: its handlers given one secret
	// accept each other's plans, across processes and restarts. Such a host
	// must also give their Backends one PlanUses, or a plan can be used once
	// at each handler.
	PlanSecret []byte
}

// life is the handlerLife of a new handler with limits. It panics for
// limits a host may not state.
func (limits HandlerLimits) life() handlerLife {
	uploads := defaultUploadLimits
	if limits.SendAllowance < 0 || limits.SendAllowance > uploads.sendAllowance {
		panic(fmt.Errorf("server: HandlerLimits.SendAllowance %s is not between 0 and the contract's %s", limits.SendAllowance, uploads.sendAllowance))
	}
	if limits.SendAllowance != 0 {
		uploads.sendAllowance = limits.SendAllowance
	}
	key := newPlanKey()
	if len(limits.PlanSecret) > 0 {
		key = planKeyFromSecret(limits.PlanSecret)
	}
	return handlerLife{planKey: key, planUses: NewPlanTable(maxUsedPlans), uploads: uploads}
}

// NewLimitedBoundHandler is NewBoundHandler with the limits a host
// states. It panics for limits over the contract's or below zero, as a
// composition that states one is wrong.
func NewLimitedBoundHandler(bind func(*http.Request) (Backend, error), logger *slog.Logger, limits HandlerLimits) http.Handler {
	life := limits.life()
	return newHandler(Backend{}, nil, func(r *http.Request) (*operations, error) {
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
		return newOperations(backend, life)
	}, logger)
}

// errBoundReadOnly refuses a read-only Backend from NewBoundHandler's
// bind: the handler's routes are built once, without the read-only
// refusals, so serving it would let it write.
var errBoundReadOnly = errors.New("NewBoundHandler cannot serve a read-only Backend")

// errBoundWithoutService refuses a Backend without a Service from
// NewBoundHandler's bind: the anchor of a path cursor the handler issues
// is sealed under a key derived from the Service's cursor secret, and
// without one each request would seal under a key of its own and refuse
// the cursor the last one gave.
var errBoundWithoutService = errors.New("NewBoundHandler cannot serve a Backend without a Service")

type boundOpsKey struct{}

// boundOps is the operations NewBoundHandler bound to ctx's request.
func boundOps(ctx context.Context) *operations {
	return ctx.Value(boundOpsKey{}).(*operations)
}
