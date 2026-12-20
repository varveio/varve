// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "github.com/varveio/varve/internal/pathcond"

// TagOrder is pathcond.TagOrder.
type TagOrder = pathcond.TagOrder

// NewTagOrder reads a tag value for ordering, as pathcond.NewTagOrder does.
func NewTagOrder(text string) TagOrder {
	return pathcond.NewTagOrder(text)
}
