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
// published. After the last, the live read is the next source
// (Refresher.ObserveRegistration).
const registrationAttempts = 3

// ErrAlreadyObserved ends a first observation of a path that has one.
var ErrAlreadyObserved = errors.New("storage: path already has an observation")

// ErrRegistrationGone ends a first observation whose registration was
// removed, or removed and made again by another call, before it published.
var ErrRegistrationGone = errors.New("storage: the registration is no longer registered")

// FirstObservationClaim is a registered path as a first observation, or a
// replacing read, found it: the registration, by its key, and the refresh
// generation its publication must still find, and the inventory handle
// attached then, which selects its source. The path is unobserved unless
// the claim allowed replacing an observation.
type FirstObservationClaim struct {
	RegistrationKey RegistrationKey
	Generation      int64
	Handle          InventoryHandleRecord
	Attached        bool
}

// MatchesHandle reports whether current, the inventory handle now attached to
// the storage (nil for none), is still the one claim was taken against, or
// still none. Two attached handles match when they name one listing of one
// inventory: the same inventory ID, location and manifest digest.
func (claim FirstObservationClaim) MatchesHandle(current *InventoryHandleRecord) bool {
	if current == nil || !claim.Attached {
		return current == nil && !claim.Attached
	}
	return sameValue(current.InventoryID, claim.Handle.InventoryID) &&
		current.Location == claim.Handle.Location &&
		current.ManifestSHA256 == claim.Handle.ManifestSHA256
}

// closeObserver closes an observer that holds resources.
func closeObserver(observer observation.MultiSource) {
	if closer, ok := observer.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
}
