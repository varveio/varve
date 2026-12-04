// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// testOwnMachine is the record's own machine a test's first Filesystem
// creates.
var testOwnMachine = storage.OwnMachine{ID: extid.Payload{0xfe, 0x01}, Name: "test-machine"}
