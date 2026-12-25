// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "context"

// Admission bounds when a server's reads of saved listings and writes to
// its record take their turns. A nil Admission admits every read and
// write at once.
//
// Implementations keep these rules:
//   - A request never waits for a turn while it already holds one.
//   - AdmitRead blocks until the read may start, and returns the context
//     the read runs under (which may end at the server's limit of a read)
//     and the release that gives the turn back, called once when the read
//     is over.
//   - On cancellation while waiting, AdmitRead returns the context's
//     cause (context.Cause). An error while ctx is live is either a
//     refusal the caller answers directly (such as UNAVAILABLE) or an
//     internal failure of the host.
//   - AdmitWrite runs before a record write begins, returning nil when
//     the write may proceed or an error that refuses it.
type Admission interface {
	AdmitRead(ctx context.Context) (context.Context, func(), error)
	AdmitWrite(ctx context.Context) error
}

// ReadAdmission adapts a read-admission function to Admission, admitting
// every write at once. A nil ReadAdmission admits every read at once.
type ReadAdmission func(ctx context.Context) (context.Context, func(), error)

// AdmitRead calls admit, or admits ctx at once when admit is nil.
func (admit ReadAdmission) AdmitRead(ctx context.Context) (context.Context, func(), error) {
	if admit == nil {
		return ctx, func() {}, nil
	}
	return admit(ctx)
}

// AdmitWrite admits every write at once.
func (ReadAdmission) AdmitWrite(context.Context) error {
	return nil
}
