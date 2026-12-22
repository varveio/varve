// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

// RegistrationMethod is how a path came to be registered: manually, or
// automatically by a build of stored totals, which a later build may
// unregister. The record holds the three below; a client of the API
// tolerates others.
//
// An automatic registration exists so that its folder has stored totals.
// It counts as a registered path only where stored totals or patterns are
// the question; everywhere else, unless the request asks for automatic
// registrations, it is a folder that is not registered, so that no answer
// changes when a build registers or unregisters folders (*Automatic
// registrations* in api/v1/spec/api/wire-rules.md). Each place that
// counts or skips them says why where it does.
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

// Manual reports whether a person registered the path: the method is
// manual or none, the opposite of Automatic.
func (method RegistrationMethod) Manual() bool {
	return !method.Automatic()
}
