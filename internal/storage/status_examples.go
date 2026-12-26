// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// ErrStatusExamplesCondition reports a StatusRequest.Examples filter that
// carries a Condition, which status examples do not support.
var ErrStatusExamplesCondition error = apierr.New(apierr.CodeNotImplemented, "status examples do not support filter conditions", nil)

// statusExampleLimit is how many examples a status reads at most: one more
// than it shows, to tell whether there are more.
const statusExampleLimit = 6

// StatusExampleRead is one read of the registered paths a status may show as
// examples: those Filter selects whose effective tags match the request's
// StatusRequest.ExampleTags.
type StatusExampleRead struct {
	Filter PathFilter

	// Outside, when set, leaves out the paths at or under it.
	Outside *StatusPlace

	// Described are the passes of the read, in order: true for the paths
	// with a description, false for those without one. A pass reads every
	// storage before the next pass begins.
	Described []bool

	// Limit is how many paths the read answers at most.
	Limit int
}

// StatusExamples chooses the examples of request, which asks for them, and
// returns them in the order they are shown. It sets result's
// LocalExampleCount and MoreExamples.
//
// Unless the request names a storage or a machine, the examples are those
// at or under result.Nearest. When these are too few and the request names
// tags, one example from elsewhere, the shared one, follows them. With none
// there, or no such place, they are those of the whole filter.
//
// read answers one read in a store's own snapshot, storage by storage in the
// filter's order. Where the filter names a path, the paths of a storage come
// nearest first. A filter carrying a Condition is refused with
// ErrStatusExamplesCondition before read is called. An error of read ends the
// choice and is returned as it is.
func StatusExamples[T any](request StatusRequest, result *StatusSnapshot, read func(StatusExampleRead) ([]T, error)) ([]T, error) {
	filter := *request.Examples
	if filter.Condition != nil {
		return nil, ErrStatusExamplesCondition
	}
	tagged := len(request.ExampleTags) > 0
	described := []bool{true}
	if tagged {
		described = []bool{true, false}
	}

	if nearest := result.Nearest; nearest != nil && len(filter.StorageIDs) == 0 && filter.Machine == nil {
		local := filter
		local.StorageIDs = []extid.StorageID{nearest.StorageID}
		local.Path = &nearest.Path
		examples, err := read(StatusExampleRead{Filter: local, Described: described, Limit: statusExampleLimit})
		if err != nil {
			return nil, err
		}
		result.LocalExampleCount = len(examples)
		if len(examples) > 0 {
			if len(examples) == statusExampleLimit || !tagged {
				return examples, nil
			}
			shared, err := read(StatusExampleRead{Filter: filter, Outside: nearest, Described: described, Limit: 2})
			if err != nil {
				return nil, err
			}
			result.MoreExamples = len(shared) > 1
			return append(examples, shared[:min(len(shared), 1)]...), nil
		}
	}

	return read(StatusExampleRead{Filter: filter, Described: described, Limit: statusExampleLimit})
}
