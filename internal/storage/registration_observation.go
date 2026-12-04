// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"time"

	"github.com/varveio/varve/internal/observation"
)

// registrationLiveBudget bounds the live read that gives a newly
// registered path its figures when no inventory has them.
const registrationLiveBudget = 5 * time.Second

// registrationAttempts bounds how often a first observation selects its
// source again because the inventory it read was replaced before it
// published.
const registrationAttempts = 3

// ErrAlreadyObserved ends a first observation of a path that has one.
var ErrAlreadyObserved = errors.New("storage: path already has an observation")

// ErrRegistrationGone ends a first observation whose registration was
// removed, or removed and made again by another call, before it published.
var ErrRegistrationGone = errors.New("storage: the registration is no longer registered")

// FirstObservationClaim is an unobserved registered path as a first
// observation found it: the registration and refresh generation its
// publication must still find, and the inventory handle attached then,
// which selects its source.
type FirstObservationClaim struct {
	// RegistrationKey identifies the repository row for this registration.
	RegistrationKey int64
	RegisteredAt    time.Time
	Generation      int64
	Handle          InventoryHandleRecord
	Attached        bool
}

// closeObserver closes an observer that holds resources.
func closeObserver(observer observation.MultiSource) {
	if closer, ok := observer.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
}
