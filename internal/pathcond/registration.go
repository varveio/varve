// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

// RegistrationMethod is how a path came to be registered: manually, or
// automatically by a build of stored totals, which a later build may
// unregister. The record holds the three below; a client of the API
// tolerates others.
type RegistrationMethod string

const (
	// RegisteredManually is a path a request registered, or wrote a
	// description, tag or attribute on.
	RegisteredManually RegistrationMethod = "manual"
	// RegisteredByObjectCount is a folder of a Bucket a build registered
	// for holding at least its number of objects (storage.FiguresOptions.RegisterMinObjects).
	RegisteredByObjectCount RegistrationMethod = "object_count"
	// RegisteredAsParent is a folder a build registered for lying above a
	// manual registration (storage.FiguresOptions.RegisterParents).
	RegisteredAsParent RegistrationMethod = "parent"
)

// Automatic reports whether a build registered the path, which a later
// build may unregister: any method but manual, none counting as manual.
func (method RegistrationMethod) Automatic() bool {
	return method != "" && method != RegisteredManually
}
